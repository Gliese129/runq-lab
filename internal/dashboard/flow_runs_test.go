package dashboard

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/store"
)

func TestMonitorKeepsOlderActiveFlowRuns(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Cross both client limits and multiple member-count batches. The
	// newest submission reuses a run born in another batch.
	_, err = st.DB().Exec(`INSERT INTO flows(id,project_id,name,created_at) VALUES('fl-1','pj-1','train',1);
		WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 1002)
		INSERT INTO flow_runs(id,flow_id,project_name,seq,status,total_runs,spec_json,created_at)
			SELECT 'fr-'||n,'fl-1','p',n,CASE WHEN n IN (1,1002) THEN 'pending' ELSE 'done' END,1,'{}',n FROM seq;
		INSERT INTO runs(id,flow_run_id,project_name,step,command,params_json,status,enqueued_at)
			SELECT 'tk-'||seq,id,'p','train','train','{}',CASE WHEN status='pending' THEN 'pending' ELSE 'success' END,1 FROM flow_runs;
		INSERT INTO flow_run_members(flow_run_id,run_id,step,role) SELECT flow_run_id,id,step,'new' FROM runs;
		INSERT INTO flow_run_members(flow_run_id,run_id,step,role) VALUES('fr-1002','tk-2','train','reused');
		UPDATE flow_runs SET total_runs=2 WHERE seq=1002;`)
	if err != nil {
		t.Fatal(err)
	}
	m, err := backend.NewMultiBackend(map[string]backend.Backend{}, st, "")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(m, &config.GlobalConfig{})
	defer s.Close()
	for _, tc := range []struct {
		query   string
		n, last int
	}{
		{"steps=live", 200, 803},
		{"steps=live&include_active=1", 201, 1},
		{"steps=1&limit=1000&include_active=1&project=p", 1001, 1},
		{"limit=3&offset=1&include_active=1", 3, 999},
	} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/flow-runs?"+tc.query, nil))
		var page listEnvelope[backend.FlowRunSummary]
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatalf("%s: %d %.200s", tc.query, w.Code, w.Body.String())
		}
		if page.Total == nil || *page.Total != 1002 || len(page.Items) != tc.n || page.Items[tc.n-1].Seq != tc.last {
			t.Fatalf("%s: got %d rows, expected %d ending in #%d", tc.query, len(page.Items), tc.n, tc.last)
		}
		if tc.n >= 200 {
			if f := page.Items[0]; f.Seq != 1002 || f.New != 1 || f.Reused != 1 || f.Tasks != (backend.TaskCountGroup{Total: 2, Pending: 1, Completed: 1}) {
				t.Fatalf("%s: incorrect summary %+v", tc.query, f)
			}
		}
	}
}
