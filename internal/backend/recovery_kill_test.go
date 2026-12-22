package backend

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/logfile"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/store"
)

func TestSSHRestoreNeverResubmitsDurableSubmittingAttempt(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{
			Name: "hpc", SubmitTemplate: "submit {{run_sh}}",
			SubmitIDRegex: `job ([0-9]+)`, MaxInflight: 1,
		},
		Store: st,
		FS:    rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatalf("new SSH backend: %v", err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.ImportFlowRun(ctx, store.FlowRun{
		ID: "job-submitting", ProjectName: "p",
		Status: "running", TotalRuns: 3, Target: "hpc", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if err := st.InsertRun(ctx, &store.Run{
		ID: "task-submitting", FlowRunID: "job-submitting", ProjectName: "p",
		Command: "true", ParamsJSON: "{}", Status: "submitting",
		Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now(),
	}); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	for _, row := range []store.Run{
		{ID: "reserved-submitting", Status: "submitting"},
		{ID: "reserved-queued", Status: "pending", ExternalID: "scheduler-42"},
	} {
		row.FlowRunID, row.ProjectName, row.Command, row.ParamsJSON = "job-submitting", "p", "true", "{}"
		row.Target, row.TargetGeneration = "hpc", be.Generation()
		row.MaxInflightExempt = true
		row.EnqueuedAt = time.Now()
		if err := st.InsertRun(ctx, &row); err != nil {
			t.Fatalf("insert reserved task: %v", err)
		}
	}

	if err := be.restoreLane(ctx); err != nil {
		t.Fatalf("restore lane: %v", err)
	}

	row, err := st.GetRun(ctx, "task-submitting")
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if row.Status != "unknown" || row.StatusSource != "submit" {
		t.Fatalf("recovered status/source = %q/%q, want unknown/submit", row.Status, row.StatusSource)
	}
	if !strings.Contains(row.FailureDetail, "submission was in flight") {
		t.Fatalf("recovery evidence missing: %q", row.FailureDetail)
	}
	queued := be.queue.Get(row.ID)
	if queued == nil || queued.Status != scheduler.StatusUnknown {
		t.Fatalf("recovered attempt became launchable: %+v", queued)
	}
	if be.pool.FreeCount() != 0 {
		t.Fatalf("free regular slots = %d, want only the ordinary attempt to hold a slot", be.pool.FreeCount())
	}
	for id, status := range map[string]scheduler.TaskStatus{
		"reserved-submitting": scheduler.StatusUnknown,
		"reserved-queued":     scheduler.StatusRunning,
	} {
		task := be.queue.Get(id)
		if task == nil || task.Status != status || !task.MaxInflightExempt {
			t.Fatalf("recovered reserved attempt %s = %+v, want %s and slot exemption", id, task, status)
		}
	}
}

func TestSSHRestoreFailsClosedWhenStoreIsUnreadable(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `job ([0-9]+)`},
		Store:  st,
		FS:     rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatalf("new SSH backend: %v", err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	if err := be.restoreLane(context.Background()); err == nil {
		t.Fatal("restore succeeded with an unreadable durable store")
	}
	if be.queue.Len() != 0 {
		t.Fatalf("failed restore published %d queue entries", be.queue.Len())
	}
}

func TestSSHRestoreReinstatesPausedDispatchGate(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `job ([0-9]+)`},
		Store:  st,
		FS:     rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "job-paused", ProjectName: "p", Status: "paused", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertRun(ctx, &store.Run{ID: "task-paused", FlowRunID: "job-paused", ProjectName: "p", Command: "true", ParamsJSON: "{}", Status: "pending", Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := be.restoreLane(ctx); err != nil {
		t.Fatalf("restore lane: %v", err)
	}
	if !be.sched.IsJobPaused("job-paused") {
		t.Fatal("paused job dispatch gate was not restored")
	}
}

func TestSSHRestorePreservesPendingExternalKillForReplay(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `job ([0-9]+)`, MaxInflight: 1},
		Store:  st,
		FS:     rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.ImportFlowRun(ctx, store.FlowRun{
		ID: "job-external-kill", ProjectName: "p",
		Status: "running", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	row := &store.Run{
		ID: "task-external-kill", FlowRunID: "job-external-kill", ProjectName: "p",
		Command: "true", ParamsJSON: "{}", Status: "pending",
		ExternalID: "scheduler-42", KillRequested: true,
		Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now(),
	}
	if err := st.InsertRun(ctx, row); err != nil {
		t.Fatal(err)
	}

	if err := be.restoreLane(ctx); err != nil {
		t.Fatalf("restore lane: %v", err)
	}
	restored, err := st.GetRun(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Status != "pending" || restored.ExternalID != row.ExternalID || !restored.KillRequested {
		t.Fatalf("durable task after recovery = %+v, want pending external work with kill intent", restored)
	}
	if queued := be.queue.Get(row.ID); queued == nil || queued.Status != scheduler.StatusRunning {
		t.Fatalf("queue did not restore external ownership: %+v", queued)
	}
	if be.pool.FreeCount() != 0 {
		t.Fatal("external work did not retain its submission slot")
	}

	// The restored in-memory kill flag must still win at the next verdict.
	be.sched.FinishTask(be.queue.Get(row.ID), scheduler.StatusFailed, map[string]any{"status_source": "probe"})
	settled, err := st.GetRun(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if settled.Status != "killed" {
		t.Fatalf("restored kill intent settled as %q, want killed", settled.Status)
	}
}

func TestSSHKillJobClearsPausedDispatchGate(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `job ([0-9]+)`},
		Store:  st,
		FS:     rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "job-paused-kill", ProjectName: "p", Status: "paused", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	row := &store.Run{ID: "task-paused-kill", FlowRunID: "job-paused-kill", ProjectName: "p", Command: "true", ParamsJSON: "{}", Status: "pending", TaskDir: t.TempDir(), Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now()}
	if err := st.InsertRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	be.queue.Push(TaskRowToSchedulerTask(row))
	be.sched.PauseJob(row.FlowRunID)

	if err := be.KillFlowRun(ctx, row.FlowRunID); err != nil {
		t.Fatalf("kill paused job: %v", err)
	}
	if be.sched.IsJobPaused(row.FlowRunID) {
		t.Fatal("whole-job kill retained the paused dispatch gate")
	}
	job, err := st.GetFlowRun(ctx, row.FlowRunID)
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || job.Status != "killed" {
		t.Fatalf("job after kill = %+v, want killed", job)
	}
}

func TestSSHKillJobSettlesUnknownAttemptWithoutExternalID(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{
			Name: "hpc", SubmitTemplate: "submit {{run_sh}}",
			SubmitIDRegex: `job ([0-9]+)`, MaxInflight: 1,
		},
		Store: st,
		FS:    rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatalf("new SSH backend: %v", err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.ImportFlowRun(ctx, store.FlowRun{
		ID: "job-unknown", ProjectName: "p",
		Status: "running", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	row := &store.Run{
		ID: "task-unknown", FlowRunID: "job-unknown", ProjectName: "p",
		Command: "true", ParamsJSON: "{}", Status: "unknown",
		StatusSource: "submit", TaskDir: t.TempDir(), Target: "hpc",
		TargetGeneration: be.Generation(), EnqueuedAt: time.Now(),
	}
	if err := st.InsertRun(ctx, row); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	queued := TaskRowToSchedulerTask(row)
	queued.Status = scheduler.StatusUnknown
	be.queue.Restore(queued)
	be.pool.Reserve(row.ID)

	if err := be.KillFlowRun(ctx, row.FlowRunID); err != nil {
		t.Fatalf("kill job: %v", err)
	}
	be.replayKillIntents(ctx)
	got, err := st.GetRun(ctx, row.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if got.Status != "killed" || got.StatusSource != "runq" {
		t.Fatalf("unknown task after whole-job kill = %q/%q, want killed/runq", got.Status, got.StatusSource)
	}
	if be.pool.FreeCount() != 1 {
		t.Fatal("whole-job kill did not release the unknown attempt's slot")
	}
}

// A blocked scheduler call must not hold up the HTTP request or consume the
// rest of the experiment's cancellation budget.
func TestSSHKillJobAcknowledgesBeforeSchedulerAndDrainsBatch(t *testing.T) {
	t.Setenv("RUNQ_DATA_DIR", t.TempDir())
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const count = 64
	fsys := &blockedKillFS{
		FS: rfs.NewLocalFS(), started: make(chan struct{}), release: make(chan struct{}),
	}
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}",
			SubmitIDRegex: `job ([0-9]+)`, KillTemplate: "qdel {{ext_id}}", MaxInflight: count},
		Store: st, FS: fsys,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	jobID := "job-bulk-kill"
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: jobID, ProjectName: "p", Status: "running", TotalRuns: count, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	for i := range count {
		if err := st.InsertRun(ctx, &store.Run{
			ID: fmt.Sprintf("task-%d", i), FlowRunID: jobID, ProjectName: "p", Command: "true",
			ParamsJSON: "{}", Status: "pending", ExternalID: fmt.Sprint(i + 1),
			Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now().Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := be.Start(ctx); err != nil {
		t.Fatal(err)
	}
	request, cancelRequest := context.WithTimeout(ctx, 2*time.Second)
	defer cancelRequest()
	if err := be.KillFlowRun(request, jobID); err != nil {
		t.Fatalf("request kill: %v", err)
	}
	cancelRequest()
	select {
	case <-fsys.started:
	case <-time.After(3 * time.Second):
		t.Fatal("fresh cancellation did not wake the worker")
	}
	pending, err := st.CountRuns(ctx, store.RunFilter{FlowRunID: jobID, KillRequested: true, Status: "pending"})
	if err != nil || pending != count {
		t.Fatalf("pending cancellations %d, err %v, want %d", pending, err, count)
	}
	close(fsys.release)
	// Room for a slow machine, and still under killRetryInterval: the first
	// pass must get past the interrupted one by itself.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		killed, err := st.CountRuns(ctx, store.RunFilter{FlowRunID: jobID, Status: "killed"})
		if err != nil {
			t.Fatal(err)
		}
		if killed == count-1 {
			row, err := st.GetRun(ctx, "task-0")
			if err != nil || row == nil || !row.KillRequested || row.Status != "pending" {
				t.Fatalf("unconfirmed cancellation: %+v, %v", row, err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("one interrupted qdel prevented the remaining versions from being cancelled")
}

type blockedKillFS struct {
	rfs.FS
	started chan struct{}
	release chan struct{}
	start   sync.Once
}

func (f *blockedKillFS) ReadFile(string) ([]byte, error) { return nil, fs.ErrPermission }

func (f *blockedKillFS) Exec(ctx context.Context, command string, args ...string) ([]byte, []byte, int, error) {
	if command != "sh" || len(args) != 2 || !strings.HasPrefix(args[1], "qdel ") {
		return nil, nil, -1, fmt.Errorf("unexpected command: %s %v", command, args)
	}
	if args[1] == "qdel '1'" {
		f.start.Do(func() { close(f.started) })
		select {
		case <-f.release:
		case <-ctx.Done():
		}
		return nil, nil, -1, context.DeadlineExceeded
	}
	return nil, nil, 0, nil
}

func TestSSHOwnershipAfterAddressChange(t *testing.T) {
	t.Run("fallback address with a host key alias", func(t *testing.T) {
		testSSHOwnershipAfterAddressChange(t, "hostname 64:ff9b::c000:207\nhostkeyalias login.example.org", nil)
	})
	t.Run("direct connection with a configured fallback", func(t *testing.T) {
		cfg := &config.GlobalConfig{SSHFilesystemAliases: map[string][]string{
			"login.example.org": {"64:ff9b::c000:207"},
		}}
		testSSHOwnershipAfterAddressChange(t, "hostname login.example.org", cfg)
	})
}

func testSSHOwnershipAfterAddressChange(t *testing.T, sshHostConfig string, cfg *config.GlobalConfig) {
	t.Helper()
	t.Setenv("RUNQ_DATA_DIR", t.TempDir())
	t.Setenv("RUNQ_TEST_SSH_HOST_CONFIG", sshHostConfig)
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "ssh"), []byte(`#!/bin/sh
test "$1" = -G || exit 1
printf '%s\n' 'user me' 'port 22' "$RUNQ_TEST_SSH_HOST_CONFIG"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{
			Name: "hpc", SSH: &config.SSHTargetConfig{Host: "hpc-login"},
			SubmitTemplate: "submit {{run_sh}}", KillTemplate: "test {{ext_id}} -lt 43",
		},
		Store:     st,
		FS:        rfs.NewLocalFS(),
		GlobalCfg: cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	m, err := NewMultiBackend(map[string]Backend{"hpc": be}, st, "hpc")
	if err != nil {
		t.Fatal(err)
	}
	const jobID = "job-address-change"
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: jobID, ProjectName: "p", Status: "pending", TotalRuns: 4, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	for _, row := range []store.Run{
		{ID: "before-address-change", Location: "ssh:me@login.example.org:22", ExternalID: "41"},
		{ID: "old-address-stamp", Location: "ssh:me@64:ff9b::c000:207:22", ExternalID: "42"},
		{ID: "other-host", Location: "ssh:me@other.example.org:22", ExternalID: "43"},
		{ID: "other-port", Location: "ssh:me@64:ff9b::c000:207:2222", ExternalID: "44"},
	} {
		row.FlowRunID, row.ProjectName, row.Command, row.ParamsJSON = jobID, "p", "true", "{}"
		row.Target, row.TargetGeneration = "hpc", be.Generation()
		row.Status, row.EnqueuedAt, row.TaskDir = "pending", time.Now(), t.TempDir()
		row.LogPath = filepath.Join(row.TaskDir, "stdout.log")
		if err := st.InsertRun(ctx, &row); err != nil {
			t.Fatal(err)
		}
	}
	if err := be.restoreLane(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"other-host", "other-port"} {
		if err := m.KillTask(ctx, id); err == nil {
			t.Fatalf("kill accepted %s", id)
		}
		if _, err := m.TaskLogPage(ctx, id, logfile.PageRequest{Tail: true}); err == nil {
			t.Fatalf("log read accepted %s", id)
		}
	}
	for _, id := range []string{"before-address-change", "old-address-stamp"} {
		if page, err := m.TaskLogPage(ctx, id, logfile.PageRequest{Tail: true}); err != nil || page == nil || len(page.Lines) != 0 {
			t.Fatalf("log for pending task %s = %+v, %v", id, page, err)
		}
		if points, err := m.TaskMetrics(ctx, id, 0); err != nil || len(points) != 0 {
			t.Fatalf("metrics for pending task %s = %+v, %v", id, points, err)
		}
		if err := m.KillTask(ctx, id); err != nil {
			t.Fatalf("request kill for %s: %v", id, err)
		}
	}
	be.replayKillIntents(ctx)
	for id, status := range map[string]string{
		"before-address-change": "killed", "old-address-stamp": "killed",
		"other-host": "pending", "other-port": "pending",
	} {
		row, err := st.GetRun(ctx, id)
		if err != nil || row == nil || row.Status != status || row.KillRequested {
			t.Fatalf("%s after kill replay = %+v, %v; want %s without a kill intent", id, row, err, status)
		}
	}
}

func TestSSHKillTaskReportsPersistenceFailure(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `job ([0-9]+)`},
		Store:  st,
		FS:     rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "job-kill-fail", ProjectName: "p", Status: "pending", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	row := &store.Run{ID: "task-kill-fail", FlowRunID: "job-kill-fail", ProjectName: "p", Command: "true", ParamsJSON: "{}", Status: "pending", TaskDir: t.TempDir(), Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now()}
	if err := st.InsertRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	be.queue.Push(TaskRowToSchedulerTask(row))
	if _, err := st.DB().Exec(`
		CREATE TRIGGER reject_killed_update
		BEFORE UPDATE OF status ON runs
		WHEN NEW.status = 'killed'
		BEGIN SELECT RAISE(ABORT, 'injected killed persistence failure'); END`); err != nil {
		t.Fatal(err)
	}

	if err := be.KillTask(ctx, row.ID); err == nil {
		t.Fatal("kill acknowledged despite rejected durable transition")
	}
	got, err := st.GetRun(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "pending" {
		t.Fatalf("failed kill changed durable status to %q", got.Status)
	}
	if qt := be.queue.Get(row.ID); qt == nil || qt.Status != scheduler.StatusPending {
		t.Fatalf("failed kill changed queue state: %+v", qt)
	}
}

func TestSSHRestoreReplaysDurableKillIntentIntoLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `job ([0-9]+)`, MaxInflight: 1},
		Store:  st,
		FS:     rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "job-kill-recover", ProjectName: "p", Status: "running", TotalRuns: 1, Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	row := &store.Run{ID: "task-kill-recover", FlowRunID: "job-kill-recover", ProjectName: "p", Command: "true", ParamsJSON: "{}", Status: "running", KillRequested: true, ExternalID: "external-1", TaskDir: t.TempDir(), Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now()}
	if err := st.InsertRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	if err := be.restoreLane(ctx); err != nil {
		t.Fatalf("restore lane: %v", err)
	}
	queued := be.queue.Get(row.ID)
	if queued == nil || queued.Status != scheduler.StatusRunning {
		t.Fatalf("restored queue entry = %+v", queued)
	}
	be.sched.FinishTask(queued, scheduler.StatusFailed, map[string]any{"status_source": "probe"})
	got, err := st.GetRun(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "killed" || got.KillRequested {
		t.Fatalf("restored kill intent settled as status=%q kill_requested=%v", got.Status, got.KillRequested)
	}
}

// A lane leaves the runs a cancel keeps for another flow run.
func TestKillFlowRunLeavesKeptRuns(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", KillTemplate: "true {{ext_id}}"},
		Store:  st, FS: rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	for id, fr := range map[string]string{"tk-train": "fr-a", "tk-eval": "fr-b"} {
		if err := st.ImportFlowRun(ctx, store.FlowRun{ID: fr, ProjectName: "p", Status: "running", Target: "hpc", CreatedAt: time.Now()}, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertRun(ctx, &store.Run{ID: id, FlowRunID: fr, ProjectName: "p", Command: "true", ParamsJSON: "{}", Status: "running",
			ExternalID: "7", Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB().Exec(`INSERT INTO flow_run_members (flow_run_id, run_id, step, role) VALUES ('fr-b', 'tk-train', '', 'reused')`); err != nil {
		t.Fatal(err)
	}
	if err := st.KeepShared(ctx, "fr-b", true); err != nil {
		t.Fatal(err)
	}
	if err := be.KillFlowRun(ctx, "fr-b"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"tk-train": false, "tk-eval": true} {
		row, err := st.GetRun(ctx, id)
		if err != nil || row.KillRequested != want {
			t.Errorf("%s kill requested = %+v (%v), want %v", id, row, err, want)
		}
	}
}
