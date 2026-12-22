package backend

import (
	"context"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/store"
)

func TestSearchFindsARunByWhatQstatShows(t *testing.T) {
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
	runs, err := st.FlowRunRuns(ctx, sub.FlowRunID)
	if err != nil {
		t.Fatal(err)
	}
	want := runs[2] // a table run
	if _, err := st.DB().Exec(`UPDATE runs SET external_id = '9762133', sched_name = 'lang-Train_b' WHERE id = ?`, want.ID); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{want.ID, want.ID[:8], "tk" + want.ID[3:], "9762133", "976213", "lang-train", " LANG-TRAIN_B "} {
		got, err := m.Search(ctx, "", q, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Runs) != 1 || got.Runs[0].ID != want.ID || got.Runs[0].FlowRunID != sub.FlowRunID {
			t.Fatalf("search %q = %+v", q, got.Runs)
		}
	}
	// A migrated run keeps no job name: the default one still finds it, also
	// cut to qstat's ten characters.
	for _, q := range []string{"rq-tk" + want.ID[3:], ("rq-tk" + want.ID[3:])[:10], "rq-" + want.ID} {
		if got, _ := m.Search(ctx, "", q, 10); len(got.Runs) != 1 || got.Runs[0].ID != want.ID {
			t.Fatalf("search %q = %+v", q, got.Runs)
		}
	}
	hit, _ := m.Search(ctx, "", "9762133", 10)
	if h := hit.Runs[0]; h.Flow != "lang" || h.Section != "main" || h.Table != "训练" || h.Cell != 2 || h.SchedName != "lang-Train_b" {
		t.Fatalf("hit = %+v", h)
	}
	if got, _ := m.Search(ctx, "", "lang main", 10); len(got.FlowRuns) != 1 || got.FlowRuns[0].ID != sub.FlowRunID || len(got.Runs) != 0 {
		t.Fatalf("flow by name = %+v", got)
	}
	if got, _ := m.Search(ctx, "", "评测", 10); len(got.Tables) != 1 || got.Tables[0].Name != "评测" {
		t.Fatalf("table by name = %+v", got.Tables)
	}
	if got, _ := m.Search(ctx, "elsewhere", "lang", 10); len(got.Runs)+len(got.FlowRuns)+len(got.Tables) != 0 {
		t.Fatalf("another project's = %+v", got)
	}
	if got, _ := m.Search(ctx, "", "%", 10); len(got.Runs)+len(got.FlowRuns)+len(got.Tables) != 0 {
		t.Fatalf("a wildcard is a plain character: %+v", got)
	}
}

func TestFoldedStepsCarryCellsAndReuse(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := context.Background()
	submit := func() string {
		t.Helper()
		res, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return sub.FlowRunID
	}
	first := submit()
	fresh, err := m.GetFlowRun(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Steps[0].Waiting != 0 || fresh.Steps[1].Waiting != 2 || !fresh.Tasks[1].Waiting || fresh.Tasks[0].Waiting {
		t.Fatalf("train waits for prep, prep for nothing: %+v", fresh.Steps)
	}
	markAll(t, st, "success")
	if _, _, err := st.RefreshFlowRun(ctx, first, false); err != nil {
		t.Fatal(err)
	}
	second := submit()

	list, err := m.ListFlowRuns(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.StepsFor(ctx, list, false); err != nil {
		t.Fatal(err)
	}
	by := map[string]FlowRunSummary{}
	for _, s := range list {
		by[s.ID] = s
	}
	if len(by[first].Steps) != 0 {
		t.Fatal("only a flow's latest flow run carries its graph")
	}
	steps := by[second].Steps
	if len(steps) != 3 || steps[2].Name != "eval" || steps[2].Reused != 4 || len(steps[2].Cells) != 4 || steps[2].Cells[0] != 1 || steps[2].Upstream[0] != "train" {
		t.Fatalf("steps = %+v", steps)
	}
	d, err := m.GetFlowRun(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if d.Tasks[1].Cell != 1 || d.Tasks[1].Role != "reused" {
		t.Fatalf("run = %+v", d.Tasks[1])
	}
}

// An imported flow run keeps no plan: its steps come from its rows and the
// edges between its runs.
func TestImportedFlowRunStillHasAGraph(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := context.Background()
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "fr-00000001", Flow: "old", ProjectName: "p", Target: "fake"}, []store.Run{
		{ID: "tk-00000001", Step: "prep", Status: "success", Command: "a", ParamsJSON: "{}", Target: "fake"},
		{ID: "tk-00000002", Step: "train", Status: "running", Command: "b", ParamsJSON: "{}", Target: "fake"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO run_inputs (run_id, kind, upstream_run_id, source) VALUES
		('tk-00000002', 'read', 'tk-00000001', 'ref'), ('tk-00000001', 'read', 'tk-0000dead', 'ref')`); err != nil {
		t.Fatal(err)
	}
	d, err := m.GetFlowRun(ctx, "fr-00000001")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Steps) != 2 || d.Steps[1].Name != "train" || len(d.Steps[1].Upstream) != 1 || d.Steps[1].Upstream[0] != "prep" {
		t.Fatalf("steps = %+v", d.Steps)
	}
	if len(d.Upstreams) != 1 || d.Upstreams[0].ID != "tk-0000dead" {
		t.Fatalf("a run read from outside is listed: %+v", d.Upstreams)
	}
}

func TestDraftNumbersItsCells(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := context.Background()
	res, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != draftFlow {
		t.Fatal("the draft carries its flow file")
	}
	if c := res.Cells["eval#3"]; c.Ordinal != 3 || c.Version != 1 || c.LastStatus != "" {
		t.Fatalf("a new cell = %+v", c)
	}
	if _, ok := res.Cells["prep#1"]; ok {
		t.Fatal("a run out of every table has no cell")
	}
	sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	markAll(t, st, "success")
	again, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if c := again.Cells["eval#3"]; c.Ordinal != 3 || c.Version != 2 || c.LastStatus != "success" {
		t.Fatalf("a rerun cell = %+v", c)
	}
}

func TestAFreshSubmissionIsNotStale(t *testing.T) {
	now := time.Now()
	if BuildFlowRunSummary(store.FlowRun{Status: "pending", CreatedAt: now}, nil).Stale {
		t.Fatal("just submitted, nothing to have been read yet")
	}
	if !BuildFlowRunSummary(store.FlowRun{Status: "pending", CreatedAt: now.Add(-staleAfter - time.Minute)}, nil).Stale {
		t.Fatal("never read for two sync periods")
	}
}

// The route names a table, not a flow run.
func TestMetricKeysOfATable(t *testing.T) {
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
	runs, err := st.FlowRunRuns(ctx, sub.FlowRunID)
	if err != nil {
		t.Fatal(err)
	}
	r := runs[2] // a table run
	if r.ExperimentID == "" {
		t.Fatalf("not a table run: %+v", r)
	}
	if err := st.MergeMetricSummaries(ctx, []store.MetricSummaryRow{
		{RunID: r.ID, ExperimentID: r.ExperimentID, Key: "loss", Last: 1, LastTS: 1, Count: 1},
	}); err != nil {
		t.Fatal(err)
	}
	keys, err := m.MetricKeys(ctx, r.ExperimentID)
	if err != nil || len(keys) != 1 || keys[0] != "loss" {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	if _, err := m.MetricKeys(ctx, "ex-0000dead"); !IsNotFound(err) {
		t.Fatalf("an unknown table = %v", err)
	}
}
