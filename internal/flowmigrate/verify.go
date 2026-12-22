package flowmigrate

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/gliese129/runq-lab/internal/flow"
)

// Report is what a migration did and what the researcher should look at.
type Report struct {
	Tables []TableCount `json:"tables"`
	// Mismatches are differences the verification found; any of them fails
	// the migration.
	Mismatches []string `json:"mismatches"`

	Live       []LiveRun      `json:"live"` // runs not finished yet
	Renamed    []Renamed      `json:"renamed"`
	Views      []ViewChange   `json:"views_changed"`
	LeftBehind map[string]int `json:"left_behind"` // "table run" → rows of runs already deleted
	Dropped    []Dropped      `json:"dropped"`
	Pins       []Pin          `json:"pins"`
	StatusMove []string       `json:"status_moves"` // flow runs whose status is not the old job's
	OpenDrafts []string       `json:"open_drafts"`

	DetectedInputs int      `json:"detected_inputs"`
	UnknownInputs  []string `json:"unknown_inputs"` // paths of runs the database does not have
	NamedRuns      int      `json:"named_runs"`     // runs whose name became the param "cell"
	// NoSource are flow runs without a rebuilt flow file: rerunning them as
	// a whole needs a file written by hand.
	NoSource []string `json:"no_source"`
	// ParamPaths are runs whose params, not their command, name a run
	// directory: not recorded as inputs.
	ParamPaths []string `json:"param_paths"`
}

// TableCount compares one table's rows in both databases.
type TableCount struct {
	Old      string `json:"old"`
	New      string `json:"new"`
	OldRows  int    `json:"old_rows"`
	NewRows  int    `json:"new_rows"`
	Expected int    `json:"expected"`
	Note     string `json:"note,omitempty"`
}

// LiveRun is a run the scheduler may still hold.
type LiveRun struct {
	Run        string `json:"run"`
	OldID      string `json:"old_id"`
	Experiment string `json:"experiment"`
	Name       string `json:"name"`
	Project    string `json:"project"`
	Status     string `json:"status"`
	Target     string `json:"target"`
	ExternalID string `json:"external_id"`
	TaskDir    string `json:"task_dir"`
	Generation string `json:"generation"`
}

// Renamed is a table that got a number because its section already had one
// of that name.
type Renamed struct {
	Experiment string `json:"experiment"`
	Project    string `json:"project"`
	Section    string `json:"section,omitempty"`
	From       string `json:"from"`
	To         string `json:"to"`
}

// ViewChange is a saved view that was rewritten; its file on disk was not.
type ViewChange struct {
	View       string `json:"view"`
	SourcePath string `json:"source_path"`
}

// Dropped is a table the new model has no place for.
type Dropped struct {
	Table string `json:"table"`
	Rows  int    `json:"rows"`
	Why   string `json:"why"`
}

// Pin is a version the researcher had fixed for a cell. Lost says the cell
// now shows another one.
type Pin struct {
	Experiment string `json:"experiment"`
	Cell       string `json:"cell"`
	Run        string `json:"run"`
	Lost       bool   `json:"lost"`
}

func (r *Report) leftBehind(table, run string) {
	if r.LeftBehind == nil {
		r.LeftBehind = map[string]int{}
	}
	r.LeftBehind[table+" "+run]++
}

func (r *Report) leftIn(table string) int {
	n := 0
	for k, v := range r.LeftBehind {
		if strings.HasPrefix(k, table+" ") {
			n += v
		}
	}
	return n
}

func (m *migrator) mismatch(format string, args ...any) {
	m.rep.Mismatches = append(m.rep.Mismatches, fmt.Sprintf(format, args...))
}

// verify reads both databases again and compares them: row counts, every
// column of every run, every metric, result and link, which version each
// cell shows, and the references between the new rows.
func (m *migrator) verify() error {
	for _, f := range []func() error{m.verifyCounts, m.verifyRuns, m.verifyData, m.verifyShown, m.verifyShape, m.describe} {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

func (m *migrator) verifyCounts() error {
	add := func(old, new string, expected int, note string) error {
		o, err := m.count(m.old.tx, old)
		if err != nil {
			return err
		}
		n, err := m.count(m.st.DB(), new)
		if err != nil {
			return err
		}
		if expected < 0 {
			expected = max(o, 0)
		}
		m.rep.Tables = append(m.rep.Tables, TableCount{Old: old, New: new, OldRows: o, NewRows: n, Expected: expected, Note: note})
		if n != expected {
			m.mismatch("%s → %s: %d rows, expected %d (%d before)", old, new, n, expected, o)
		}
		return nil
	}
	usage, cells := 0, map[string]bool{}
	for _, j := range m.jobList {
		var n int
		if err := m.each(`SELECT COUNT(*) FROM job_usage WHERE job_id = ?`, func(r *sql.Rows) error { return r.Scan(&n) }, j.id); err != nil {
			return err
		}
		usage += n * len(j.batches)
		for _, t := range j.tasks {
			// Counted apart from the cells the migration wrote: the old
			// identity is the run name, or the run itself before rc6.
			name := t.name
			if name == "" {
				name = "\x00" + t.run.CellKey
			}
			cells[j.id+"\x00"+name] = true
		}
	}
	for _, c := range []struct {
		old, new string
		expected int
		note     string
	}{
		{"projects", "projects", -1, ""},
		{"sections", "sections", -1, ""},
		{"section_rules", "section_rules", -1, ""},
		{"jobs", "flows", -1, "一个实验一个流程"},
		{"jobs", "experiments", -1, "一个实验一张表"},
		{"job_batches", "flow_runs", -1, "一次提交一次流程运行"},
		{"job_batches", "steps", -1, "每次流程运行一个步骤"},
		{"tasks", "runs", -1, ""},
		{"tasks", "flow_run_members", -1, ""},
		{"cell_versions", "cells", len(cells), "格子 = run 名 + experiment 参数"},
		{"job_usage", "flow_run_usage", usage, "同一目录的每次流程运行各记一份"},
		{"views", "views", -1, ""},
		{"view_source_cache", "view_source_cache", -1, ""},
		{"curve_pins", "curve_pins", -1, ""},
	} {
		if err := add(c.old, c.new, c.expected, c.note); err != nil {
			return err
		}
	}
	for _, c := range dataTables {
		o, err := m.count(m.old.tx, c.from)
		if err != nil {
			return err
		}
		left, note := m.rep.leftIn(c.from), ""
		if left > 0 {
			note = fmt.Sprintf("%d 行属于已删除的 run，没有搬", left)
		}
		if err := add(c.from, c.target(), o-left, note); err != nil {
			return err
		}
	}
	for _, t := range sortedKeys(droppedTables) {
		n, err := m.count(m.old.tx, t)
		if err != nil {
			return err
		}
		if n > 0 {
			m.rep.Dropped = append(m.rep.Dropped, Dropped{Table: t, Rows: n, Why: droppedTables[t]})
		}
	}
	return nil
}

// sameRunColumns are the columns tasks and runs share, compared raw.
var sameRunColumns = []string{"project_name", "command", "gpus_needed", "gpus", "target", "status", "retry_count", "max_retry",
	"pid", "start_time", "log_path", "working_dir", "env_json", "resumable", "extra_args", "uid", "timeout",
	"enqueued_at", "started_at", "finished_at", "task_dir", "external_id", "status_source", "orphaned_at", "native_state",
	"queue", "target_generation", "kill_requested", "failure_detail", "timing_json", "version", "location", "max_inflight_exempt"}

func (m *migrator) verifyRuns() error {
	type row struct {
		job, batch, params, name string
		vals                     []any
	}
	want := map[string]row{}
	list := strings.Join(sameRunColumns, ", ")
	if err := m.each(`SELECT id, job_id, batch_seq, params_json, COALESCE(run_name, ''), `+list+` FROM tasks`, func(r *sql.Rows) error {
		v, err := scanAny(r, 5+len(sameRunColumns))
		if err != nil {
			return err
		}
		want[NewID(v[0].(string))] = row{job: v[1].(string), batch: fmt.Sprint(v[2]), params: v[3].(string), name: v[4].(string), vals: v[5:]}
		return nil
	}); err != nil {
		return err
	}
	return eachRow(m.ctx, m.st.DB(), `SELECT r.id, r.experiment_id, (SELECT seq FROM flow_runs WHERE id = r.flow_run_id), r.params_json,
		COALESCE((SELECT experiment_id FROM cells WHERE id = r.cell_id), ''), (SELECT params_json FROM cells WHERE id = r.cell_id), `+prefix("r.", sameRunColumns)+` FROM runs r`, func(r *sql.Rows) error {
		v, err := scanAny(r, 6+len(sameRunColumns))
		if err != nil {
			return err
		}
		id := v[0].(string)
		w, ok := want[id]
		if !ok {
			m.mismatch("run %s is not in the old database", id)
			return nil
		}
		if v[1] != NewID(w.job) || v[4] != v[1] || fmt.Sprint(v[2]) != w.batch {
			m.mismatch("run %s: table %v, cell in %v, flow run #%v; was %s submission %s", id, v[1], v[4], v[2], w.job, w.batch)
		}
		for i, col := range sameRunColumns {
			a, b := w.vals[i], v[6+i]
			if a == nil && isZero(b) || b == nil && isZero(a) {
				continue // an unset column: NULL and its zero value read the same
			}
			if fmt.Sprint(a) != fmt.Sprint(b) {
				m.mismatch("run %s: %s was %v, is %v", id, col, a, b)
			}
		}
		var before, after, cell map[string]any
		if json.Unmarshal([]byte(w.params), &before) != nil || json.Unmarshal([]byte(v[3].(string)), &after) != nil || json.Unmarshal([]byte(fmt.Sprint(v[5])), &cell) != nil {
			m.mismatch("run %s: params do not parse", id)
			return nil
		}
		if before == nil {
			before = map[string]any{}
		}
		if w.name != "" {
			before[CellParam] = w.name
			m.rep.NamedRuns++
		}
		if !sameParams(before, after) {
			m.mismatch("run %s: params changed", id)
		}
		for k, val := range cell {
			if !flow.SameValue(val, after[k]) {
				m.mismatch("run %s: its cell has %s=%v, the run %v", id, k, val, after[k])
			}
		}
		return nil
	})
}

func isZero(v any) bool {
	switch fmt.Sprint(v) {
	case "", "0", "false":
		return true
	}
	return false
}

func prefix(p string, names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = p + n
	}
	return strings.Join(out, ", ")
}

// verifyData compares the data tables row by row, whole.
func (m *migrator) verifyData() error {
	for _, c := range dataTables {
		var want, got []string
		line := func(row []any) string {
			b, _ := json.Marshal(row)
			return string(b)
		}
		if err := m.each(`SELECT `+c.names(false)+` FROM `+c.from, func(r *sql.Rows) error {
			row, err := scanAny(r, len(c.cols))
			if err != nil {
				return err
			}
			if m.goneOwner(c, row) == "" {
				m.renameRow(c, row)
				want = append(want, line(row))
			}
			return nil
		}); err != nil {
			return err
		}
		if err := eachRow(m.ctx, m.st.DB(), `SELECT `+c.names(true)+` FROM `+c.target(), func(r *sql.Rows) error {
			row, err := scanAny(r, len(c.cols))
			got = append(got, line(row))
			return err
		}); err != nil {
			return err
		}
		if a, b := strings.Join(sortedRows(want), "\n"), strings.Join(sortedRows(got), "\n"); a != b {
			m.mismatch("%s: the rows differ", c.from)
		}
	}
	return nil
}

// verifyShown: every cell shows the version it showed before.
func (m *migrator) verifyShown() error {
	shown := map[string]bool{}
	if err := eachRow(m.ctx, m.st.DB(), `SELECT run_id FROM shown_runs`, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		shown[id] = true
		return err
	}); err != nil {
		return err
	}
	for _, j := range m.jobList {
		pinned := map[string]bool{}
		for _, cell := range sortedKeys(j.picks) {
			id := NewID(j.picks[cell])
			pinned[cell] = true
			m.rep.Pins = append(m.rep.Pins, Pin{Experiment: NewID(j.id), Cell: cell, Run: id, Lost: !shown[id]})
		}
		for _, t := range j.tasks {
			if was := t.superseded == ""; was != shown[t.run.ID] && !pinned[t.name] {
				m.mismatch("run %s (%s v%d): shown before: %v, now: %v", t.run.ID, t.name, t.run.Version, was, shown[t.run.ID])
			}
		}
	}
	return nil
}

func (m *migrator) verifyShape() error {
	for _, c := range []struct{ what, query string }{
		{"broken reference in", `SELECT "table" || ' row ' || rowid FROM pragma_foreign_key_check`},
		{"integrity:", `SELECT integrity_check FROM pragma_integrity_check WHERE integrity_check != 'ok'`},
		{"run without a cell:", `SELECT id FROM runs WHERE cell_id IS NULL OR cell_id NOT IN (SELECT id FROM cells)`},
		{"cell behind its versions:", `SELECT id FROM cells WHERE last_version < (SELECT MAX(version) FROM runs WHERE cell_id = cells.id)`},
		{"two runs of one version:", `SELECT cell_id FROM runs GROUP BY cell_id, version HAVING COUNT(*) > 1`},
		{"old id left in", `SELECT id FROM runs WHERE id NOT LIKE 'tk-%' UNION ALL SELECT id FROM experiments WHERE id NOT LIKE 'ex-%'
			UNION ALL SELECT id FROM flow_runs WHERE id NOT LIKE 'fr-%' UNION ALL SELECT id FROM projects WHERE id NOT LIKE 'pj-%'`},
		{"wrong run count:", `SELECT id FROM flow_runs WHERE total_runs != (SELECT COUNT(*) FROM flow_run_members WHERE flow_run_id = flow_runs.id)`},
	} {
		if err := eachRow(m.ctx, m.st.DB(), c.query, func(r *sql.Rows) error {
			var s string
			err := r.Scan(&s)
			m.mismatch("%s %s", c.what, s)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// describe fills the parts of the report that are for reading.
func (m *migrator) describe() error {
	for _, j := range m.jobList {
		for _, t := range j.tasks {
			switch u := t.run; u.Status {
			case "success", "failed", "killed":
			default:
				m.rep.Live = append(m.rep.Live, LiveRun{Run: u.ID, OldID: "tk" + u.ID[3:], Experiment: NewID(j.id), Name: j.name, Project: j.project,
					Status: u.Status, Target: u.Target, ExternalID: u.ExternalID, TaskDir: u.TaskDir, Generation: u.TargetGeneration})
			}
			if len(detectRunPaths(t.run.Command)) == 0 && runPathRe.MatchString(t.run.ParamsJSON) {
				m.rep.ParamPaths = append(m.rep.ParamPaths, t.run.ID)
			}
		}
		if len(j.batches) == 1 {
			var status string
			if err := m.st.DB().QueryRowContext(m.ctx, `SELECT status FROM flow_runs WHERE id = ?`, j.batches[0].frID).Scan(&status); err != nil {
				return err
			}
			if status != j.status {
				m.rep.StatusMove = append(m.rep.StatusMove, fmt.Sprintf("%s %s: %s → %s", j.batches[0].frID, j.name, j.status, status))
			}
		}
	}
	if err := m.each(`SELECT id, project_id, COALESCE(json_extract(config_json, '$.name'), ''), source_path FROM drafts WHERE status = 'open' ORDER BY id`, func(r *sql.Rows) error {
		var id, proj, name, path string
		err := r.Scan(&id, &proj, &name, &path)
		m.rep.OpenDrafts = append(m.rep.OpenDrafts, fmt.Sprintf("%s %s %q (%s)", id, proj, name, path))
		return err
	}); err != nil {
		return err
	}
	sort.Strings(m.rep.NoSource)
	return nil
}

// Summary is the report in a few lines.
func (r *Report) Summary() string {
	var b strings.Builder
	for _, t := range r.Tables {
		fmt.Fprintf(&b, "%-20s %6d → %-20s %6d", t.Old, t.OldRows, t.New, t.NewRows)
		if t.NewRows != t.Expected {
			fmt.Fprintf(&b, "  expected %d", t.Expected)
		}
		if t.Note != "" {
			b.WriteString("  " + t.Note)
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "mismatches %d · live runs %d · renamed tables %d · views rewritten %d · detected inputs %d · flow runs without a source file %d\n",
		len(r.Mismatches), len(r.Live), len(r.Renamed), len(r.Views), r.DetectedInputs, len(r.NoSource))
	return b.String()
}
