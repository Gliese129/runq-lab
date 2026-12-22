package store

import (
	"context"
	"testing"
	"time"
)

func TestFlowRunUsageUpsertKeepsLargerAndFootprint(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	seedRuns(t, s, "fr-small", Run{ID: "tk-s1", Status: "success"}, Run{ID: "tk-s2", Status: "success"})
	seedRuns(t, s, "fr-big", Run{ID: "tk-b1", Status: "success"}, Run{ID: "tk-b2", Status: "failed"})
	if u, err := s.GetFlowRunUsage(ctx, "fr-small"); err != nil || u != nil {
		t.Fatalf("unmeasured = %+v %v", u, err)
	}
	if _, ok, err := s.ProjectRunFootprint(ctx, "p"); ok || err != nil {
		t.Fatalf("no measurements yet: ok=%v err=%v", ok, err)
	}
	now := time.Now()
	for _, u := range []FlowRunUsage{
		{FlowRunID: "fr-small", Bytes: 2000, Files: 900, RunCount: 2, MeasuredAt: now},
		{FlowRunID: "fr-big", Bytes: 10000, Files: 40, RunCount: 2, MeasuredAt: now},
		{FlowRunID: "fr-big", Bytes: 100, Files: 10, RunCount: 2, MeasuredAt: now},
	} {
		if err := s.UpsertFlowRunUsage(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if u, _ := s.GetFlowRunUsage(ctx, "fr-big"); u == nil || u.Bytes != 10000 || u.Files != 40 {
		t.Fatalf("re-measure must keep the larger footprint: %+v", u)
	}
	fp, ok, err := s.ProjectRunFootprint(ctx, "p")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	want := RunFootprint{BytesPerRun: 5000, BytesFlowRunID: "fr-big", FilesPerRun: 450, FilesFlowRunID: "fr-small", FlowRuns: 2}
	if fp != want {
		t.Fatalf("footprint = %+v, want %+v", fp, want)
	}
}
