package dashboard

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gliese129/runq-lab/internal/backend"
)

// handleSearch — GET /search?q=&project=&limit=: runs by run id, scheduler job id or
// scheduler job name (qstat); flow runs and tables by name or id, tables
// also by a param of their cells.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	se, ok := s.backend.(backend.Searcher)
	if !ok {
		writeErrorStatus(w, http.StatusNotImplemented, fmt.Errorf("search is not supported by this backend"))
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := se.Search(r.Context(), r.URL.Query().Get("project"), r.URL.Query().Get("q"), min(limit, 100))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
