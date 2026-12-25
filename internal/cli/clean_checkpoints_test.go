package cli

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/diskspace"
	"github.com/spf13/cobra"
)

type blockedCleanBackend struct {
	backend.Backend
}

func (blockedCleanBackend) Clean(context.Context, backend.CleanOptions) (*backend.CleanResult, error) {
	return &backend.CleanResult{Skipped: []backend.CleanSkip{{
		TaskID: "tk-source", JobID: "fr-origin", Reason: "still in use by tk-reader",
	}}}, nil
}

func TestCleanCheckpointsReportsBlockedOnlySelection(t *testing.T) {
	for _, show := range []bool{true, false} {
		cmd := &cobra.Command{}
		cmd.Flags().Bool("yes", !show, "")
		out := captureStdout(t, func() {
			err := runCleanCheckpoints(cmd, blockedCleanBackend{}, backend.CleanOptions{TaskID: "tk-source", Checkpoints: true, DryRun: show})
			if err != nil {
				t.Fatal(err)
			}
		})
		if !strings.Contains(out, "kept tk-source (fr-origin): still in use by tk-reader") {
			t.Fatalf("missing blocker (show=%t): %s", show, out)
		}
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestPrintCheckpointPreviewListsJobsAndFreeSpace(t *testing.T) {
	r := &backend.CleanResult{
		CheckpointJobs: []backend.CheckpointJob{
			{JobID: "fr-1", Project: "p", Target: "tsubame", Tasks: 4, Bytes: 3 << 30, Files: 12, Mount: "/gs/bs"},
			{JobID: "fr-2", Project: "p", Target: "tsubame", Tasks: 1, Bytes: -1, Files: -1},
		},
		Filesystems: []backend.CleanFilesystem{{Target: "tsubame", Filesystem: diskspace.Filesystem{
			Mount: "/gs/bs", TotalBytes: 100 << 30, FreeBytes: 2 << 30, TotalInodes: 1000, FreeInodes: 10, InodesKnown: true}}},
	}
	var total int64
	out := captureStdout(t, func() { total = printCheckpointPreview(r) })
	if total != 3<<30 {
		t.Fatalf("total = %d", total)
	}
	for _, want := range []string{"fr-1", "3.0 GB", "/gs/bs on tsubame: 2.0 GB free of 100.0 GB (2%)", "10 of 1000 inodes free (1%)", "unknown", "Total: 3.0 GB of checkpoints in 2 flow runs"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}
