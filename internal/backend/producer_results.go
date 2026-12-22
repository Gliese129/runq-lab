package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"time"

	"github.com/gliese129/runq-lab/internal/ingest"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
)

// Results a script other than the run itself wrote for it: the SDK's
// Version.result (runq.experiment, runq.read_run) appends to
// <task_dir>/results.<producer>.jsonl, also long after the run ended. This
// pass finds those files and reads what is new into the store, as the record
// source <tk-…>@<producer>.
//
// Cost: one listing exec per producerListChunk flow run directories; a file
// whose size has not changed is not opened. Background passes cover the runs
// of the last producerWindow, every producerScanEvery while the target has
// something running and once more after the last run ended; an idle target
// gets no request. A forced refresh (--fresh) covers what was asked for: the
// whole target, or one flow run.

const (
	producerWindow    = 14 * 24 * time.Hour
	producerListChunk = 100
	producerScanEvery = time.Minute
)

// scanRecentProducers is the background pass: runs going on or ended within
// producerWindow.
func (b *SSHBackend) scanRecentProducers(ctx context.Context) error {
	return b.scanProducers(ctx, store.RunFilter{Target: b.targetName}, time.Now().Add(-producerWindow))
}

// scanProducers reads the producer files of the runs filter picks, leaving
// out those that ended before since. A non-nil error means some results could
// not be collected; it names the first failure and counts the rest.
func (b *SSHBackend) scanProducers(ctx context.Context, filter store.RunFilter, since time.Time) error {
	rows, err := b.store.ListRuns(ctx, filter)
	if err != nil {
		return fmt.Errorf("producer results: list runs: %w", err)
	}
	runs := map[string]string{} // task dir → run id
	seen := map[string]bool{}
	var roots []string
	for _, r := range rows {
		if r.TaskDir == "" || r.FinishedAt != nil && r.FinishedAt.Before(since) || !b.scansFiles(r) {
			continue
		}
		dir := path.Clean(r.TaskDir)
		runs[dir] = r.ID
		if root := path.Dir(dir); !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	var first error
	failed := 0
	fail := func(err error) {
		if failed++; first == nil {
			first = err
		}
	}
	fsys := rfs.WithContext(b.backend.FS, ctx)
	for start := 0; start < len(roots); start += producerListChunk {
		files, err := listProducerFiles(ctx, fsys, roots[start:min(start+producerListChunk, len(roots))])
		if err != nil {
			fail(err)
			continue
		}
		for _, f := range files {
			id := runs[f.taskDir]
			if id == "" {
				continue // not a run this lane reads
			}
			if err := b.ingestProducerFile(ctx, fsys, id, f); err != nil {
				fail(fmt.Errorf("producer results: %s of %s: %w", f.producer, id, err))
			}
		}
	}
	if failed > 1 {
		return fmt.Errorf("%w (and %d more)", first, failed-1)
	}
	return first
}

func (b *SSHBackend) ingestProducerFile(ctx context.Context, fsys rfs.FS, id string, f producerFile) error {
	return b.store.WithTaskLock(id, func() error {
		row, err := b.store.GetRun(ctx, id)
		if err != nil || row == nil || !b.scansFiles(*row) { // cleaned or moved since the listing
			return err
		}
		_, err = ingest.ReapProducerResults(ctx, b.store, ingest.Target{TaskID: row.ID, ExperimentID: row.ExperimentID, Dir: row.TaskDir, FS: fsys}, f.producer, f.size)
		return err
	})
}

type producerFile struct {
	taskDir  string
	producer string
	size     int64
}

// listProducerScript prints [[task_dir, file name, size], …] for every
// <root>/<run>/results.*.jsonl under the given flow run directories, in one
// exec on the machine that owns the files.
const listProducerScript = `import json, os, sys
out = []
for root in sys.argv[1:]:
    try:
        runs = list(os.scandir(root))
    except OSError:
        continue
    for run in runs:
        try:
            if not run.is_dir():
                continue
            for f in os.scandir(run.path):
                if f.name.startswith("results.") and f.name.endswith(".jsonl"):
                    out.append([run.path, f.name, f.stat().st_size])
        except OSError:
            continue
print(json.dumps(out))
`

func listProducerFiles(ctx context.Context, fsys rfs.FS, roots []string) ([]producerFile, error) {
	stdout, stderr, code, err := fsys.Exec(ctx, "python3", append([]string{"-c", listProducerScript}, roots...)...)
	if err != nil {
		return nil, fmt.Errorf("producer results: list files: %w", err)
	}
	if code != 0 {
		return nil, fmt.Errorf("producer results: list files: exit %d: %s", code, stderr)
	}
	var rows [][]any
	if err := json.Unmarshal(stdout, &rows); err != nil {
		return nil, fmt.Errorf("producer results: list files: %w", err)
	}
	var out []producerFile
	for _, r := range rows {
		if len(r) != 3 {
			continue
		}
		dir, _ := r[0].(string)
		name, _ := r[1].(string)
		size, _ := r[2].(float64)
		if producer, ok := ingest.ProducerFromFile(name); ok && dir != "" {
			out = append(out, producerFile{taskDir: path.Clean(dir), producer: producer, size: int64(size)})
		}
	}
	return out, nil
}
