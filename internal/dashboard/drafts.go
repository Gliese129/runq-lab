package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/gliese129/runq-lab/internal/backend"
)

// Draft endpoints: the CLI (`runq draft`, `runq submit dr-…`) and the
// draft page share them; every write is rev-checked. Drafts live in the
// service's memory only (backend.DraftTTL).

func (s *Server) drafter(w http.ResponseWriter) (backend.Drafter, bool) {
	d, ok := s.backend.(backend.Drafter)
	if !ok {
		writeErrorStatus(w, http.StatusNotImplemented, fmt.Errorf("drafts are not supported by this backend"))
	}
	return d, ok
}

// writeDraftError maps a rev conflict to 409 {code: changed}, a draft that
// is gone to 404 {code: expired}; anything else is a 400 (the plan is
// invalid).
func writeDraftError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, backend.ErrDraftConflict):
		writeJSON(w, http.StatusConflict, backend.ErrorResponse{Error: err.Error(), Code: "changed"})
	case errors.Is(err, backend.ErrDraftGone):
		writeJSON(w, http.StatusNotFound, backend.ErrorResponse{Error: err.Error(), Code: "expired"})
	case errors.Is(err, backend.ErrNoTargetConfigured): // the service's state, not the plan
		writeError(w, err)
	default:
		writeJSON(w, http.StatusBadRequest, backend.ErrorResponse{Error: err.Error(), Code: "invalid_plan"})
	}
}

func (s *Server) handleCreateDraft(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drafter(w)
	if !ok {
		return
	}
	var req backend.DraftRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrorStatus(w, http.StatusBadRequest, err)
		return
	}
	res, err := d.CreateDraft(r.Context(), req)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleGetDraft(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drafter(w)
	if !ok {
		return
	}
	res, err := d.GetDraft(r.Context(), r.PathValue("id"))
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleEditDraft — PUT /drafts/{id} {rev, source?, shards?, pack?}.
func (s *Server) handleEditDraft(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drafter(w)
	if !ok {
		return
	}
	var edit backend.DraftEdit
	if err := json.NewDecoder(r.Body).Decode(&edit); err != nil {
		writeErrorStatus(w, http.StatusBadRequest, err)
		return
	}
	res, err := d.EditDraft(r.Context(), r.PathValue("id"), edit)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSubmitDraft(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drafter(w)
	if !ok {
		return
	}
	var opts backend.DraftSubmitOptions
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
			writeErrorStatus(w, http.StatusBadRequest, err)
			return
		}
	}
	res, err := d.SubmitDraft(r.Context(), r.PathValue("id"), opts)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDiscardDraft(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drafter(w)
	if !ok {
		return
	}
	if err := d.DiscardDraft(r.Context(), r.PathValue("id")); err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "discarded"})
}

// handleRerunFlowRun — POST /flow-runs/{id}/rerun {runs?, all?}: a draft
// that runs the flow run's flow file again (open its page to submit).
func (s *Server) handleRerunFlowRun(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drafter(w)
	if !ok {
		return
	}
	var req backend.RerunRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErrorStatus(w, http.StatusBadRequest, err)
			return
		}
	}
	req.FlowRun = r.PathValue("id")
	res, err := d.RerunDraft(r.Context(), req)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}
