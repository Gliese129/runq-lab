package backend

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
)

const draftFlow = `
project: p
section: main
name: lang
params: {group: g1}
steps:
  prep: {command: "prep --group-free"}
  train:
    into: 训练
    tags: [Train]
    sweep: {model: [a, b]}
    command: "train {{@prep}} {{model}}"
  eval:
    into: 评测
    sweep: {ckpt: "@train[*]", w: [1, 2]}
    command: "eval {{ckpt}} {{w}}"
`

func newDraftHarness(t *testing.T) (*MultiBackend, *fakeFlowLane, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lane := newFakeFlowLane(st)
	m, err := NewMultiBackend(map[string]Backend{"fake": lane}, st, "fake")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := m.registry.Add(ctx, project.Config{ProjectName: "p", Target: "fake", WorkingDir: "/w",
		Params: []project.ParamDef{{Name: "group", Scope: project.ScopeExternal}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSection(ctx, "p", "main"); err != nil {
		t.Fatal(err)
	}
	return m, lane, st
}

func decisions(res *DraftResult) map[string]string {
	out := map[string]string{}
	for _, r := range res.Plan.Runs {
		out[r.Key] = r.Decision
	}
	return out
}

func markAll(t *testing.T, st *store.Store, status string) {
	t.Helper()
	if _, err := st.DB().Exec(`UPDATE runs SET status = ?`, status); err != nil {
		t.Fatal(err)
	}
}

func TestDraftSubmitMakesOneFlowRunWithTablesAndEdges(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := context.Background()
	res, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow, SourcePath: "flows/lang.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Draft.ID, "dr-") || res.Draft.New != 7 || res.Draft.Reused != 0 || res.Draft.Section != "main" {
		t.Fatalf("draft = %+v", res.Draft)
	}
	if lane.previews != 1 || res.Preview == "" {
		t.Fatalf("the draft carries the lane's preview: %d %q", lane.previews, res.Preview)
	}
	sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{Rev: res.Draft.Rev, Note: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sub.FlowRunID, "fr-") || sub.NewRuns != 7 || sub.Reused != 0 {
		t.Fatalf("submit = %+v", sub)
	}
	// Idempotent: the same draft again returns the same flow run.
	again, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
	if err != nil || !again.AlreadySubmitted || again.FlowRunID != sub.FlowRunID {
		t.Fatalf("resubmit = %+v %v", again, err)
	}
	// …and the draft itself is gone.
	if _, err := m.GetDraft(ctx, res.Draft.ID); !errors.Is(err, ErrDraftGone) {
		t.Fatalf("submitted draft = %v", err)
	}

	detail, err := m.GetFlowRun(ctx, sub.FlowRunID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.FlowRun.Flow != "lang" || detail.FlowRun.Section != "main" || detail.FlowRun.Note != "first" || len(detail.Tasks) != 7 {
		t.Fatalf("flow run = %+v (%d runs)", detail.FlowRun, len(detail.Tasks))
	}
	if len(detail.Steps) != 3 || detail.Steps[1].Table != "训练" || len(detail.Steps[2].Runs) != 4 {
		t.Fatalf("steps = %+v", detail.Steps)
	}
	// prep→train×2 and train→eval×4: 6 read edges.
	if len(detail.Edges) != 6 {
		t.Fatalf("edges = %+v", detail.Edges)
	}
	// eval commands read the train run's directory; the external param
	// stays out.
	req := lane.requests[0]
	var evalCmd string
	for _, r := range req.Plan.Runs {
		if r.Step == "eval" {
			evalCmd = r.Command
			if r.ExperimentID == "" {
				t.Errorf("an eval run names its table in its environment")
			}
			break
		}
	}
	if !strings.HasPrefix(evalCmd, "eval /data/") || !strings.Contains(evalCmd, "/"+sub.FlowRunID+"/tk-") || strings.Contains(evalCmd, "g1") {
		t.Fatalf("eval command = %q", evalCmd)
	}
	exps, err := m.ListExperiments(ctx, "p")
	if err != nil || len(exps) != 2 {
		t.Fatalf("tables = %+v %v", exps, err)
	}
	ev, err := m.GetExperiment(ctx, exps[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Name != "评测" || len(ev.Cells) != 4 || ev.Cells[0].Params["model"] != "a" || !flow.SameValue(ev.Cells[0].Params["w"], 1) || len(ev.FlowRuns) != 1 {
		t.Fatalf("eval table = %+v", ev)
	}
	if _, ok := ev.Cells[0].Params["group"]; ok {
		t.Fatal("an external param is not part of a cell")
	}
	tr, _ := m.GetExperiment(ctx, exps[0].ID)
	if strings.Join(tr.Tags, ",") != "train" {
		t.Fatalf("train tags = %v", tr.Tags)
	}
	// Upstreams for the executor: every eval run waits on one train run.
	evRun := ev.Cells[0].Shown[0]
	ups, err := st.RunUpstreams(ctx, evRun)
	if err != nil || len(ups) != 1 || ups[0].Kind != "read" || !strings.HasPrefix(ups[0].TaskDir, "/data/") {
		t.Fatalf("upstreams of %s = %+v %v", evRun, ups, err)
	}
	ins, err := m.RunInputs(ctx, evRun)
	if err != nil || len(ins) != 1 || ins[0].Upstream != ups[0].RunID {
		t.Fatalf("inputs = %+v %v", ins, err)
	}
}

func TestDraftReuseAcrossSubmissions(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := context.Background()
	first, _ := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	sub1, err := m.SubmitDraft(ctx, first.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// Still running: the same file reuses everything (a running run is
	// reused too) and submits a flow run of reused members only.
	same, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	if err != nil {
		t.Fatal(err)
	}
	if same.Draft.New != 0 || same.Draft.Reused != 7 {
		t.Fatalf("same file while running = %+v", same.Draft)
	}
	sub2, err := m.SubmitDraft(ctx, same.Draft.ID, DraftSubmitOptions{})
	if err != nil || sub2.NewRuns != 0 || sub2.Reused != 7 {
		t.Fatalf("all-reused submit = %+v %v", sub2, err)
	}
	fr2, _ := st.GetFlowRun(ctx, sub2.FlowRunID)
	if fr2.Status != "pending" || fr2.TotalRuns != 7 || fr2.Seq != 2 {
		t.Fatalf("all-reused flow run = %+v", fr2)
	}

	// A changed eval command: train and prep reused, eval runs anew.
	markAll(t, st, "success")
	changed := strings.Replace(draftFlow, `"eval {{ckpt}} {{w}}"`, `"eval2 {{ckpt}} {{w}}"`, 1)
	res, err := m.CreateDraft(ctx, DraftRequest{Source: changed})
	if err != nil {
		t.Fatal(err)
	}
	d := decisions(res)
	if d["prep#1"] != flow.DecisionReuse || d["train#2"] != flow.DecisionReuse || d["eval#1"] != flow.DecisionNew {
		t.Fatalf("decisions = %v", d)
	}
	if note := res.Plan.Run("eval#1").Note; note != flow.NoteCommandChanged {
		t.Fatalf("eval note = %q", note)
	}

	// A failed train run reruns, and its evals behind it.
	if _, err := st.DB().Exec(`UPDATE runs SET status = 'failed' WHERE step = 'train' AND flow_run_id = ? AND params_json = '{}' AND id IN (SELECT id FROM runs WHERE step = 'train' ORDER BY rowid LIMIT 1)`, sub1.FlowRunID); err != nil {
		t.Fatal(err)
	}
	res2, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	if err != nil {
		t.Fatal(err)
	}
	d2 := decisions(res2)
	if d2["train#1"] != flow.DecisionNew || d2["eval#1"] != flow.DecisionNew || d2["eval#2"] != flow.DecisionNew ||
		d2["train#2"] != flow.DecisionReuse || d2["eval#3"] != flow.DecisionReuse {
		t.Fatalf("after a failed train run = %v", d2)
	}
	sub3, err := m.SubmitDraft(ctx, res2.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The rerun cell's next execution is its v2.
	runs, _ := st.FlowRunRuns(ctx, sub3.FlowRunID)
	for _, r := range runs {
		if r.FlowRunID == sub3.FlowRunID && r.Step == "train" && r.Version != 2 {
			t.Fatalf("rerun train run is v%d", r.Version)
		}
	}
}

func TestRerunDraftAndGrouping(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := context.Background()
	res, _ := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	// Two shards per prep run; rev-checked.
	if _, err := m.EditDraft(ctx, res.Draft.ID, DraftEdit{Rev: res.Draft.Rev + 1, Shards: map[string]int{"prep": 2}}); !errors.Is(err, ErrDraftConflict) {
		t.Fatalf("stale rev = %v", err)
	}
	edited, err := m.EditDraft(ctx, res.Draft.ID, DraftEdit{Rev: res.Draft.Rev, Shards: map[string]int{"prep": 2}})
	if err != nil {
		t.Fatal(err)
	}
	if edited.Draft.Rev != 2 || edited.Draft.New != 8 {
		t.Fatalf("edited = %+v", edited.Draft)
	}
	if _, err := m.EditDraft(ctx, res.Draft.ID, DraftEdit{Rev: 2, Shards: map[string]int{"nope": 2}}); err == nil {
		t.Fatal("a shard count for a step the flow lacks is refused")
	}
	sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var prepShards int
	for _, r := range lane.requests[0].Plan.Runs {
		if r.Step == "prep" {
			prepShards++
			if r.ShardCount != 2 {
				t.Fatalf("prep shard = %+v", r)
			}
		}
		if r.Step == "train" && strings.Count(r.Command, "/data/") != 2 {
			t.Fatalf("train reads both prep shards: %q", r.Command)
		}
	}
	if prepShards != 2 {
		t.Fatalf("prep shards = %d", prepShards)
	}

	// Rerun everything: a draft from the flow run with every run fresh.
	markAll(t, st, "success")
	rr, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if rr.Draft.ParentFR != sub.FlowRunID || rr.Draft.Reused != 0 || rr.Draft.Shards["prep"] != 2 {
		t.Fatalf("rerun-all draft = %+v", rr.Draft)
	}
	// Rerun one eval run: only it is fresh.
	evalRun := ""
	runs, _ := st.FlowRunRuns(ctx, sub.FlowRunID)
	for _, r := range runs {
		if r.Step == "eval" {
			evalRun = r.ID
			break
		}
	}
	one, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID, Runs: []string{evalRun}})
	if err != nil {
		t.Fatal(err)
	}
	if one.Draft.New != 1 || one.Draft.Reused != 7 { // including both prep shards
		t.Fatalf("rerun-one draft = %+v", one.Draft)
	}
}

func TestDraftsExpireAndDiscard(t *testing.T) {
	m, _, _ := newDraftHarness(t)
	ctx := context.Background()
	now := time.Now()
	m.drafts().now = func() time.Time { return now }
	res, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	if err != nil {
		t.Fatal(err)
	}
	if res.Draft.ExpiresAt != now.Add(DraftTTL).Unix() {
		t.Fatalf("expires_at = %d", res.Draft.ExpiresAt)
	}
	now = now.Add(50 * time.Minute)
	if _, err := m.GetDraft(ctx, res.Draft.ID); err != nil {
		t.Fatalf("within the hour: %v", err)
	}
	now = now.Add(59 * time.Minute) // activity reset the clock at +50m
	if _, err := m.GetDraft(ctx, res.Draft.ID); err != nil {
		t.Fatalf("an hour after the last activity it is still there: %v", err)
	}
	now = now.Add(61 * time.Minute)
	if _, err := m.GetDraft(ctx, res.Draft.ID); !errors.Is(err, ErrDraftGone) || !strings.Contains(err.Error(), "草稿已过期") {
		t.Fatalf("expired draft = %v", err)
	}
	res2, _ := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	if err := m.DiscardDraft(ctx, res2.Draft.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SubmitDraft(ctx, res2.Draft.ID, DraftSubmitOptions{}); !errors.Is(err, ErrDraftGone) {
		t.Fatalf("a discarded draft cannot be submitted: %v", err)
	}
}

func TestDraftPlanErrors(t *testing.T) {
	m, _, _ := newDraftHarness(t)
	ctx := context.Background()
	for name, c := range map[string]struct{ src, want string }{
		"unknown section": {strings.Replace(draftFlow, "section: main", "section: nope", 1), "runq section create"},
		"zero runs":       {strings.Replace(draftFlow, `"@train[*]"`, `"@train[model=z]"`, 1), "no run of train has model=z"},
		"unknown project": {strings.Replace(draftFlow, "project: p", "project: q", 1), "q"},
	} {
		if _, err := m.CreateDraft(ctx, DraftRequest{Source: c.src}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

// What the CLI's draft and ps read beyond the plan: a grouping given when
// the draft is made, the status of what is reused, the draft's own source,
// and each run's table and cell number.
func TestDraftGroupingAtCreateAndRunPlaces(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := context.Background()
	if _, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow, Shards: map[string]int{"nope": 2}}); err == nil || !strings.Contains(err.Error(), "steps: prep, train, eval") {
		t.Fatalf("a grouping of an unknown step names the steps: %v", err)
	}
	res, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow, Shards: map[string]int{"prep": 2}, Pack: map[string]int{"eval": 4}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Draft.Rev != 1 || res.Draft.New != 8 || res.Draft.Pack["eval"] != 4 || res.Source != draftFlow {
		t.Fatalf("draft = %+v", res.Draft)
	}
	sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.GetFlowRun(ctx, sub.FlowRunID)
	if err != nil {
		t.Fatal(err)
	}
	// Shards and shared jobs are said per step; train has neither.
	for _, sv := range d.Steps {
		want := map[string][2]int{"prep": {2, 0}, "eval": {0, 1}}[sv.Name]
		if got := [2]int{sv.Shards, sv.Jobs}; got != want {
			t.Errorf("%s: shards, jobs = %v, want %v", sv.Name, got, want)
		}
	}
	cells := map[string]int{}
	for _, r := range d.Tasks {
		if r.Step == "prep" && (r.Table != "" || r.Cell != 0) {
			t.Fatalf("a run out of every table has no cell: %+v", r)
		}
		if r.Cell > 0 {
			cells[r.Table]++
		}
	}
	if cells["训练"] != 2 || cells["评测"] != 4 {
		t.Fatalf("cells by table = %v", cells)
	}
	// The four evals are one scheduler job; every other run has its own.
	runs, err := st.ListRuns(ctx, store.RunFilter{FlowRunID: sub.FlowRunID})
	if err != nil {
		t.Fatal(err)
	}
	jobs := map[int64]int{}
	for _, r := range runs {
		if (r.SchedJobID != 0) != (r.Step == "eval") {
			t.Errorf("%s run in scheduler job %d", r.Step, r.SchedJobID)
		}
		jobs[r.SchedJobID]++
	}
	if len(runs) != 8 || len(jobs) != 2 || jobs[0] != 4 {
		t.Fatalf("%d runs, runs by scheduler job = %v", len(runs), jobs)
	}
	markAll(t, st, "success")
	// The same split keeps all eight runs.
	same, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID})
	if err != nil || same.Draft.Reused != 8 || same.Plan.Run("prep#1").ReusedStatus != "success" {
		t.Fatalf("same split = %+v, %v", same, err)
	}
	// So does another split, or a file drafted again without its flag:
	// finished work is not repeated for how it was cut.
	rr, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID, Shards: map[string]int{"prep": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if rr.Draft.Shards != nil || rr.Draft.Pack["eval"] != 4 || rr.Draft.New != 0 || rr.Draft.Reused != 8 {
		t.Fatalf("rerun draft = %+v %+v", rr.Draft, rr.Plan.Run("prep#1"))
	}
	if more := previewDraft(t, m, draftFlow+"  probe: {command: echo}\n"); more.Draft.New != 1 || more.Draft.Reused != 8 {
		t.Fatalf("one step added without the flag = %+v", more.Draft)
	}
	// With a shard to run again, another split runs all of prep, and its
	// consumers.
	if _, err := st.DB().Exec("UPDATE runs SET status='failed', status_source='wrapper' WHERE step='prep' AND shard_index=1"); err != nil {
		t.Fatal(err)
	}
	rr, err = m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID, Shards: map[string]int{"prep": 3}})
	if err != nil {
		t.Fatal(err)
	}
	if r := rr.Plan.Run("prep#1"); rr.Draft.New != 9 || rr.Draft.Reused != 0 || r.Note != flow.NoteShardChanged || r.Kept != nil {
		t.Fatalf("rerun draft = %+v %+v", rr.Draft, r)
	}
}

// A flow is its section + name: a rerun stays with the flow it came from
// even when the file names another section, so its history is reused.
func TestRerunDraftKeepsTheFlowsSection(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := context.Background()
	res, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	markAll(t, st, "success")
	if err := m.MoveFlow(ctx, "p", "main", "lang", "unsorted"); err != nil {
		t.Fatal(err)
	}
	rr, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID})
	if err != nil {
		t.Fatal(err)
	}
	if rr.Draft.Section != "unsorted" || rr.Draft.New != 0 || rr.Draft.Reused != 7 {
		t.Fatalf("rerun draft = %+v", rr.Draft)
	}
}

func TestPackRunsFillsJobsInOrderPerStep(t *testing.T) {
	var runs []store.NewRun
	add := func(step string, ids ...string) {
		for _, id := range ids {
			runs = append(runs, store.NewRun{Run: store.Run{ID: id, Step: step}})
		}
	}
	add("a", "a1", "a2")
	add("b", "b1", "b2", "b3")
	add("a", "a3", "a4", "a5")
	add("c", "c1", "c2")
	got := fmt.Sprint(packRuns(runs, map[string]int{"a": 2, "b": 9, "c": 1}))
	if got != "[[a1 a2] [b1 b2 b3] [a3 a4]]" { // a5 is left alone: a job of its own
		t.Fatalf("packs = %s", got)
	}
	if packRuns(runs, nil) != nil {
		t.Fatal("no grouping, no packs")
	}
}

// A run's environment says which cell and version it is, under a name a
// person can read; a script lists the table's runs with their directories.
func TestRunsKnowTheirCellAndTablesListTheirRuns(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := context.Background()
	submit := func(src string) {
		t.Helper()
		res, err := m.CreateDraft(ctx, DraftRequest{Source: src, Shards: map[string]int{"prep": 2}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	describe := func() string {
		var out []string
		for _, r := range lane.requests[len(lane.requests)-1].Plan.Runs {
			out = append(out, fmt.Sprintf("%s #%d v%d %s", r.Step, r.Cell, r.Version, r.Label))
		}
		return strings.Join(out, "\n")
	}
	submit(draftFlow)
	want := "prep #0 v0 prep shard 1/2\nprep #0 v0 prep shard 2/2\ntrain #1 v1 model=a\ntrain #2 v1 model=b\n" +
		"eval #1 v1 model=a w=1\neval #2 v1 model=a w=2\neval #3 v1 model=b w=1\neval #4 v1 model=b w=2"
	if got := describe(); got != want {
		t.Fatalf("first submit:\n%s\nwant:\n%s", got, want)
	}
	key := map[string]string{}
	at := func(r submitplan.RunSpec) string { return fmt.Sprintf("%s#%d", r.Step, r.Cell) }
	for _, r := range lane.requests[0].Plan.Runs {
		key[at(r)] = r.CellKey
	}
	// The failed ones again: the same cells, version 2.
	if _, err := st.DB().Exec(`UPDATE runs SET status = CASE step WHEN 'eval' THEN 'failed' ELSE 'success' END`); err != nil {
		t.Fatal(err)
	}
	submit(draftFlow)
	if got := describe(); !strings.HasPrefix(got, "eval #1 v2 model=a w=1\n") {
		t.Fatalf("second submit:\n%s", got)
	}
	for _, r := range lane.requests[1].Plan.Runs {
		if r.CellKey == "" || r.CellKey != key[at(r)] {
			t.Errorf("%s: cell key %q, was %q", at(r), r.CellKey, key[at(r)])
		}
	}

	list, err := m.ListExperiments(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if e.Name != "评测" {
			continue
		}
		runs, err := m.ExperimentRuns(ctx, e.ID)
		if err != nil || len(runs) != 8 {
			t.Fatalf("runs = %d, %v; want 4 cells × 2 versions", len(runs), err)
		}
		for i, r := range runs {
			if r.Cell != i/2+1 || r.Version != i%2+1 || r.Shown != (r.Version == 2) || r.OutputDir != r.TaskDir+"/outputs" {
				t.Errorf("run %d = %+v", i, r)
			}
		}
	}
}

// A failed shard runs again alone, and the cell stays whole: its new version
// holds the new shard and the ones that stand, in the table, for what reads
// it, and for the next rerun.
func TestRerunOnlyTheFailedShard(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := context.Background()
	submit := func(res *DraftResult, err error) *DraftSubmitResult {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return sub
	}
	fail := func(id string) {
		t.Helper()
		if _, err := st.DB().Exec(`UPDATE runs SET status = CASE WHEN id = ? THEN 'failed' ELSE 'success' END`, id); err != nil {
			t.Fatal(err)
		}
	}
	first := submit(m.CreateDraft(ctx, DraftRequest{Source: draftFlow, Shards: map[string]int{"train": 3}}))
	a := map[int]string{} // model=a by shard
	var ex string
	runs, _ := st.FlowRunRuns(ctx, first.FlowRunID)
	for _, r := range runs {
		if r.Step == "train" && strings.HasSuffix(r.Command, " a") {
			a[r.ShardIndex], ex = r.ID, r.ExperimentID
		}
	}
	fail(a[1])

	res, err := m.RerunDraft(ctx, RerunRequest{FlowRun: first.FlowRunID})
	if err != nil {
		t.Fatal(err)
	}
	// One shard of model=a and the two evals that read it.
	if res.Draft.New != 3 || strings.Join(res.Plan.Run("train#1").Kept, ",") != a[0]+",,"+a[2] {
		t.Fatalf("draft = %+v, train#1 = %+v", res.Draft, res.Plan.Run("train#1"))
	}
	second := submit(res, nil)
	req := lane.requests[len(lane.requests)-1].Plan
	var again string
	for _, r := range req.Runs {
		if r.Step == "train" {
			if again != "" || r.ShardIndex != 1 || r.ShardCount != 3 {
				t.Fatalf("train run = %+v", r)
			}
			again = r.RunID
		}
	}
	for _, r := range req.Runs {
		if r.Step == "eval" && !(strings.Contains(r.Command, a[0]) && strings.Contains(r.Command, again) && strings.Contains(r.Command, a[2]) && !strings.Contains(r.Command, a[1])) {
			t.Fatalf("eval reads the shards that stand and the new one: %s", r.Command)
		}
	}
	whole := []string{a[0], again, a[2]}
	check := func(when, status string) {
		t.Helper()
		v, err := m.GetExperiment(ctx, ex)
		if err != nil {
			t.Fatal(err)
		}
		c := v.Cells[0]
		shown := append([]string(nil), c.Shown...)
		slices.Sort(shown)
		if want := slices.Sorted(slices.Values(whole)); !slices.Equal(shown, want) {
			t.Fatalf("%s: the table shows %v, want %v", when, shown, want)
		}
		if len(c.Versions) != 2 || c.Versions[0].Status != "failed" || c.Versions[1].Status != status || !slices.Equal(c.Versions[1].Runs, whole) {
			t.Fatalf("%s: versions = %+v", when, c.Versions)
		}
		rows, err := m.ExperimentRuns(ctx, ex)
		if err != nil || len(rows) != 7 { // 6 of the first flow run, 1 of the second
			t.Fatalf("%s: %d rows %v", when, len(rows), err)
		}
	}
	fail(a[1])
	check("after the rerun", "success")

	// Nothing is missing now: the whole cell is reused, also from the first
	// flow run, and --all starts every shard.
	for _, fr := range []string{first.FlowRunID, second.FlowRunID} {
		res, err := m.RerunDraft(ctx, RerunRequest{FlowRun: fr})
		if err != nil {
			t.Fatal(err)
		}
		if r := res.Plan.Run("train#1"); res.Draft.New != 0 || !slices.Equal(r.Reused, whole) {
			t.Fatalf("rerun of %s: %+v %+v", fr, res.Draft, r)
		}
	}
	if all, err := m.RerunDraft(ctx, RerunRequest{FlowRun: second.FlowRunID, All: true}); err != nil || all.Draft.New != 11 || all.Plan.Run("train#1").Kept != nil {
		t.Fatalf("--all: %+v %v", all, err)
	}
	// The table can still show the first flow run as it was.
	if err := m.SelectFlowRun(ctx, ex, first.FlowRunID); err != nil {
		t.Fatal(err)
	}
	if v, _ := m.GetExperiment(ctx, ex); !slices.Contains(v.Cells[0].Shown, a[1]) || slices.Contains(v.Cells[0].Shown, again) {
		t.Fatalf("selected flow run shows %v", v.Cells[0].Shown)
	}
}
