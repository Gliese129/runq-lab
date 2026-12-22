package store

import (
	"context"
	"testing"
	"time"
)

// seedProject registers a project row directly (the registry lives in
// another package).
func seedProject(t *testing.T, s *Store, name string) string {
	t.Helper()
	id := "pj-" + name
	if _, err := s.DB().Exec(`INSERT OR IGNORE INTO projects (name, id, config_json) VALUES (?, ?, '{}')`, name, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// seedRuns submits runs as one flow run of flow "f" (project p), out of
// every table; returns the flow run id.
func seedRuns(t *testing.T, s *Store, frID string, runs ...Run) string {
	t.Helper()
	pid := seedProject(t, s, "p")
	sub := &FlowRunSubmission{ProjectID: pid, ProjectName: "p", FlowName: "f",
		FlowRun: FlowRun{ID: frID, Target: "local", SpecJSON: "{}", CreatedAt: time.Now()}}
	for _, r := range runs {
		if r.ProjectName == "" {
			r.ProjectName = "p"
		}
		if r.Status == "" {
			r.Status = "pending"
		}
		if r.Step == "" {
			r.Step = "s"
		}
		if r.EnqueuedAt.IsZero() {
			r.EnqueuedAt = time.Now()
		}
		sub.New = append(sub.New, NewRun{Run: r, Exec: r.ID})
	}
	if err := s.InsertFlowRun(context.Background(), sub); err != nil {
		t.Fatalf("seed flow run: %v", err)
	}
	return frID
}

// seedRun is seedRuns for one run in its own flow run.
func seedRun(t *testing.T, s *Store, r Run) {
	t.Helper()
	seedRuns(t, s, "fr-"+r.ID, r)
}

// seedTable submits runs into table expID (each run its own cell) of flow
// "f"; the table gets exactly that id.
func seedTable(t *testing.T, s *Store, expID string, runs ...Run) {
	t.Helper()
	pid := seedProject(t, s, "p")
	if _, err := s.DB().Exec(`INSERT OR IGNORE INTO flows (id, project_id, section_id, name, created_at) VALUES ('fl-f', ?, '', 'f', 0)`, pid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`INSERT OR IGNORE INTO experiments (id, flow_id, project_name, name, created_at) VALUES (?, 'fl-f', 'p', ?, 0)`, expID, expID); err != nil {
		t.Fatal(err)
	}
	sub := &FlowRunSubmission{ProjectID: pid, ProjectName: "p", FlowName: "f", Tables: []TableSpec{{Name: expID}},
		FlowRun: FlowRun{ID: "fr-" + expID + "-" + runs[0].ID, Target: "local", SpecJSON: "{}", CreatedAt: time.Now()}}
	for _, r := range runs {
		if r.ProjectName == "" {
			r.ProjectName = "p"
		}
		if r.Step == "" {
			r.Step = "s"
		}
		if r.EnqueuedAt.IsZero() {
			r.EnqueuedAt = time.Now()
		}
		if r.CellKey == "" {
			r.CellKey = r.ID
		}
		sub.New = append(sub.New, NewRun{Run: r, Table: expID, CellParams: map[string]any{"cell": r.CellKey}, Exec: r.ID})
	}
	if err := s.InsertFlowRun(context.Background(), sub); err != nil {
		t.Fatalf("seed table: %v", err)
	}
}
