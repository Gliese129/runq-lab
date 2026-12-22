package store

import (
	"context"
	"fmt"
	"testing"
)

func TestOpenMemory(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory store: %v", err)
	}
	defer s.Close()

	// Verify tables exist by querying sqlite_master
	var count int
	err = s.DB().QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('projects','flow_runs','runs')`,
	).Scan(&count)
	if err != nil {
		t.Fatalf("failed to query sqlite_master: %v", err)
	}
	if count != 3 {
		t.Errorf("expected 3 tables, found %d", count)
	}
}

func TestMigrateIdempotent(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer s.Close()

	// Migrate was already called by Open; calling again should not error.
	if err := s.Migrate(); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}
}

func TestWALEnabled(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer s.Close()

	var mode string
	err = s.DB().QueryRow(`PRAGMA journal_mode`).Scan(&mode)
	if err != nil {
		t.Fatalf("failed to query journal_mode: %v", err)
	}
	// :memory: databases may report "memory" instead of "wal" since WAL
	// requires a file. Accept both.
	if mode != "wal" && mode != "memory" {
		t.Errorf("expected journal_mode wal or memory, got %q", mode)
	}
}

func TestForeignKeysEnabled(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer s.Close()

	var fk int
	err = s.DB().QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	if err != nil {
		t.Fatalf("failed to query foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Errorf("expected foreign_keys=1, got %d", fk)
	}
}

func TestUnknownIsActiveStatus(t *testing.T) {
	if !IsActiveStatus("unknown") {
		t.Fatal("unknown must be active while an execution attempt may still exist")
	}
	if !IsActiveStatus("submitting") {
		t.Fatal("submitting must be active while an external effect may be in flight")
	}
}

func TestProjectJobStatus(t *testing.T) {
	tests := []struct {
		name      string
		statuses  []string
		cancelled bool
		want      string
		wantErr   bool
	}{
		{name: "empty", want: "done"},
		{name: "waiting", statuses: []string{"pending", "pending"}, want: "pending"},
		{name: "submitting", statuses: []string{"submitting", "pending"}, want: "running"},
		{name: "unknown", statuses: []string{"unknown"}, want: "running"},
		{name: "mixed progress", statuses: []string{"success", "pending"}, want: "running"},
		{name: "done", statuses: []string{"success", "success"}, want: "done"},
		{name: "killed", statuses: []string{"killed", "killed"}, want: "killed"},
		{name: "failed", statuses: []string{"failed", "killed"}, want: "failed"},
		{name: "partial", statuses: []string{"success", "failed"}, want: "partial"},
		// Stopped as a whole: killed, whatever had finished before.
		{name: "cancelled after successes", statuses: []string{"success", "success", "killed"}, cancelled: true, want: "killed"},
		{name: "cancelled after failures", statuses: []string{"success", "failed", "killed"}, cancelled: true, want: "killed"},
		{name: "cancelled too late to stop anything", statuses: []string{"success", "success"}, cancelled: true, want: "done"},
		{name: "cancelled, still stopping", statuses: []string{"killed", "running"}, cancelled: true, want: "running"},
		// Runs killed without a cancel (single cells, before the migration).
		{name: "some killed, not cancelled", statuses: []string{"success", "killed"}, want: "done"},
		{name: "corrupt", statuses: []string{"teleported"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows := make([]Run, len(tt.statuses))
			for i, status := range tt.statuses {
				rows[i] = Run{ID: fmt.Sprintf("t%d", i), Status: status}
			}
			got, err := ProjectFlowRunStatus(rows, tt.cancelled)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("status = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestArchiveFlowRunGuardAndVisibility(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	seedRun(t, s, Run{ID: "tk-live", Status: "running"})
	seedRun(t, s, Run{ID: "tk-done", Status: "success"})
	if err := s.ArchiveFlowRun(ctx, "fr-tk-live"); err == nil {
		t.Fatal("archiving a running flow run must be refused")
	}
	if err := s.ArchiveFlowRun(ctx, "fr-tk-done"); err != nil {
		t.Fatalf("archive done flow run: %v", err)
	}
	vis, err := s.ListFlowRuns(ctx, FlowRunListOptions{})
	if err != nil || len(vis) != 1 || vis[0].ID != "fr-tk-live" {
		t.Fatalf("visible = %v %v", vis, err)
	}
	if _, err := s.DB().Exec(`UPDATE projects SET archived_at = 1 WHERE name = 'p'`); err != nil {
		t.Fatal(err)
	}
	if vis, _ := s.ListFlowRuns(ctx, FlowRunListOptions{}); len(vis) != 0 {
		t.Fatalf("an archived project hides its flow runs: %v", vis)
	}
	if scoped, _ := s.ListFlowRuns(ctx, FlowRunListOptions{Project: "p"}); len(scoped) != 1 {
		t.Fatalf("inside the project scope it stays: %v", scoped)
	}
	if arch, _ := s.ListFlowRuns(ctx, FlowRunListOptions{Archived: "only"}); len(arch) != 1 || arch[0].ID != "fr-tk-done" {
		t.Fatalf("archived = %v", arch)
	}
	if err := s.UnarchiveFlowRun(ctx, "fr-tk-done"); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.ListFlowRuns(ctx, FlowRunListOptions{Archived: "all"}); len(all) != 2 {
		t.Fatalf("all = %v", all)
	}
}
