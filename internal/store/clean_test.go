package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCleanUsersAcrossFlows(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	ids := []string{"tk-source", "tk-reused", "tk-1234abcd"}
	seedRuns(t, s, "fr-origin",
		Run{ID: ids[0], Status: "success", StatusSource: "wrapper"},
		Run{ID: ids[1], Status: "success", StatusSource: "wrapper"},
		Run{ID: ids[2], Status: "success", StatusSource: "wrapper"})
	sub := &FlowRunSubmission{
		ProjectID: "pj-p", ProjectName: "p", FlowName: "downstream",
		FlowRun: FlowRun{ID: "fr-other", Target: "local", SpecJSON: "{}"},
		Reused:  []Member{{RunID: "tk-reused", Step: "train"}},
		New: []NewRun{
			{Run: Run{ID: "tk-read", ProjectName: "p", Status: "running"}},
			{Run: Run{ID: "tk-wait", ProjectName: "p", Status: "pending"}},
			{Run: Run{ID: "tk-guess", ProjectName: "p", Status: "failed", StatusSource: "inferred", EnqueuedAt: time.Now()}},
		},
		Inputs: []RunInput{
			{RunID: "tk-read", Kind: InputRead, UpstreamRunID: "tk-source", Source: SourceRef},
			{RunID: "tk-read", Kind: InputWait, UpstreamRunID: "tk-source", Source: SourceRef},
			{RunID: "tk-wait", Kind: InputWait, UpstreamRunID: "tk-source", Source: SourceRef},
			{RunID: "tk-guess", Kind: InputRead, UpstreamRunID: "tk-source", Source: SourceRef},
			{RunID: "tk-read", Kind: InputPath, Path: "/data/tk1234abcd/outputs/x", Source: SourceDetected},
			{RunID: "tk-read", Kind: InputPath, Path: "/data/tk-1234abcd/outputs/y", Source: SourceDetected},
			{RunID: "tk-read", Kind: InputPath, Path: "/external/tk-deadbeef", Source: SourceDetected},
		},
	}
	if err := s.InsertFlowRun(ctx, sub); err != nil {
		t.Fatal(err)
	}
	users, err := CleanUsers(ctx, s.DB(), ids)
	want := map[string][]string{
		"tk-source":   {"tk-guess", "tk-read", "tk-wait"},
		"tk-reused":   {"fr-other"},
		"tk-1234abcd": {"tk-read"},
	}
	if err != nil || !reflect.DeepEqual(users, want) {
		t.Fatalf("users = %v, %v, want %v", users, err, want)
	}
	if _, err := s.DB().Exec(`UPDATE runs SET status = 'success', status_source = 'wrapper' WHERE flow_run_id = 'fr-other'`); err != nil {
		t.Fatal(err)
	}
	if users, err = CleanUsers(ctx, s.DB(), ids); err != nil || len(users) != 0 {
		t.Fatalf("settled users still block clean: %v, %v", users, err)
	}
}

func TestCleanAndSubmitCoordination(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const id = "tk-1234abcd"
	seedRun(t, s, Run{ID: id, Status: "success", StatusSource: "wrapper"})
	submit := func(kind string) error {
		sub := &FlowRunSubmission{
			ProjectID: "pj-p", ProjectName: "p", FlowName: "f",
			FlowRun: FlowRun{ID: "fr-" + kind, Target: "local", SpecJSON: "{}"},
			New:     []NewRun{{Run: Run{ID: "tk-" + kind, ProjectName: "p", Status: "pending"}}},
		}
		switch kind {
		case InputRead, InputWait:
			sub.Inputs = []RunInput{{RunID: "tk-" + kind, Kind: kind, UpstreamRunID: id, Source: SourceRef}}
		case InputPath:
			sub.Inputs = []RunInput{{RunID: "tk-" + kind, Kind: kind, Path: "/data/" + id, Source: SourceDetected}}
		case "reuse":
			sub.Reused = []Member{{RunID: id}}
		}
		return s.InsertFlowRun(ctx, sub)
	}
	// Simulate a slow checkpoint deletion. A submission on another run
	// should finish while this one is reserved, with no database lock.
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- s.WithCheckpointClean(ctx, []string{id}, func(_ map[string][]string) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, kind := range []string{InputRead, InputWait, InputPath, "reuse"} {
		if err := submit(kind); err == nil || !strings.Contains(err.Error(), id) {
			t.Errorf("submitted %s during checkpoint deletion: %v", kind, err)
		}
	}
	if err := submit("independent"); err != nil {
		t.Errorf("unrelated submission blocked: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := submit(InputPath); err != nil {
		t.Fatalf("reservation not released: %v", err)
	}
	// A full clean that won the race removes the row. Reused members
	// and external edges must both fail before publishing a flow run.
	if _, err := s.DB().Exec(`DELETE FROM runs WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{InputRead, InputWait, "reuse"} {
		if err := submit(kind); err == nil || !strings.Contains(err.Error(), id) {
			t.Errorf("submitted %s with missing run: %v", kind, err)
		}
		if fr, err := s.GetFlowRun(ctx, "fr-"+kind); err != nil || fr != nil {
			t.Errorf("submitted a partial flow run %s: %v, %v", kind, fr, err)
		}
	}
}
