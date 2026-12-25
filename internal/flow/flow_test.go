package flow

import (
	"fmt"
	"strings"
	"testing"
)

const exampleFlow = `
project: think-lang
section: lang-reward
target: tsubame
params: {group: my-group, pool: big}
steps:
  votes: {command: python3 -m grpo.votes --first 125}
  aux-cache: {command: "python3 freeze.py {{@votes}} {{pool}}"}
  train:
    into: 训练
    sweep: {model: [original, paired]}
    command: python3 train.py --cache {{@aux-cache}} --recipe {{model}}
  eval:
    into: 评测
    sweep: {ckpt: "@train[*]", window: [w1, w2]}
    command: python3 eval.py --ckpt {{ckpt}} --window {{window}}
  ready: {wait: ["@aux-cache", "@votes"]}
  report:
    command: python3 report.py {{@eval[window=w2]}}
    after: ["@ready"]
`

func testRules() Rules {
	return Rules{External: map[string]bool{"group": true}, Infra: map[string]bool{"dp": true}}
}

func mustExpand(t *testing.T, src string) *Plan {
	t.Helper()
	f, err := Parse([]byte(src), "flows/lang.yaml")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	p, err := Expand(f, Env{Rules: testRules()})
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	return p
}

func expandErr(t *testing.T, src string) error {
	t.Helper()
	f, err := Parse([]byte(src), "x.yaml")
	if err != nil {
		return err
	}
	_, err = Expand(f, Env{Rules: testRules()})
	if err == nil {
		t.Fatalf("expected an error")
	}
	return err
}

func edgeKeys(es []Edge) string {
	var out []string
	for _, e := range es {
		s := e.target()
		if !e.Read {
			s += "(wait)"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestParseKeepsStepOrderAndNamesFlowFromFile(t *testing.T) {
	f, err := Parse([]byte(exampleFlow), "flows/lang.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "lang" {
		t.Fatalf("name = %q, want lang", f.Name)
	}
	var names []string
	for _, s := range f.Steps {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "votes,aux-cache,train,eval,ready,report" {
		t.Fatalf("order = %s", got)
	}
	if !f.Steps[4].IsJoin() {
		t.Fatal("ready should be a join")
	}
}

func TestExpandSweepRefInheritsUpstreamParams(t *testing.T) {
	p := mustExpand(t, exampleFlow)
	var evals []*PlannedRun
	for _, r := range p.Runs {
		if r.Step == "eval" {
			evals = append(evals, r)
		}
	}
	if len(evals) != 4 {
		t.Fatalf("eval runs = %d, want 4 (2 ckpts × 2 windows)", len(evals))
	}
	want := []struct{ model, window, up string }{
		{"original", "w1", "train#1"}, {"original", "w2", "train#1"},
		{"paired", "w1", "train#2"}, {"paired", "w2", "train#2"},
	}
	for i, w := range want {
		r := evals[i]
		if r.CellParams["model"] != w.model || r.CellParams["window"] != w.window {
			t.Errorf("%s cell = %v, want model=%s window=%s", r.Key, r.CellParams, w.model, w.window)
		}
		if _, ok := r.CellParams["ckpt"]; ok {
			t.Errorf("%s: a ref-valued param is not part of the cell", r.Key)
		}
		if _, ok := r.CellParams["group"]; ok {
			t.Errorf("%s: an external param is not part of the cell", r.Key)
		}
		if edgeKeys(r.Upstreams) != w.up {
			t.Errorf("%s upstreams = %s, want %s", r.Key, edgeKeys(r.Upstreams), w.up)
		}
		wantCmd := fmt.Sprintf("python3 eval.py --ckpt {{@%s}} --window %s", w.up, w.window)
		if r.Command != wantCmd {
			t.Errorf("%s command = %q, want %q", r.Key, r.Command, wantCmd)
		}
		if strings.Join(r.Inherited, ",") != "model,pool" {
			t.Errorf("%s inherited = %v", r.Key, r.Inherited)
		}
	}
	if evals[0].CellKey == evals[1].CellKey || evals[0].CellKey == evals[2].CellKey {
		t.Fatal("different cells share a key")
	}
	tr := p.Run("train#1")
	if tr.Command != "python3 train.py --cache {{@aux-cache#1}} --recipe original" {
		t.Fatalf("train command = %q", tr.Command)
	}
}

func TestExpandJoinDissolvesIntoEdges(t *testing.T) {
	p := mustExpand(t, exampleFlow)
	ready := p.Step("ready")
	if ready.Kind != KindJoin || len(ready.Runs) != 0 {
		t.Fatalf("ready = %+v, want a join without runs", ready)
	}
	rep := p.Run("report#1")
	if got := edgeKeys(rep.Upstreams); got != "eval#2 eval#4 aux-cache#1(wait) votes#1(wait)" {
		t.Fatalf("report upstreams = %s", got)
	}
	if rep.Command != "python3 report.py {{@eval#2}} {{@eval#4}}" {
		t.Fatalf("several selected runs join with spaces: %q", rep.Command)
	}
	for _, r := range p.Runs {
		if r.Step == "ready" {
			t.Fatal("a join makes no run")
		}
	}
}

func TestExpandFilters(t *testing.T) {
	src := `
project: p
name: f
steps:
  train:
    sweep: {model: [a, b, c], seed: [1, 2]}
    command: train {{model}} {{seed}}
  pick:
    command: "eval {{@train[model=[a,c], seed=2]}}"
  per-model:
    sweep: {model: [a, b]}
    command: "eval {{@train[model={{model}}, seed=1]}} --m {{model}}"
`
	p := mustExpand(t, src)
	if got := edgeKeys(p.Run("pick#1").Upstreams); got != "train#2 train#6" {
		t.Fatalf("pick selects %s, want train#2 train#6", got)
	}
	if got := edgeKeys(p.Run("per-model#1").Upstreams); got != "train#1" {
		t.Fatalf("per-model#1 selects %s", got)
	}
	if got := p.Run("per-model#2").Command; got != "eval {{@train#3}} --m b" {
		t.Fatalf("per-model#2 command = %q", got)
	}
}

func TestExpandPlanErrors(t *testing.T) {
	base := "project: p\nname: f\nsteps:\n  train: {sweep: {model: [a, b]}, command: \"t {{model}}\"}\n"
	cases := map[string]struct{ step, want string }{
		"zero runs":                {`  ev: {sweep: {ckpt: "@train[model=z]"}, command: "e {{ckpt}}"}`, "no run of train has model=z"},
		"extra value":              {`  ev: {command: "e {{@train[model=[a,z]]}}"}`, "model=z"},
		"unknown param":            {`  ev: {command: "e {{@train[lr=1]}}"}`, "has no param lr"},
		"unknown step":             {`  ev: {command: "e {{@nope}}"}`, "not a step of this flow"},
		"self loop":                {`  ev: {command: "e {{@ev}}"}`, "refers to itself"},
		"join in command":          {"  j: {wait: [\"@train\"]}\n  ev: {command: \"e {{@j}}\"}", "join step has no directory"},
		"own axis clashes":         {`  ev: {sweep: {ckpt: "@train[*]", model: [x]}, command: "e {{ckpt}}"}`, "also a param"},
		"unknown param in command": {`  ev: {command: "e {{lr}}"}`, "unknown param"},
		"same cell twice":          {`  ev: {sweep: [{w: [1]}, {w: [1]}], command: "e {{w}}"}`, "same cell"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := expandErr(t, base+c.step+"\n")
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not mention %q", err, c.want)
			}
		})
	}
	cyc := "project: p\nname: f\nsteps:\n  a: {command: \"x {{@b}}\"}\n  b: {command: \"y {{@a}}\"}\n"
	if err := expandErr(t, cyc); !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle: %v", err)
	}
	empty := "project: p\nname: f\nsteps:\n  a: {sweep: {m: []}, command: x}\n"
	if _, err := Parse([]byte(empty), ""); err == nil || !strings.Contains(err.Error(), "no values") {
		t.Fatalf("empty sweep axis: %v", err)
	}
}

func TestExpandExistingRunRef(t *testing.T) {
	f, err := Parse([]byte("project: p\nname: f\nsteps:\n  ev: {command: \"e {{@tk-3c0e91}}\"}\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	env := Env{Run: func(id string) (*PriorRun, error) {
		if id == "tk-3c0e91" {
			return &PriorRun{ID: id, TaskDir: "/d/tk-3c0e91"}, nil
		}
		return nil, nil
	}}
	p, err := Expand(f, env)
	if err != nil {
		t.Fatal(err)
	}
	r := p.Runs[0]
	if edgeKeys(r.Upstreams) != "tk-3c0e91" {
		t.Fatalf("upstreams = %s", edgeKeys(r.Upstreams))
	}
	cmd, err := Finalize(r.Command, func(target string) (string, error) { return "/d/" + target, nil })
	if err != nil || cmd != "e /d/tk-3c0e91" {
		t.Fatalf("finalize = %q, %v", cmd, err)
	}
	f2, _ := Parse([]byte("project: p\nname: f\nsteps:\n  ev: {command: \"e {{@tk-ffff00}}\"}\n"), "")
	if _, err := Expand(f2, env); err == nil || !strings.Contains(err.Error(), "no such run") {
		t.Fatalf("missing run: %v", err)
	}
}

func TestExpandArgsAndScopes(t *testing.T) {
	src := `
project: p
name: f
params: {group: g1, dp: 2, lr: 0.001}
steps:
  train: {command: "train {{args}}"}
`
	p := mustExpand(t, src)
	r := p.Runs[0]
	if r.Command != "train --dp=2 --lr=0.001" {
		t.Fatalf("command = %q (external stays out, infra reaches the code)", r.Command)
	}
	if len(r.CellParams) != 1 || r.CellParams["lr"] != 0.001 {
		t.Fatalf("cell params = %v, want only lr", r.CellParams)
	}
}

// fakeHistory serves executions by identity.
type fakeHistory map[Identity][]PriorExec

func (h fakeHistory) Executions(id Identity) ([]PriorExec, error) { return h[id], nil }

const reuseFlow = `
project: p
name: f
params: {dp: 1}
steps:
  prep: {command: prep}
  train:
    into: T
    sweep: {model: [a, b]}
    command: train {{@prep}} {{model}}
  eval:
    into: E
    sweep: {ckpt: "@train[*]"}
    command: eval {{ckpt}}
`

func decided(t *testing.T, src string, h History, opt DecideOptions) *Plan {
	t.Helper()
	p := mustExpand(t, src)
	if err := Decide(p, h, opt); err != nil {
		t.Fatal(err)
	}
	return p
}

func idOf(p *Plan, key string) Identity { return IdentityOf(p.Run(key)) }

func TestDecideReusesSameParamsSameUpstream(t *testing.T) {
	p0 := mustExpand(t, reuseFlow)
	h := fakeHistory{
		idOf(p0, "prep#1"):  {{RunIDs: []string{"tk-01"}, Status: "success", Template: "prep"}},
		idOf(p0, "train#1"): {{RunIDs: []string{"tk-a1"}, Status: "success", Template: "train {{@prep}} {{model}}", Upstreams: []string{"tk-01"}}},
		// a still-running run is reused too
		idOf(p0, "train#2"): {{RunIDs: []string{"tk-b1"}, Status: "running", Template: "train {{@prep}} {{model}}", Upstreams: []string{"tk-01"}}},
		idOf(p0, "eval#1"):  {{RunIDs: []string{"tk-e1"}, Status: "failed", Template: "eval {{ckpt}}", Upstreams: []string{"tk-a1"}}},
	}
	p := decided(t, reuseFlow, h, DecideOptions{})
	want := map[string]string{"prep#1": "reuse", "train#1": "reuse", "train#2": "reuse", "eval#1": "new", "eval#2": "new"}
	for k, d := range want {
		if got := p.Run(k).Decision; got != d {
			t.Errorf("%s = %s, want %s (note %q)", k, got, d, p.Run(k).Note)
		}
	}
	if p.Run("eval#1").Note != NoteFailed {
		t.Errorf("eval#1 note = %q", p.Run("eval#1").Note)
	}
	if got := strings.Join(p.Run("train#2").Reused, ","); got != "tk-b1" {
		t.Errorf("train#2 reuses %s", got)
	}
	fresh, reused := p.Counts()
	if fresh != 2 || reused != 3 {
		t.Errorf("counts = %d new, %d reused", fresh, reused)
	}

	// Rerunning tk-a1 explicitly makes train#1 new, and eval#1 behind it.
	p2 := decided(t, reuseFlow, h, DecideOptions{Fresh: map[Identity][]bool{idOf(p0, "train#1"): {true}}})
	if r := p2.Run("train#1"); r.Decision != DecisionNew || r.Note != NoteRerun {
		t.Errorf("train#1 = %s %q", r.Decision, r.Note)
	}
	if r := p2.Run("eval#1"); r.Note != NoteUpstreamNew {
		t.Errorf("eval#1 note = %q", r.Note)
	}
}

func TestDecideCommandChangeRunsAnew(t *testing.T) {
	p0 := mustExpand(t, reuseFlow)
	h := fakeHistory{
		idOf(p0, "prep#1"): {{RunIDs: []string{"tk-01"}, Status: "success", Template: "prep --old"}},
	}
	p := decided(t, reuseFlow, h, DecideOptions{})
	if r := p.Run("prep#1"); r.Decision != DecisionNew || r.Note != NoteCommandChanged {
		t.Fatalf("prep#1 = %s %q", r.Decision, r.Note)
	}
	for _, k := range []string{"train#1", "train#2", "eval#1"} {
		if r := p.Run(k); r.Decision != DecisionNew || r.Note != NoteUpstreamNew {
			t.Errorf("%s = %s %q, want new behind a new upstream", k, r.Decision, r.Note)
		}
	}
}

func TestDecideInfraParamsKeepReuse(t *testing.T) {
	p0 := mustExpand(t, reuseFlow)
	h := fakeHistory{idOf(p0, "prep#1"): {{RunIDs: []string{"tk-01"}, Status: "success", Template: "prep"}}}
	changed := strings.Replace(reuseFlow, "params: {dp: 1}", "params: {dp: 4}", 1)
	p := decided(t, changed, h, DecideOptions{})
	if p.Run("prep#1").Decision != DecisionReuse {
		t.Fatal("an infra param change must not break reuse")
	}
	exp := strings.Replace(reuseFlow, "params: {dp: 1}", "params: {dp: 1, lr: 2}", 1)
	p2 := decided(t, exp, h, DecideOptions{})
	if p2.Run("prep#1").Decision != DecisionNew {
		t.Fatal("an experiment param change makes another cell")
	}
}

func TestDecideUpstreamChanged(t *testing.T) {
	p0 := mustExpand(t, reuseFlow)
	h := fakeHistory{
		idOf(p0, "prep#1"):  {{RunIDs: []string{"tk-02"}, Status: "success", Template: "prep"}, {RunIDs: []string{"tk-01"}, Status: "success", Template: "prep"}},
		idOf(p0, "train#1"): {{RunIDs: []string{"tk-a1"}, Status: "success", Template: "train {{@prep}} {{model}}", Upstreams: []string{"tk-01"}}},
	}
	p := decided(t, reuseFlow, h, DecideOptions{})
	if r := p.Run("prep#1"); strings.Join(r.Reused, ",") != "tk-02" {
		t.Fatalf("prep reuses the newest: %v", r.Reused)
	}
	if r := p.Run("train#1"); r.Decision != DecisionNew || r.Note != NoteUpstreamChanged {
		t.Fatalf("train#1 = %s %q", r.Decision, r.Note)
	}
}

func TestFinalizeShardsAndParams(t *testing.T) {
	dirs := map[string]string{"train#1": "/r/tk-1 /r/tk-2"}
	got, err := Finalize("eval {{@train#1}} --x", func(k string) (string, error) { return dirs[k], nil })
	if err != nil || got != "eval /r/tk-1 /r/tk-2 --x" {
		t.Fatalf("finalize = %q %v", got, err)
	}
	ps, err := FinalizeParams(Params{"ckpt": "{{@train#1}}", "n": 1}, func(k string) (string, error) { return dirs[k], nil })
	if err != nil || ps["ckpt"] != "/r/tk-1 /r/tk-2" || ps["n"] != 1 {
		t.Fatalf("params = %v %v", ps, err)
	}
}

func TestRefRoundTrip(t *testing.T) {
	for _, s := range []string{"train", "train[*]", "tk-3c0e91", "train[model=a, w=[1,2], m={{model}}]"} {
		r, err := ParseRef(s)
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		if r.String() != s {
			t.Errorf("%s → %s", s, r.String())
		}
	}
}

// Of a split run only the shards that did not make it run again, as long as
// the split is the same; what reads it runs anew.
func TestDecideKeepsTheShardsThatStand(t *testing.T) {
	p0 := mustExpand(t, reuseFlow)
	shard := func(id, status string, i int) PriorShard {
		return PriorShard{RunID: id, Status: status, Index: i, Count: 3}
	}
	history := func(a, b, c string) fakeHistory {
		return fakeHistory{
			idOf(p0, "prep#1"): {{RunIDs: []string{"tk-01"}, Status: "success", Template: "prep"}},
			idOf(p0, "train#1"): {{RunIDs: []string{"tk-a0", "tk-a1", "tk-a2"}, Status: "failed", Template: "train {{@prep}} {{model}}", Upstreams: []string{"tk-01"},
				Shards: []PriorShard{shard("tk-a0", a, 0), shard("tk-a1", b, 1), shard("tk-a2", c, 2)}}},
			idOf(p0, "eval#1"): {{RunIDs: []string{"tk-e1"}, Status: "success", Template: "eval {{ckpt}}", Upstreams: []string{"tk-a0", "tk-a1", "tk-a2"}}},
		}
	}
	split := map[string]int{"train": 3}
	r := decided(t, reuseFlow, history("success", "failed", "running"), DecideOptions{Shards: split}).Run("train#1")
	if r.Decision != DecisionNew || r.Note != NoteFailed || strings.Join(r.Kept, ",") != "tk-a0,,tk-a2" || r.Starts(3) != 1 {
		t.Fatalf("train#1 = %+v", r)
	}
	for name, c := range map[string]struct {
		h    fakeHistory
		opt  DecideOptions
		kept string
	}{
		"nothing stands":    {history("failed", "failed", "killed"), DecideOptions{Shards: split}, ""},
		"another split":     {history("success", "failed", "success"), DecideOptions{Shards: map[string]int{"train": 4}}, ""},
		"no split":          {history("success", "failed", "success"), DecideOptions{}, ""},
		"everything again":  {history("success", "failed", "success"), DecideOptions{Shards: split, All: true}, ""},
		"one shard by name": {history("success", "success", "success"), DecideOptions{Shards: split, Fresh: map[Identity][]bool{idOf(p0, "train#1"): {false, false, true}}}, "tk-a0,tk-a1,"},
	} {
		p := decided(t, reuseFlow, c.h, c.opt)
		if r := p.Run("train#1"); r.Decision != DecisionNew || strings.Join(r.Kept, ",") != c.kept {
			t.Errorf("%s: %s kept %q", name, r.Decision, r.Kept)
		}
		if e := p.Run("eval#1"); e.Decision != DecisionNew || e.Note != NoteUpstreamNew {
			t.Errorf("%s: eval#1 reads a new shard, note %q", name, e.Note)
		}
	}
	// A shard runq clean deleted leaves the execution short: it runs again.
	h := history("success", "success", "success")
	e := &h[idOf(p0, "train#1")][0]
	e.Status, e.Shards = "success", e.Shards[:2]
	if r := decided(t, reuseFlow, h, DecideOptions{Shards: split}).Run("train#1"); r.Note != NoteShardGone || r.Starts(3) != 1 {
		t.Errorf("a deleted shard: %+v", r)
	}
}

func TestDecideAnotherSplit(t *testing.T) {
	p := mustExpand(t, reuseFlow)
	for _, ids := range [][]string{{"tk-0"}, {"tk-0", "tk-1"}} {
		h := fakeHistory{
			idOf(p, "prep#1"): {{RunIDs: ids, Status: "success", Template: "prep"}},
		}
		// Older histories may record the run ids alone.
		split := map[string]int{"prep": len(ids)}
		same := decided(t, reuseFlow, h, DecideOptions{Shards: split}).Run("prep#1")
		if same.Decision != DecisionReuse || len(same.Reused) != len(ids) {
			t.Fatalf("same split of %d = %+v", len(ids), same)
		}
		split["prep"]++
		if whole := decided(t, reuseFlow, h, DecideOptions{Shards: split}).Run("prep#1"); whole.Decision != DecisionReuse || whole.Shards != len(ids) {
			t.Fatalf("a finished split of %d was not reused: %+v", len(ids), whole)
		}
		h[idOf(p, "prep#1")][0].Status = "failed"
		more := decided(t, reuseFlow, h, DecideOptions{Shards: split}).Run("prep#1")
		if more.Decision != DecisionNew || more.Note != NoteShardChanged || more.Starts(more.Shards) != len(ids)+1 {
			t.Fatalf("changed split of %d = %+v", len(ids), more)
		}
	}
}
