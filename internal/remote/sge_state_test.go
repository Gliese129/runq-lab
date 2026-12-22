package remote

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/utils"
)

// qstat as TSUBAME prints it: a queued job has no queue, so the slot count
// slides into column 8; a run held by -hold_jid is "hqw", not "qw".
const ugeQstat = `job-ID     prior   name       user         state submit/start at     queue                          jclass                         slots ja-task-ID
------------------------------------------------------------------------------------------------------------------------------------------------
   9816897 0.55256 rq-a       un00000      qw    12/15/2026 12:10:42                                                                 192
   9816923 0.00000 rq-b       un00000      hqw   12/15/2026 12:11:03                                                                 192
   9816924 0.55256 rq-c       un00000      r     12/15/2026 12:11:03 all.q@r1n1                                                        4
   9816925 0.55256 rq-d       un00000      t     12/15/2026 12:11:03 all.q@r1n1                                                        4
   9816926 0.55256 rq-e       un00000      Eqw   12/15/2026 12:11:03                                                                   4
`

func TestSGEPresetsReadCombinedStates(t *testing.T) {
	want := map[string]ProbeResult{
		"9816897": {Signal: SchedPending}, "9816923": {Signal: SchedPending},
		"9816924": {Signal: SchedRunning, Queue: "all.q"}, "9816925": {Signal: SchedRunning, Queue: "all.q"},
		"9816926": {Signal: SchedFailed},
	}
	for _, preset := range []string{"sge", "tsubame"} {
		cfg, err := config.HPCPreset(preset)
		if err != nil {
			t.Fatal(err)
		}
		b := &Backend{Cfg: cfg, FS: newTestFSFromRunner(func(ctx context.Context, command string) (string, error) {
			if command == "qstat" {
				return ugeQstat, nil
			}
			out, err := exec.CommandContext(ctx, "sh", "-c", command).Output()
			return string(out), err
		})}
		got, err := b.probeBatch(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for id, w := range want {
			if got[id].Signal != w.Signal || got[id].Queue != w.Queue {
				t.Errorf("%s batch %s: %+v, want %+v", preset, id, got[id], w)
			}
		}
		for id, w := range map[string]string{"9816923": "pending", "9816924": "running", "9816926": "failed", "1": "gone"} {
			stage, err := utils.Render(cfg.StatusParser[0], map[string]string{"ext_id": id})
			if err != nil {
				t.Fatal(err)
			}
			c := exec.Command("sh", "-c", stage)
			c.Stdin = strings.NewReader(ugeQstat)
			out, err := c.Output()
			if err != nil || strings.TrimSpace(string(out)) != w {
				t.Errorf("%s per-job %s: %q %v, want %s", preset, id, out, err, w)
			}
		}
	}
}
