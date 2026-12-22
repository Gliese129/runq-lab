package cli

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/views"
	"github.com/spf13/cobra"
)

// Every command with --json takes --detail, so an agent can add it anywhere.
func TestEveryJSONCommandTakesDetail(t *testing.T) {
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Flags().Lookup("json") != nil && c.Flags().Lookup("detail") == nil {
			t.Errorf("%s has --json but no --detail", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
}

func marshal(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The compact run list keeps what an agent acts on; params, commands and
// scheduler fields are --detail.
func TestCompactRuns(t *testing.T) {
	exit := 1
	runs := []backend.TaskView{
		{ID: "tk-2", Step: "train", Table: "训练", Cell: 3, Version: 2, Status: "failed", ExitCode: &exit, Params: map[string]any{"lr": 0.1},
			Command: "python train.py", ExternalID: "123", NativeState: "r", FailureDetail: "qsub said no", ShardCount: 1,
			Capabilities: &backend.Capabilities{StateModel: "poll"}, Metrics: map[string]float64{"loss": 0.5},
			URL: "http://x/tk-2"},
		{ID: "tk-3", ShardIndex: 0, ShardCount: 3, Status: "running"},
	}
	out := marshal(t, compactRuns(runs))
	for _, gone := range []string{"params", "command", "external_id", "native_state", "capabilities", "failure_detail"} {
		if strings.Contains(out, `"`+gone+`"`) {
			t.Errorf("compact list has %q: %s", gone, out)
		}
	}
	for _, kept := range []string{`"step":"train"`, `"table":"训练","cell":3,"version":2`, `"exit_code":1`, `"loss":0.5`, `"url":"http://x/tk-2"`, `"shard_index":0,"shard_count":3`} {
		if !strings.Contains(out, kept) {
			t.Errorf("compact list lacks %s: %s", kept, out)
		}
	}
	if strings.Count(out, "shard_index") != 1 {
		t.Errorf("only a sharded run names its shard: %s", out)
	}
	if show := marshal(t, compactRunShow(runs[0])); !strings.Contains(show, `"failure_detail":"qsub said no"`) {
		t.Errorf("show tk-… should keep the failure evidence: %s", show)
	}
}

func TestCompactFlowRunDetail(t *testing.T) {
	d := &backend.FlowRunDetail{
		FlowRun:      backend.FlowRunSummary{ID: "fr-1", Flow: "n"},
		Tasks:        []backend.TaskView{{ID: "tk-1", Status: "done", Params: map[string]any{"seed": 1}}},
		Edges:        []backend.EdgeView{{Run: "tk-1", Upstream: "tk-0", Kind: "read"}},
		Spec:         json.RawMessage(`{"source":"x"}`),
		Capabilities: &backend.Capabilities{},
	}
	out := marshal(t, compactFlowRunDetail(d))
	for _, gone := range []string{"spec", "capabilities", "params"} {
		if strings.Contains(out, `"`+gone+`"`) {
			t.Errorf("compact show fr-… has %q: %s", gone, out)
		}
	}
	for _, kept := range []string{`"id":"fr-1"`, `"id":"tk-1"`, `"upstream":"tk-0"`} {
		if !strings.Contains(out, kept) {
			t.Errorf("compact show fr-… lost %s: %s", kept, out)
		}
	}
}

// Every field of a compact form is one of the API's, under the API's name:
// an agent that learns the compact form can read the full one.
func TestCompactIsASubsetOfTheAPI(t *testing.T) {
	names := func(v any) map[string]bool {
		out := map[string]bool{}
		var walk func(reflect.Type)
		walk = func(rt reflect.Type) {
			for i := 0; i < rt.NumField(); i++ {
				f := rt.Field(i)
				if f.Anonymous {
					walk(f.Type)
					continue
				}
				n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				out[n] = true
			}
		}
		walk(reflect.TypeOf(v))
		return out
	}
	for _, c := range []struct{ compact, full any }{
		{flowRunJSON{}, backend.FlowRunSummary{}},
		{runJSON{}, backend.TaskView{}},
		{flowRunDetailJSON{}, backend.FlowRunDetail{}},
		{stepJSON{}, backend.StepView{}},
		{planJSON{}, flow.Plan{}},
		{planStepJSON{}, flow.PlanStep{}},
		{planRunJSON{}, flow.PlannedRun{}},
		{cellJSON{}, backend.CellView{}},
		{projectTableJSON{}, backend.ExperimentView{}},
	} {
		full := names(c.full)
		for n := range names(c.compact) {
			if !full[n] {
				t.Errorf("%T has %q, %T does not", c.compact, n, c.full)
			}
		}
	}
}

func TestCompactView(t *testing.T) {
	mean := 0.5
	r := &views.Result{Name: "v", RowKeys: []string{"series"},
		Columns: []views.Column{{Name: "acc", Format: "pct1", Value: "acc"}},
		Rows: []views.Row{{Key: map[string]any{"series": "a"},
			Cells: []views.Cell{{Value: 0.5, Text: "50.0%", Mean: &mean, Show: []string{"std"}}}}},
		Charts:     []map[string]any{{"type": "line"}},
		KeyFormats: map[string]string{"acc": "pct1"},
	}
	out := marshal(t, compactView(r))
	for _, gone := range []string{"charts", "key_formats", "mean", "show", "format"} {
		if strings.Contains(out, `"`+gone+`"`) {
			t.Errorf("compact view has %q: %s", gone, out)
		}
	}
	if !strings.Contains(out, `"value":0.5,"text":"50.0%"`) {
		t.Errorf("compact view lost a cell: %s", out)
	}
}
