package backend

import (
	"context"
	"path"

	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/remote"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
)

// fakeFlowLane is a lane that "submits" by writing the store submission
// (runs pending, directories under /data/<pj>/<fr>/), as PrepareFlowRun
// does, without any target.
type fakeFlowLane struct {
	*UnavailableBackend
	st        *store.Store
	requests  []remote.FlowRunRequest
	previews  int
	schedRefs []string
}

func newFakeFlowLane(st *store.Store) *fakeFlowLane {
	return &fakeFlowLane{UnavailableBackend: NewUnavailableBackend(nil), st: st}
}

func (l *fakeFlowLane) FlowRunRoot(_ context.Context, proj *project.Config, frID string) (string, error) {
	return path.Join("/data", proj.ID, frID), nil
}

func (l *fakeFlowLane) SubmitFlowRun(ctx context.Context, proj *project.Config, req remote.FlowRunRequest) (int, error) {
	l.requests = append(l.requests, req)
	root, _ := l.FlowRunRoot(ctx, proj, req.Submission.FlowRun.ID)
	byID := map[string]submitplan.RunSpec{}
	for _, r := range req.Plan.Runs {
		byID[r.RunID] = r
	}
	for i := range req.Submission.New {
		r := &req.Submission.New[i].Run
		spec := byID[r.ID]
		r.Command, r.ParamsJSON, r.Status, r.Target = spec.Command, "{}", "pending", "fake"
		r.TaskDir = path.Join(root, r.ID)
	}
	if err := l.st.InsertFlowRun(ctx, req.Submission); err != nil {
		return 0, err
	}
	return len(req.Submission.New), nil
}

func (l *fakeFlowLane) PreviewFlowRun(context.Context, *project.Config, submitplan.Request) (PreviewResult, error) {
	l.previews++
	return PreviewResult{Preview: "fake preview\n"}, nil
}

func (l *fakeFlowLane) SchedulerParamRefs() []string { return l.schedRefs }

// intoTable files existing runs (of one flow run) as the cells of table
// expID, one cell each, so table reads (results, views, shown runs) see them.
func intoTable(t interface{ Fatalf(string, ...any) }, st *store.Store, expID string, runIDs ...string) {
	db := st.DB()
	if _, err := db.Exec(`INSERT OR IGNORE INTO experiments (id, flow_id, project_name, name, created_at)
		SELECT ?, fr.flow_id, r.project_name, ?, 0 FROM runs r JOIN flow_runs fr ON fr.id = r.flow_run_id WHERE r.id = ?`, expID, expID, runIDs[0]); err != nil {
		t.Fatalf("seed table: %v", err)
	}
	for i, id := range runIDs {
		if _, err := db.Exec(`INSERT INTO cells (id, experiment_id, ordinal, params_json, params_key, last_version) VALUES ('ce-'||?, ?, ?, '{}', ?, 1)`, id, expID, i+1, id); err != nil {
			t.Fatalf("seed cell: %v", err)
		}
		if _, err := db.Exec(`UPDATE runs SET cell_id = 'ce-'||id, experiment_id = ?, version = 1 WHERE id = ?`, expID, id); err != nil {
			t.Fatalf("seed run cell: %v", err)
		}
	}
}
