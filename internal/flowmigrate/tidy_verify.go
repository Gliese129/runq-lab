package flowmigrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/views"
)

// TidyReport says what tidying changed and what it checked.
type TidyReport struct {
	Counts     []TidyCount `json:"counts"`
	Mismatches []string    `json:"mismatches"`
	// Gone are the tables that are no more: the one each joined, "" when
	// its runs are in no table now.
	Gone         map[string]string `json:"gone"`
	RunsMoved    int               `json:"runs_moved"`
	RunsTableOff int               `json:"runs_out_of_tables"`
	Live         []TidyLive        `json:"live"`
	Chains       []FlowRunChain    `json:"chains"`
	Views        []string          `json:"views_rewritten"`
	ViewsSame    int               `json:"views_with_the_same_numbers"`
	// LostSource are flow runs whose flow file could not be written again.
	LostSource []string `json:"lost_source"`
	// Mentions are descriptions and legends that name a table that is gone.
	Mentions []string `json:"mentions"`
}

// TidyCount is a table's rows before and after.
type TidyCount struct {
	Table  string `json:"table"`
	Before int    `json:"before"`
	After  int    `json:"after"`
}

// TidyLive is an unfinished run: its execution columns compared equal, its
// place may have changed.
type TidyLive struct {
	Run        string `json:"run"`
	Status     string `json:"status"`
	ExternalID string `json:"external_id"`
	Table      string `json:"table"`
	Was        string `json:"was"`
}

// FlowRunChain is a flow run made of several: its steps in order.
type FlowRunChain struct {
	FlowRun string   `json:"flow_run"`
	Status  string   `json:"status"`
	Runs    []string `json:"runs"`
}

// Summary is the report in a few lines.
func (r *TidyReport) Summary() string {
	var b strings.Builder
	for _, c := range r.Counts {
		mark := ""
		if c.Before != c.After {
			mark = fmt.Sprintf("  (%+d)", c.After-c.Before)
		}
		fmt.Fprintf(&b, "%-20s %6d → %6d%s\n", c.Table, c.Before, c.After, mark)
	}
	joined := 0
	for _, into := range r.Gone {
		if into != "" {
			joined++
		}
	}
	fmt.Fprintf(&b, "tables joined %d · tables taken away %d · runs out of tables %d · views rewritten %d · views with the same numbers %d\n",
		joined, len(r.Gone)-joined, r.RunsTableOff, len(r.Views), r.ViewsSame)
	for _, c := range r.Chains {
		fmt.Fprintf(&b, "one flow run %s (%s): %s\n", c.FlowRun, c.Status, strings.Join(c.Runs, " → "))
	}
	for _, l := range r.Live {
		fmt.Fprintf(&b, "live %s %s job %s: table %s → %s\n", l.Run, l.Status, l.ExternalID, orNone(l.Was), orNone(l.Table))
	}
	for _, m := range r.Mentions {
		fmt.Fprintf(&b, "text: %s\n", m)
	}
	fmt.Fprintf(&b, "mismatches %d · flow files lost %d\n", len(r.Mismatches), len(r.LostSource))
	return b.String()
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// views points saved views at the tables that stayed.
func (t *tidier) views() error {
	type row struct{ project, name, spec string }
	var rows []row
	if err := eachRow(t.ctx, t.tx, `SELECT project_name, name, spec_json FROM views ORDER BY rowid`, func(r *sql.Rows) error {
		var v row
		err := r.Scan(&v.project, &v.name, &v.spec)
		rows = append(rows, v)
		return err
	}); err != nil {
		return err
	}
	for _, v := range rows {
		var s views.Spec
		if err := json.Unmarshal([]byte(v.spec), &s); err != nil {
			return fmt.Errorf("view %s: %w", v.name, err)
		}
		changed := false
		follow := func(id string) (string, error) {
			into, gone := t.gone[id]
			if !gone {
				return id, nil
			}
			if into == "" {
				return "", fmt.Errorf("view %s reads table %s, which the plan takes away", v.name, id)
			}
			changed = true
			return into, nil
		}
		if jobs, ok := s.Jobs.([]any); ok {
			var out []any
			for _, j := range jobs {
				if id, ok := j.(string); ok {
					into, err := follow(id)
					if err != nil {
						return err
					}
					j = into
				}
				if !slices.Contains(out, j) {
					out = append(out, j)
				}
			}
			s.Jobs = out
		}
		for i := range s.Extra {
			into, err := follow(s.Extra[i].Job)
			if err != nil {
				return err
			}
			s.Extra[i].Job = into
		}
		if !changed {
			continue
		}
		raw, err := json.Marshal(s)
		if err != nil {
			return err
		}
		if err := t.exec(`UPDATE views SET spec_json = ? WHERE project_name = ? AND name = ?`, string(raw), v.project, v.name); err != nil {
			return err
		}
		t.rep.Views = append(t.rep.Views, v.project+"/"+v.name)
	}
	return nil
}

// renderViews renders every saved view and keeps what a reader sees:
// columns, row keys, numbers, charts. Which table or version a number came
// from is left out, as that is what tidying changes.
func renderViews(ctx context.Context, st *store.Store) (map[string]string, error) {
	list, err := st.ListViews(ctx, "")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, l := range list {
		v, err := st.GetView(ctx, l.Project, l.Name)
		if err != nil {
			return nil, err
		}
		seen := any(nil)
		in, err := st.ViewInput(ctx, v.Spec, nil)
		if err == nil {
			var res *views.Result
			if res, err = views.Render(v.Spec, in, 0); err == nil {
				for i := range res.Rows {
					r := &res.Rows[i]
					r.JobID, r.Contributors = "", nil
					for j := range r.Cells {
						r.Cells[j].Contributors = nil
					}
				}
				seen = []any{res.Columns, res.Rows, res.Extra, res.Charts, res.RowKeys}
			}
		}
		if err != nil {
			seen = "error: " + err.Error()
		}
		raw, err := json.Marshal(seen)
		if err != nil {
			return nil, err
		}
		out[l.Project+"/"+l.Name] = string(raw)
	}
	return out, nil
}

func (t *tidier) mismatch(format string, args ...any) {
	t.rep.Mismatches = append(t.rep.Mismatches, fmt.Sprintf(format, args...))
}

// placeColumns are the only columns of each table tidying may change; every
// other column of every row must be as it was.
var placeColumns = map[string][]string{
	"runs":             {"flow_run_id", "step", "cell_id", "experiment_id", "version", "cell_key", "params_json"},
	"flow_runs":        {"flow_id", "seq", "spec_json"},
	"flow_run_members": {"step"},
	"metric_summary":   {"experiment_id"},
	"result_records":   {"experiment_id"},
	"record_latest":    {"experiment_id"},
	"record_schema":    {"experiment_id"},
	"views":            {"spec_json"},
}

// rebuiltTables change by rows, not only by columns; verifyPlaces checks them.
var rebuiltTables = []string{"flows", "experiments", "cells", "steps"}

func (t *tidier) verify() error {
	t.rep.Gone = t.gone
	for _, f := range []func() error{t.verifyRows, t.verifyRuns, t.verifyUntouched, t.verifyChains, t.verifyShape, t.verifyViews} {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

// verifyRows compares every table of the database.
func (t *tidier) verifyRows() error {
	var tables []string
	if err := eachRow(t.ctx, t.old, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`, func(r *sql.Rows) error {
		var n string
		err := r.Scan(&n)
		tables = append(tables, n)
		return err
	}); err != nil {
		return err
	}
	for _, table := range tables {
		c := TidyCount{Table: table}
		for _, q := range []struct {
			db queryer
			n  *int
		}{{t.old, &c.Before}, {t.st.DB(), &c.After}} {
			if err := eachRow(t.ctx, q.db, `SELECT COUNT(*) FROM `+table, func(r *sql.Rows) error { return r.Scan(q.n) }); err != nil {
				return err
			}
		}
		t.rep.Counts = append(t.rep.Counts, c)
		if slices.Contains(rebuiltTables, table) {
			continue
		}
		// Flow runs a chain joined are new rows; verifyChains checks them.
		key, not := "", map[string]bool(nil)
		switch table {
		case "flow_runs":
			key, not = "id", t.chained
		case "flow_run_members", "flow_run_usage":
			key, not = "flow_run_id", t.chained
		}
		if err := t.sameRows(table, placeColumns[table], key, not); err != nil {
			return err
		}
	}
	return nil
}

// sameRows compares a table's rows in both databases, without some columns.
// not leaves out the rows whose key column it holds.
func (t *tidier) sameRows(table string, without []string, key string, not map[string]bool) error {
	var names []string
	if err := eachRow(t.ctx, t.old, `SELECT name FROM pragma_table_info(?)`, func(r *sql.Rows) error {
		var n string
		err := r.Scan(&n)
		if !slices.Contains(without, n) {
			names = append(names, n)
		}
		return err
	}, table); err != nil {
		return err
	}
	added := map[string]bool{}
	if table == "run_inputs" {
		for _, e := range t.edges {
			added[e[0]+" "+e[1]] = true
		}
	}
	var sides [2][]string
	for i, db := range []queryer{t.old, t.st.DB()} {
		if err := eachRow(t.ctx, db, `SELECT `+strings.Join(names, ", ")+` FROM `+table, func(r *sql.Rows) error {
			row, err := scanAny(r, len(names))
			if err != nil {
				return err
			}
			if key != "" && not[fmt.Sprint(row[slices.Index(names, key)])] {
				return nil
			}
			if i == 1 && len(added) > 0 && added[fmt.Sprintf("%v %v", row[slices.Index(names, "run_id")], row[slices.Index(names, "upstream_run_id")])] {
				return nil
			}
			b, err := json.Marshal(row)
			sides[i] = append(sides[i], string(b))
			return err
		}); err != nil {
			return err
		}
		sortedRows(sides[i])
	}
	if !reflect.DeepEqual(sides[0], sides[1]) {
		t.mismatch("%s: rows differ in columns the plan does not touch", table)
	}
	return nil
}

// verifyRuns checks the place of every run: where the plan put it, or where
// it was.
func (t *tidier) verifyRuns() error {
	type place struct {
		fr                                                string
		step, cell, table, key, params, name, status, ext string
		version                                           int
	}
	read := func(db queryer) (map[string]place, error) {
		out := map[string]place{}
		err := eachRow(t.ctx, db, `SELECT id, flow_run_id, step, COALESCE(cell_id, ''), experiment_id, cell_key, params_json, COALESCE(json_extract(params_json, '$.cell'), ''), status, COALESCE(external_id, ''), version FROM runs`, func(r *sql.Rows) error {
			var id string
			var p place
			err := r.Scan(&id, &p.fr, &p.step, &p.cell, &p.table, &p.key, &p.params, &p.name, &p.status, &p.ext, &p.version)
			out[id] = p
			return err
		})
		return out, err
	}
	was, err := read(t.old)
	if err != nil {
		return err
	}
	now, err := read(t.st.DB())
	if err != nil {
		return err
	}
	for _, id := range sortedKeys(was) {
		w, n := was[id], now[id]
		if !t.changed[id] && w != n {
			t.mismatch("run %s is not in the plan but moved: %+v → %+v", id, w, n)
		}
		if w.fr != n.fr && !t.chained[w.fr] {
			t.mismatch("run %s went from flow run %s to %s", id, w.fr, n.fr)
		}
		if w.table != n.table {
			t.rep.RunsMoved++
		}
		into, gone := t.gone[w.table]
		switch {
		case n.table == "":
			t.rep.RunsTableOff++
			if n.cell != "" || n.version != 0 || (gone && into != "") {
				t.mismatch("run %s left its table but has cell %q v%d", id, n.cell, n.version)
			}
		case gone && n.table != into, !gone && n.table != w.table:
			t.mismatch("run %s went from table %s to %s", id, w.table, n.table)
		}
		if !t.aliased[id] && (w.params != n.params || w.key != n.key) {
			t.mismatch("run %s: params changed", id)
		}
		if t.aliased[id] {
			var a, b map[string]any
			if json.Unmarshal([]byte(w.params), &a) != nil || json.Unmarshal([]byte(n.params), &b) != nil {
				t.mismatch("run %s: params do not parse", id)
				continue
			}
			delete(a, CellParam)
			delete(b, CellParam)
			if !sameParams(a, b) {
				t.mismatch("run %s: params besides its name changed", id)
			}
		}
		switch w.status {
		case "success", "failed", "killed":
		default:
			t.rep.Live = append(t.rep.Live, TidyLive{Run: id, Status: n.status, ExternalID: n.ext, Table: n.table, Was: w.table})
		}
	}
	return nil
}

// verifyUntouched: tables, cells, flows and steps the plan does not name
// are as they were.
func (t *tidier) verifyUntouched() error {
	tables, flows, frs := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for id := range t.frs {
		frs[id] = true
		tables[t.frs[id].from.Table] = true
	}
	for id := range tables {
		if err := eachRow(t.ctx, t.old, `SELECT flow_id FROM experiments WHERE id = ?`, func(r *sql.Rows) error {
			var f string
			err := r.Scan(&f)
			flows[f] = true
			return err
		}, id); err != nil {
			return err
		}
	}
	for _, c := range []struct {
		table, key string
		not        map[string]bool
	}{{"experiments", "id", tables}, {"cells", "experiment_id", tables}, {"flows", "id", flows}, {"steps", "flow_run_id", frs}, {"flow_runs", "id", frs}, {"flow_run_members", "flow_run_id", frs}} {
		if err := t.sameRows(c.table, nil, c.key, c.not); err != nil {
			return err
		}
	}
	return nil
}

// verifyChains reads every joined flow run back and compares it with the
// plan: its runs, their steps and roles, what each waits for, its status.
func (t *tidier) verifyChains() error {
	waits := map[string]string{}
	for _, e := range t.edges {
		waits[e[0]] = e[1]
	}
	for id, fr := range t.frs {
		if fr.chain == nil {
			continue
		}
		var want, got []string
		for i, m := range fr.chain {
			role, born, up := "new", id, ""
			if m.reused {
				role, born = "reused", ""
			}
			if i > 0 {
				up = fr.chain[i-1].run
				if waits[m.run] != up {
					t.mismatch("flow run %s: run %s does not wait for %s", id, m.run, up)
				}
			}
			want = append(want, strings.Join([]string{m.step, m.run, role, born, up}, " "))
		}
		if err := eachRow(t.ctx, t.st.DB(), `SELECT m.step, m.run_id, m.role, CASE WHEN m.role = 'new' THEN r.flow_run_id ELSE '' END,
			COALESCE((SELECT upstream_run_id FROM run_inputs i WHERE i.run_id = m.run_id AND i.kind = 'wait' AND i.source = 'ref'), '')
			FROM flow_run_members m JOIN runs r ON r.id = m.run_id JOIN steps s ON s.flow_run_id = m.flow_run_id AND s.name = m.step
			WHERE m.flow_run_id = ? ORDER BY s.position`, func(r *sql.Rows) error {
			v := make([]string, 5)
			err := r.Scan(&v[0], &v[1], &v[2], &v[3], &v[4])
			got = append(got, strings.Join(v, " "))
			return err
		}, id); err != nil {
			return err
		}
		if !slices.Equal(want, got) {
			t.mismatch("flow run %s holds %v, the plan says %v", id, got, want)
		}
		row, err := t.st.GetFlowRun(t.ctx, id)
		if err != nil {
			return err
		}
		runs, err := t.st.FlowRunRuns(t.ctx, id)
		if err != nil {
			return err
		}
		if status, err := store.ProjectFlowRunStatus(runs, false); err != nil || row == nil || row.Status != status || row.TotalRuns != len(runs) || (row.FinishedAt != nil) != store.IsTerminalFlowRunStatus(status) {
			t.mismatch("flow run %s: %+v does not say what its %d runs are (%s, %v)", id, row, len(runs), status, err)
		}
	}
	return nil
}

func (t *tidier) verifyShape() error {
	const runTable = `COALESCE((SELECT experiment_id FROM runs WHERE id = substr(%s, 1, 11)), 'no run')`
	checks := []struct{ what, query string }{
		{"broken reference in", `SELECT "table" || ' row ' || COALESCE(rowid, '') FROM pragma_foreign_key_check`},
		{"integrity:", `SELECT integrity_check FROM pragma_integrity_check WHERE integrity_check != 'ok'`},
		{"run and its cell in two tables:", `SELECT r.id FROM runs r LEFT JOIN cells c ON c.id = r.cell_id WHERE r.experiment_id != COALESCE(c.experiment_id, '') OR (r.cell_id IS NOT NULL AND (c.id IS NULL OR c.params_key != r.cell_key))`},
		{"two runs of one version:", `SELECT cell_id FROM runs WHERE cell_id IS NOT NULL GROUP BY cell_id, version, shard_index HAVING COUNT(*) > 1`},
		{"cell behind its versions:", `SELECT id FROM cells WHERE last_version < (SELECT MAX(version) FROM runs WHERE cell_id = cells.id)`},
		{"cell without a run:", `SELECT id FROM cells WHERE id NOT IN (SELECT cell_id FROM runs WHERE cell_id IS NOT NULL)`},
		{"cell numbers of table", `SELECT experiment_id FROM cells GROUP BY experiment_id HAVING MIN(ordinal) != 1 OR MAX(ordinal) != COUNT(*)`},
		{"baseline cell is gone in", `SELECT id FROM experiments WHERE baseline_cell IS NOT NULL AND NOT EXISTS (SELECT 1 FROM cells WHERE id = baseline_cell AND experiment_id = experiments.id)`},
		{"flow without a flow run:", `SELECT id FROM flows WHERE id NOT IN (SELECT flow_id FROM flow_runs)`},
		{"flow run numbers of flow", `SELECT flow_id FROM flow_runs GROUP BY flow_id HAVING MIN(seq) != 1 OR MAX(seq) != COUNT(*)`},
		{"run and its table in two flows:", `SELECT r.id FROM runs r JOIN flow_runs fr ON fr.id = r.flow_run_id JOIN experiments e ON e.id = r.experiment_id WHERE e.flow_id != fr.flow_id`},
		{"run not a member of the flow run it was born in:", `SELECT r.id FROM runs r WHERE (SELECT COUNT(*) FROM flow_run_members m WHERE m.run_id = r.id AND m.role = 'new') != 1 OR NOT EXISTS (SELECT 1 FROM flow_run_members m WHERE m.run_id = r.id AND m.flow_run_id = r.flow_run_id AND m.role = 'new')`},
		{"member in another step:", `SELECT m.run_id FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE m.role = 'new' AND m.step != r.step`},
		{"run whose step fills another table:", `SELECT r.id FROM runs r LEFT JOIN steps s ON s.flow_run_id = r.flow_run_id AND s.name = r.step WHERE s.name IS NULL OR COALESCE(s.experiment_id, '') != r.experiment_id`},
		{"step without a run:", `SELECT s.flow_run_id || ' ' || s.name FROM steps s WHERE s.kind = 'run' AND NOT EXISTS (SELECT 1 FROM flow_run_members m WHERE m.flow_run_id = s.flow_run_id AND m.step = s.name)`},
		{"metric in another table:", `SELECT run_id FROM metric_summary x WHERE experiment_id != ` + fmt.Sprintf(runTable, "run_id")},
		{"record in another table:", `SELECT run_id FROM result_records x WHERE experiment_id != ` + fmt.Sprintf(runTable, "run_id")},
		{"result in another table:", `SELECT run_id FROM record_latest x WHERE experiment_id != ` + fmt.Sprintf(runTable, "run_id")},
		{"schema in another table:", `SELECT source_id FROM record_schema x WHERE experiment_id != ` + fmt.Sprintf(runTable, "source_id")},
	}
	for _, c := range checks {
		if err := eachRow(t.ctx, t.st.DB(), c.query, func(r *sql.Rows) error {
			var s string
			err := r.Scan(&s)
			t.mismatch("%s %s", c.what, s)
			return err
		}); err != nil {
			return fmt.Errorf("%s %w", c.what, err)
		}
	}
	// Prose may still name a table that is gone; what a view reads was
	// followed or refused already.
	for _, q := range []string{`SELECT 'view ' || name, spec_json FROM views`, `SELECT 'table ' || id, description FROM experiments`} {
		if err := eachRow(t.ctx, t.st.DB(), q, func(r *sql.Rows) error {
			var what, text string
			err := r.Scan(&what, &text)
			for id := range t.gone {
				if strings.Contains(text, id) {
					t.rep.Mentions = append(t.rep.Mentions, what+" mentions "+id)
				}
			}
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// verifyViews: every saved view shows the numbers it showed.
func (t *tidier) verifyViews() error {
	after, err := renderViews(t.ctx, t.st)
	if err != nil {
		return err
	}
	for _, name := range sortedKeys(t.before) {
		if t.before[name] == after[name] {
			t.rep.ViewsSame++
		} else {
			t.mismatch("view %s shows something else", name)
		}
	}
	return nil
}
