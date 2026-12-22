package remote

import (
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/submitplan"
)

// The scheduler job name a run is submitted under stays on its row: it is
// what a person reads in qstat and looks the run up by.
func TestRunKeepsItsSchedulerJobName(t *testing.T) {
	r := planToRun(submitplan.PlannedTask{TaskID: "tk-00000001", Name: "eval-w1"}, submitplan.Plan{FlowRunID: "fr-00000001"}, time.Now(), "tsubame", "g1")
	if r.SchedName != "eval-w1" {
		t.Fatalf("sched name = %q", r.SchedName)
	}
}
