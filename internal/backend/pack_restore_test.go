package backend

import (
	"context"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/store"
)

// A restart in the middle of a pack: its job still holds one slot for the
// runs that are left, and the slot goes back when the last one ends.
func TestRestoreCountsAPackAsOneSubmission(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	be, err := NewSSHBackend(SSHBackendConfig{
		Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}", SubmitIDRegex: `job ([0-9]+)`, MaxInflight: 3},
		Store:  st, FS: rfs.NewLocalFS(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	run := func(id, status, ext string, job int64) {
		t.Helper()
		if err := st.InsertRun(ctx, &store.Run{ID: id, FlowRunID: "fr-1", ProjectName: "p", Command: "true", ParamsJSON: "{}", Status: status,
			ExternalID: ext, SchedJobID: job, Target: "hpc", TargetGeneration: be.Generation(), EnqueuedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	run("out-1", "success", "901", 1) // already over
	run("out-2", "running", "901", 1)
	run("out-3", "pending", "901", 1)
	run("waiting-1", "pending", "", 2)
	run("waiting-2", "pending", "", 2)
	if err := be.restoreLane(ctx); err != nil {
		t.Fatal(err)
	}
	if n := be.pool.FreeCount(); n != 2 {
		t.Fatalf("free slots = %d of 3: one scheduler job is out", n)
	}
	for id, want := range map[string]scheduler.TaskStatus{"out-2": scheduler.StatusRunning, "out-3": scheduler.StatusRunning, "waiting-1": scheduler.StatusPending, "waiting-2": scheduler.StatusPending} {
		if got := be.queue.StatusOf(id); got != want {
			t.Errorf("%s restored as %q, want %q", id, got, want)
		}
	}
	for i, id := range []string{"out-2", "out-3"} {
		if err := be.sched.FinishTaskChecked(be.queue.Get(id), scheduler.StatusSuccess, nil); err != nil {
			t.Fatal(err)
		}
		if n := be.pool.FreeCount(); n != 2+i {
			t.Errorf("free slots after %s = %d, want %d", id, n, 2+i)
		}
	}
}
