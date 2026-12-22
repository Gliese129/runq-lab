package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func cancelFixture(t *testing.T, s *Store, id string, statuses ...string) {
	t.Helper()
	ctx := context.Background()
	if err := s.ImportFlowRun(ctx, FlowRun{ID: id, Flow: id, ProjectName: "p", Target: "a", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	for i, st := range statuses {
		if err := s.InsertRun(ctx, &Run{ID: "tk-" + id + string(rune('a'+i)), FlowRunID: id, ProjectName: "p", Command: "true", ParamsJSON: "{}", Status: st, Target: "a", EnqueuedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
}

func refreshed(t *testing.T, s *Store, id string) string {
	t.Helper()
	status, _, err := s.RefreshFlowRun(context.Background(), id, false)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func TestCancelMark(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.DB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}

	// A finished flow run cannot be cancelled after the fact.
	cancelFixture(t, s, "fr-1", "success", "killed")
	if err := s.MarkFlowRunCancelled(ctx, "fr-1"); err != nil {
		t.Fatal(err)
	}
	if got := refreshed(t, s, "fr-1"); got != "done" {
		t.Errorf("killing a finished flow run made it %s", got)
	}

	// Cancelled while one run was still going.
	cancelFixture(t, s, "fr-2", "success", "running")
	if err := s.MarkFlowRunCancelled(ctx, "fr-2"); err != nil {
		t.Fatal(err)
	}
	if got := refreshed(t, s, "fr-2"); got != "running" {
		t.Errorf("while its runs stop it is %s", got)
	}
	exec(`UPDATE runs SET status = 'killed', finished_at = ? WHERE id = 'tk-fr-2b'`, time.Now().Unix())
	// The kill reached a run, so a late error does not take the mark back.
	if err := s.UnmarkFlowRunCancelled(ctx, "fr-2"); err != nil {
		t.Fatal(err)
	}
	if got := refreshed(t, s, "fr-2"); got != "killed" {
		t.Errorf("a cancelled flow run is %s", got)
	}

	// A flow run that shares the stopped run was not cancelled itself.
	cancelFixture(t, s, "fr-3", "success")
	exec(`INSERT INTO flow_run_members (flow_run_id, run_id, step, role) VALUES ('fr-3', 'tk-fr-2b', '', 'reused')`)
	if got := refreshed(t, s, "fr-3"); got != "done" {
		t.Errorf("a flow run sharing a stopped run is %s", got)
	}

	// A run another flow run needs goes on: the cancelled one is over once the
	// rest has stopped, and with nothing else going there is nothing to cancel.
	cancelFixture(t, s, "fr-5", "running")
	cancelFixture(t, s, "fr-6", "pending")
	cancelFixture(t, s, "fr-7", "success")
	for _, id := range []string{"fr-6", "fr-7"} {
		exec(`INSERT INTO flow_run_members (flow_run_id, run_id, step, role) VALUES (?, 'tk-fr-5a', '', 'reused')`, id)
		if err := s.KeepShared(ctx, id, true); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkFlowRunCancelled(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE runs SET status = 'killed' WHERE id = 'tk-fr-6a'`)
	if got := refreshed(t, s, "fr-6"); got != "killed" {
		t.Errorf("cancelled while a shared run goes on it is %s", got)
	}
	if got := refreshed(t, s, "fr-7"); got != "running" {
		t.Errorf("with only a shared run going it is %s", got)
	}
	if got := refreshed(t, s, "fr-5"); got != "running" {
		t.Errorf("the flow run that started the shared run is %s", got)
	}

	// The kill never reached a run: not cancelled.
	cancelFixture(t, s, "fr-4", "success", "running")
	if err := s.MarkFlowRunCancelled(ctx, "fr-4"); err != nil {
		t.Fatal(err)
	}
	if err := s.UnmarkFlowRunCancelled(ctx, "fr-4"); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE runs SET status = 'failed' WHERE id = 'tk-fr-4b'`)
	if got := refreshed(t, s, "fr-4"); got != "partial" {
		t.Errorf("after a kill that failed it is %s", got)
	}
}

// A database created before the cancel columns gets them on open, with every flow run
// as it was.
func TestOpenAddsCancelledAt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runq.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cancelFixture(t, s, "fr-1", "success", "killed")
	refreshed(t, s, "fr-1")
	for _, q := range []string{`ALTER TABLE flow_runs DROP COLUMN cancelled_at`, `ALTER TABLE flow_run_members DROP COLUMN kept`} {
		if _, err := s.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	for range 2 { // and opening again is harmless
		if s, err = Open(path); err != nil {
			t.Fatal(err)
		}
		if got := refreshed(t, s, "fr-1"); got != "done" {
			t.Errorf("status after the upgrade = %s, want done as before", got)
		}
		s.Close()
	}
}

// What another flow run needs: its members, what its live runs read, and
// with them their own upstreams and the runs in the same scheduler job.
func TestSharedRuns(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.DB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// a ─▶ b, c packed with b, d alone, e finished.
	cancelFixture(t, s, "fr-1", "running", "pending", "pending", "running", "success")
	cancelFixture(t, s, "fr-2", "pending")
	exec(`INSERT INTO run_inputs (run_id, kind, upstream_run_id, source) VALUES ('tk-fr-1b', 'read', 'tk-fr-1a', 'ref')`)
	exec(`UPDATE runs SET sched_job_id = 7 WHERE id IN ('tk-fr-1b', 'tk-fr-1c')`)
	check := func(when string, want ...string) {
		t.Helper()
		got, err := s.SharedRuns(ctx, "fr-1")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Errorf("%s: shared = %v, want %v", when, got, want)
		}
		for _, id := range want {
			if len(got[id]) != 1 || got[id][0] != "fr-2" {
				t.Errorf("%s: %s is shared with %v", when, id, got[id])
			}
		}
	}
	check("nobody else")
	exec(`INSERT INTO run_inputs (run_id, kind, upstream_run_id, source) VALUES ('tk-fr-2a', 'read', 'tk-fr-1d', 'ref')`)
	check("read by a live run", "tk-fr-1d")
	exec(`INSERT INTO flow_run_members (flow_run_id, run_id, step, role) VALUES ('fr-2', 'tk-fr-1b', '', 'reused')`)
	check("reused", "tk-fr-1a", "tk-fr-1b", "tk-fr-1c", "tk-fr-1d")
	exec(`UPDATE flow_runs SET cancelled_at = 1 WHERE id = 'fr-2'`)
	check("the other one was cancelled")
}
