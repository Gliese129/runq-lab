package flowmigrate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/store"
)

func tidyPlan(t *testing.T, src string) *TidyPlan {
	t.Helper()
	p, err := ReadTidyPlan([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// tidied migrates the old database of the tests and tidies the result.
func tidied(t *testing.T, plan string) (*store.Store, *TidyReport) {
	t.Helper()
	from, _ := migrate(t, legacyDB(t))
	before := dump(t, from)
	to := filepath.Join(t.TempDir(), "tidy.db")
	rep, err := Tidy(context.Background(), from, to, tidyPlan(t, plan))
	if err != nil {
		t.Fatalf("%v\n%+v", err, rep)
	}
	if dump(t, from) != before {
		t.Error("the database it read changed")
	}
	st, err := store.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, rep
}

func specOf(t *testing.T, st *store.Store, fr string) flowRunSpec {
	t.Helper()
	var s flowRunSpec
	if err := json.Unmarshal([]byte(one(t, st.DB(), `SELECT spec_json FROM flow_runs WHERE id = ?`, fr)), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTidyMerge(t *testing.T) {
	st, rep := tidied(t, `
merge:
  - into: ex-000000a1
    from: [ex-000000a2]
    name: training
    same: [{table: ex-000000a2, cell: base, as: twin}]
`)
	db := st.DB()
	for _, c := range []struct{ what, q, want string }{
		{"tables", `SELECT group_concat(id || ' ' || name) FROM experiments WHERE id IN ('ex-000000a1', 'ex-000000a2')`, "ex-000000a1 training"},
		{"flow runs by time", `SELECT group_concat(fr.seq || ' ' || f.name) FROM (SELECT * FROM flow_runs ORDER BY seq) fr JOIN flows f ON f.id = fr.flow_id WHERE f.name = 'training'`, "1 training,2 training,3 training"},
		{"joined flow is gone", `SELECT COUNT(*) FROM flows WHERE name = 'train (2)'`, "0"},
		// Versions of a cell that met another are numbered by time; the others keep theirs.
		{"versions", `SELECT group_concat(id || ' v' || version) FROM (SELECT * FROM runs WHERE experiment_id = 'ex-000000a1' ORDER BY id)`,
			"tk-000000b1 v1,tk-000000b2 v1,tk-000000b3 v4,tk-000000b4 v2"},
		{"one cell", `SELECT COUNT(DISTINCT cell_id) FROM runs WHERE id IN ('tk-000000b2', 'tk-000000b4')`, "1"},
		{"its name", `SELECT json_extract(params_json, '$.cell') FROM runs WHERE id = 'tk-000000b4'`, "twin"},
		{"its own params", `SELECT json_extract(params_json, '$.lr') FROM runs WHERE id = 'tk-000000b4'`, "1"},
		{"last version", `SELECT last_version FROM cells WHERE id = (SELECT cell_id FROM runs WHERE id = 'tk-000000b3')`, "5"},
		{"baseline", `SELECT json_extract(c.params_json, '$.cell') FROM experiments e JOIN cells c ON c.id = e.baseline_cell WHERE e.id = 'ex-000000a1'`, "base"},
	} {
		if got := one(t, db, c.q); got != c.want {
			t.Errorf("%s = %q, want %q", c.what, got, c.want)
		}
	}
	s := specOf(t, st, "fr-000000a2")
	if s.Plan.Flow != "training" || s.Plan.Steps[0].Into != "training" || s.Tidied == nil || s.Tidied.Table != "ex-000000a2" ||
		s.Tidied.TableName != "train (2)" || s.Tidied.Cells["tk-000000b4"].Cell != "base" || s.Migrated.Job != twinEx {
		t.Errorf("snapshot = %+v", s)
	}
	if f, err := flow.Parse([]byte(s.Source), ""); err != nil || f.Name != "training" || f.Steps[0].Into != "training" {
		t.Errorf("source: %v\n%s", err, s.Source)
	}
	if rep.ViewsSame != 1 || len(rep.LostSource) != 0 {
		t.Errorf("report = %+v", rep)
	}
}

// Taking a table away leaves its runs, finished or not, as they were.
func TestTidyDemoteKeepsALiveRun(t *testing.T) {
	st, rep := tidied(t, `demote: [{tables: [ex-000000a4, ex-000000a3], name: checks}]`)
	r, err := st.GetRun(context.Background(), "tk-000000b7")
	if err != nil || r == nil {
		t.Fatal(err)
	}
	if r.Status != "pending" || r.ExternalID != "777" || !strings.HasSuffix(r.TaskDir, "/"+evalEx+"/tk000000b7") || r.TargetGeneration != "gen" {
		t.Errorf("execution changed: %+v", r)
	}
	if r.CellID != "" || r.ExperimentID != "" || r.Version != 0 || r.CellKey == "" {
		t.Errorf("still in a table: %+v", r)
	}
	if len(rep.Live) != 1 || rep.Live[0].Was != "ex-000000a4" || rep.Live[0].Table != "" || rep.RunsTableOff != 3 || len(rep.Mentions) != 1 {
		t.Errorf("report = %+v", rep)
	}
	// What ran is still found: by flow, step and params now.
	fr, err := st.GetFlowRun(context.Background(), r.FlowRunID)
	if err != nil || fr.Flow != "checks" || fr.Seq != 2 || fr.Status != "pending" {
		t.Fatalf("flow run = %+v, %v", fr, err)
	}
	execs, err := st.Executions(context.Background(), fr.FlowID, "", StepName, r.CellKey)
	if err != nil || len(execs) != 1 || execs[0].RunIDs[0] != r.ID {
		t.Errorf("executions = %+v, %v", execs, err)
	}
	if s := specOf(t, st, fr.ID); s.Plan.Steps[0].Into != "" || strings.Contains(s.Source, "into:") || s.Source == "" {
		t.Errorf("snapshot: %+v\n%s", s.Plan.Steps[0], s.Source)
	}
}

func TestTidySmokeCells(t *testing.T) {
	st, _ := tidied(t, `smoke: [{table: ex-000000a1, cells: [twin]}]`)
	db := st.DB()
	for _, c := range []struct{ what, q, want string }{
		{"cells", `SELECT group_concat(ordinal || json_extract(params_json, '$.cell')) FROM cells WHERE experiment_id = 'ex-000000a1'`, "1base"},
		{"steps of the mixed flow run", `SELECT group_concat(name || ':' || COALESCE(experiment_id, '-')) FROM (SELECT * FROM steps WHERE flow_run_id = 'fr-000000a1' ORDER BY position)`, "run:ex-000000a1,smoke:-"},
		{"run", `SELECT step || ' ' || COALESCE(cell_id, 'none') FROM runs WHERE id = 'tk-000000b2'`, "smoke none"},
	} {
		if got := one(t, db, c.q); got != c.want {
			t.Errorf("%s = %q, want %q", c.what, got, c.want)
		}
	}
	s := specOf(t, st, "fr-000000a1")
	if len(s.Plan.Steps) != 2 || s.Runs["smoke#1"][0] != "tk-000000b2" || s.Runs["run#1"][0] != "tk-000000b1" {
		t.Errorf("snapshot = %+v", s)
	}
	if f, err := flow.Parse([]byte(s.Source), ""); err != nil || len(f.Steps) != 2 || f.Steps[1].Into != "" {
		t.Errorf("source: %v\n%s", err, s.Source)
	}
}

// A plan that would lose something stops, and leaves no file.
func TestTidyRefuses(t *testing.T) {
	from, _ := migrate(t, legacyDB(t))
	for _, c := range []struct{ name, plan, want string }{
		{"a view reads the table", `demote: [{tables: [ex-000000a1]}]`, "view v reads table ex-000000a1"},
		{"a view would show less", `smoke: [{table: ex-000000a1, cells: [base]}]`, "view p/v shows something else"},
		{"another section", "merge: [{into: ex-000000a1, from: [ex-000000a4], name: x}]", "another section"},
		{"unknown table", `demote: [{tables: [ex-0000ffff]}]`, "not in this database"},
		{"unknown cell", `smoke: [{table: ex-000000a1, cells: [nope]}]`, `no cell "nope"`},
		{"every cell", `smoke: [{table: ex-000000a2, cells: [base]}]`, "demote the table instead"},
	} {
		dir := t.TempDir()
		_, err := Tidy(context.Background(), from, filepath.Join(dir, "x.db"), tidyPlan(t, c.plan))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%s left %v", c.name, left)
		}
	}
	if _, err := ReadTidyPlan([]byte(`demote: [{tables: [ex-1]}, {tables: [ex-1]}]`)); err == nil {
		t.Error("a table named twice was accepted")
	}
}

// A table submitted to again since the migration is not the plan's to move.
func TestTidyRefusesANewerSubmission(t *testing.T) {
	from, _ := migrate(t, legacyDB(t))
	st, err := store.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFlowRun(context.Background(), store.FlowRun{ID: "fr-99999999", ProjectName: "p", Flow: "eval", Target: "hpc"}, nil); err != nil {
		t.Fatal(err)
	}
	st.Close()
	_, err = Tidy(context.Background(), from, filepath.Join(t.TempDir(), "x.db"), tidyPlan(t, `demote: [{tables: [ex-000000a4]}]`))
	if err == nil || !strings.Contains(err.Error(), "not written by the migration") {
		t.Errorf("err = %v", err)
	}
}
