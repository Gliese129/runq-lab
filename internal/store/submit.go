package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gliese129/runq-lab/internal/tags"
	"github.com/gliese129/runq-lab/internal/utils"
)

// FlowRunSubmission is everything one submission writes, in one
// transaction: the flow (found or made), the flow run, its steps, tables
// and cells (found or made), the new runs, the reused members, and what
// each new run reads.
type FlowRunSubmission struct {
	ProjectID   string
	ProjectName string
	SectionID   string
	FlowName    string
	SourcePath  string

	FlowRun FlowRun // ID, Target, Note, SpecJSON, ParentFR, CreatedAt
	Steps   []StepRow
	Tables  []TableSpec
	New     []NewRun
	Reused  []Member
	Inputs  []RunInput
	// Packs are groups of New (run ids, in running order) that share one
	// scheduler job. A run in none has its own.
	Packs [][]string
}

// StepRow is one step of a flow run.
type StepRow struct {
	Name  string
	Kind  string // run | join
	Table string // into: ("" = none)
}

// TableSpec is a table a step fills, as the flow file describes it.
type TableSpec struct {
	// ID is the id a new table takes (PlanTableIDs); an existing one keeps
	// its own.
	ID          string
	Name        string
	Description string
	Tags        []string
	// BaselineKey is the CellKey of the baseline cell ("" = keep).
	BaselineKey string
}

// NewRun is a run this submission starts. Exec groups the shards of one
// execution: they share the cell's next version.
type NewRun struct {
	Run        Run
	Table      string
	CellParams map[string]any
	Exec       string
}

// Member is a run a flow run holds.
type Member struct {
	RunID string
	Step  string
	Role  string // new | reused
}

// Input kinds and sources of run_inputs.
const (
	InputRead      = "read"
	InputWait      = "wait"
	InputPath      = "path"
	SourceRef      = "ref"
	SourceDetected = "detected"
)

// RunInput is one row of run_inputs.
type RunInput struct {
	RunID         string
	Kind          string
	UpstreamRunID string
	Path          string
	Source        string
}

// InsertFlowRun writes a submission atomically and fills in what it
// decided: the flow run's FlowID and Seq, and each new run's CellID,
// ExperimentID and Version.
func (s *Store) InsertFlowRun(ctx context.Context, sub *FlowRunSubmission) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if err := s.checkSubmissionInputs(ctx, tx, sub); err != nil {
		return err
	}
	now := sub.FlowRun.CreatedAt
	if now.IsZero() {
		now = time.Now()
		sub.FlowRun.CreatedAt = now
	}
	flowID, err := upsertFlowTx(ctx, tx, sub, now)
	if err != nil {
		return err
	}
	fr := &sub.FlowRun
	fr.FlowID, fr.ProjectName = flowID, sub.ProjectName
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM flow_runs WHERE flow_id = ?`, flowID).Scan(&fr.Seq); err != nil {
		return err
	}
	fr.Status = "pending"
	fr.TotalRuns = len(sub.New) + len(sub.Reused)
	if _, err := tx.ExecContext(ctx, `INSERT INTO flow_runs (id, flow_id, project_name, seq, status, total_runs, target, note, spec_json, parent_fr, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, fr.ID, flowID, sub.ProjectName, fr.Seq, fr.Status, fr.TotalRuns, fr.Target, fr.Note,
		fr.SpecJSON, nullIfEmpty(fr.ParentFR), now.Unix()); err != nil {
		return fmt.Errorf("insert flow run: %w", err)
	}
	tableIDs := map[string]string{}
	for _, t := range sub.Tables {
		id, err := upsertExperimentTx(ctx, tx, flowID, sub.ProjectName, t, now)
		if err != nil {
			return err
		}
		tableIDs[t.Name] = id
	}
	for i, st := range sub.Steps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO steps (flow_run_id, name, kind, experiment_id, position) VALUES (?, ?, ?, ?, ?)`,
			fr.ID, st.Name, st.Kind, nullIfEmpty(tableIDs[st.Table]), i); err != nil {
			return fmt.Errorf("insert step %s: %w", st.Name, err)
		}
	}
	schedJobs, err := insertSchedJobsTx(ctx, tx, sub)
	if err != nil {
		return err
	}
	versions := map[string]int{}
	for i := range sub.New {
		nr := &sub.New[i]
		r := &nr.Run
		r.FlowRunID, r.SchedJobID = fr.ID, schedJobs[r.ID]
		if nr.Table != "" {
			expID, ok := tableIDs[nr.Table]
			if !ok {
				return fmt.Errorf("run %s names table %q the submission does not declare", r.ID, nr.Table)
			}
			cellID, err := upsertCellTx(ctx, tx, expID, r.CellKey, nr.CellParams)
			if err != nil {
				return err
			}
			r.CellID, r.ExperimentID = cellID, expID
			v, ok := versions[nr.Exec]
			if !ok {
				if _, err := tx.ExecContext(ctx, `UPDATE cells SET last_version = last_version + 1 WHERE id = ?`, cellID); err != nil {
					return err
				}
				if err := tx.QueryRowContext(ctx, `SELECT last_version FROM cells WHERE id = ?`, cellID).Scan(&v); err != nil {
					return err
				}
				versions[nr.Exec] = v
			}
			r.Version = v
		}
		if err := insertRunTx(ctx, tx, r); err != nil {
			return fmt.Errorf("insert run %s: %w", r.ID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO flow_run_members (flow_run_id, run_id, step, role) VALUES (?, ?, ?, 'new')`, fr.ID, r.ID, r.Step); err != nil {
			return err
		}
	}
	for _, m := range sub.Reused {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO flow_run_members (flow_run_id, run_id, step, role) VALUES (?, ?, ?, 'reused')`, fr.ID, m.RunID, m.Step); err != nil {
			return err
		}
	}
	for _, in := range sub.Inputs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO run_inputs (run_id, kind, upstream_run_id, path, source) VALUES (?, ?, ?, ?, ?)`,
			in.RunID, in.Kind, in.UpstreamRunID, in.Path, in.Source); err != nil {
			return err
		}
	}
	for _, t := range sub.Tables {
		if t.BaselineKey == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET baseline_cell = (SELECT id FROM cells WHERE experiment_id = ? AND params_key = ?) WHERE id = ?`,
			tableIDs[t.Name], t.BaselineKey, tableIDs[t.Name]); err != nil {
			return err
		}
	}
	// Reused runs may already be running or done. Project their status
	// before commit: a client disconnect afterwards must not turn a saved
	// submission into a failed request that can be submitted a second time.
	if err := initialFlowRunStatusTx(ctx, tx, fr); err != nil {
		return err
	}
	return tx.Commit()
}

func initialFlowRunStatusTx(ctx context.Context, tx *sql.Tx, fr *FlowRun) error {
	rows, err := tx.QueryContext(ctx, `SELECT r.id, r.status FROM flow_run_members m
		JOIN runs r ON r.id = m.run_id WHERE m.flow_run_id = ?`, fr.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	runs := make([]Run, 0, fr.TotalRuns)
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.Status); err != nil {
			return err
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	fr.Status, err = ProjectFlowRunStatus(runs, false)
	if err != nil {
		return err
	}
	fr.TotalRuns = len(runs)
	return writeFlowRunStatus(ctx, tx, fr.ID, fr.TotalRuns, fr.Status)
}

// A full clean can win after planning but before this transaction. Do
// not publish dangling edges or memberships. New runs are inserted in
// this same transaction, and detected paths need not be ledger runs.
func (s *Store) checkSubmissionInputs(ctx context.Context, tx *sql.Tx, sub *FlowRunSubmission) error {
	if len(sub.Reused) == 0 && len(sub.Inputs) == 0 {
		return nil
	}
	required := map[string]bool{}
	for _, m := range sub.Reused {
		required[m.RunID] = true
	}
	for _, in := range sub.Inputs {
		if in.Kind == InputPath {
			id := detectedInputID(in.Path)
			if _, cleaning := s.checkpointClean.Load(id); cleaning {
				return fmt.Errorf("run %s is having its checkpoints cleaned", id)
			}
			continue
		}
		required[in.UpstreamRunID] = true
	}
	for _, nr := range sub.New {
		delete(required, nr.Run.ID)
	}
	if len(required) == 0 {
		return nil
	}
	for id := range required {
		if _, cleaning := s.checkpointClean.Load(id); cleaning {
			return fmt.Errorf("run %s is having its checkpoints cleaned", id)
		}
	}
	ids, err := json.Marshal(required)
	if err != nil {
		return err
	}
	var missing string
	err = tx.QueryRowContext(ctx, `SELECT key FROM json_each(?) WHERE NOT EXISTS
		(SELECT 1 FROM runs WHERE id = key) LIMIT 1`, string(ids)).Scan(&missing)
	switch err {
	case sql.ErrNoRows:
		return nil
	case nil:
		return fmt.Errorf("upstream or reused run %s no longer exists", missing)
	default:
		return fmt.Errorf("check submission inputs: %w", err)
	}
}

// insertSchedJobsTx makes one sched_jobs row per pack: run id → its job.
func insertSchedJobsTx(ctx context.Context, tx *sql.Tx, sub *FlowRunSubmission) (map[string]int64, error) {
	if len(sub.Packs) == 0 {
		return nil, nil
	}
	target := make(map[string]string, len(sub.New))
	for _, nr := range sub.New {
		target[nr.Run.ID] = targetOrDefault(nr.Run.Target)
	}
	out := map[string]int64{}
	for _, pack := range sub.Packs {
		if len(pack) == 0 {
			continue
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO sched_jobs (target) VALUES (?)`, target[pack[0]])
		if err != nil {
			return nil, fmt.Errorf("insert scheduler job: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		for _, run := range pack {
			if target[run] == "" || out[run] != 0 {
				return nil, fmt.Errorf("run %s is packed twice or is not new in this submission", run)
			}
			out[run] = id
		}
	}
	return out, nil
}

func upsertFlowTx(ctx context.Context, tx *sql.Tx, sub *FlowRunSubmission, now time.Time) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM flows WHERE project_id = ? AND section_id = ? AND name = ?`,
		sub.ProjectID, sub.SectionID, sub.FlowName).Scan(&id)
	if err == sql.ErrNoRows {
		id = "fl-" + utils.GenerateID()
		_, err = tx.ExecContext(ctx, `INSERT INTO flows (id, project_id, section_id, name, source_path, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, sub.ProjectID, sub.SectionID, sub.FlowName, sub.SourcePath, now.Unix())
		return id, err
	}
	if err != nil {
		return "", err
	}
	if sub.SourcePath != "" {
		_, err = tx.ExecContext(ctx, `UPDATE flows SET source_path = ?, archived_at = NULL WHERE id = ?`, sub.SourcePath, id)
	}
	return id, err
}

func upsertExperimentTx(ctx context.Context, tx *sql.Tx, flowID, project string, t TableSpec, now time.Time) (string, error) {
	norm, err := tags.Normalize(t.Tags)
	if err != nil {
		return "", fmt.Errorf("table %s: %w", t.Name, err)
	}
	raw, _ := json.Marshal(norm)
	if norm == nil {
		raw = []byte("[]")
	}
	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM experiments WHERE flow_id = ? AND name = ?`, flowID, t.Name).Scan(&id)
	if err == sql.ErrNoRows {
		id = t.ID
		if id == "" {
			id = utils.GenerateExperimentID()
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO experiments (id, flow_id, project_name, name, description, tags, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, flowID, project, t.Name, t.Description, string(raw), now.Unix())
		return id, err
	}
	if err != nil {
		return "", err
	}
	// The file is the source of truth for description and tags.
	_, err = tx.ExecContext(ctx, `UPDATE experiments SET description = ?, tags = ?, archived_at = NULL WHERE id = ?`, t.Description, string(raw), id)
	return id, err
}

func upsertCellTx(ctx context.Context, tx *sql.Tx, experimentID, key string, params map[string]any) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM cells WHERE experiment_id = ? AND params_key = ?`, experimentID, key).Scan(&id)
	if err == nil || err != sql.ErrNoRows {
		return id, err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	id = "ce-" + utils.GenerateID()
	_, err = tx.ExecContext(ctx, `INSERT INTO cells (id, experiment_id, ordinal, params_json, params_key)
		VALUES (?, ?, (SELECT COALESCE(MAX(ordinal), 0) + 1 FROM cells WHERE experiment_id = ?), ?, ?)`,
		id, experimentID, experimentID, string(raw), key)
	return id, err
}

// PlanTableIDs gives each table name of a flow its id before submission:
// the existing table's, or a fresh one the submission will create (so a
// run's environment can name its table before the rows exist).
func (s *Store) PlanTableIDs(ctx context.Context, projectID, sectionID, flowName string, names []string) (map[string]string, error) {
	out := make(map[string]string, len(names))
	for _, n := range names {
		var id string
		err := s.db.QueryRowContext(ctx, `SELECT e.id FROM experiments e JOIN flows f ON f.id = e.flow_id
			WHERE f.project_id = ? AND f.section_id = ? AND f.name = ? AND e.name = ?`, projectID, sectionID, flowName, n).Scan(&id)
		if err == sql.ErrNoRows {
			id, err = utils.GenerateExperimentID(), nil
		}
		if err != nil {
			return nil, err
		}
		out[n] = id
	}
	return out, nil
}

// ImportFlowRun writes a flow run whose runs are given as they are (all
// born in it, out of every table unless a run names its cell): for
// importing earlier data and for tests. The flow (named fr.Flow, default
// "imported", unsorted) is found or made; a project not registered yet
// gets a bare row.
func (s *Store) ImportFlowRun(ctx context.Context, fr FlowRun, runs []Run) error {
	if fr.ProjectName == "" && len(runs) > 0 {
		fr.ProjectName = runs[0].ProjectName
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO projects (name, id, config_json) VALUES (?, ?, '{}')`,
		fr.ProjectName, utils.GenerateProjectID()); err != nil {
		return err
	}
	pid, err := s.projectID(ctx, fr.ProjectName)
	if err != nil {
		return err
	}
	if fr.Flow == "" {
		fr.Flow = "imported"
	}
	if fr.SpecJSON == "" {
		fr.SpecJSON = "{}"
	}
	sub := &FlowRunSubmission{ProjectID: pid, ProjectName: fr.ProjectName, SectionID: fr.SectionID, FlowName: fr.Flow, FlowRun: fr}
	for _, r := range runs {
		if r.ProjectName == "" {
			r.ProjectName = fr.ProjectName
		}
		sub.New = append(sub.New, NewRun{Run: r, Exec: r.ID})
	}
	if err := s.InsertFlowRun(ctx, sub); err != nil {
		return err
	}
	if fr.Status != "" && fr.Status != "pending" {
		_, err = s.db.ExecContext(ctx, `UPDATE flow_runs SET status = ? WHERE id = ?`, fr.Status, fr.ID)
	}
	return err
}
