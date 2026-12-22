package backend

import (
	"context"
	"github.com/gliese129/runq-lab/internal/store"
	"testing"
	"time"
)

func TestV2StateReadsSurviveRemovedTarget(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seedGenerationJob(t, st, "job-offline", "old")
	m, err := NewMultiBackend(map[string]Backend{}, st, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MergeMetricSummaries(ctx, []store.MetricSummaryRow{{RunID: "job-offline-ta", ExperimentID: "job-offline", Key: "loss", Last: 0.4, Min: 0.4, Max: 0.4, Count: 1, LastTS: time.Now().Unix()}}); err != nil {
		t.Fatal(err)
	}
	detail, err := m.GetFlowRun(ctx, "job-offline")
	if err != nil {
		t.Fatal(err)
	}
	view, err := m.GetTask(ctx, "job-offline-ta")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Tasks) != 1 || view.Status != "running" || view.Target != "hpc" || !view.Stale || !detail.FlowRun.Stale || view.Command != "true" || view.Metrics["loss"] != 0.4 {
		t.Fatalf("lost snapshot: %+v", view)
	}
	if _, err := m.ListFlowRuns(ctx, ""); err != nil {
		t.Fatal(err)
	}
}

type v2CapsLane struct {
	*UnavailableBackend
	caps Capabilities
}

func (l *v2CapsLane) Capabilities() Capabilities { return l.caps }
func TestV2TaskViewsUseOwningGenerationCapabilities(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seedGenerationJob(t, st, "job-old", "old")
	active := &v2CapsLane{UnavailableBackend: NewUnavailableBackend(nil), caps: Capabilities{StateModel: "push"}}
	old := &v2CapsLane{UnavailableBackend: NewUnavailableBackend(nil), caps: Capabilities{StateModel: "poll", KillAsync: true}}
	m, err := NewMultiBackend(map[string]Backend{"default": active, "hpc": active}, st, "default")
	if err != nil {
		t.Fatal(err)
	}
	m.SetRetiringLane("hpc", "old", old)
	view, err := m.GetTask(ctx, "job-old-ta")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := m.GetFlowRun(ctx, "job-old")
	if err != nil {
		t.Fatal(err)
	}
	if view.Capabilities == nil || !view.Capabilities.KillAsync || view.Capabilities.StateModel != "poll" || detail.Capabilities == nil || !detail.Capabilities.KillAsync {
		t.Fatalf("views used default/active lane: %+v %+v", view.Capabilities, detail.Capabilities)
	}
}

func TestV2TaskListHidesArchivedHistoryButDetailsRemain(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seedGenerationJob(t, st, "job-archived", "old")
	seedGenerationJob(t, st, "job-visible", "old")
	if _, err := st.DB().ExecContext(ctx, `UPDATE flow_runs SET status='done',archived_at=? WHERE id='job-archived'`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	m, err := NewMultiBackend(map[string]Backend{}, st, "")
	if err != nil {
		t.Fatal(err)
	}
	items, total, err := m.ListTasks(ctx, TaskListOptions{Limit: 25})
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != "job-visible-ta" {
		t.Fatalf("main task list: %+v %d %v", items, total, err)
	}
	items, total, err = m.ListTasks(ctx, TaskListOptions{JobID: "job-archived", Limit: 25})
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("explicit archived detail hidden: %+v %d %v", items, total, err)
	}
}
