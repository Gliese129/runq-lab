package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/tags"
)

// Tags are labels that cut across sections (kind of run, benchmark). They
// are set from the job / view file, and on existing experiments and views
// with `runq tag`; the dashboard only reads and filters by them.
func (s *Server) registerTags() {
	s.mux.HandleFunc("PUT /api/v1/experiments/{id}/tags", s.handleSetJobTags)
	s.mux.HandleFunc("PUT /api/v1/views/{name}/tags", s.handleSetViewTags)
	s.mux.HandleFunc("GET /api/v1/projects/{p}/tags", s.handleProjectTags)
}

func (s *Server) tagger(w http.ResponseWriter) (backend.Tagger, bool) {
	t, ok := s.backend.(backend.Tagger)
	if !ok {
		writeErrorStatus(w, http.StatusNotImplemented, fmt.Errorf("tags are not supported by this backend"))
	}
	return t, ok
}

// handleSetJobTags — PUT /jobs/{id}/tags {tags}: replaces the experiment's
// tags (an empty list clears them).
func (s *Server) handleSetJobTags(w http.ResponseWriter, r *http.Request) {
	t, ok := s.tagger(w)
	if !ok {
		return
	}
	var body struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErrorStatus(w, http.StatusBadRequest, fmt.Errorf("invalid body: %w", err))
		return
	}
	if _, err := tags.Normalize(body.Tags); err != nil {
		writeErrorStatus(w, http.StatusBadRequest, err)
		return
	}
	id, stored, err := t.SetExperimentTags(r.Context(), r.PathValue("id"), body.Tags)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "tags": nonNil(stored)})
}

// handleSetViewTags — PUT /views/{name}/tags {project?, tags}.
func (s *Server) handleSetViewTags(w http.ResponseWriter, r *http.Request) {
	t, ok := s.tagger(w)
	if !ok {
		return
	}
	var body struct {
		Project string   `json:"project"`
		Tags    []string `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErrorStatus(w, http.StatusBadRequest, fmt.Errorf("invalid body: %w", err))
		return
	}
	project, stored, err := t.SetViewTags(r.Context(), body.Project, r.PathValue("name"), body.Tags)
	if err != nil {
		writeErrorStatus(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": project, "view": r.PathValue("name"), "tags": nonNil(stored)})
}

// handleProjectTags — GET /projects/{p}/tags: the tags the project's
// experiments and views use, most used first.
func (s *Server) handleProjectTags(w http.ResponseWriter, r *http.Request) {
	t, ok := s.tagger(w)
	if !ok {
		return
	}
	project, counts, err := t.ProjectTags(r.Context(), r.PathValue("p"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": project, "tags": counts})
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
