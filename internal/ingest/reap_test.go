package ingest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/workspace"
)

func openMemoryStoreAndSeed(t *testing.T, taskID, jobID, taskDir string) *store.Store {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	ctx := context.Background()
	if _, err := st.DB().Exec(`INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if err := st.ImportFlowRun(ctx, store.FlowRun{
		ID: jobID, ProjectName: "p",
		Status: "pending", TotalRuns: 1, CreatedAt: time.Now(),
	}, nil); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if err := st.InsertRun(ctx, &store.Run{
		ID: taskID, FlowRunID: jobID, ProjectName: "p",
		Command: "echo hi", ParamsJSON: "{}", GPUsNeeded: 1,
		Status: "pending", EnqueuedAt: time.Now(),
		TaskDir: taskDir,
	}); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	// The run is the one cell of table jobID, so table reads see it.
	for _, q := range []string{
		`INSERT INTO experiments (id, flow_id, project_name, name, created_at) SELECT ?, flow_id, 'p', ?, 0 FROM flow_runs WHERE id = ?`,
	} {
		if _, err := st.DB().Exec(q, jobID, jobID, jobID); err != nil {
			t.Fatalf("seed table: %v", err)
		}
	}
	if _, err := st.DB().Exec(`INSERT INTO cells (id, experiment_id, ordinal, params_json, params_key, last_version) VALUES ('ce-'||?, ?, 1, '{}', 'k', 1)`, taskID, jobID); err != nil {
		t.Fatalf("seed cell: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE runs SET cell_id = 'ce-'||id, experiment_id = ?, version = 1 WHERE id = ?`, jobID, taskID); err != nil {
		t.Fatalf("seed run cell: %v", err)
	}
	return st
}

func writeMetricsFile(t *testing.T, taskDir string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatalf("mkdir taskDir: %v", err)
	}
	path := workspace.MetricsPath(taskDir)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write metrics.jsonl: %v", err)
	}
}

// A legacy checkpoint line (pre-v0.6.0 SDK, mixed metrics.jsonl) is skipped
// without disturbing metric ingest.
func TestReapNormal(t *testing.T) {
	taskDir := t.TempDir()
	writeMetricsFile(t, taskDir, []string{
		`{"type":"metric","key":"loss","value":0.42,"step":100,"ts":1700000000}`,
		`{"type":"checkpoint","path":"/p","size_bytes":1024,"step":100,"is_best":true,"ts":1700000001}`,
	})
	st := openMemoryStoreAndSeed(t, "t1", "j1", taskDir)

	res, err := ReapIncremental(context.Background(), st, Target{TaskID: "t1", ExperimentID: "j1", Dir: taskDir}, false)
	if err != nil {
		t.Fatalf("ReapIncremental: %v", err)
	}
	if res.MetricCount != 1 {
		t.Errorf("MetricCount = %d, want 1", res.MetricCount)
	}

	got, _ := st.ListMetricSummaries(context.Background(), "j1", "loss")
	if len(got) != 1 || got[0].Min != 0.42 || got[0].Max != 0.42 || got[0].Count != 1 {
		t.Errorf("summary row mismatch: %+v", got)
	}
}

func TestReapBrokenLine(t *testing.T) {
	taskDir := t.TempDir()
	writeMetricsFile(t, taskDir, []string{
		`{"type":"metric","key":"loss","value":0.1,"step":1,"ts":1}`,
		`{this is broken`,
		`{"type":"metric","key":"acc","value":0.95,"step":1,"ts":2}`,
	})
	st := openMemoryStoreAndSeed(t, "t1", "j1", taskDir)

	res, err := ReapIncremental(context.Background(), st, Target{TaskID: "t1", ExperimentID: "j1", Dir: taskDir}, false)
	if err != nil {
		t.Fatalf("ReapIncremental: %v", err)
	}
	if res.MetricCount != 2 {
		t.Errorf("MetricCount = %d, want 2 (broken line skipped)", res.MetricCount)
	}
}

func TestReapUnknownType(t *testing.T) {
	taskDir := t.TempDir()
	writeMetricsFile(t, taskDir, []string{
		`{"type":"metric","key":"loss","value":0.1,"step":1,"ts":1}`,
		`{"type":"image","key":"sample","path":"/img.png","ts":2}`,
		`{"type":"future_table","data":[],"ts":3}`,
	})
	st := openMemoryStoreAndSeed(t, "t1", "j1", taskDir)

	res, err := ReapIncremental(context.Background(), st, Target{TaskID: "t1", ExperimentID: "j1", Dir: taskDir}, false)
	if err != nil {
		t.Fatalf("ReapIncremental: %v", err)
	}
	if res.MetricCount != 1 {
		t.Errorf("MetricCount = %d, want 1 (other types ignored)", res.MetricCount)
	}
}

func TestReapDiskLowIgnored(t *testing.T) {
	taskDir := t.TempDir()
	writeMetricsFile(t, taskDir, []string{
		`{"type":"metric","key":"loss","value":0.1,"step":1,"ts":1}`,
		`{"type":"disk_low","free_bytes":1048576,"needed_est":2097152,"ts":2}`,
	})
	st := openMemoryStoreAndSeed(t, "t1", "j1", taskDir)

	res, err := ReapIncremental(context.Background(), st, Target{TaskID: "t1", ExperimentID: "j1", Dir: taskDir}, false)
	if err != nil {
		t.Fatalf("ReapIncremental: %v", err)
	}
	if res.MetricCount != 1 {
		t.Errorf("MetricCount = %d, want 1 (disk_low must be ignored, metric must still land)", res.MetricCount)
	}
}

func TestReapMissingFile(t *testing.T) {
	taskDir := t.TempDir()
	st := openMemoryStoreAndSeed(t, "t1", "j1", taskDir)

	res, err := ReapIncremental(context.Background(), st, Target{TaskID: "t1", ExperimentID: "j1", Dir: taskDir}, false)
	if err != nil {
		t.Errorf("missing file should be silent, got %v", err)
	}
	if res.MetricCount != 0 {
		t.Errorf("missing file should yield zero result, got %+v", res)
	}
}

func TestReapIdempotent(t *testing.T) {
	taskDir := t.TempDir()
	writeMetricsFile(t, taskDir, []string{
		`{"type":"metric","key":"loss","value":0.42,"step":1,"ts":1}`,
	})
	st := openMemoryStoreAndSeed(t, "t1", "j1", taskDir)
	target := Target{TaskID: "t1", ExperimentID: "j1", Dir: taskDir}

	if _, err := ReapIncremental(context.Background(), st, target, false); err != nil {
		t.Fatalf("first reap: %v", err)
	}
	if _, err := ReapIncremental(context.Background(), st, target, false); err != nil {
		t.Fatalf("second reap: %v", err)
	}
	got, _ := st.ListMetricSummaries(context.Background(), "j1", "loss")
	if len(got) != 1 || got[0].Count != 1 {
		t.Errorf("double-reap must not double-count (the (size,offset) mark makes pass 2 a zero-transfer no-op): %+v", got)
	}
}

func TestMetricsPathComesFromWorkspaceContract(t *testing.T) {
	taskDir := filepath.Join(t.TempDir(), "task")
	if got := workspace.MetricsPath(taskDir); got != filepath.Join(taskDir, "metrics.jsonl") {
		t.Fatalf("workspace.MetricsPath = %q", got)
	}
}

// A null metric value (the SDK's NaN/Inf) is kept out of min/max/last
// instead of folding in as 0.
func TestReapMetricNullIsNotZero(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st := openMemoryStoreAndSeed(t, "t1", "j1", dir)
	lines := `{"type":"metric","key":"loss","value":2.5,"step":1,"ts":1}
{"type":"metric","key":"loss","value":null,"step":2,"ts":2}
`
	if err := os.WriteFile(workspace.MetricsPath(dir), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReapIncremental(ctx, st, Target{TaskID: "t1", ExperimentID: "j1", Dir: dir}, false); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListMetricSummaries(ctx, "j1", "loss")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Min != 2.5 || rows[0].Last != 2.5 || rows[0].Count != 1 {
		t.Fatalf("summary = %+v, want the null left out", rows)
	}
}
