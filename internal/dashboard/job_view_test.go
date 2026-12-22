package dashboard

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/views"
)

// GET /jobs/{id}/view renders a job with no saved view: a short id
// resolves, superseded tasks stay out, rows are one per cell.
func TestJobViewRoute(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB().Exec(`INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFlowRun(ctx, store.FlowRun{ID: "jbview123", ProjectName: "p", Status: "success", TotalRuns: 2, CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []struct{ id, params string }{{"tka", `{"lr":0.1}`}, {"tkb", `{"lr":0.2}`}, {"tkold", `{"lr":0.2}`}} {
		if err := st.InsertRun(ctx, &store.Run{ID: tk.id, FlowRunID: "jbview123", ProjectName: "p", Command: "x", ParamsJSON: tk.params, Status: "success", EnqueuedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		rec := store.ResultRecordRow{RunID: tk.id, ExperimentID: "jbview123", TS: 1, AxesJSON: `{"split":"test"}`, MetricsJSON: `{"acc":0.5}`}
		if err := st.ApplyResultsIngestDelta(ctx, tk.id, false, []store.ResultRecordRow{rec}, 1, store.FileIngestMark{}); err != nil {
			t.Fatal(err)
		}
	}
	// jbview123 is a table: tka its cell #1, tkold v1 and tkb v2 of #2.
	for _, q := range []string{
		`INSERT INTO experiments (id, flow_id, project_name, name, created_at) SELECT 'jbview123', flow_id, 'p', 'view', 0 FROM flow_runs WHERE id = 'jbview123'`,
		`INSERT INTO cells (id, experiment_id, ordinal, params_json, params_key, last_version) VALUES ('ce-1', 'jbview123', 1, '{"lr":0.1}', '1', 1), ('ce-2', 'jbview123', 2, '{"lr":0.2}', '2', 2)`,
		`UPDATE runs SET cell_id = 'ce-1', experiment_id = 'jbview123', version = 1 WHERE id = 'tka'`,
		`UPDATE runs SET cell_id = 'ce-2', experiment_id = 'jbview123', version = 1, status = 'failed' WHERE id = 'tkold'`,
		`UPDATE runs SET cell_id = 'ce-2', experiment_id = 'jbview123', version = 2 WHERE id = 'tkb'`,
	} {
		if _, err := st.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	m, err := backend.NewMultiBackend(map[string]backend.Backend{}, st, "")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(m, &config.GlobalConfig{})
	defer s.Close()
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest("GET", "/api/v1/experiments/jbview/view", nil))
	if res.Code != 200 {
		t.Fatalf("status %d: %s", res.Code, res.Body.String())
	}
	var out views.JobView
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.JobID != "jbview123" || len(out.Views) != 1 || len(out.Views[0].Rows) != 2 {
		t.Fatalf("job view = %s", res.Body.String())
	}
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, httptest.NewRequest("GET", "/api/v1/experiments/jbnope/view", nil))
	if res.Code != 404 {
		t.Fatalf("unknown job: %d %s", res.Code, res.Body.String())
	}
}
