package dashboard

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/store"
)

// A draft that does not exist (or expired) is a 404 {code: expired}.
func TestDraftRoutesReportExpired(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m, err := backend.NewMultiBackend(map[string]backend.Backend{}, st, "")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(m, &config.GlobalConfig{})
	defer s.Close()
	for _, req := range []struct{ method, path string }{
		{"GET", "/api/v1/drafts/dr-nope"},
		{"POST", "/api/v1/drafts/dr-nope/submit"},
	} {
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, httptest.NewRequest(req.method, req.path, strings.NewReader("{}")))
		if res.Code != 404 || !strings.Contains(res.Body.String(), `"expired"`) {
			t.Fatalf("%s %s: %d %s", req.method, req.path, res.Code, res.Body.String())
		}
	}
	res := httptest.NewRecorder()
	s.RemoteCLIHandler("c").ServeHTTP(res, httptest.NewRequest("GET", "/api/v1/drafts/dr-nope", nil))
	if res.Code != 404 {
		t.Fatalf("forward to a gone draft: %d %s", res.Code, res.Body.String())
	}
	_ = context.Background()
}
