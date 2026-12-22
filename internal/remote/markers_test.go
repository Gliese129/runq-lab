package remote

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
)

type readDirErrorFS struct {
	*rfs.LocalFS
	err error
}

func (f *readDirErrorFS) ReadDir(string) ([]fs.DirEntry, error) {
	return nil, f.err
}

func TestScanDoneMarkersPropagatesReadDirFailure(t *testing.T) {
	want := errors.New("injected marker transport failure")
	b := &Backend{
		Cfg: &config.TargetConfig{Name: "lab", DoneDir: "/remote/.runq-done"},
		FS:  &readDirErrorFS{LocalFS: rfs.NewLocalFS(), err: want},
	}

	err := b.ScanDoneMarkers(context.Background())
	if !errors.Is(err, want) {
		t.Fatalf("ScanDoneMarkers error = %v, want wrapped %v", err, want)
	}
}

func TestScanDoneMarkersDisabledIsNotSuccessfulObservation(t *testing.T) {
	b := &Backend{
		Cfg: &config.TargetConfig{Name: "lab"},
		FS:  rfs.NewLocalFS(),
	}

	err := b.ScanDoneMarkers(context.Background())
	if !errors.Is(err, ErrMarkerDetectionDisabled) {
		t.Fatalf("ScanDoneMarkers error = %v, want %v", err, ErrMarkerDetectionDisabled)
	}
	if at, _, _ := b.LastContact(); !at.IsZero() {
		t.Fatalf("disabled marker detection recorded contact at %v", at)
	}
}

func TestScanDoneMarkersPropagatesOwnershipLookupFailure(t *testing.T) {
	doneDir := t.TempDir()
	markerID := "task-with-failed-lookup"
	if err := os.WriteFile(filepath.Join(doneDir, markerID), nil, 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := &Backend{
		Cfg:   &config.TargetConfig{Name: "lab", DoneDir: doneDir},
		Store: s,
		FS:    rfs.NewLocalFS(),
	}

	err = b.ScanDoneMarkers(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ScanDoneMarkers error = %v, want wrapped context cancellation", err)
	}
	if !strings.Contains(err.Error(), markerID) {
		t.Fatalf("ScanDoneMarkers error = %q, want marker id", err)
	}
}

func TestScanDoneMarkersFinalIngestsShortTask(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	taskDir := t.TempDir()
	_, taskID := seedTask(t, st, taskDir, "running", SourceScheduler)
	writeFile(t, filepath.Join(taskDir, statusFileName),
		`{"status":"success","exit_code":0,"finished_at":1730000000}`)
	writeFile(t, filepath.Join(taskDir, "results.jsonl"),
		"{\"ts\":1,\"axes\":{\"step\":1},\"metrics\":{\"score\":9}}\n")
	doneDir := t.TempDir()
	writeFile(t, filepath.Join(doneDir, taskID), "")
	loaded, err := st.GetRun(ctx, taskID)
	if err != nil || loaded == nil {
		t.Fatalf("GetTask: %v", err)
	}

	b := &Backend{
		Cfg:   &config.TargetConfig{Name: loaded.Target, DoneDir: doneDir},
		Store: st,
		FS:    rfs.NewLocalFS(),
	}
	if err := b.ScanDoneMarkers(ctx); err != nil {
		t.Fatalf("ScanDoneMarkers: %v", err)
	}
	rows, err := st.RunResultRecords(ctx, taskID)
	if err != nil {
		t.Fatalf("ListResultRecords: %v", err)
	}
	if len(rows) != 1 || rows[0].MetricsJSON != `{"score":9}` {
		mark, markErr := st.GetFileIngestMark(ctx, taskID, store.IngestFileResults)
		t.Fatalf("short task results were not ingested before completion: rows=%+v mark=%+v markErr=%v", rows, mark, markErr)
	}
	got, err := st.GetRun(ctx, taskID)
	if err != nil || got == nil || got.Status != "success" {
		t.Fatalf("completed task = %#v, %v; want success", got, err)
	}
	if _, err := os.Stat(filepath.Join(doneDir, taskID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("settled marker still exists: %v", err)
	}
}

func TestHasInFlightIsGenerationScoped(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.ImportFlowRun(ctx, store.FlowRun{
		ID: "job", ProjectName: "project", Status: "running",
		TotalRuns: 1, Target: "lab", CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertRun(ctx, &store.Run{
		ID: "task", FlowRunID: "job", ProjectName: "project", Command: "true",
		ParamsJSON: "{}", Status: "pending", ExternalID: "external-1",
		Target: "lab", TargetGeneration: "old", EnqueuedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertRetiredGeneration(ctx, &store.TargetGenerationRow{
		Target: "lab", Generation: "old", ConfigJSON: "{}", Reason: "changed", RetiredAt: time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	activeScope := store.NewLaneScope("lab", "new")
	active := &Backend{Cfg: &config.TargetConfig{Name: "lab"}, Store: s, Scope: activeScope}
	if got, err := active.HasInFlight(ctx); err != nil || got {
		t.Fatalf("active lane HasInFlight = %v, %v; want false", got, err)
	}

	retiringScope := store.NewLaneScope("lab", "old")
	retiringScope.MarkRetiring()
	retiring := &Backend{Cfg: &config.TargetConfig{Name: "lab"}, Store: s, Scope: retiringScope}
	if got, err := retiring.HasInFlight(ctx); err != nil || !got {
		t.Fatalf("retiring lane HasInFlight = %v, %v; want true", got, err)
	}
}

func TestTerminalExternalIDDoesNotKeepSensorAwake(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.ImportFlowRun(ctx, store.FlowRun{ID: "done", ProjectName: "project", Status: "success", Target: "lab", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.InsertRun(ctx, &store.Run{ID: "done-1", FlowRunID: "done", ProjectName: "project", Command: "true", ParamsJSON: "{}", Status: "success", ExternalID: "external-1", Target: "lab", EnqueuedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	b := &Backend{Cfg: &config.TargetConfig{Name: "lab"}, Store: s}
	if active, err := b.HasInFlight(ctx); err != nil || active {
		t.Fatalf("terminal external ID caused background polling: %v %v", active, err)
	}
}

// A queued run whose log appeared has begun: its status file says so and the
// scheduler is not asked. One with no log yet stays queued.
func TestScanStartedNoticesALogWithoutAskingTheScheduler(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "fr-1", ProjectName: "p", Status: "pending", TotalRuns: 2, Target: "lab", CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, id := range []string{"tk-1", "tk-2"} {
		if err := os.MkdirAll(filepath.Join(dir, id), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertRun(ctx, &store.Run{ID: id, FlowRunID: "fr-1", ProjectName: "p", Command: "c", ParamsJSON: "{}", Status: "pending",
			StatusSource: SourceScheduler, ExternalID: "5" + id[3:], Target: "lab", TaskDir: filepath.Join(dir, id),
			LogPath: filepath.Join(dir, id+".log"), EnqueuedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	asked := 0
	b := &Backend{Cfg: &config.TargetConfig{Name: "lab", StatusTemplate: "qstat {{ext_id}}"}, Store: st,
		FS: newTestFSFromRunner(func(_ context.Context, cmd string) (string, error) {
			if strings.Contains(cmd, "qstat") {
				asked++
			}
			return "", nil
		})}
	status := func(id string) string {
		r, err := st.GetRun(ctx, id)
		if err != nil || r == nil {
			t.Fatalf("run %s: %v", id, err)
		}
		return r.Status
	}
	if err := b.ScanStarted(ctx); err != nil {
		t.Fatal(err)
	}
	if status("tk-1") != "pending" {
		t.Fatal("a run without a log was moved")
	}
	for p, text := range map[string]string{filepath.Join(dir, "tk-1.log"): "hello\n", filepath.Join(dir, "tk-1", statusFileName): `{"status":"running"}`} {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.ScanStarted(ctx); err != nil {
		t.Fatal(err)
	}
	if got := []string{status("tk-1"), status("tk-2")}; got[0] != "running" || got[1] != "pending" {
		t.Fatalf("statuses = %v, want running and pending", got)
	}
	if asked != 0 {
		t.Fatalf("asked the scheduler %d times", asked)
	}
}
