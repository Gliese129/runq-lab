package flow

import (
	"strings"
	"testing"
)

func TestHandShardsNamesTheStepThatSweepsThem(t *testing.T) {
	src := `
project: p
section: s
steps:
  prep: {command: "prep {{shard}}", sweep: {shard: [0, 1]}}
  gen:
    into: gen
    sweep: {recipe: [a, b], shard_index: [0, 1, 2]}
    command: gen {{recipe}} {{shard_index}}
  eval:
    into: eval
    sweep: {g: "@gen[*]"}
    command: eval {{g}}
`
	got := mustExpand(t, src).HandShards()
	// Not prep (in no table), not eval (the param comes along from gen).
	if len(got) != 1 || !strings.Contains(got[0], "step gen sweeps shard_index") || !strings.Contains(got[0], "--shard gen=3") {
		t.Fatalf("warnings = %q", got)
	}
	for _, sweep := range []string{"num_shards: [2, 4]", "shard: [0]", "sharding: [a, b]", "shard_size: [1, 2]"} {
		name, _, _ := strings.Cut(sweep, ":")
		p := mustExpand(t, "project: p\nsection: s\nsteps:\n  gen: {into: gen, sweep: {"+sweep+"}, command: \"gen {{"+name+"}}\"}\n")
		if got := p.HandShards(); len(got) != 0 {
			t.Errorf("%s: %q", sweep, got)
		}
	}
}
