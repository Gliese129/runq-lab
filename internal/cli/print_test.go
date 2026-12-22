package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/flow"
)

func TestKindOf(t *testing.T) {
	for ref, want := range map[string]refKind{
		"fr-1a2b": refFlowRun, "tk-": refRun, "ex-0": refTable, "dr-9f": refDraft, "pj-3f2a": refProject,
		"ex-1a/#3": refRun, "ex-1a/#3@v2": refRun,
		"fr1a2b": refName, "think-lang": refName, "ex-periment": refName, "fr-1a/x": refName, "flows/ex-1.yaml": refName, "": refName,
	} {
		if got := kindOf(ref); got != want {
			t.Errorf("kindOf(%q) = %v, want %v", ref, got, want)
		}
	}
}

// CJK names take two columns per character, color codes none.
func TestTableAlignsByDisplayWidth(t *testing.T) {
	var b bytes.Buffer
	if err := printRows(&b, "", [][]string{{"NAME", "EMPTY", "N"}, {"训练", "", "1"}, {"\x1b[36mab\x1b[0m", "", "2"}}); err != nil {
		t.Fatal(err)
	}
	want := "NAME  N\n训练  1\n\x1b[36mab\x1b[0m    2\n"
	if b.String() != want {
		t.Errorf("got\n%q\nwant\n%q", b.String(), want)
	}
}

func TestParamsThatTellCellsApart(t *testing.T) {
	dir := "/data/pj-1/fr-1/tk-0a1b2c3d"
	sets := []map[string]any{
		{"model": "a", "w": 1, "pool": "x", "ckpt": dir},
		{"model": "a", "w": 2.0, "pool": "x", "ckpt": dir},
		{"model": "b", "w": 1.0, "pool": "x", "ckpt": dir + "9"},
	}
	names := varying(sets)
	if fmt.Sprint(names) != "[ckpt model w]" {
		t.Fatalf("varying = %v", names)
	}
	names = withoutRunDirs(names, sets)
	if got := pickParams(sets[1], names); got != "model=a w=2" {
		t.Errorf("label = %q", got)
	}
	if got := shape(sets[:2]); got != "w" {
		t.Errorf("shape = %q", got)
	}
	if got := shape([]map[string]any{{"m": "a", "w": 1}, {"m": "a", "w": 2}, {"m": "b", "w": 1}}); got != "m, w" {
		t.Errorf("an incomplete grid is no cross product: %q", got)
	}
	for v, want := range map[string]string{
		dir:         "tk-0a1b2c3d",
		dir + "/ck": "tk-0a1b2c3d/ck",
		"/a/very/long/path/to/some/where/else/pool.jsonl": "…/pool.jsonl",
		"two\nlines": "two lines",
	} {
		if got := shortValue(v); got != want {
			t.Errorf("shortValue(%q) = %q, want %q", v, got, want)
		}
	}
}

// A step with many cells folds the ones that go the same way.
func TestPlanStepFoldsManyCells(t *testing.T) {
	p := &flow.Plan{}
	st := &flow.PlanStep{Name: "eval", Kind: flow.KindRun, Into: "评测"}
	for i := 0; i < 12; i++ {
		r := &flow.PlannedRun{Key: fmt.Sprintf("eval#%d", i+1), Step: "eval", CellParams: flow.Params{"w": i}, Command: "eval"}
		if i < 11 {
			r.Decision, r.Reused, r.ReusedStatus = flow.DecisionReuse, []string{"tk-1"}, "success"
		} else {
			r.Note = flow.NoteFailed
		}
		p.Runs = append(p.Runs, r)
		st.Runs = append(st.Runs, r.Key)
	}
	p.Steps = []*flow.PlanStep{st}
	var b bytes.Buffer
	printPlanStep(&b, p, st)
	mustContain(t, b.String(), "(12 cells: w)", "reuse  11 cells  succeeded", "run    1 cell    its last run failed")
	if n := strings.Count(b.String(), "\n"); n != 4 {
		t.Errorf("%d lines:\n%s", n, b.String())
	}
}

// Every note the plan can carry has words here.
func TestEveryPlanNoteIsTranslated(t *testing.T) {
	for _, n := range []string{flow.NoteFailed, flow.NoteKilled, flow.NoteCommandChanged, flow.NoteUpstreamChanged, flow.NoteUpstreamNew, flow.NoteRerun} {
		if reasons[n] == "" {
			t.Errorf("no words for note %q", n)
		}
	}
}

// The plan graph keeps joins as their own node and shows runs the project
// already had where they are read.
func TestPlanGraph(t *testing.T) {
	src := `
project: p
name: f
steps:
  votes: {command: v}
  cache: {command: "c {{@votes}} {{@tk-3c0e91}}"}
  ready: {wait: ["@votes", "@tk-aaaa11"]}
  report: {command: "r {{@cache}}", after: ["@ready"]}
`
	f, err := flow.Parse([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := flow.Expand(f, flow.Env{Run: func(id string) (*flow.PriorRun, error) { return &flow.PriorRun{ID: id}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range planGraph(p) {
		got = append(got, n.label+" < "+strings.Join(n.ups, " "))
	}
	want := []string{"tk-3c0e91 (existing) < ", "tk-aaaa11 (existing) < ", "votes < ", "cache < votes tk-3c0e91", "◇ ready < votes tk-aaaa11", "report < cache ready"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Failures are told once per reason; a run held for its upstreams is
// waiting, not failing.
func TestRunFailures(t *testing.T) {
	started := int64(1)
	var b bytes.Buffer
	printRunFailures(&b, []backend.TaskView{
		{ID: "tk-1", Step: "train", Status: "failed", StartedAt: &started, FailureDetail: "disk full (inodes): /gs/bs has no free inodes"},
		{ID: "tk-2", Step: "prep", Status: "failed", FailureDetail: "qsub: rejected\n2\n3\n4"},
		{ID: "tk-3", Step: "eval", Status: "failed", FailureDetail: "上游失败：tk-1（failed）"},
		{ID: "tk-4", Step: "eval", Status: "failed", FailureDetail: "上游失败：tk-1（failed）"},
		{ID: "tk-5", Step: "eval", Status: "pending", FailureDetail: "等 runq：上游 tk-9 未完成"},
		{ID: "tk-6", Step: "x", Status: "pending", FailureDetail: "qsub: timeout"},
	}, map[string]string{})
	out := b.String()
	mustContain(t, out, "tk-1 train failed:\n    disk full (inodes)", "tk-2 prep failed before running:\n    qsub: rejected", "(all of it: runq show tk-2)",
		"tk-3 eval and 1 more failed before running:", "tk-6 x not accepted yet, retrying")
	mustLack(t, out, "tk-4", "tk-5")
}

func TestHumanSeconds(t *testing.T) {
	for sec, want := range map[float64]string{0.4: "0s", 59.4: "59s", 60: "1m", 3599: "59m", 15120: "4h12m", 190800: "2d5h"} {
		if got := humanSeconds(sec); got != want {
			t.Errorf("humanSeconds(%v) = %s, want %s", sec, got, want)
		}
	}
}
