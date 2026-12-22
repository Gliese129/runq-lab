package remote

import (
	"context"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/config"
)

func TestPrepareRollsBackWholeSweepWhenAnyTaskInsertFails(t *testing.T) {
	cfg := &config.TargetConfig{
		Name: "hpc", SubmitTemplate: "submit {{run_sh}}",
		SubmitIDRegex: `job ([0-9]+)`,
	}
	b, proj, jobCfg := newTestBackend(t, cfg, func(context.Context, string) (string, error) {
		return "", nil
	})
	jobCfg.LRs = []any{0.1, 0.2}
	if _, err := b.Store.DB().Exec(`
		CREATE TRIGGER reject_second_task
		BEFORE INSERT ON runs
		WHEN (SELECT COUNT(*) FROM runs WHERE flow_run_id = NEW.flow_run_id) > 0
		BEGIN SELECT RAISE(ABORT, 'injected second task failure'); END;
	`); err != nil {
		t.Fatal(err)
	}

	jobID, rows, err := prepareJob(b, context.Background(), jobCfg, proj, SubmitOpts{})
	if err == nil || !strings.Contains(err.Error(), "persist flow run") {
		t.Fatalf("Prepare error = %v, want atomic persistence failure", err)
	}
	if jobID == "" {
		t.Fatal("Prepare did not preserve the rejected plan id for diagnostics")
	}
	if len(rows) != 0 {
		t.Fatalf("returned rows after rejected admission = %d, want 0", len(rows))
	}
	for table, want := range map[string]int{"flow_runs": 0, "runs": 0, "flow_run_members": 0} {
		var got int
		if err := b.Store.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s rows after rollback = %d, want %d", table, got, want)
		}
	}
}
