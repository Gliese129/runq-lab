// Package flowmigrate moves a runq database of the job/task model into a
// new database of the flow model. It is a one-time tool: runq itself never
// reads the old tables (store.ErrLegacyDatabase).
//
// The mapping, nothing merged and nothing dropped silently:
//
//	job              → a flow with one step and one table of the same name
//	submission batch → a flow run (seq kept)
//	task             → a run (version, scheduler id, directory, status, times kept)
//	run name + experiment params → a cell; the name stays as the param "cell"
//	id "xx12345678"  → "xx-12345678" ("jb…" becomes "ex-…")
//
// Directories on the targets are never touched: task_dir, log_path, the
// command and the environment keep the old spelling, because that is where
// the files are.
package flowmigrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
)

// CellParam holds a run's old name: cells have no names any more, and the
// name is what saved views and the researcher tell cells apart by.
const CellParam = "cell"

// StepName is the one step of a migrated flow.
const StepName = "run"

// MigrationName marks a migrated database in store_migrations.
const MigrationName = "jobs-to-flows-v1"

// Options say what to migrate.
type Options struct {
	From string // the old database; opened read-only
	To   string // the new database; must not exist
	// SubmitParams are, per target, the params its submit template reads:
	// external scope even where a project never declared them.
	SubmitParams map[string][]string
	Now          time.Time // recorded as the migration time; zero = now
}

// Run migrates and verifies. The new database appears at opt.To only when
// every check passed; a failure leaves nothing behind.
func Run(ctx context.Context, opt Options) (*Report, error) {
	if _, err := os.Stat(opt.To); err == nil {
		return nil, fmt.Errorf("%s exists: choose a new file", opt.To)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	old, err := openOld(ctx, opt.From)
	if err != nil {
		return nil, err
	}
	defer old.Close()

	tmp := opt.To + ".partial"
	removeDB(tmp)
	defer removeDB(tmp)
	st, err := store.Open(tmp)
	if err != nil {
		return nil, fmt.Errorf("create new database: %w", err)
	}
	defer st.Close()
	// The file is rebuilt from scratch on any failure.
	if _, err := st.DB().ExecContext(ctx, `PRAGMA synchronous=OFF`); err != nil {
		return nil, err
	}
	m := &migrator{ctx: ctx, old: old, st: st, opt: opt, rep: &Report{}}
	for _, step := range []struct {
		what string
		do   func() error
	}{
		{"read old database", m.load},
		{"projects and sections", m.copyProjects},
		{"experiments", m.jobs},
		{"metrics and results", m.copyData},
		{"views", m.views},
		{"finish", m.finish},
		{"verify", m.verify},
	} {
		if err := step.do(); err != nil {
			return m.rep, fmt.Errorf("%s: %w", step.what, err)
		}
	}
	if len(m.rep.Mismatches) > 0 {
		return m.rep, fmt.Errorf("verify: %d difference(s) between the databases, first: %s", len(m.rep.Mismatches), m.rep.Mismatches[0])
	}
	if err := singleFile(ctx, st); err != nil {
		return m.rep, err
	}
	return m.rep, os.Rename(tmp, opt.To)
}

// singleFile closes a database into one plain file, no WAL next to it: what
// is renamed is complete. runq turns WAL on again when it opens it.
func singleFile(ctx context.Context, st *store.Store) error {
	var mode string
	if err := st.DB().QueryRowContext(ctx, `PRAGMA journal_mode=DELETE`).Scan(&mode); err != nil || mode != "delete" {
		return fmt.Errorf("close the new database into one file: journal mode %q, %v", mode, err)
	}
	return st.Close()
}

// openOld opens the old database read-only, inside one read transaction so
// every query sees the same moment.
func openOld(ctx context.Context, path string) (*oldDB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('jobs', 'tasks', 'job_batches')`).Scan(&n); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if n != 3 {
		db.Close()
		return nil, fmt.Errorf("%s is not a runq database of the job/task model", path)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &oldDB{db: db, tx: tx}, nil
}

type oldDB struct {
	db *sql.DB
	tx *sql.Tx
}

func (o *oldDB) Close() {
	_ = o.tx.Rollback()
	_ = o.db.Close()
}

func removeDB(path string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
}

type migrator struct {
	ctx context.Context
	old *oldDB
	st  *store.Store
	opt Options
	rep *Report

	jobList  []*oldJob
	projects map[string]*oldProject
	sections map[string]string // id → name
	ids      map[string]string // every old id → its new one
}

type oldProject struct {
	id     string
	config *project.Config
}

type oldJob struct {
	id, project, description, note, configJSON, status, target, sectionID string
	created                                                               int64
	finished, refreshed, archived                                         sql.NullInt64
	tags                                                                  string

	config  jobConfig
	name    string // table and flow name, unique in its section
	batches []*oldBatch
	tasks   []*oldTask
	last    map[string]int    // cell name → highest version handed out
	rules   flow.Rules        // what makes a cell
	picks   map[string]string // cell name → task pinned by hand
}

type oldBatch struct {
	seq                                int
	submitted                          int64
	name, description, command, target string
	configJSON, draft                  string
	config                             jobConfig
	frID                               string
	tasks                              []*oldTask
}

// oldTask is a task and what it becomes.
type oldTask struct {
	run        store.Run
	name       string // run name, "" before rc6
	seq        int
	superseded string
	retries    [2]int // retry_count, max_retry
	orphaned   sql.NullInt64
	timing     sql.NullString

	cellParams map[string]any
}

// jobConfig is the part of an old job.yaml snapshot the migration reads.
type jobConfig struct {
	Name            string           `json:"name"`
	Command         string           `json:"command"`
	SourcePath      string           `json:"source_path"`
	Baseline        string           `json:"baseline"`
	Tasks           []map[string]any `json:"tasks"`
	SchedulerParams []string         `json:"scheduler_params"`
	InfraParams     []string         `json:"infra_params"`
	EffectiveConfig *project.Config  `json:"effective_config"`
	Overrides       struct {
		GPUs *int              `json:"gpus_per_task"`
		Env  map[string]string `json:"env"`
	} `json:"overrides"`
}

var oldID = regexp.MustCompile(`^(?:pj|ex|jb|tk)[0-9a-f]{8}$`)

// NewID is an old id in the new spelling; other strings come back as they
// are. Experiments were "jb…" before they were "ex…"; both are tables now.
func NewID(id string) string {
	if !oldID.MatchString(id) {
		return id
	}
	kind := id[:2]
	if kind == "jb" {
		kind = "ex"
	}
	return kind + "-" + id[2:]
}

// newSource renames the run of a result source id ("<task>@<producer>").
func newSource(id string) string {
	task, producer, ok := strings.Cut(id, "@")
	if !ok {
		return NewID(id)
	}
	return NewID(task) + "@" + producer
}

// derivedID is a stable id for something that had none, so migrating the
// same database again gives the same ids.
func derivedID(kind string, parts ...string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + strings.Join(parts, "\x00")))
	return kind + "-" + hex.EncodeToString(sum[:4])
}

// load reads the jobs, batches and tasks, and gives everything its new id
// and name.
func (m *migrator) load() error {
	m.projects, m.sections, m.ids = map[string]*oldProject{}, map[string]string{}, map[string]string{}
	if err := m.each(`SELECT name, COALESCE(id, ''), config_json FROM projects`, func(r *sql.Rows) error {
		var name, id, raw string
		if err := r.Scan(&name, &id, &raw); err != nil {
			return err
		}
		cfg := &project.Config{}
		if err := json.Unmarshal([]byte(raw), cfg); err != nil {
			return fmt.Errorf("project %s: %w", name, err)
		}
		if !oldID.MatchString(id) {
			return fmt.Errorf("project %s has id %q, not an old project id", name, id)
		}
		m.projects[name] = &oldProject{id: id, config: cfg}
		m.ids[id] = NewID(id)
		return nil
	}); err != nil {
		return err
	}
	if err := m.each(`SELECT id, name FROM sections`, func(r *sql.Rows) error {
		var id, name string
		if err := r.Scan(&id, &name); err != nil {
			return err
		}
		m.sections[id] = name
		return nil
	}); err != nil {
		return err
	}
	byID := map[string]*oldJob{}
	if err := m.each(`SELECT id, project_name, COALESCE(description, ''), COALESCE(note, ''), config_json, status, target,
		COALESCE(section_id, ''), COALESCE(created_at, 0), finished_at, refreshed_at, archived_at, COALESCE(tags, '')
		FROM jobs ORDER BY created_at, rowid`, func(r *sql.Rows) error {
		j := &oldJob{last: map[string]int{}, picks: map[string]string{}}
		if err := r.Scan(&j.id, &j.project, &j.description, &j.note, &j.configJSON, &j.status, &j.target,
			&j.sectionID, &j.created, &j.finished, &j.refreshed, &j.archived, &j.tags); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(j.configJSON), &j.config); err != nil {
			return fmt.Errorf("experiment %s: %w", j.id, err)
		}
		if m.projects[j.project] == nil {
			return fmt.Errorf("experiment %s is in project %q, which is not registered", j.id, j.project)
		}
		if _, ok := m.sections[j.sectionID]; !ok && j.sectionID != "" {
			return fmt.Errorf("experiment %s is in section %s, which does not exist", j.id, j.sectionID)
		}
		byID[j.id] = j
		m.jobList = append(m.jobList, j)
		m.ids[j.id] = NewID(j.id)
		return nil
	}); err != nil {
		return err
	}
	batches := map[string]map[int]*oldBatch{}
	if err := m.each(`SELECT job_id, seq, submitted_at, name, description, command, target, config_json, COALESCE(draft_id, '')
		FROM job_batches ORDER BY job_id, seq`, func(r *sql.Rows) error {
		var job string
		b := &oldBatch{}
		if err := r.Scan(&job, &b.seq, &b.submitted, &b.name, &b.description, &b.command, &b.target, &b.configJSON, &b.draft); err != nil {
			return err
		}
		j := byID[job]
		if j == nil {
			return nil // counted by verify
		}
		if b.configJSON == "" {
			b.configJSON = j.configJSON
		}
		if err := json.Unmarshal([]byte(b.configJSON), &b.config); err != nil {
			return fmt.Errorf("experiment %s submission %d: %w", job, b.seq, err)
		}
		if batches[job] == nil {
			batches[job] = map[int]*oldBatch{}
		}
		// The first submission keeps the experiment's own hex.
		b.frID = "fr-" + job[2:]
		if b.seq != 1 {
			b.frID = derivedID("fr", job, fmt.Sprint(b.seq))
		}
		batches[job][b.seq] = b
		j.batches = append(j.batches, b)
		return nil
	}); err != nil {
		return err
	}
	if err := m.loadTasks(byID, batches); err != nil {
		return err
	}
	if err := m.each(`SELECT job_id, cell, last FROM cell_versions`, func(r *sql.Rows) error {
		var job, cell string
		var last int
		if err := r.Scan(&job, &cell, &last); err != nil {
			return err
		}
		if j := byID[job]; j != nil {
			j.last[cell] = last
		}
		return nil
	}); err != nil {
		return err
	}
	if err := m.each(`SELECT job_id, cell, task_id FROM cell_picks`, func(r *sql.Rows) error {
		var job, cell, task string
		if err := r.Scan(&job, &cell, &task); err != nil {
			return err
		}
		if j := byID[job]; j != nil {
			j.picks[cell] = task
		}
		return nil
	}); err != nil {
		return err
	}
	if err := m.checkNewIDs(); err != nil {
		return err
	}
	m.nameFlows()
	return nil
}

func (m *migrator) loadTasks(jobs map[string]*oldJob, batches map[string]map[int]*oldBatch) error {
	return m.each(`SELECT id, job_id, project_name, command, params_json, gpus_needed, COALESCE(gpus, ''), target, status,
		retry_count, max_retry, COALESCE(pid, 0), COALESCE(start_time, 0), COALESCE(log_path, ''), COALESCE(working_dir, ''),
		COALESCE(env_json, ''), resumable, COALESCE(extra_args, ''), COALESCE(uid, 0), COALESCE(timeout, 0),
		enqueued_at, started_at, finished_at, COALESCE(task_dir, ''), COALESCE(external_id, ''), COALESCE(status_source, ''),
		kill_requested, COALESCE(native_state, ''), COALESCE(queue, ''), COALESCE(failure_detail, ''), target_generation,
		timing_json, location, max_inflight_exempt, orphaned_at, COALESCE(run_name, ''), batch_seq, COALESCE(superseded_by, ''), version
		FROM tasks ORDER BY enqueued_at, rowid`, func(r *sql.Rows) error {
		t := &oldTask{}
		u := &t.run
		var id, job string
		var enqueued int64
		var started, finished sql.NullInt64
		if err := r.Scan(&id, &job, &u.ProjectName, &u.Command, &u.ParamsJSON, &u.GPUsNeeded, &u.GPUs, &u.Target, &u.Status,
			&t.retries[0], &t.retries[1], &u.PID, &u.StartTime, &u.LogPath, &u.WorkingDir,
			&u.EnvJSON, &u.Resumable, &u.ExtraArgs, &u.UID, &u.Timeout,
			&enqueued, &started, &finished, &u.TaskDir, &u.ExternalID, &u.StatusSource,
			&u.KillRequested, &u.NativeState, &u.Queue, &u.FailureDetail, &u.TargetGeneration,
			&t.timing, &u.Location, &u.MaxInflightExempt, &t.orphaned, &t.name, &t.seq, &t.superseded, &u.Version); err != nil {
			return err
		}
		j := jobs[job]
		if j == nil {
			return fmt.Errorf("run %s belongs to experiment %s, which does not exist", id, job)
		}
		b := batches[job][t.seq]
		if b == nil {
			return fmt.Errorf("run %s belongs to submission %d of %s, which does not exist", id, t.seq, job)
		}
		u.ID, u.FlowRunID, u.Step, u.ExperimentID = NewID(id), b.frID, StepName, NewID(job)
		u.EnqueuedAt = time.Unix(enqueued, 0)
		u.StartedAt, u.FinishedAt = unixPtr(started), unixPtr(finished)
		u.ShardCount = 1
		m.ids[id] = u.ID
		j.tasks = append(j.tasks, t)
		b.tasks = append(b.tasks, t)
		return nil
	})
}

// checkNewIDs refuses to go on when two old ids meet in one new id.
func (m *migrator) checkNewIDs() error {
	seen := map[string]string{}
	add := func(id, of string) error {
		if prev, ok := seen[id]; ok {
			return fmt.Errorf("%s and %s would both become %s", prev, of, id)
		}
		seen[id] = of
		return nil
	}
	for old, id := range m.ids {
		if err := add(id, old); err != nil {
			return err
		}
	}
	for _, j := range m.jobList {
		for _, b := range j.batches {
			if err := add(b.frID, fmt.Sprintf("%s submission %d", j.id, b.seq)); err != nil {
				return err
			}
		}
	}
	return nil
}

// nameFlows gives every job the name of its flow and table: its own, else
// its note (what runq showed before experiments had names), else its id. A
// flow name is unique in its section, so later ones of the same name get a
// number — each stays its own table until the researcher joins them.
func (m *migrator) nameFlows() {
	taken := map[string]bool{}
	for _, j := range m.jobList {
		base := firstLine(j.config.Name)
		if base == "" {
			base = firstLine(j.note)
		}
		if base == "" {
			base = firstLine(j.description)
		}
		if base == "" {
			base = NewID(j.id)
		}
		key := func(name string) string { return j.project + "\x00" + j.sectionID + "\x00" + name }
		j.name = base
		for n := 2; taken[key(j.name)]; n++ {
			j.name = fmt.Sprintf("%s (%d)", base, n)
		}
		taken[key(j.name)] = true
		if j.name != base {
			m.rep.Renamed = append(m.rep.Renamed, Renamed{Experiment: NewID(j.id), Project: j.project, Section: m.sections[j.sectionID], From: base, To: j.name})
		}
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

// cellRules are the params that do not make a cell of this job: what the
// submission recorded, what the project declared then and declares now, and
// what the target's submit template reads. The last two are how runq will
// tell the cells of the next submission apart.
func (m *migrator) cellRules(j *oldJob) flow.Rules {
	r := flow.Rules{External: map[string]bool{}, Infra: map[string]bool{}, Flags: map[string]bool{}}
	mark := func(set map[string]bool, names []string) {
		for _, n := range names {
			set[n] = true
		}
	}
	configs := []*project.Config{m.projects[j.project].config, j.config.EffectiveConfig}
	mark(r.External, j.config.SchedulerParams)
	mark(r.Infra, j.config.InfraParams)
	mark(r.External, m.opt.SubmitParams[j.target])
	for _, b := range j.batches {
		mark(r.External, b.config.SchedulerParams)
		mark(r.Infra, b.config.InfraParams)
		configs = append(configs, b.config.EffectiveConfig)
	}
	for _, c := range configs {
		if c == nil {
			continue
		}
		for n := range c.ExternalParams() {
			r.External[n] = true
		}
		for n := range c.InfraParams() {
			r.Infra[n] = true
		}
		for n := range c.FlagParams() {
			r.Flags[n] = true
		}
	}
	return r
}

func unixPtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0)
	return &t
}

// each runs a query on the old database.
func (m *migrator) each(query string, fn func(*sql.Rows) error, args ...any) error {
	return eachRow(m.ctx, m.old.tx, query, fn, args...)
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func eachRow(ctx context.Context, q queryer, query string, fn func(*sql.Rows) error, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (m *migrator) exec(query string, args ...any) error {
	_, err := m.st.DB().ExecContext(m.ctx, query, args...)
	return err
}

func sortedKeys[V any](in map[string]V) []string {
	out := make([]string, 0, len(in))
	for k := range in {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
