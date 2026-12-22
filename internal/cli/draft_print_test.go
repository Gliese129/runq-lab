package cli

import (
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/flow"
)

// The jobs lines teach the grouping with the draft's own id and steps, in
// the text and in --json.
func TestDraftSaysHowToRegroup(t *testing.T) {
	f, err := flow.Parse([]byte(`
project: p
section: s
steps:
  prep: {command: prep}
  eval: {into: eval, sweep: {seed: [1, 2, 3, 4, 5]}, command: "eval {{@prep}} {{seed}}"}
`), "x.yaml")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := flow.Expand(f, flow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	res := &backend.DraftResult{Draft: backend.DraftView{ID: "dr-1"}, Plan: plan}
	got := strings.Join(compactDraft(res, "").Jobs, "\n")
	for _, want := range []string{"6, one per run", "runq draft edit dr-1 --shard eval=4", "--pack eval=4 puts 4 in one job"} {
		if !strings.Contains(got, want) {
			t.Errorf("jobs lack %q:\n%s", want, got)
		}
	}

	res.Draft.Shards, res.Draft.Pack = map[string]int{"prep": 3}, map[string]int{"eval": 5}
	got = strings.Join(groupingLines(res), "\n")
	if !strings.HasPrefix(got, "4 for 8 runs") || strings.Contains(got, "draft edit") {
		t.Errorf("a grouped draft says what it is, not how to group:\n%s", got)
	}
}
