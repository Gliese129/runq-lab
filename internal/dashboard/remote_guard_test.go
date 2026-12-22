package dashboard

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/store"
)

// killLane counts the kills a target's execution lane receives.
type killLane struct {
	*backend.UnavailableBackend
	jobKills, taskKills int
}

func (l *killLane) KillFlowRun(context.Context, string) error { l.jobKills++; return nil }
func (l *killLane) KillTask(context.Context, string) error    { l.taskKills++; return nil }

// guardFixture: targets a and b; exaa000001 runs on a only, exbb000001 on b
// only, exab000001 started on a and has a later version on b.
func guardFixture(t *testing.T) (*Server, *store.Store, *killLane, *killLane) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB().Exec(`INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}')`); err != nil {
		t.Fatal(err)
	}
	a := &killLane{UnavailableBackend: backend.NewUnavailableBackend(nil)}
	b := &killLane{UnavailableBackend: backend.NewUnavailableBackend(nil)}
	m, err := backend.NewMultiBackend(map[string]backend.Backend{"a": a, "b": b}, st, "a")
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range []struct{ id, target string }{{"fr-aa000001", "a"}, {"fr-bb000001", "b"}, {"fr-ab000001", "a"}} {
		if err := st.ImportFlowRun(ctx, store.FlowRun{ID: j.id, ProjectName: "p", Flow: "orig", Status: "running", Target: j.target, CreatedAt: time.Now()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, tk := range []struct{ id, job, run, target string }{
		{"tk-aa000001", "fr-aa000001", "c1", "a"},
		{"tk-bb000001", "fr-bb000001", "c1", "b"},
		{"tk-ab000001", "fr-ab000001", "c1", "a"},
		{"tk-ab000002", "fr-ab000001", "c2", "b"},
	} {
		if err := st.InsertRun(ctx, &store.Run{ID: tk.id, FlowRunID: tk.job, ProjectName: "p", Command: "x", ParamsJSON: "{}", Status: "running", Target: tk.target, EnqueuedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	s := NewServer(m, &config.GlobalConfig{})
	t.Cleanup(s.Close)
	return s, st, a, b
}

func call(t *testing.T, s *Server, forward, method, path, body string) (int, string) {
	t.Helper()
	rr := httptest.NewRecorder()
	h := s.Handler()
	if forward != "" {
		h = s.RemoteCLIHandler(forward)
	}
	h.ServeHTTP(rr, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rr.Code, rr.Body.String()
}

// The guard resolves short ids the way the handlers do: another target's
// flow run is out of reach by any prefix; one's own is reachable.
func TestForwardShortIDCannotReachOtherTarget(t *testing.T) {
	s, _, _, b := guardFixture(t)
	for _, ref := range []string{"fr-bb000001", "fr-bb", "fr-bb0"} {
		if code, body := call(t, s, "a", "POST", "/api/v1/flow-runs/"+ref+"/kill", ""); code != 403 {
			t.Fatalf("%s through a: %d %s", ref, code, body)
		}
	}
	if b.jobKills != 0 {
		t.Fatalf("b's lane reached %d times", b.jobKills)
	}
	if code, body := call(t, s, "a", "GET", "/api/v1/flow-runs/fr-aa", ""); code != 200 || !strings.Contains(body, "fr-aa000001") {
		t.Fatalf("own short id: %d %s", code, body)
	}
}

// A flow run with runs on a and b is refused through either forward; the
// controller kills it on every lane.
func TestForwardRefusesCrossTargetFlowRun(t *testing.T) {
	s, _, a, b := guardFixture(t)
	for _, ref := range []string{"fr-ab000001", "fr-ab"} {
		code, body := call(t, s, "a", "POST", "/api/v1/flow-runs/"+ref+"/kill", "")
		if code != 403 || !strings.Contains(body, "other targets (b)") {
			t.Fatalf("kill %s through a: %d %s", ref, code, body)
		}
	}
	if code, _ := call(t, s, "b", "GET", "/api/v1/flow-runs/fr-ab000001", ""); code != 403 {
		t.Fatalf("read mixed through b: %d", code)
	}
	if a.jobKills != 0 || b.jobKills != 0 {
		t.Fatalf("lanes reached: a=%d b=%d", a.jobKills, b.jobKills)
	}
	if code, body := call(t, s, "a", "POST", "/api/v1/runs/tk-ab000001/kill", ""); code != 200 || a.taskKills != 1 {
		t.Fatalf("own run kill: %d %s", code, body)
	}
	if code, _ := call(t, s, "a", "POST", "/api/v1/runs/tk-ab000002/kill", ""); code != 403 || b.taskKills != 0 {
		t.Fatalf("foreign run kill: %d b=%d", code, b.taskKills)
	}
	if code, body := call(t, s, "", "POST", "/api/v1/flow-runs/fr-ab/kill", ""); code != 200 || a.jobKills != 1 || b.jobKills != 1 {
		t.Fatalf("controller kill: %d %s a=%d b=%d", code, body, a.jobKills, b.jobKills)
	}
}

func TestForwardRefusesUnknownAndAmbiguousIDs(t *testing.T) {
	s, _, _, _ := guardFixture(t)
	if code, body := call(t, s, "a", "POST", "/api/v1/flow-runs/fr-zz/kill", ""); code != 404 {
		t.Fatalf("unknown: %d %s", code, body)
	}
	code, body := call(t, s, "a", "POST", "/api/v1/flow-runs/fr-/kill", "")
	if code != 409 || strings.Contains(body, "fr-bb000001") {
		t.Fatalf("ambiguous must be refused without naming other targets' ids: %d %s", code, body)
	}
	for _, ref := range []string{"fr-%25", "fr-__000001", "fr-bb_"} {
		if code, body := call(t, s, "a", "POST", "/api/v1/flow-runs/"+ref+"/kill", ""); code != 404 {
			t.Fatalf("%s: %d %s", ref, code, body)
		}
	}
}

// The controller's handlers get the same resolution.
func TestHandlerCanonicalizesRefs(t *testing.T) {
	s, _, _, b := guardFixture(t)
	if code, body := call(t, s, "", "POST", "/api/v1/flow-runs/fr-bb/kill", ""); code != 200 || b.jobKills != 1 {
		t.Fatalf("short-id kill: %d %s", code, body)
	}
	if code, body := call(t, s, "", "POST", "/api/v1/runs/tk-bb/kill", ""); code != 200 || b.taskKills != 1 {
		t.Fatalf("short run kill: %d %s", code, body)
	}
	if code, body := call(t, s, "", "POST", "/api/v1/flow-runs/fr-/kill", ""); code != 409 || !strings.Contains(body, "fr-bb000001") {
		t.Fatalf("ambiguous: %d %s", code, body)
	}
}
