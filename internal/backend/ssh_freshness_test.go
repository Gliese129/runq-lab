package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/logfile"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
)

func newFreshnessSSHBackend(t *testing.T, st *store.Store, submitTemplate string) *SSHBackend {
	t.Helper()
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{
			Name: "hpc", SubmitTemplate: submitTemplate,
			SubmitIDRegex: `job ([0-9]+)`, MaxInflight: 1,
		},
		Store: st,
		FS:    rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	return be
}

func TestSSHListObservationFailureMarksReturnedSnapshotStale(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{
			Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `([0-9]+)`,
			StatusTemplate: "exit 17", MaxInflight: 1,
		},
		Store: st,
		FS:    rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	ctx := context.Background()
	if _, err := st.DB().ExecContext(ctx,
		`INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFlowRun(ctx, store.FlowRun{
		ID: "job-read-failure", ProjectName: "p", Status: "running", TotalRuns: 1,
		Target: "hpc", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertRun(ctx, &store.Run{
		ID: "task-read-failure", FlowRunID: "job-read-failure", ProjectName: "p",
		Command: "true", ParamsJSON: "{}", Status: "running", ExternalID: "42",
		Target: "hpc", TargetGeneration: be.Generation(), TaskDir: t.TempDir(),
		EnqueuedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	be.recordTasksSync(nil)
	jobs, err := be.ListFlowRuns(ctx, "")
	if err != nil || len(jobs) != 1 {
		t.Fatalf("best-effort list jobs = %+v, err %v", jobs, err)
	}
	row, err := st.GetSyncState(ctx, "hpc", be.tasksSyncResource())
	if err != nil {
		t.Fatal(err)
	}
	if row == nil || row.LastError == "" {
		t.Fatalf("sync state = %+v, want synchronous observation failure", row)
	}
	if _, stale := be.SyncInfo(ctx); !stale {
		t.Fatal("failed list observation returned data labeled fresh")
	}
}

func TestMultiListObservationFailureMarksReturnedSnapshotStale(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{
			Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `([0-9]+)`,
			StatusTemplate: "exit 17", MaxInflight: 1,
		},
		Store: st,
		FS:    rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	ctx := context.Background()
	if _, err := st.DB().ExecContext(ctx,
		`INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFlowRun(ctx, store.FlowRun{
		ID: "job-multi-read-failure", ProjectName: "p", Status: "running", TotalRuns: 1,
		Target: "hpc", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertRun(ctx, &store.Run{
		ID: "task-multi-read-failure", FlowRunID: "job-multi-read-failure", ProjectName: "p",
		Command: "true", ParamsJSON: "{}", Status: "running", ExternalID: "42",
		Target: "hpc", TargetGeneration: be.Generation(), TaskDir: t.TempDir(),
		EnqueuedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	m, err := NewMultiBackend(map[string]Backend{"hpc": be}, st, "hpc")
	if err != nil {
		t.Fatal(err)
	}
	be.recordTasksSync(nil)
	jobs, err := m.ListFlowRuns(ctx, "")
	if err != nil || len(jobs) != 1 {
		t.Fatalf("best-effort multi list jobs = %+v, err %v", jobs, err)
	}
	row, err := st.GetSyncState(ctx, "hpc", be.tasksSyncResource())
	if err != nil {
		t.Fatal(err)
	}
	if row == nil || row.LastError != "" {
		t.Fatalf("sync state = %+v, want unchanged last successful observation", row)
	}
	if _, stale, known := m.SyncInfo(ctx, "hpc"); !known || stale {
		t.Fatalf("multi list freshness known/stale = %t/%t, want true/false", known, stale)
	}
}

func TestSSHSyncStateIsGenerationSpecific(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	active := newFreshnessSSHBackend(t, st, "new-submit {{run_sh}}")
	retiring := newFreshnessSSHBackend(t, st, "old-submit {{run_sh}}")
	if active.tasksSyncResource() == retiring.tasksSyncResource() {
		t.Fatalf("different generations share sync resource %q", active.tasksSyncResource())
	}

	retiringErr := errors.New("old endpoint unavailable")
	retiring.recordTasksSync(retiringErr)
	active.recordTasksSync(nil)
	ctx := context.Background()
	oldState, err := st.GetSyncState(ctx, "hpc", retiring.tasksSyncResource())
	if err != nil {
		t.Fatal(err)
	}
	newState, err := st.GetSyncState(ctx, "hpc", active.tasksSyncResource())
	if err != nil {
		t.Fatal(err)
	}
	if oldState == nil || oldState.LastError != retiringErr.Error() {
		t.Fatalf("retiring sync state = %+v, want preserved failure", oldState)
	}
	if newState == nil || newState.LastError != "" || newState.LastSuccess == 0 {
		t.Fatalf("active sync state = %+v, want independent success", newState)
	}
}

func TestSSHForcedSyncUsesSchedulerOutcomeWhenMarkersDisabled(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be := newFreshnessSSHBackend(t, st, "submit {{run_sh}}")
	be.recordTasksSync(errors.New("previous failure"))

	// With neither done_dir nor workspace configured, marker detection is
	// disabled. The empty scheduler/status pass succeeds and must determine
	// the forced-pass outcome instead of persisting the marker sentinel.
	be.forcedSync(context.Background())
	row, err := st.GetSyncState(context.Background(), "hpc", be.tasksSyncResource())
	if err != nil {
		t.Fatal(err)
	}
	if row == nil || row.LastError != "" || row.LastSuccess == 0 {
		t.Fatalf("forced sync state = %+v, want scheduler-derived success", row)
	}
}

// A pass already in progress cannot satisfy a refresh requested after it began.
func TestRefreshWaitsForItsOwnIssuedCycle(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	b := newFreshnessSSHBackend(t, st, "true")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan *RefreshReceipt, 1)
	go func() { receipt, _ := b.ForceRefresh(ctx); done <- receipt }()
	select {
	case <-b.nudgeCh:
	case <-ctx.Done():
		t.Fatal("refresh not issued")
	}
	b.syncMu.Lock()
	ticket := b.syncIssued
	b.syncMu.Unlock()
	b.completeSyncCycle(ticket - 1)
	select {
	case <-done:
		t.Fatal("old pass completed a newer request")
	case <-time.After(20 * time.Millisecond):
	}
	b.completeSyncCycle(ticket)
	select {
	case receipt := <-done:
		if receipt == nil || !receipt.Refreshed {
			t.Fatalf("new pass failed: %+v", receipt)
		}
	case <-ctx.Done():
		t.Fatal("new pass did not wake waiter")
	}
}

// A read of soft-stale data nudges the sensor only when the lane has not
// tried lately: during an outage the lane keeps failing on its own cadence,
// and readers (any number of `runq wait`s) must not add forced passes.
func TestSyncInfoNudgesOnlyALaneThatHasNotTriedLately(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	be := newFreshnessSSHBackend(t, st, "submit {{run_sh}}")
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "jb1", ProjectName: "p", Status: "running", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertRun(ctx, &store.Run{ID: "tk1", FlowRunID: "jb1", ProjectName: "p", Command: "true", ParamsJSON: "{}",
		Status: "running", ExternalID: "42", Target: "hpc", TargetGeneration: be.Generation(), TaskDir: t.TempDir(), EnqueuedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	be.recordTasksSync(errors.New("ssh: connect timed out"))
	set := func(success, attempt time.Duration) {
		now := time.Now()
		if _, err := st.DB().ExecContext(ctx, `UPDATE sync_state SET last_success = ?, last_attempt = ? WHERE target = 'hpc'`,
			now.Add(-success).Unix(), now.Add(-attempt).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	drained := func() bool {
		select {
		case <-be.nudgeCh:
			return true
		default:
			return false
		}
	}

	set(time.Hour, 10*time.Second) // offline an hour, last try 10s ago
	for range 20 {
		be.SyncInfo(ctx)
	}
	if drained() {
		t.Fatal("reads nudged a lane that is already retrying")
	}
	set(time.Hour, 10*time.Minute) // stale and nobody tried for 10 minutes
	be.SyncInfo(ctx)
	if !drained() {
		t.Fatal("a stale lane that stopped trying was not nudged")
	}
}

// Two signs that the store is behind ask for a pass at once: contact coming
// back after failed passes, and output in the log of a run still queued.
func TestSignsOfBeingBehindAskForAPass(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	be := newFreshnessSSHBackend(t, st, "submit {{run_sh}}")
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "fr1", ProjectName: "p", Status: "pending", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "tk1.log")
	if err := st.InsertRun(ctx, &store.Run{ID: "tk1", FlowRunID: "fr1", ProjectName: "p", Command: "true", ParamsJSON: "{}", LogPath: log,
		Status: "pending", ExternalID: "42", Target: "hpc", TargetGeneration: be.Generation(), TaskDir: t.TempDir(), EnqueuedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	asked := func() bool {
		select {
		case <-be.nudgeCh:
			return true
		default:
			return false
		}
	}

	be.recordTasksSync(nil)
	be.RecordContactOK()
	if asked() {
		t.Fatal("contact with a lane that is up to date asked for a pass")
	}
	be.recordTasksSync(errors.New("ssh: no route to host"))
	be.RecordContactOK()
	if !asked() {
		t.Fatal("contact after a failed pass asked for nothing")
	}
	be.RecordContactOK()
	if asked() {
		t.Fatal("a flapping connection asked twice within the floor")
	}

	be.lastCatchUp = time.Time{}
	if _, err := be.TaskLogPage(ctx, "tk1", logfile.PageRequest{Tail: true, MaxBytes: 1024}); err != nil {
		t.Fatal(err)
	}
	if asked() {
		t.Fatal("an empty log asked for a pass")
	}
	if err := os.WriteFile(log, []byte("started\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := be.TaskLogPage(ctx, "tk1", logfile.PageRequest{Tail: true, MaxBytes: 1024}); err != nil {
		t.Fatal(err)
	}
	if !asked() {
		t.Fatal("output of a queued run asked for nothing")
	}
}
