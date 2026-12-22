package flowmigrate

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/store"
)

func (m *migrator) copyProjects() error {
	err := m.each(`SELECT name, id, config_json, CAST(created_at AS TEXT), CAST(updated_at AS TEXT), archived_at FROM projects ORDER BY rowid`, func(r *sql.Rows) error {
		var name, id, raw string
		var created, updated sql.NullString
		var archived sql.NullInt64
		if err := r.Scan(&name, &id, &raw, &created, &updated, &archived); err != nil {
			return err
		}
		// The config carries its own id in some projects; the rest of it
		// stays byte for byte.
		raw = strings.ReplaceAll(raw, `"id":"`+id+`"`, `"id":"`+NewID(id)+`"`)
		return m.exec(`INSERT INTO projects (name, id, config_json, created_at, updated_at, archived_at) VALUES (?, ?, ?, ?, ?, ?)`,
			name, NewID(id), raw, created, updated, archived)
	})
	if err != nil {
		return err
	}
	for _, c := range []tableCopy{
		{from: "sections", cols: cols("id", "project_id:id", "name", "position", "created_at")},
		{from: "section_rules", cols: cols("id", "project_id:id", "section_id", "kind", "pattern", "position")},
		{from: "curve_pins", cols: cols("project_name", "key", "position")},
	} {
		if err := m.copyTable(c); err != nil {
			return err
		}
	}
	return nil
}

// jobs writes every job as a flow with one table, its batches as flow runs
// and its tasks as runs in cells.
func (m *migrator) jobs() error {
	for _, j := range m.jobList {
		if err := m.job(j); err != nil {
			return fmt.Errorf("%s %q: %w", j.id, j.name, err)
		}
	}
	return nil
}

type cellRow struct {
	id, key, params string
	ordinal, last   int
}

func (m *migrator) job(j *oldJob) error {
	expID, flowID := NewID(j.id), "fl-"+j.id[2:]
	j.rules = m.cellRules(j)
	if err := m.exec(`INSERT INTO flows (id, project_id, section_id, name, source_path, created_at, archived_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		flowID, NewID(m.projects[j.project].id), j.sectionID, j.name, j.config.SourcePath, j.created, j.archived); err != nil {
		return err
	}
	tagsJSON := j.tags
	if tagsJSON == "" {
		tagsJSON = "[]"
	}
	if err := m.exec(`INSERT INTO experiments (id, flow_id, project_name, name, description, tags, created_at, archived_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		expID, flowID, j.project, j.name, m.rewriteText(j.description), tagsJSON, j.created, j.archived); err != nil {
		return err
	}
	cells, err := m.cells(j, expID)
	if err != nil {
		return err
	}
	for _, c := range cells {
		if err := m.exec(`INSERT INTO cells (id, experiment_id, ordinal, params_json, params_key, last_version) VALUES (?, ?, ?, ?, ?, ?)`,
			c.id, expID, c.ordinal, c.params, c.key, c.last); err != nil {
			return err
		}
	}
	for _, b := range j.batches {
		if err := m.batch(j, b, flowID, expID); err != nil {
			return fmt.Errorf("submission %d: %w", b.seq, err)
		}
	}
	if j.config.Baseline != "" {
		for _, t := range j.tasks {
			if t.name == j.config.Baseline {
				return m.exec(`UPDATE experiments SET baseline_cell = ? WHERE id = ?`, t.run.CellID, expID)
			}
		}
	}
	return nil
}

// cells groups a job's runs by run name and experiment params, in the order
// they first appeared, and gives every run its cell.
func (m *migrator) cells(j *oldJob, expID string) ([]*cellRow, error) {
	byKey := map[string]*cellRow{}
	taken := map[string]string{}
	var out []*cellRow
	for _, t := range j.tasks {
		u := &t.run
		var params map[string]any
		if err := json.Unmarshal([]byte(u.ParamsJSON), &params); err != nil {
			return nil, fmt.Errorf("run %s params: %w", u.ID, err)
		}
		if params == nil {
			params = map[string]any{}
		}
		if t.name != "" {
			if v, ok := params[CellParam]; ok && flow.FormatValue(v) != t.name {
				return nil, fmt.Errorf("run %s has a param %q of its own (%v) next to its name %q", u.ID, CellParam, v, t.name)
			}
			raw, err := addParam(u.ParamsJSON, CellParam, t.name)
			if err != nil {
				return nil, fmt.Errorf("run %s params: %w", u.ID, err)
			}
			u.ParamsJSON = raw
			params[CellParam] = t.name
		}
		t.cellParams = map[string]any{}
		for k, v := range params {
			if j.rules.CellParam(k) {
				t.cellParams[k] = v
			}
		}
		u.CellKey = flow.CellKey(t.cellParams)
		c := byKey[u.CellKey]
		if c == nil {
			raw, err := keepParams(u.ParamsJSON, j.rules.CellParam)
			if err != nil {
				return nil, err
			}
			c = &cellRow{id: derivedID("ce", expID, u.CellKey), key: u.CellKey, params: raw, ordinal: len(out) + 1, last: j.last[t.name]}
			byKey[u.CellKey] = c
			out = append(out, c)
		}
		u.CellID = c.id
		c.last = max(c.last, u.Version)
		slot := fmt.Sprintf("%s@v%d", c.id, u.Version)
		if prev, ok := taken[slot]; ok {
			return nil, fmt.Errorf("runs %s and %s are both v%d of one cell", prev, u.ID, u.Version)
		}
		taken[slot] = u.ID
	}
	return out, nil
}

// addParam adds one param to a params JSON object, leaving the spelling of
// the numbers in it alone.
func addParam(raw, name, value string) (string, error) {
	p, err := rawParams(raw)
	if err != nil {
		return "", err
	}
	if p[name], err = marshalPlain(value); err != nil {
		return "", err
	}
	b, err := marshalPlain(p)
	return string(b), err
}

func keepParams(raw string, keep func(string) bool) (string, error) {
	p, err := rawParams(raw)
	if err != nil {
		return "", err
	}
	for k := range p {
		if !keep(k) {
			delete(p, k)
		}
	}
	b, err := marshalPlain(p)
	return string(b), err
}

func rawParams(raw string) (map[string]json.RawMessage, error) {
	p := map[string]json.RawMessage{}
	err := json.Unmarshal([]byte(raw), &p)
	if p == nil {
		p = map[string]json.RawMessage{}
	}
	return p, err
}

// marshalPlain is json.Marshal without HTML escaping.
func marshalPlain(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}

func (m *migrator) batch(j *oldJob, b *oldBatch, flowID, expID string) error {
	template := b.command
	if template == "" {
		template = b.config.Command
	}
	if template == "" {
		template = m.projects[j.project].config.CmdTemplate
	}
	runs := make([]store.Run, len(b.tasks))
	for i, t := range b.tasks {
		t.run.Template = template
		runs[i] = t.run
	}
	spec, rerunnable := m.spec(j, b, template)
	if !rerunnable && len(b.tasks) > 0 {
		m.rep.NoSource = append(m.rep.NoSource, b.frID)
	}
	raw, err := marshalPlain(spec)
	if err != nil {
		return err
	}
	// Never cancelled: the old model killed cell by cell, and what it kept
	// does not say whether all of a submission was stopped at once.
	status, err := store.ProjectFlowRunStatus(runs, false)
	if err != nil {
		return err
	}
	fr := store.FlowRun{ID: b.frID, Flow: j.name, SectionID: j.sectionID, ProjectName: j.project, Target: b.target, Note: m.batchNote(j, b),
		SpecJSON: string(raw), Status: status, CreatedAt: time.Unix(b.submitted, 0)}
	if err := m.st.ImportFlowRun(m.ctx, fr, nil); err != nil {
		return err
	}
	for _, t := range b.tasks {
		if err := m.st.InsertRun(m.ctx, &t.run); err != nil {
			return err
		}
		// What the store no longer writes but still has a column for, and the
		// timing exactly as it was (InsertRun starts one where there is none).
		if err := m.exec(`UPDATE runs SET retry_count = ?, max_retry = ?, orphaned_at = ?, timing_json = ? WHERE id = ?`,
			t.retries[0], t.retries[1], t.orphaned, t.timing, t.run.ID); err != nil {
			return err
		}
		for _, p := range detectRunPaths(t.run.Command) {
			if err := m.exec(`INSERT OR IGNORE INTO run_inputs (run_id, kind, path, source) VALUES (?, ?, ?, ?)`,
				t.run.ID, store.InputPath, p.path, store.SourceDetected); err != nil {
				return err
			}
			m.rep.DetectedInputs++
			if _, known := m.ids[p.run]; !known {
				m.rep.UnknownInputs = append(m.rep.UnknownInputs, fmt.Sprintf("%s reads %s", t.run.ID, p.path))
			}
		}
	}
	if err := m.exec(`INSERT INTO steps (flow_run_id, name, kind, experiment_id, position) VALUES (?, ?, ?, ?, 0)`, b.frID, StepName, flow.KindRun, expID); err != nil {
		return err
	}
	// The flow run ends when its last run does; a job with one submission
	// recorded that moment itself.
	var finished any
	if store.IsTerminalFlowRunStatus(status) {
		var last int64
		for _, r := range runs {
			if r.FinishedAt != nil {
				last = max(last, r.FinishedAt.Unix())
			}
		}
		if len(j.batches) == 1 && j.finished.Valid {
			last = j.finished.Int64
		}
		if last > 0 {
			finished = last
		}
	}
	return m.exec(`UPDATE flow_runs SET seq = ?, status = ?, finished_at = ?, refreshed_at = ?, archived_at = ? WHERE id = ? AND flow_id = ?`,
		b.seq, status, finished, j.refreshed, j.archived, b.frID, flowID)
}

// batchNote is what the submission said about itself beyond the table's
// name: the job's note, or the name this submission went by.
func (m *migrator) batchNote(j *oldJob, b *oldBatch) string {
	note := ""
	switch {
	case b.name != "" && b.name != j.name && b.name != j.config.Name:
		note = b.name
	case b.seq == 1 && j.note != j.name && j.note != j.config.Name:
		note = j.note
	}
	return m.rewriteText(note)
}

// flowRunSpec mirrors what a submission stores in flow_runs.spec_json, plus
// the old submission as it was.
type flowRunSpec struct {
	Source     string              `json:"source"`
	SourcePath string              `json:"source_path,omitempty"`
	Plan       *flow.Plan          `json:"plan"`
	Runs       map[string][]string `json:"runs"`
	Migrated   migratedFrom        `json:"migrated"`
	Tidied     *tidiedFrom         `json:"tidied,omitempty"`
}

// migratedFrom keeps the parts of the old model the new one has no place
// for, in the old spelling.
type migratedFrom struct {
	Job         string            `json:"job"`
	Batch       int               `json:"batch"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Note        string            `json:"note,omitempty"`
	Draft       string            `json:"draft,omitempty"`
	RunNames    map[string]string `json:"run_names,omitempty"`
	BatchConfig json.RawMessage   `json:"batch_config,omitempty"`
	JobConfig   json.RawMessage   `json:"job_config,omitempty"` // only where it differs
}

// spec rebuilds the flow file this submission would have been and its plan.
// The file is kept only when expanding it gives exactly the runs and
// commands that ran; without it the flow run cannot be rerun as a whole.
func (m *migrator) spec(j *oldJob, b *oldBatch, template string) (*flowRunSpec, bool) {
	from := migratedFrom{Job: j.id, Batch: b.seq, Name: b.name, Description: b.description, Note: j.note, Draft: b.draft,
		RunNames: map[string]string{}, BatchConfig: json.RawMessage(b.configJSON)}
	if b.configJSON != j.configJSON && b.seq == 1 {
		from.JobConfig = json.RawMessage(j.configJSON)
	}
	s := &flowRunSpec{SourcePath: b.config.SourcePath, Runs: map[string][]string{}, Migrated: from}
	step := &flow.PlanStep{Name: StepName, Kind: flow.KindRun, Into: j.name, Description: m.rewriteText(j.description),
		Command: template, Target: b.target, Env: b.config.Overrides.Env, GPUs: b.config.Overrides.GPUs}
	s.Plan = &flow.Plan{Project: j.project, Section: m.sections[j.sectionID], Flow: j.name, Target: b.target, Steps: []*flow.PlanStep{step}}
	for i, t := range b.tasks {
		key := fmt.Sprintf("%s#%d", StepName, i+1)
		if t.name != "" {
			s.Migrated.RunNames[t.run.ID] = t.name
		}
		var params flow.Params
		_ = json.Unmarshal([]byte(t.run.ParamsJSON), &params) // parsed once already
		step.Runs = append(step.Runs, key)
		if t.name != "" && t.name == j.config.Baseline {
			step.Baseline = key
		}
		s.Plan.Runs = append(s.Plan.Runs, &flow.PlannedRun{Key: key, Step: StepName, Into: j.name, Params: params,
			CellParams: t.cellParams, CellKey: t.run.CellKey, Template: template, Command: t.run.Command, Shards: 1, Decision: flow.DecisionNew})
		s.Runs[key] = []string{t.run.ID}
	}
	if step.Baseline == "" && len(step.Runs) > 0 {
		step.Baseline = step.Runs[0]
	}
	if src, ok := rebuildSource(s.Plan, j.rules); ok {
		s.Source = src
		return s, true
	}
	return s, false
}

// stepFile is one step as a rebuilt flow file writes it.
type stepFile struct {
	Command     string            `yaml:"command"`
	Into        string            `yaml:"into,omitempty"`
	Description string            `yaml:"description,omitempty"`
	Baseline    map[string]any    `yaml:"baseline,omitempty"`
	Params      map[string]any    `yaml:"params,omitempty"`
	Sweep       []map[string]any  `yaml:"sweep,omitempty"`
	After       []string          `yaml:"after,omitempty"`
	Env         map[string]string `yaml:"env,omitempty"`
	GPUs        *int              `yaml:"gpus,omitempty"`
}

// rebuildSource writes a plan (its runs listed step by step) back as a flow
// file and checks it by expanding it again.
func rebuildSource(p *flow.Plan, rules flow.Rules) (string, bool) {
	steps := yaml.Node{Kind: yaml.MappingNode} // keeps the steps' order
	for _, step := range p.Steps {
		var runs []*flow.PlannedRun
		for _, r := range p.Runs {
			if r.Step == step.Name {
				runs = append(runs, r)
			}
		}
		if len(runs) == 0 || step.Command == "" {
			return "", false
		}
		var key, val yaml.Node
		if key.Encode(step.Name) != nil || val.Encode(stepSource(p, step, runs)) != nil {
			return "", false
		}
		steps.Content = append(steps.Content, &key, &val)
	}
	raw, err := yaml.Marshal(struct {
		Project string    `yaml:"project"`
		Section string    `yaml:"section,omitempty"`
		Name    string    `yaml:"name"`
		Target  string    `yaml:"target,omitempty"`
		Steps   yaml.Node `yaml:"steps"`
	}{p.Project, p.Section, p.Flow, p.Target, steps})
	if err != nil {
		return "", false
	}
	f, err := flow.Parse(raw, "")
	if err != nil {
		return "", false
	}
	again, err := flow.Expand(f, flow.Env{Rules: rules})
	if err != nil || len(again.Runs) != len(p.Runs) {
		return "", false
	}
	for i, r := range again.Runs {
		want := p.Runs[i]
		if r.Step != want.Step || r.Into != want.Into || r.CellKey != want.CellKey || r.Template != want.Template || r.Command != want.Command ||
			!sameParams(r.Params, want.Params) || !slices.Equal(r.Upstreams, want.Upstreams) {
			return "", false
		}
	}
	return string(raw), true
}

// stepSource puts the params every run of a step shares in params: and the
// rest in one sweep row per run.
func stepSource(p *flow.Plan, step *flow.PlanStep, runs []*flow.PlannedRun) stepFile {
	shared := map[string]any{}
	for k, v := range runs[0].Params {
		same := true
		for _, r := range runs[1:] {
			if w, ok := r.Params[k]; !ok || !flow.SameValue(v, w) {
				same = false
				break
			}
		}
		if same && (k != CellParam || len(runs) == 1) {
			shared[k] = plainNumber(v)
		}
	}
	var rows []map[string]any
	for _, r := range runs {
		row := map[string]any{}
		for k, v := range r.Params {
			if _, ok := shared[k]; !ok {
				row[k] = []any{plainNumber(v)}
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	sf := stepFile{Command: step.Command, Into: step.Into, Description: step.Description, Params: shared, Sweep: rows, Env: step.Env, GPUs: step.GPUs}
	for _, up := range step.Upstream {
		sf.After = append(sf.After, "@"+up)
	}
	if base := p.Run(step.Baseline); step.Into != "" && base != nil && base.CellParams[CellParam] != nil {
		sf.Baseline = map[string]any{CellParam: base.CellParams[CellParam]}
	}
	return sf
}

func sameParams(a, b flow.Params) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || !(flow.SameValue(v, w) || reflect.DeepEqual(v, w)) {
			return false
		}
	}
	return true
}

// plainNumber writes a whole JSON number as an integer, so a seed reads
// 20261009 and not 2.0261009e+07.
func plainNumber(v any) any {
	if f, ok := v.(float64); ok && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return int64(f)
	}
	return v
}

// runPathRe finds paths into an old run directory written out in a command
// (…/.runq/pj…/ex…/tk…/outputs): the spelling directories keep on disk.
var runPathRe = regexp.MustCompile(`[^\s'"]*/(tk[0-9a-f]{8})(?:/[^\s'"]*)?`)

type runPath struct{ path, run string }

func detectRunPaths(cmd string) []runPath {
	var out []runPath
	seen := map[string]bool{}
	for _, f := range runPathRe.FindAllStringSubmatch(cmd, -1) {
		if !seen[f[0]] {
			seen[f[0]] = true
			out = append(out, runPath{path: f[0], run: f[1]})
		}
	}
	return out
}

// textID finds an id mentioned in prose: not one inside a path.
var textID = regexp.MustCompile(`(^|[^/\w-])((?:pj|ex|jb|tk)[0-9a-f]{8})($|[^/\w-])`)

// rewriteText puts the ids a description mentions in the new spelling; only
// ids this database has.
func (m *migrator) rewriteText(s string) string {
	// Twice: two ids sharing one separator overlap in a single pass.
	for i := 0; i < 2; i++ {
		s = textID.ReplaceAllStringFunc(s, func(hit string) string {
			p := textID.FindStringSubmatch(hit)
			if id, ok := m.ids[p[2]]; ok {
				return p[1] + id + p[3]
			}
			return hit
		})
	}
	return s
}
