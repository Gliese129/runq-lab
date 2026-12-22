package store

import (
	"context"
	"testing"
	"time"
)

// Submit-rejection evidence written by the scheduler must come back verbatim
// through GetTask/ListTasks.
func TestFailureDetailRoundTrip(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	if _, err := s.DB().Exec(`INSERT INTO projects (name, id, config_json) VALUES ('proj', 'pj-proj', '{}')`); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if err := s.InsertRun(ctx, &Run{
		ID: "t1", FlowRunID: "j1", ProjectName: "proj",
		Command: "echo hi", ParamsJSON: "{}", GPUsNeeded: 1,
		Status: "pending", EnqueuedAt: time.Now(),
	}); err != nil {
		t.Fatalf("insert task: %v", err)
	}

	detail := "submit t1 rejected (exit 255):\nqsub: Please specify a valid group name after option -g.\n\nsubmit command (/w/j1/t1/submit.cmd):\nqsub -g '' run.sh"
	if err := s.UpdateRunStatus(ctx, "t1", "failed", map[string]any{
		"failure_detail": detail,
		"status_source":  "submit",
	}); err != nil {
		t.Fatalf("update with failure_detail: %v", err)
	}

	got, err := s.GetRun(ctx, "t1")
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if got.FailureDetail != detail {
		t.Errorf("failure_detail round-trip mismatch:\n got: %q\nwant: %q", got.FailureDetail, detail)
	}
	if got.StatusSource != "submit" {
		t.Errorf("status_source = %q, want submit", got.StatusSource)
	}
}
