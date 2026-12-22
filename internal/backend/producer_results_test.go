package backend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/views"
)

// producerHarness is a lane on the local filesystem with two finished runs
// of one table: tk-new an hour ago (so short that runq never saw it start),
// tk-old a year ago.
func producerHarness(t *testing.T) (*SSHBackend, *store.Store, map[string]string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lane, err := NewSSHBackend(SSHBackendConfig{Target: config.TargetConfig{Name: "hpc", SubmitTemplate: "submit {{run_sh}}"}, Store: st, FS: rfs.NewLocalFS()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lane.Close() })
	root := t.TempDir()
	dirs := map[string]string{}
	for id, ended := range map[string]time.Time{"tk-new": time.Now().Add(-time.Hour), "tk-old": time.Now().AddDate(-1, 0, 0)} {
		dirs[id] = filepath.Join(root, "fr-a", id)
		if err := os.MkdirAll(dirs[id], 0o755); err != nil {
			t.Fatal(err)
		}
		queued := ended.Add(-time.Minute)
		var started *time.Time
		if id == "tk-old" {
			started = &queued
		}
		if err := st.InsertRun(ctx, &store.Run{ID: id, FlowRunID: "fr-a", ProjectName: "p", Command: "true", ParamsJSON: `{"lr":0.1}`,
			Status: "success", Target: "hpc", TargetGeneration: lane.Generation(), TaskDir: dirs[id], EnqueuedAt: queued, StartedAt: started, FinishedAt: &ended}); err != nil {
			t.Fatal(err)
		}
	}
	intoTable(t, st, "ex-a", "tk-new", "tk-old")
	return lane, st, dirs
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// accOf is what the table's results say, by source.
func accOf(t *testing.T, st *store.Store) map[string]float64 {
	t.Helper()
	in, err := st.ViewInput(context.Background(), views.Spec{Project: "p"}, []string{"ex-a"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, r := range in.Records {
		out[r.SourceID], _ = r.Metrics["acc"].(float64)
	}
	return out
}

func TestProducerResultsReachTheTable(t *testing.T) {
	lane, st, dirs := producerHarness(t)
	ctx := context.Background()
	line := func(acc float64) string {
		return fmt.Sprintf(`{"ts":10,"section":"math","axes":{},"metrics":{"acc":%v}}`+"\n", acc)
	}
	appendFile(t, filepath.Join(dirs["tk-new"], "results.score.jsonl"), line(0.5))
	appendFile(t, filepath.Join(dirs["tk-new"], "results.bad name.jsonl"), line(9))
	appendFile(t, filepath.Join(dirs["tk-old"], "results.score.jsonl"), line(0.1))
	if err := os.MkdirAll(filepath.Join(filepath.Dir(dirs["tk-new"]), "tk-stray"), 0o755); err != nil {
		t.Fatal(err)
	}
	appendFile(t, filepath.Join(filepath.Dir(dirs["tk-new"]), "tk-stray", "results.score.jsonl"), line(7))

	// The background pass reads recent runs; nothing else is let in.
	if err := lane.scanRecentProducers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := accOf(t, st); len(got) != 1 || got["tk-new@score"] != 0.5 {
		t.Fatalf("after the background pass: %v", got)
	}
	// A grown file adds what is new; a half-written line waits.
	appendFile(t, filepath.Join(dirs["tk-new"], "results.score.jsonl"), line(0.75)+`{"ts":11,`)
	// Asking for the flow run covers its old runs too.
	if err := lane.scanProducers(ctx, store.RunFilter{FlowRunID: "fr-a"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := accOf(t, st); len(got) != 2 || got["tk-new@score"] != 0.75 || got["tk-old@score"] != 0.1 {
		t.Fatalf("after the asked-for pass: %v", got)
	}
}
