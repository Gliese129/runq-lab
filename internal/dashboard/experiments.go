package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/gliese129/runq-lab/internal/backend"
)

// Table (experiment) and run-input endpoints.

func (s *Server) experimenter(w http.ResponseWriter) (backend.Experimenter, bool) {
	e, ok := s.backend.(backend.Experimenter)
	if !ok {
		writeErrorStatus(w, http.StatusNotImplemented, fmt.Errorf("tables are not supported by this backend"))
	}
	return e, ok
}

// handleListExperiments — GET /experiments?project=.
func (s *Server) handleListExperiments(w http.ResponseWriter, r *http.Request) {
	e, ok := s.experimenter(w)
	if !ok {
		return
	}
	list, err := e.ListExperiments(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, envelope(list))
}

// handleGetExperiment — GET /experiments/{id}: the static ablation table.
func (s *Server) handleGetExperiment(w http.ResponseWriter, r *http.Request) {
	e, ok := s.experimenter(w)
	if !ok {
		return
	}
	v, err := e.GetExperiment(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// handleExperimentRuns — GET /experiments/{id}/runs: every run of the table,
// with params and directories (runq.experiment in the SDK).
func (s *Server) handleExperimentRuns(w http.ResponseWriter, r *http.Request) {
	e, ok := s.backend.(interface {
		ExperimentRuns(context.Context, string) ([]backend.TableRun, error)
	})
	if !ok {
		writeErrorStatus(w, http.StatusNotImplemented, fmt.Errorf("tables are not supported by this backend"))
		return
	}
	runs, err := e.ExperimentRuns(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, envelope(runs))
}

// handleSelectFlowRun — PUT /experiments/{id}/selected {flow_run}: which
// flow run the table shows ("" = latest).
func (s *Server) handleSelectFlowRun(w http.ResponseWriter, r *http.Request) {
	e, ok := s.experimenter(w)
	if !ok {
		return
	}
	var body struct {
		FlowRun string `json:"flow_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErrorStatus(w, http.StatusBadRequest, err)
		return
	}
	if err := e.SelectFlowRun(r.Context(), r.PathValue("id"), body.FlowRun); err != nil {
		writeErrorStatus(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"selected_flow_run": body.FlowRun})
}

// handleRunInputs — GET /runs/{id}/inputs: what a run read and waited on.
func (s *Server) handleRunInputs(w http.ResponseWriter, r *http.Request) {
	e, ok := s.experimenter(w)
	if !ok {
		return
	}
	ins, err := e.RunInputs(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"inputs": ins})
}
