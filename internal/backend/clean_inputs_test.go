package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
)

// The preparation run is old enough to clean while both training runs
// are pending. Protect its outputs and checkpoints even for exact IDs.
func TestCleanKeepsPendingInputs(t *testing.T) {
	m, _, st := newDraftHarness(t)
	ctx := context.Background()
	p, err := m.CreateDraft(ctx, DraftRequest{Source: draftFlow})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := m.SubmitDraft(ctx, p.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := st.DB().QueryRow(`SELECT id FROM runs WHERE step = 'prep'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), sub.FlowRunID, id)
	files := []string{filepath.Join(dir, "outputs", "x"), filepath.Join(dir, "checkpoints", "model.pt")}
	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("mock"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	finished := time.Now().Add(-10 * 24 * time.Hour)
	if _, err := st.DB().Exec(`UPDATE runs SET status='success', status_source='wrapper', finished_at=?, task_dir=? WHERE id=?`, finished.Unix(), dir, id); err != nil {
		t.Fatal(err)
	}
	edges, err := st.FlowRunEdges(ctx, sub.FlowRunID)
	if err != nil {
		t.Fatal(err)
	}
	var readers []string
	for _, e := range edges {
		if e[1] == id && e[2] == store.InputRead {
			readers = append(readers, e[0])
		}
	}
	if len(readers) != 2 {
		t.Fatalf("want two pending readers, got %v", readers)
	}
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	for _, checkpoints := range []bool{false, true} {
		for _, opts := range []CleanOptions{{OlderThan: &cutoff, DryRun: true}, {TaskID: id}} {
			opts.Checkpoints = checkpoints
			res, err := PerformClean(ctx, st, nil, opts)
			if err != nil || len(res.Preview) != 0 || len(res.CheckpointJobs) != 0 || res.Tasks != 0 || len(res.Skipped) != 1 {
				t.Fatalf("clean %+v: %+v, %v", opts, res, err)
			}
			for _, reader := range readers {
				if res.Skipped[0].TaskID != id || !strings.Contains(res.Skipped[0].Reason, reader) {
					t.Fatalf("missing reader %s: %+v", reader, res.Skipped)
				}
			}
		}
	}
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			t.Fatal(err)
		}
	}
	if upstream, err := st.GetRun(ctx, id); err != nil || upstream == nil {
		t.Fatalf("lost upstream: %v, %v", upstream, err)
	}
	// Once the direct readers settle, unrelated work in the original
	// flow does not keep the upstream alive indefinitely.
	if _, err := st.DB().Exec(`UPDATE runs SET status='success', status_source='wrapper' WHERE step='train'`); err != nil {
		t.Fatal(err)
	}
	for _, checkpoints := range []bool{true, false} {
		res, err := PerformClean(ctx, st, nil, CleanOptions{TaskID: id, Checkpoints: checkpoints})
		if err != nil || res.Tasks != 1 || len(res.Failures) > 0 {
			t.Fatalf("clean after readers settled: %+v, %v", res, err)
		}
	}
}

func TestCleanRechecksCrossFlowInputsBeforeDeletion(t *testing.T) {
	for _, mode := range []string{"full", "checkpoints"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			st, err := store.Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			dir := filepath.Join(t.TempDir(), "fr-origin", "tk-up")
			file := filepath.Join(dir, "checkpoints", "model.pt")
			if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("mock"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "fr-origin", ProjectName: "p"},
				[]store.Run{{ID: "tk-up", TaskDir: dir, Status: "success", StatusSource: "wrapper"}}); err != nil {
				t.Fatal(err)
			}
			// Publish a reader after selection, during resolution (full
			// clean) or the first filesystem round trip (checkpoint clean).
			addReader := func() {
				var pid string
				if err := st.DB().QueryRow(`SELECT id FROM projects WHERE name = 'p'`).Scan(&pid); err != nil {
					t.Fatal(err)
				}
				err := st.InsertFlowRun(ctx, &store.FlowRunSubmission{
					ProjectID: pid, ProjectName: "p", FlowName: "other",
					FlowRun: store.FlowRun{ID: "fr-other", SpecJSON: "{}"},
					New:     []store.NewRun{{Run: store.Run{ID: "tk-new", ProjectName: "p", Status: "running"}}},
					Inputs:  []store.RunInput{{RunID: "tk-new", Kind: store.InputRead, UpstreamRunID: "tk-up", Source: store.SourceRef}},
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			fsys := &flipOnFirstExecFS{LocalFS: rfs.NewLocalFS(), hook: addReader}
			resolve := func(store.Run) (rfs.FS, error) {
				if mode == "full" {
					addReader()
					return nil, nil
				}
				return fsys, nil
			}
			res, err := PerformClean(ctx, st, resolve, CleanOptions{TaskIDs: []string{"tk-up"}, Checkpoints: mode == "checkpoints"})
			if err != nil || res.Tasks != 0 || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0].Reason, "tk-new") {
				t.Fatalf("new reader: %+v, %v", res, err)
			}
			if _, err := os.Stat(file); err != nil {
				t.Fatal(err)
			}
			if refs, err := st.RunUpstreams(ctx, "tk-new"); err != nil || len(refs) != 1 || refs[0].RunID != "tk-up" {
				t.Fatalf("lost upstream: %v, %v", refs, err)
			}
		})
	}
}
