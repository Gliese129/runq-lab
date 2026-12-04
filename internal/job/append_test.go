package job

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestClassifyCells(t *testing.T) {
	existing := []ExistingCell{
		{Name: "base", TaskID: "t1", Status: "success", Params: TaskParams{"lr": 1.0, "h_rt": "1:00"}, Command: "python a.py"},
		{Name: "lr=2", TaskID: "t2", Status: "failed", Params: TaskParams{"lr": 2.0}, Command: "python a.py"},
		{Name: "lr=3", TaskID: "t3", Status: "killed", InFlight: true, Params: TaskParams{"lr": 3.0}},
	}
	rows := []Row{
		{Run: "base", Params: TaskParams{"lr": 1, "h_rt": "4:00"}}, // 1 == 1.0; h_rt is the scheduler's
		{Run: "lr=2", Params: TaskParams{"lr": 2}},
		{Run: "lr=3", Params: TaskParams{"lr": 3}},
		{Run: "lr=4", Params: TaskParams{"lr": 4}},
		{Run: "again", Params: TaskParams{"lr": 4}}, // same params, another name: another cell
	}
	exclude := map[string]bool{"h_rt": true}
	got, err := ClassifyCells(rows, existing, CommandRules{Exclude: exclude}, nil, "python a.py")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{CellSkipped, CellNewVersion, CellSkipped, CellNew, CellNew}
	for i := range want {
		if got[i].Class != want[i] {
			t.Errorf("row %s: %s, want %s", rows[i].Run, got[i].Class, want[i])
		}
	}
	if got[1].TaskID != "t2" || got[1].CommandChanged {
		t.Errorf("lr=2: %+v (the same command)", got[1])
	}

	got, err = ClassifyCells(rows[:2], existing, CommandRules{Exclude: exclude}, []string{"base"}, "venv/bin/python a.py")
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Class != CellRerun || !got[0].CommandChanged || !got[1].CommandChanged {
		t.Errorf("rerun with another command: %+v", got)
	}
	s := SummarizeCells("jb1", 2, got)
	if s.Rerun != 1 || s.NewVersion != 1 || s.Submits() != 2 {
		t.Errorf("summary: %+v", s)
	}
}

func TestClassifyCellsRefuses(t *testing.T) {
	existing := []ExistingCell{
		{Name: "base", TaskID: "t1", Status: "success", Params: TaskParams{"lr": 1.0}},
		{Name: "run", TaskID: "t2", Status: "running", InFlight: true, Params: TaskParams{"lr": 2.0}},
	}
	for name, tc := range map[string]struct {
		rows  []Row
		rerun []string
		want  string
	}{
		"other params":       {[]Row{{Run: "base", Params: TaskParams{"lr": 2}}}, nil, `lr=2 (the cell has 1)`},
		"param added":        {[]Row{{Run: "base", Params: TaskParams{"lr": 1, "wd": 0.1}}}, nil, `wd=0.1 (the cell has none)`},
		"rerun unknown cell": {nil, []string{"nope"}, `--rerun "nope": the job has no such cell`},
		"rerun running cell": {nil, []string{"run"}, `still queued or running`},
	} {
		_, err := ClassifyCells(tc.rows, existing, CommandRules{}, tc.rerun, "")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// Export leaves out only values that are really the baseline's, so a
// string "true" survives the round trip as a string.
func TestExportKeepsParamTypes(t *testing.T) {
	raw, err := ExportYAML(ExportInput{Project: "p", Rows: []Row{{Run: "A", Params: TaskParams{"x": true}}, {Run: "B", Params: TaskParams{"x": "true"}}}})
	if err != nil {
		t.Fatal(err)
	}
	var cfg JobConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	rows, err := Rows(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rows[1].Params["x"].(string); !ok {
		t.Fatalf("row B x = %#v after round trip:\n%s", rows[1].Params["x"], raw)
	}
}

// Tags survive an export: `runq export` → job.yaml → a new experiment.
func TestExportKeepsTags(t *testing.T) {
	raw, err := ExportYAML(ExportInput{Project: "p", Name: "lr sweep", Tags: []string{"eval", "polymath"}, Rows: []Row{{Run: "A", Params: TaskParams{"x": 1}}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "tags: [eval, polymath]") {
		t.Fatalf("tags missing from the export:\n%s", raw)
	}
	var cfg JobConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Tags) != 2 || cfg.Tags[0] != "eval" {
		t.Fatalf("tags after round trip = %v", cfg.Tags)
	}
}

// Infra params (parallelism, GPUs, output directory) change how a cell
// runs: a version may differ in them, and a new cell that differs from an
// existing one only there is flagged as that cell run another way.
func TestClassifyCellsInfra(t *testing.T) {
	existing := []ExistingCell{
		{Name: "A1", TaskID: "t1", Status: "failed", Params: TaskParams{"model": "a1", "server_dp": 1, "h_rt": "1:00"}, Command: "python t.py"},
	}
	rules := CommandRules{Exclude: map[string]bool{"h_rt": true}, Infra: map[string]bool{"server_dp": true}}
	rows := []Row{
		{Run: "A1", Params: TaskParams{"model": "a1", "server_dp": 2, "h_rt": "4:00"}},
		{Run: "A1 on node_h dp2", Params: TaskParams{"model": "a1", "server_dp": 2}},
		{Run: "A1 eval", Params: TaskParams{"model": "a1", "server_dp": 2}, Command: "python eval.py"},
	}
	got, err := ClassifyCells(rows, existing, rules, nil, "python t.py")
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Class != CellNewVersion {
		t.Errorf("A1 with another server_dp: %s, want a new version", got[0].Class)
	}
	if got[1].Class != CellNew || got[1].LooksLike != "A1" {
		t.Errorf("look-alike new cell: %+v", got[1])
	}
	if got[2].LooksLike != "" {
		t.Errorf("another command is another cell, not a look-alike: %+v", got[2])
	}
	if r := SummarizeCells("ex1", 2, got).Report(); !strings.Contains(r, `keep its name "A1"`) {
		t.Errorf("report does not point at the cell:\n%s", r)
	}

	// Without the infra scope, the same row is refused — and told how to fix it.
	_, err = ClassifyCells(rows[:1], existing, CommandRules{Exclude: rules.Exclude}, nil, "python t.py")
	if err == nil || !strings.Contains(err.Error(), "scope: infra") {
		t.Fatalf("err = %v, want a pointer to scope: infra", err)
	}
}

func TestCellNamesRepeat(t *testing.T) {
	rows := []Row{{Run: "AUX-tree offline comparison on the original model"}, {Run: "AUX-tree offline comparison on A1"}}
	if w := CellNamesRepeat("AUX-tree offline comparison", rows); !strings.Contains(w, "2 cell name(s)") {
		t.Errorf("warning = %q", w)
	}
	if w := CellNamesRepeat("AUX-tree offline comparison", []Row{{Run: "original"}, {Run: "A1"}}); w != "" {
		t.Errorf("short names flagged: %q", w)
	}
	if w := CellNamesRepeat("A1", []Row{{Run: "A1 lr"}}); w != "" {
		t.Errorf("a short experiment name says nothing: %q", w)
	}
}
