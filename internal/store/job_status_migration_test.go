package store

import (
	"context"
	"testing"
	"time"
)

// seedTerminalJob inserts a settled ("done") job with unnamed tasks in the
// given statuses — each is a cell of its own.
func seedTerminalJob(t *testing.T, s *Store, jobID string, taskStatuses []string) {
	t.Helper()
	if _, err := s.db.Exec(
		`INSERT INTO jobs (id, project_name, config_json, status, total_tasks, created_at)
		 VALUES (?, 'p', '{}', 'done', ?, 1)`, jobID, len(taskStatuses)); err != nil {
		t.Fatalf("seed job %s: %v", jobID, err)
	}
	for i, status := range taskStatuses {
		if _, err := s.db.Exec(
			`INSERT INTO tasks (id, job_id, project_name, command, params_json, status, enqueued_at)
			 VALUES (?, ?, 'p', 'true', '{}', ?, 1)`,
			jobID+"-t"+string(rune('a'+i)), jobID, status); err != nil {
			t.Fatalf("seed task for %s: %v", jobID, err)
		}
	}
}

func migratedStatus(t *testing.T, s *Store, jobID string) string {
	t.Helper()
	j, err := s.GetJob(context.Background(), jobID)
	if err != nil || j == nil {
		t.Fatalf("get job %s: %v", jobID, err)
	}
	return j.Status
}

// The one-time recompute settles every settled job by the live rule (the
// cells' shown versions) and runs once: a later Migrate leaves the statuses
// alone even if someone changed them.
func TestRecomputeSettledJobs(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	if _, err := s.db.Exec(`INSERT INTO projects (name, config_json) VALUES ('p', '{}')`); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	seedTerminalJob(t, s, "j-done", []string{"success", "success"})
	seedTerminalJob(t, s, "j-killed", []string{"killed", "killed"})
	seedTerminalJob(t, s, "j-failed", []string{"failed", "killed"})
	seedTerminalJob(t, s, "j-partial", []string{"success", "failed"})
	seedTerminalJob(t, s, "j-ok-killed", []string{"success", "killed"}) // a person stopped one: done
	// Left alone: no tasks, a live task, a status outside the vocabulary.
	seedTerminalJob(t, s, "j-empty", nil)
	seedTerminalJob(t, s, "j-dirty", []string{"success", "pending"})
	seedTerminalJob(t, s, "j-unknown", []string{"success", "cancelling"})

	// Open already ran Migrate (before the seeds): forget that it did.
	if _, err := s.db.Exec(`DELETE FROM store_migrations`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	want := map[string]string{
		"j-done": "done", "j-killed": "killed", "j-failed": "failed", "j-partial": "partial",
		"j-ok-killed": "done", "j-empty": "done", "j-dirty": "done", "j-unknown": "done",
	}
	for jobID, w := range want {
		if got := migratedStatus(t, s, jobID); got != w {
			t.Errorf("after migrate: job %s status = %q, want %q", jobID, got, w)
		}
	}
	// Once: a second Migrate does not recompute.
	if _, err := s.db.Exec(`UPDATE jobs SET status = 'partial' WHERE id = 'j-done'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := migratedStatus(t, s, "j-done"); got != "partial" {
		t.Fatalf("the recompute ran again: j-done = %s", got)
	}
}

// The bug the recompute replaces: a cell whose v1 was killed and v2 failed,
// fixed by a successful v3, is "done" — and stays done when the service
// starts again (the old start-up pass counted every version and turned it
// back to "partial").
func TestRestartKeepsStatusOfFixedCells(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.InsertJob(ctx, &JobRow{ID: "ex4d28f518", ProjectName: "p", Name: "votes", ConfigJSON: "{}", Status: "pending", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"a", "b", "c"} {
		for v, st := range []string{"killed", "failed", "success"} {
			tr := TaskRow{ID: c + string(rune('1'+v)), RunName: c, BatchSeq: v + 1, JobID: "ex4d28f518", ProjectName: "p", Command: "x", ParamsJSON: "{}", Status: st, EnqueuedAt: time.Now()}
			if err := s.InsertTask(ctx, &tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	if st, _, err := s.RefreshJob(ctx, "ex4d28f518", false); err != nil || st != "done" {
		t.Fatalf("refresh: %s, %v", st, err)
	}
	if _, err := s.db.Exec(`DELETE FROM store_migrations`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // the one-time pass, then an ordinary start
		if err := s.Migrate(); err != nil {
			t.Fatal(err)
		}
		if got := migratedStatus(t, s, "ex4d28f518"); got != "done" {
			t.Fatalf("start %d: status = %s, want done", i+1, got)
		}
	}
}
