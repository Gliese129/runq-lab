package flowmigrate

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/store"
)

// SmokeStep is the step runs move to when their cells leave a table.
const SmokeStep = "smoke"

// TidyPlan is the researcher's list: which migrated tables are one table,
// and which were never tables. Everything it does not name stays.
type TidyPlan struct {
	Merge  []MergeTables `yaml:"merge"`
	Chain  []Chain       `yaml:"chain"`
	Demote []Demote      `yaml:"demote"`
	Smoke  []SmokeCells  `yaml:"smoke"`
}

// MergeTables joins tables (and their flows) into one that keeps its id.
// Cells with the same params become one cell, its versions numbered by
// time.
type MergeTables struct {
	Into string   `yaml:"into"`
	From []string `yaml:"from"`
	Name string   `yaml:"name"` // of the joined flow and table
	Same []Same   `yaml:"same"`
}

// Same says a cell is another attempt at a cell its params do not match:
// the run name got a suffix, a path was spelled differently.
type Same struct {
	Table string `yaml:"table"`
	Cell  string `yaml:"cell"`
	As    string `yaml:"as"`
}

// Demote takes tables away: their runs stay, in no table. Several tables
// were attempts at one step and become one flow, the first one's.
type Demote struct {
	Tables []string `yaml:"tables"`
	Name   string   `yaml:"name"` // of the joined flow; needed for several tables
}

// SmokeCells takes some cells out of a table; their runs go to the step
// "smoke", which fills no table.
type SmokeCells struct {
	Table string   `yaml:"table"`
	Cells []string `yaml:"cells"`
}

// tidiedFrom keeps in the flow run's snapshot what tidying changed, enough
// to say where each run was.
type tidiedFrom struct {
	Flow        string               `json:"flow"` // its flow's name before
	Seq         int                  `json:"seq"`
	Table       string               `json:"table"`
	TableName   string               `json:"table_name"`
	Description string               `json:"description,omitempty"`
	Cells       map[string]tidiedRun `json:"cells"` // by run id
	Joined      []joinedFlowRun      `json:"joined,omitempty"`
}

type tidiedRun struct {
	Ordinal int    `json:"ordinal"`
	Version int    `json:"version"`
	Cell    string `json:"cell,omitempty"` // its param "cell"
}

// ReadTidyPlan reads a plan file.
func ReadTidyPlan(raw []byte) (*TidyPlan, error) {
	var p TidyPlan
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("read plan: %w", err)
	}
	seen := map[string]bool{}
	name := func(ids ...string) error {
		for _, id := range ids {
			if seen[id] {
				return fmt.Errorf("plan names table %s twice", id)
			}
			seen[id] = true
		}
		return nil
	}
	for _, g := range p.Merge {
		if g.Into == "" || len(g.From) == 0 || g.Name == "" {
			return nil, fmt.Errorf("merge into %q: into, from and name are required", g.Into)
		}
		if err := name(append([]string{g.Into}, g.From...)...); err != nil {
			return nil, err
		}
	}
	for _, g := range p.Demote {
		if len(g.Tables) == 0 || len(g.Tables) > 1 && g.Name == "" {
			return nil, fmt.Errorf("demote %v: tables is required, and a name for several", g.Tables)
		}
		if err := name(g.Tables...); err != nil {
			return nil, err
		}
	}
	for _, g := range p.Chain {
		if err := g.check(); err != nil {
			return nil, err
		}
	}
	for _, g := range p.Smoke {
		if len(g.Cells) == 0 {
			return nil, fmt.Errorf("smoke %s: cells is required", g.Table)
		}
		if err := name(g.Table); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

// Tidy copies a migrated database and applies the plan to the copy. Like
// Run, it leaves the old file alone and makes the new one appear only when
// the two compare equal in everything the plan does not change.
func Tidy(ctx context.Context, from, to string, plan *TidyPlan) (*TidyReport, error) {
	if _, err := os.Stat(to); err == nil {
		return nil, fmt.Errorf("%s exists: choose a new file", to)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if _, err := os.Stat(from); err != nil {
		return nil, err
	}
	old, err := sql.Open("sqlite", "file:"+from+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer old.Close()
	old.SetMaxOpenConns(1)
	tmp := to + ".partial"
	removeDB(tmp)
	defer removeDB(tmp)
	if _, err := old.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return nil, fmt.Errorf("copy %s: %w", from, err)
	}
	st, err := store.Open(tmp)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	t := &tidier{ctx: ctx, st: st, old: old, plan: plan, rep: &TidyReport{}, gone: map[string]string{}, changed: map[string]bool{}, frs: map[string]*tidyFR{}, chained: map[string]bool{}}
	if t.before, err = renderViews(ctx, st); err != nil {
		return nil, err
	}
	if err := t.apply(); err != nil {
		return nil, err
	}
	if err := t.verify(); err != nil {
		return t.rep, err
	}
	if len(t.rep.Mismatches) > 0 {
		return t.rep, fmt.Errorf("verify: %d difference(s), first: %s", len(t.rep.Mismatches), t.rep.Mismatches[0])
	}
	if err := singleFile(ctx, st); err != nil {
		return t.rep, err
	}
	return t.rep, os.Rename(tmp, to)
}

type tidier struct {
	ctx  context.Context
	st   *store.Store
	old  *sql.DB
	tx   *sql.Tx
	plan *TidyPlan
	rep  *TidyReport

	before  map[string]string // view → its numbers
	gone    map[string]string // table id → the one it joined, "" when demoted
	changed map[string]bool   // runs whose place changed
	aliased map[string]bool   // runs whose cell has other params than they do
	frs     map[string]*tidyFR
	chained map[string]bool // flow runs a chain joined or was joined into
	edges   [][2]string     // run → upstream, added by chains
}

// tidyFR is a flow run whose snapshot needs writing again.
type tidyFR struct {
	from  tidiedFrom
	spec  *flowRunSpec    // its snapshot before anything moved
	step  string          // the name of the step its runs are in
	smoke map[string]bool // runs that moved to the smoke step
	chain []chainMember   // it is one run of a chain now: a member per step
	gone  bool            // its runs are in another flow run
}

type tidyTable struct {
	id, flowID, project, section, name, description string
	baseline                                        string
	cells                                           []*tidyCell
}

type tidyCell struct {
	id, key, params, name string
	ordinal, last         int
	runs                  []*tidyRun
}

type tidyRun struct {
	id, fr      string
	version     int
	at          int64
	from        *tidyCell
	fromOrdinal int
}

func (t *tidier) apply() error {
	tx, err := t.st.DB().BeginTx(t.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t.tx, t.aliased = tx, map[string]bool{}
	for _, g := range t.plan.Merge {
		if err := t.merge(g); err != nil {
			return fmt.Errorf("merge into %s: %w", g.Into, err)
		}
	}
	for _, g := range t.plan.Chain {
		if err := t.chain(g); err != nil {
			return fmt.Errorf("chain into %s: %w", g.Table, err)
		}
	}
	for _, g := range t.plan.Demote {
		if err := t.demote(g); err != nil {
			return fmt.Errorf("demote %s: %w", strings.Join(g.Tables, ", "), err)
		}
	}
	for _, g := range t.plan.Smoke {
		if err := t.smoke(g); err != nil {
			return fmt.Errorf("smoke cells of %s: %w", g.Table, err)
		}
	}
	for _, id := range sortedKeys(t.frs) {
		if t.frs[id].gone {
			continue
		}
		if err := t.snapshot(id, t.frs[id]); err != nil {
			return fmt.Errorf("flow run %s: %w", id, err)
		}
	}
	if err := t.views(); err != nil {
		return err
	}
	return tx.Commit()
}

func (t *tidier) exec(q string, args ...any) error {
	if _, err := t.tx.ExecContext(t.ctx, q, args...); err != nil {
		return fmt.Errorf("%w (%s)", err, q)
	}
	return nil
}

func (t *tidier) table(id string) (*tidyTable, error) {
	tb := &tidyTable{id: id}
	err := t.tx.QueryRowContext(t.ctx, `SELECT e.flow_id, e.project_name, f.section_id, e.name, e.description, COALESCE(e.baseline_cell, '')
		FROM experiments e JOIN flows f ON f.id = e.flow_id WHERE e.id = ?`, id).Scan(&tb.flowID, &tb.project, &tb.section, &tb.name, &tb.description, &tb.baseline)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("table %s is not in this database (already tidied?)", id)
	}
	if err != nil {
		return nil, err
	}
	var tables, selected int
	if err := t.tx.QueryRowContext(t.ctx, `SELECT (SELECT COUNT(*) FROM experiments WHERE flow_id = ?), (SELECT COUNT(*) FROM experiments WHERE id = ? AND selected_fr IS NOT NULL)`, tb.flowID, id).Scan(&tables, &selected); err != nil {
		return nil, err
	}
	if tables != 1 {
		return nil, fmt.Errorf("its flow fills %d tables; only migrated flows of one table can be tidied", tables)
	}
	if selected != 0 {
		return nil, fmt.Errorf("table %s shows a flow run picked by hand; unpick it first", id)
	}
	byID := map[string]*tidyCell{}
	if err := eachRow(t.ctx, t.tx, `SELECT id, params_key, params_json, ordinal, last_version, COALESCE(json_extract(params_json, '$.cell'), '') FROM cells WHERE experiment_id = ? ORDER BY ordinal`, func(r *sql.Rows) error {
		c := &tidyCell{}
		if err := r.Scan(&c.id, &c.key, &c.params, &c.ordinal, &c.last, &c.name); err != nil {
			return err
		}
		byID[c.id] = c
		tb.cells = append(tb.cells, c)
		return nil
	}, id); err != nil {
		return nil, err
	}
	err = eachRow(t.ctx, t.tx, `SELECT id, flow_run_id, cell_id, version, enqueued_at FROM runs WHERE experiment_id = ? ORDER BY enqueued_at, rowid`, func(r *sql.Rows) error {
		u := &tidyRun{}
		var cell string
		if err := r.Scan(&u.id, &u.fr, &cell, &u.version, &u.at); err != nil {
			return err
		}
		c := byID[cell]
		if c == nil {
			return fmt.Errorf("run %s is in cell %s, not one of this table", u.id, cell)
		}
		u.from, u.fromOrdinal = c, c.ordinal
		c.runs = append(c.runs, u)
		return nil
	}, id)
	if err != nil {
		return nil, err
	}
	// A run reused from elsewhere would be in two flow runs at once; the
	// migration never made one.
	var reused int
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM flow_run_members m JOIN runs r ON r.id = m.run_id
		WHERE r.experiment_id = ? AND m.role != 'new' OR m.flow_run_id IN (SELECT id FROM flow_runs WHERE flow_id = ?) AND m.role != 'new'`, id, tb.flowID).Scan(&reused); err != nil {
		return nil, err
	}
	if reused > 0 {
		return nil, fmt.Errorf("table %s has been submitted again since the migration (it reuses runs); tidy it by hand", id)
	}
	return tb, t.note(tb)
}

// note remembers how a table's flow runs were before anything moves.
func (t *tidier) note(tb *tidyTable) error {
	fresh := map[string]bool{}
	if err := eachRow(t.ctx, t.tx, `SELECT fr.id, fr.seq, f.name, fr.spec_json FROM flow_runs fr JOIN flows f ON f.id = fr.flow_id WHERE fr.flow_id = ?`, func(r *sql.Rows) error {
		fr := &tidyFR{from: tidiedFrom{Table: tb.id, TableName: tb.name, Description: tb.description, Cells: map[string]tidiedRun{}}, step: StepName, smoke: map[string]bool{}}
		var id, raw string
		if err := r.Scan(&id, &fr.from.Seq, &fr.from.Flow, &raw); err != nil {
			return err
		}
		if t.frs[id] != nil {
			return nil // an earlier part of the plan moved it; that is not how it was
		}
		if err := json.Unmarshal([]byte(raw), &fr.spec); err != nil {
			return fmt.Errorf("flow run %s: %w", id, err)
		}
		if s := fr.spec; s.Migrated.Job == "" || s.Plan == nil || len(s.Plan.Steps) != 1 || s.Tidied != nil {
			return fmt.Errorf("flow run %s was not written by the migration, or is tidied already; tidy its tables by hand", id)
		}
		t.frs[id], fresh[id] = fr, true
		return nil
	}, tb.flowID); err != nil {
		return err
	}
	for _, c := range tb.cells {
		for _, u := range c.runs {
			fr := t.frs[u.fr]
			if fr == nil {
				return fmt.Errorf("run %s was started by flow run %s of another flow", u.id, u.fr)
			}
			if fresh[u.fr] {
				fr.from.Cells[u.id] = tidiedRun{Ordinal: c.ordinal, Version: u.version, Cell: c.name}
			}
		}
	}
	return nil
}

// cellGroup is one cell of a joined table: the cell that stays and all the
// cells that are it.
type cellGroup struct {
	stays *tidyCell
	cells []*tidyCell
}

func (t *tidier) merge(g MergeTables) error {
	into, err := t.table(g.Into)
	if err != nil {
		return err
	}
	all := []*tidyTable{into}
	for _, id := range g.From {
		tb, err := t.table(id)
		if err != nil {
			return err
		}
		if tb.project != into.project || tb.section != into.section {
			return fmt.Errorf("table %s is in another section", id)
		}
		all = append(all, tb)
	}
	groups, err := groupCells(all, g.Same)
	if err != nil {
		return err
	}
	// The plan's other tables may hold the same numbers: step aside first.
	for _, tb := range all {
		if err := t.exec(`UPDATE cells SET ordinal = -ordinal WHERE experiment_id = ?`, tb.id); err != nil {
			return err
		}
	}
	baseline := ""
	for i, cg := range groups {
		if err := t.joinCells(into.id, i+1, cg); err != nil {
			return err
		}
		for _, c := range cg.cells {
			if c.id == into.baseline {
				baseline = cg.stays.id
			}
		}
	}
	for _, tb := range all[1:] {
		for _, table := range experimentTables {
			if err := t.exec(`UPDATE `+table+` SET experiment_id = ? WHERE experiment_id = ?`, into.id, tb.id); err != nil {
				return err
			}
		}
		if err := t.exec(`DELETE FROM experiments WHERE id = ?`, tb.id); err != nil {
			return err
		}
		t.gone[tb.id] = into.id
	}
	var base any
	if baseline != "" {
		base = baseline
	}
	if err := t.exec(`UPDATE experiments SET name = ?, baseline_cell = ? WHERE id = ?`, g.Name, base, into.id); err != nil {
		return err
	}
	return t.joinFlows(all, g.Name)
}

// experimentTables carry the table id next to the run; steps does too.
var experimentTables = []string{"metric_summary", "result_records", "record_latest", "record_schema", "steps"}

// groupCells says which cells of several tables are one: those with the
// same params, and those the plan calls another attempt at one. In the
// order their first runs were queued.
func groupCells(all []*tidyTable, same []Same) ([]*cellGroup, error) {
	other := map[*tidyCell]string{}
	for _, s := range same {
		c, err := findCell(all, s.Table, s.Cell)
		if err != nil {
			return nil, err
		}
		other[c] = s.As
	}
	byKey := map[string]*cellGroup{}
	var groups []*cellGroup
	for _, tb := range all { // the table that stays comes first: its cells stay
		for _, c := range tb.cells {
			if _, ok := other[c]; ok {
				continue
			}
			cg := byKey[c.key]
			if cg == nil {
				cg = &cellGroup{stays: c}
				byKey[c.key] = cg
				groups = append(groups, cg)
			}
			cg.cells = append(cg.cells, c)
		}
	}
	for _, tb := range all {
		for _, c := range tb.cells {
			as, ok := other[c]
			if !ok {
				continue
			}
			var hit *cellGroup
			for _, cg := range groups {
				if cg.stays.name == as {
					if hit != nil {
						return nil, fmt.Errorf("cell %q is another attempt at %q, but two cells have that name", c.name, as)
					}
					hit = cg
				}
			}
			if hit == nil {
				return nil, fmt.Errorf("cell %q is another attempt at %q, but no cell has that name", c.name, as)
			}
			hit.cells = append(hit.cells, c)
		}
	}
	first := func(cg *cellGroup) int64 {
		at := int64(1<<62 - 1)
		for _, c := range cg.cells {
			for _, u := range c.runs {
				at = min(at, u.at)
			}
		}
		return at
	}
	sort.SliceStable(groups, func(i, j int) bool { return first(groups[i]) < first(groups[j]) })
	return groups, nil
}

func findCell(tables []*tidyTable, table, name string) (*tidyCell, error) {
	var hit *tidyCell
	for _, tb := range tables {
		if tb.id != table {
			continue
		}
		for _, c := range tb.cells {
			if c.name != name {
				continue
			}
			if hit != nil {
				return nil, fmt.Errorf("table %s has two cells named %q", table, name)
			}
			hit = c
		}
	}
	if hit == nil {
		return nil, fmt.Errorf("table %s has no cell %q", table, name)
	}
	return hit, nil
}

// joinCells makes one cell of a group. Versions are numbered again, by
// time, only where several cells meet.
func (t *tidier) joinCells(table string, ordinal int, cg *cellGroup) error {
	stays := cg.stays
	var runs []*tidyRun
	last := 0
	for _, c := range cg.cells {
		runs = append(runs, c.runs...)
		last = max(last, c.last)
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].at < runs[j].at })
	for i, u := range runs {
		version := u.version
		if len(cg.cells) > 1 {
			version = i + 1
		}
		if err := t.exec(`UPDATE runs SET cell_id = ?, experiment_id = ?, version = ?, cell_key = ? WHERE id = ?`, stays.id, table, version, stays.key, u.id); err != nil {
			return err
		}
		t.changed[u.id] = true
		if u.from.key != stays.key {
			t.aliased[u.id] = true
			if u.from.name != stays.name {
				if err := t.renameRun(u.id, stays.name); err != nil {
					return err
				}
			}
		}
	}
	for _, c := range cg.cells {
		if c != stays {
			if err := t.exec(`DELETE FROM cells WHERE id = ?`, c.id); err != nil {
				return err
			}
		}
	}
	return t.exec(`UPDATE cells SET experiment_id = ?, ordinal = ?, last_version = ? WHERE id = ?`, table, ordinal, max(last, len(runs)), stays.id)
}

// renameRun gives a run the name of the cell it joined (its param "cell").
func (t *tidier) renameRun(id, name string) error {
	var raw string
	if err := t.tx.QueryRowContext(t.ctx, `SELECT params_json FROM runs WHERE id = ?`, id).Scan(&raw); err != nil {
		return err
	}
	raw, err := addParam(raw, CellParam, name)
	if err != nil {
		return err
	}
	return t.exec(`UPDATE runs SET params_json = ? WHERE id = ?`, raw, id)
}

// joinFlows files every flow run of these tables' flows under the first
// one, numbered by time, and names it.
func (t *tidier) joinFlows(tables []*tidyTable, name string) error {
	into := tables[0]
	in := make([]string, len(tables))
	args := make([]any, len(tables))
	for i, tb := range tables {
		in[i], args[i] = "?", tb.flowID
	}
	var frs []string
	if err := eachRow(t.ctx, t.tx, `SELECT id FROM flow_runs WHERE flow_id IN (`+strings.Join(in, ", ")+`) ORDER BY created_at, rowid`, func(r *sql.Rows) error {
		var id string
		err := r.Scan(&id)
		frs = append(frs, id)
		return err
	}, args...); err != nil {
		return err
	}
	for i, id := range frs { // below zero first: (flow, seq) is unique
		if err := t.exec(`UPDATE flow_runs SET flow_id = ?, seq = ? WHERE id = ?`, into.flowID, -1-i, id); err != nil {
			return err
		}
	}
	if err := t.exec(`UPDATE flow_runs SET seq = -seq WHERE flow_id = ?`, into.flowID); err != nil {
		return err
	}
	for _, tb := range tables[1:] {
		if err := t.exec(`DELETE FROM flows WHERE id = ?`, tb.flowID); err != nil {
			return err
		}
	}
	return t.exec(`UPDATE flows SET name = ? WHERE id = ?`, name, into.flowID)
}

func (t *tidier) demote(g Demote) error {
	var all []*tidyTable
	for _, id := range g.Tables {
		tb, err := t.table(id)
		if err != nil {
			return err
		}
		if len(all) > 0 && (tb.project != all[0].project || tb.section != all[0].section) {
			return fmt.Errorf("table %s is in another section", id)
		}
		all = append(all, tb)
	}
	for _, tb := range all {
		if err := t.dropTable(tb); err != nil {
			return err
		}
	}
	if len(all) == 1 && g.Name == "" {
		return nil
	}
	return t.joinFlows(all, g.Name)
}

// dropTable takes a table away; its runs stay, in no table.
func (t *tidier) dropTable(tb *tidyTable) error {
	for _, c := range tb.cells {
		for _, u := range c.runs {
			if err := t.leaveTable(u.id); err != nil {
				return err
			}
		}
	}
	for _, q := range []string{`UPDATE steps SET experiment_id = NULL WHERE experiment_id = ?`, `DELETE FROM cells WHERE experiment_id = ?`, `DELETE FROM experiments WHERE id = ?`} {
		if err := t.exec(q, tb.id); err != nil {
			return err
		}
	}
	t.gone[tb.id] = ""
	return nil
}

// leaveTable takes a run and what it reported out of its table. Nothing
// about its execution changes: it may be running.
func (t *tidier) leaveTable(run string) error {
	t.changed[run] = true
	if err := t.exec(`UPDATE runs SET cell_id = NULL, experiment_id = '', version = 0 WHERE id = ?`, run); err != nil {
		return err
	}
	for _, table := range []string{"metric_summary", "result_records"} {
		if err := t.exec(`UPDATE `+table+` SET experiment_id = '' WHERE run_id = ?`, run); err != nil {
			return err
		}
	}
	for _, c := range [][2]string{{"record_latest", "run_id"}, {"record_schema", "source_id"}} {
		if err := t.exec(`UPDATE `+c[0]+` SET experiment_id = '' WHERE `+c[1]+` = ? OR substr(`+c[1]+`, 1, 12) = ?`, run, run+"@"); err != nil {
			return err
		}
	}
	return nil
}

func (t *tidier) smoke(g SmokeCells) error {
	tb, err := t.table(g.Table)
	if err != nil {
		return err
	}
	leaving := map[*tidyCell]bool{}
	for _, name := range g.Cells {
		c, err := findCell([]*tidyTable{tb}, tb.id, name)
		if err != nil {
			return err
		}
		leaving[c] = true
	}
	if len(leaving) == len(tb.cells) {
		return fmt.Errorf("every cell would leave; demote the table instead")
	}
	keeps := map[string]bool{} // flow runs that still fill the table
	ordinal := 0
	for _, c := range tb.cells {
		if !leaving[c] {
			ordinal++
			if err := t.exec(`UPDATE cells SET ordinal = ? WHERE id = ?`, -ordinal, c.id); err != nil {
				return err
			}
			for _, u := range c.runs {
				keeps[u.fr] = true
			}
			continue
		}
		for _, u := range c.runs {
			if err := t.leaveTable(u.id); err != nil {
				return err
			}
			if err := t.exec(`UPDATE runs SET step = ? WHERE id = ?`, SmokeStep, u.id); err != nil {
				return err
			}
			if err := t.exec(`UPDATE flow_run_members SET step = ? WHERE run_id = ?`, SmokeStep, u.id); err != nil {
				return err
			}
			t.frs[u.fr].smoke[u.id] = true
		}
		if err := t.exec(`DELETE FROM cells WHERE id = ?`, c.id); err != nil {
			return err
		}
		if c.id == tb.baseline { // the first cell is the baseline again
			if err := t.exec(`UPDATE experiments SET baseline_cell = NULL WHERE id = ?`, tb.id); err != nil {
				return err
			}
		}
	}
	if err := t.exec(`UPDATE cells SET ordinal = -ordinal WHERE experiment_id = ?`, tb.id); err != nil {
		return err
	}
	for _, c := range tb.cells {
		for _, u := range c.runs {
			if !leaving[c] {
				continue
			}
			pos := 1
			if !keeps[u.fr] {
				pos = 0
				if err := t.exec(`DELETE FROM steps WHERE flow_run_id = ? AND experiment_id = ?`, u.fr, tb.id); err != nil {
					return err
				}
			}
			if err := t.exec(`INSERT OR IGNORE INTO steps (flow_run_id, name, kind, position) VALUES (?, ?, ?, ?)`, u.fr, SmokeStep, flow.KindRun, pos); err != nil {
				return err
			}
		}
	}
	return nil
}

// snapshot writes a flow run's spec again: its plan and flow file say the
// same as the rows now do, and what they said before is kept beside them.
func (t *tidier) snapshot(id string, fr *tidyFR) error {
	var flowName, into string
	if err := t.tx.QueryRowContext(t.ctx, `SELECT f.name, COALESCE((SELECT e.name FROM experiments e WHERE e.flow_id = f.id), '') FROM flow_runs fr JOIN flows f ON f.id = fr.flow_id WHERE fr.id = ?`, id).Scan(&flowName, &into); err != nil {
		return err
	}
	if fr.chain != nil {
		return t.chainSnapshot(id, fr, flowName, into)
	}
	s := *fr.spec
	old := s.Plan
	s.Plan = &flow.Plan{Project: old.Project, Section: old.Section, Flow: flowName, Description: old.Description, Target: old.Target}
	runs := map[string][]string{}
	for _, name := range []string{fr.step, SmokeStep} {
		step := *old.Steps[0]
		step.Name, step.Into, step.Runs, step.Baseline = name, into, nil, ""
		if name == SmokeStep {
			step.Into = ""
		}
		for _, r := range old.Runs {
			ids := s.Runs[r.Key]
			if len(ids) != 1 {
				return fmt.Errorf("%s stands for %d runs", r.Key, len(ids))
			}
			if fr.smoke[ids[0]] != (name == SmokeStep) {
				continue
			}
			nr := *r
			nr.Key, nr.Step, nr.Into = fmt.Sprintf("%s#%d", name, len(step.Runs)+1), name, step.Into
			if err := t.renamePlanned(ids[0], &nr); err != nil {
				return err
			}
			if step.Into != "" && r.Key == old.Steps[0].Baseline {
				step.Baseline = nr.Key
			}
			step.Runs = append(step.Runs, nr.Key)
			runs[nr.Key] = ids
			s.Plan.Runs = append(s.Plan.Runs, &nr)
		}
		if len(step.Runs) == 0 {
			continue
		}
		if step.Into != "" && step.Baseline == "" {
			step.Baseline = step.Runs[0]
		}
		s.Plan.Steps = append(s.Plan.Steps, &step)
	}
	s.Runs, s.Tidied = runs, &fr.from
	return t.writeSpec(id, &s)
}

// writeSpec stores a snapshot, its flow file written from its plan.
func (t *tidier) writeSpec(id string, s *flowRunSpec) error {
	if s.Source != "" {
		src, ok := t.source(s.Plan)
		if !ok {
			t.rep.LostSource = append(t.rep.LostSource, id)
		}
		s.Source = src
	}
	out, err := marshalPlain(s)
	if err != nil {
		return err
	}
	return t.exec(`UPDATE flow_runs SET spec_json = ? WHERE id = ?`, string(out), id)
}

// renamePlanned follows a run whose name changed into the plan.
func (t *tidier) renamePlanned(id string, r *flow.PlannedRun) error {
	if !t.aliased[id] {
		return nil
	}
	var name string
	if err := t.tx.QueryRowContext(t.ctx, `SELECT json_extract(params_json, '$.cell') FROM runs WHERE id = ?`, id).Scan(&name); err != nil {
		return err
	}
	set := func(p flow.Params) flow.Params {
		out := flow.Params{}
		for k, v := range p {
			out[k] = v
		}
		out[CellParam] = name
		return out
	}
	r.Params, r.CellParams = set(r.Params), set(r.CellParams)
	r.CellKey = flow.CellKey(r.CellParams)
	return nil
}

// source rebuilds the flow file. Which params are external and which infra
// is not in the plan, only that they make no cell; the two differ where a
// command has {{args}}, so whichever gives the commands that ran is right.
func (t *tidier) source(p *flow.Plan) (string, bool) {
	out := map[string]bool{}
	for _, r := range p.Runs {
		for k := range r.Params {
			if _, ok := r.CellParams[k]; !ok {
				out[k] = true
			}
		}
	}
	for _, rules := range []flow.Rules{{External: out}, {Infra: out}} {
		if src, ok := rebuildSource(p, rules); ok {
			return src, true
		}
	}
	return "", false
}
