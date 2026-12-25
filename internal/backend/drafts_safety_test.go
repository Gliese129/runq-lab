package backend

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
)

func previewDraft(t *testing.T, m *MultiBackend, source string) *DraftResult {
	t.Helper()
	d, err := m.CreateDraft(t.Context(), DraftRequest{Source: source})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func submitPreview(t *testing.T, m *MultiBackend, d *DraftResult) *DraftSubmitResult {
	t.Helper()
	res, err := m.SubmitDraft(t.Context(), d.Draft.ID, DraftSubmitOptions{Rev: d.Draft.Rev})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestDraftRequiresReviewBeforeIncreasingWork(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := t.Context()
	submitPreview(t, m, previewDraft(t, m, draftFlow))
	d := previewDraft(t, m, draftFlow+"  probe: {command: echo}\n")
	if d.Draft.New != 1 || d.Draft.Reused != 7 {
		t.Fatalf("preview = %+v", d.Draft)
	}
	if _, err := st.DB().Exec("UPDATE runs SET status='failed', status_source='wrapper' WHERE step='prep'"); err != nil {
		t.Fatal(err)
	}
	id := d.Draft.ID
	// Neither an unversioned submission nor retries should spend more
	// without a fresh confirmation.
	for i, rev := range []int{0, d.Draft.Rev, 0} {
		_, err := m.SubmitDraft(ctx, id, DraftSubmitOptions{Rev: rev})
		if !errors.Is(err, ErrDraftConflict) || !strings.Contains(err.Error(), "runq show "+id) || !strings.Contains(err.Error(), "--rev 2") {
			t.Fatalf("submit with rev %d: %v", rev, err)
		}
		if i == 0 && !strings.Contains(err.Error(), "1 to 8") {
			t.Errorf("missing change in workload: %v", err)
		}
	}
	if rows, err := st.ListFlowRuns(ctx, store.FlowRunListOptions{}); err != nil || len(rows) != 1 || len(lane.requests) != 1 {
		t.Fatalf("before confirmation: %d flow runs, %d requests, err=%v", len(rows), len(lane.requests), err)
	}
	updated, err := m.GetDraft(ctx, id)
	if err != nil || updated.Draft.Rev != 2 || updated.Draft.New != 8 || updated.Draft.Reused != 0 {
		t.Fatalf("updated preview = %+v, %v", updated, err)
	}
	if sub := submitPreview(t, m, updated); sub.NewRuns != 8 || len(lane.requests) != 2 {
		t.Fatalf("confirmed = %+v, %d requests", sub, len(lane.requests))
	}
}

func TestDraftReplanningAllowsSavingsButPreservesSelectedInputs(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := t.Context()
	first := previewDraft(t, m, draftFlow)
	concurrent := previewDraft(t, m, draftFlow)
	sub := submitPreview(t, m, first)
	if second := submitPreview(t, m, concurrent); second.NewRuns != 0 || second.Reused != 7 {
		t.Fatalf("newly available reuse = %+v", second)
	}
	const probe = "  probe: {command: 'probe {{@prep}}'}\n"
	preview := previewDraft(t, m, draftFlow+probe)
	markAll(t, st, "success")
	// The same IDs progressing from pending to success are harmless.
	if res := submitPreview(t, m, preview); res.NewRuns != 1 {
		t.Fatalf("status-only change = %+v", res)
	}
	// This probe is new both before and after the rerun. Only its input
	// changed, so comparing totals alone would silently accept the swap.
	preview = previewDraft(t, m, draftFlow+strings.Replace(probe, "probe {{", "probe2 {{", 1))
	again, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID, All: true})
	if err != nil {
		t.Fatal(err)
	}
	submitPreview(t, m, again)
	n := len(lane.requests)
	if _, err := m.SubmitDraft(ctx, preview.Draft.ID, DraftSubmitOptions{Rev: preview.Draft.Rev}); !errors.Is(err, ErrDraftConflict) || !strings.Contains(err.Error(), "prep#1") || len(lane.requests) != n {
		t.Fatalf("replaced upstream: %v, %d requests", err, len(lane.requests))
	}
	updated, err := m.GetDraft(ctx, preview.Draft.ID)
	if err != nil || preview.Draft.New != 1 || updated.Draft.New != preview.Draft.New {
		t.Fatalf("updated plan = %+v, %v", updated, err)
	}
}

func TestDraftRequiresReviewWhenDifferentShardsFail(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := t.Context()
	d, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow, Shards: map[string]int{"prep": 2}})
	if err != nil {
		t.Fatal(err)
	}
	sub := submitPreview(t, m, d)
	fail := func(shard int) {
		t.Helper()
		if _, err := st.DB().Exec("UPDATE runs SET status = CASE WHEN step='prep' AND shard_index=? THEN 'failed' ELSE 'success' END", shard); err != nil {
			t.Fatal(err)
		}
	}
	fail(0)
	rr, err := m.RerunDraft(ctx, RerunRequest{FlowRun: sub.FlowRunID})
	if err != nil || rr.Draft.New != 7 || rr.Draft.Reused != 1 {
		t.Fatalf("preview = %+v, %v", rr, err)
	}
	fail(1)
	if _, err := m.SubmitDraft(ctx, rr.Draft.ID, DraftSubmitOptions{}); !errors.Is(err, ErrDraftConflict) || !strings.Contains(err.Error(), "shard 2") || len(lane.requests) != 1 {
		t.Fatalf("replaced kept shard: %v, %d requests", err, len(lane.requests))
	}
}

type versionedDraftLane struct {
	*fakeFlowLane
	generation string
}

func (l *versionedDraftLane) Generation() string { return l.generation }

func TestDraftReviewsExecutionChangesOnly(t *testing.T) {
	m, lane, _ := newDraftHarness(t)
	ctx := t.Context()
	m.SetTarget("fake", &versionedDraftLane{lane, "old"})
	d := previewDraft(t, m, draftFlow)
	p, err := m.registry.Get(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	p.SourceSHA, p.SourcePath = "metadata only", "project.yaml"
	p.Preflight = &project.PreflightConfig{HF: []string{"check"}}
	if err := m.registry.Update(ctx, *p); err != nil {
		t.Fatal(err)
	}
	submitPreview(t, m, d)
	const probe = "  probe: {command: echo}\n"
	d = previewDraft(t, m, draftFlow+probe)
	p.Environment = map[string]string{"TRAINING": "1"}
	if err := m.registry.Update(ctx, *p); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{}); !errors.Is(err, ErrDraftConflict) {
		t.Fatalf("changed environment: %v", err)
	}
	m.SetTarget("fake", &versionedDraftLane{lane, "new"})
	if _, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{Rev: 2}); !errors.Is(err, ErrDraftConflict) || len(lane.requests) != 1 {
		t.Fatalf("reloaded target: %v, %d requests", err, len(lane.requests))
	}
}

func TestDraftRequiresReviewWhenTargetChanges(t *testing.T) {
	m, original, st := newDraftHarness(t)
	ctx := t.Context()
	d := previewDraft(t, m, draftFlow)
	other := newFakeFlowLane(st)
	m.SetTarget("other", other)
	p, err := m.registry.Get(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	p.Target = "other"
	if err := m.registry.Update(ctx, *p); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{}); !errors.Is(err, ErrDraftConflict) || !strings.Contains(err.Error(), "fake to other") {
		t.Fatalf("target changed: %v", err)
	}
	if len(original.requests)+len(other.requests) != 0 {
		t.Fatal("a target received work before confirmation")
	}
	updated, err := m.GetDraft(ctx, d.Draft.ID)
	if err != nil || updated.Draft.Target != "other" || updated.Draft.Rev != 2 {
		t.Fatalf("updated draft = %+v, %v", updated, err)
	}
	submitPreview(t, m, updated)
	if len(other.requests) != 1 {
		t.Fatal("confirmed submit did not use the new target")
	}
}

func TestDraftConcurrentSubmitSharesOneReceipt(t *testing.T) {
	m, lane, st := newDraftHarness(t)
	ctx := t.Context()
	d := previewDraft(t, m, draftFlow)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var results [16]*DraftSubmitResult
	for i := range results {
		wg.Go(func() {
			<-start
			res, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{Rev: d.Draft.Rev})
			if err != nil {
				t.Errorf("submit %d: %v", i, err)
			}
			results[i] = res
		})
	}
	close(start)
	wg.Wait()
	rows, err := st.ListFlowRuns(ctx, store.FlowRunListOptions{})
	if err != nil || len(rows) != 1 || len(lane.requests) != 1 {
		t.Fatalf("%d flow runs, %d requests, err=%v", len(rows), len(lane.requests), err)
	}
	originals := 0
	for i, res := range results {
		if res == nil || res.FlowRunID != rows[0].ID || res.NewRuns != 7 {
			t.Fatalf("receipt %d = %+v", i, res)
		}
		if !res.AlreadySubmitted {
			originals++
		}
	}
	if originals != 1 {
		t.Fatalf("got %d original receipts", originals)
	}
	if target, err := m.DraftTarget(ctx, d.Draft.ID); err != nil || target != d.Draft.Target {
		t.Fatalf("remote CLI retry target = %q, %v", target, err)
	}
}

func TestDraftConcurrentReadEditDiscardAndSubmit(t *testing.T) {
	m, _, _ := newDraftHarness(t)
	ctx := t.Context()
	id := previewDraft(t, m, draftFlow).Draft.ID
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 4 {
				if _, err := m.GetDraft(ctx, id); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	start := make(chan struct{})
	var submitErr, discardErr error
	wg.Go(func() {
		<-start
		_, submitErr = m.SubmitDraft(ctx, id, DraftSubmitOptions{})
	})
	wg.Go(func() {
		<-start
		discardErr = m.DiscardDraft(ctx, id)
	})
	for range 4 {
		wg.Go(func() {
			<-start
			_, err := m.EditDraft(ctx, id, DraftEdit{Rev: 1, Pack: map[string]int{"eval": 2}})
			if err != nil && !errors.Is(err, ErrDraftConflict) && !errors.Is(err, ErrDraftGone) {
				t.Error(err)
			}
			if _, err := m.GetDraft(ctx, id); err != nil && !errors.Is(err, ErrDraftGone) {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	if !((submitErr == nil && errors.Is(discardErr, ErrDraftGone)) || (discardErr == nil && errors.Is(submitErr, ErrDraftGone))) {
		t.Fatalf("exactly one operation must consume the draft: submit=%v, discard=%v", submitErr, discardErr)
	}
}

func TestRerunOlderVersionSelectsLogicalShardsAndDescendants(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := t.Context()
	first, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow, Shards: map[string]int{"train": 3}})
	if err != nil {
		t.Fatal(err)
	}
	v1 := submitPreview(t, m, first)
	markAll(t, st, "success")
	fromFirst := func(all bool, ids ...string) *DraftResult {
		t.Helper()
		d, err := m.RerunDraft(ctx, RerunRequest{FlowRun: v1.FlowRunID, All: all, Runs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	original := fromFirst(false)
	submitPreview(t, m, fromFirst(true))
	markAll(t, st, "success")
	latest := fromFirst(false)
	if all := fromFirst(true); all.Draft.New != 11 || all.Draft.Reused != 0 {
		t.Fatalf("--all = %+v", all.Draft)
	}
	oldPrep := original.Plan.Run("prep#1").Reused[0]
	if prep := fromFirst(false, oldPrep); prep.Draft.New != 11 || prep.Draft.Reused != 0 {
		t.Fatalf("--run old prep = %+v", prep.Draft)
	}
	oldShard := original.Plan.Run("train#1").Reused[1]
	one := fromFirst(false, oldShard)
	newest := latest.Plan.Run("train#1").Reused
	got := one.Plan.Run("train#1")
	if one.Draft.New != 3 || !slices.Equal(got.Kept, []string{newest[0], "", newest[2]}) ||
		one.Plan.Run("train#2").Decision != flow.DecisionReuse || one.Plan.Run("eval#1").Decision != flow.DecisionNew {
		t.Fatalf("--run old shard = %+v, train = %+v", one.Draft, got)
	}
	if _, err := m.RerunDraft(ctx, RerunRequest{FlowRun: v1.FlowRunID, Runs: []string{newest[1]}}); err == nil {
		t.Fatal("accepted a run outside the selected flow run")
	}
	if sub := submitPreview(t, m, one); sub.NewRuns != 3 || sub.Reused != 8 || one.Draft.Reused != sub.Reused {
		t.Fatalf("preview and receipt differ: %+v, %+v", one.Draft, sub)
	}
}
