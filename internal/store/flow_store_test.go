package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func submitTwo(t *testing.T, s *Store, frID string, trainStatus string, reuse []Member, newRuns ...NewRun) *FlowRunSubmission {
	t.Helper()
	pid := seedProject(t, s, "p")
	sub := &FlowRunSubmission{ProjectID: pid, ProjectName: "p", FlowName: "lang",
		FlowRun: FlowRun{ID: frID, Target: "local", SpecJSON: "{}", CreatedAt: time.Now()},
		Steps:   []StepRow{{Name: "train", Kind: "run", Table: "T"}, {Name: "eval", Kind: "run"}},
		Tables:  []TableSpec{{Name: "T", Description: "训练", Tags: []string{"Train"}}},
		New:     newRuns, Reused: reuse}
	for i := range sub.New {
		r := &sub.New[i].Run
		r.ProjectName, r.EnqueuedAt = "p", time.Now()
		if r.Status == "" {
			r.Status = trainStatus
		}
	}
	if err := s.InsertFlowRun(context.Background(), sub); err != nil {
		t.Fatal(err)
	}
	return sub
}

func TestInsertFlowRunCellsVersionsReuse(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	cell := func(model string) map[string]any { return map[string]any{"model": model} }
	// fr 1: train a (2 shards), train b, eval reading a.
	sub := submitTwo(t, s, "fr-1", "success", nil,
		NewRun{Run: Run{ID: "tk-a0", Step: "train", CellKey: "ka", Template: "train", ShardCount: 2}, Table: "T", CellParams: cell("a"), Exec: "a"},
		NewRun{Run: Run{ID: "tk-a1", Step: "train", CellKey: "ka", Template: "train", ShardIndex: 1, ShardCount: 2}, Table: "T", CellParams: cell("a"), Exec: "a"},
		NewRun{Run: Run{ID: "tk-b0", Step: "train", CellKey: "kb", Template: "train", Status: "failed"}, Table: "T", CellParams: cell("b"), Exec: "b"},
		NewRun{Run: Run{ID: "tk-e0", Step: "eval", CellKey: "ke", Template: "eval"}, Exec: "e"},
	)
	sub.Inputs = nil
	if _, err := s.DB().Exec(`INSERT INTO run_inputs (run_id, kind, upstream_run_id, source) VALUES ('tk-e0','read','tk-a0','ref'),('tk-e0','read','tk-a1','ref')`); err != nil {
		t.Fatal(err)
	}
	if sub.FlowRun.Seq != 1 || sub.New[0].Run.Version != 1 || sub.New[1].Run.Version != 1 || sub.New[1].Run.CellID != sub.New[0].Run.CellID {
		t.Fatalf("shards share cell and version: %+v %+v", sub.New[0].Run, sub.New[1].Run)
	}
	exp := sub.New[0].Run.ExperimentID
	if !strings.HasPrefix(exp, "ex-") || sub.New[3].Run.CellID != "" {
		t.Fatalf("table id %q, eval cell %q", exp, sub.New[3].Run.CellID)
	}
	fr, _ := s.GetFlowRun(ctx, "fr-1")
	if fr.Status != "partial" || fr.TotalRuns != 4 || fr.Flow != "lang" {
		t.Fatalf("flow run = %+v", fr)
	}
	ups, err := s.RunUpstreams(ctx, "tk-e0")
	if err != nil || len(ups) != 2 || ups[0].Kind != "read" || ups[0].Status != "success" {
		t.Fatalf("upstreams = %+v %v", ups, err)
	}
	execs, err := s.Executions(ctx, fr.FlowID, "", "eval", "ke")
	if err != nil || len(execs) != 1 || strings.Join(execs[0].Upstreams, ",") != "tk-a0,tk-a1" {
		t.Fatalf("eval executions = %+v %v", execs, err)
	}
	execs, _ = s.Executions(ctx, fr.FlowID, "T", "", "ka")
	if len(execs) != 1 || len(execs[0].RunIDs) != 2 || execs[0].Status != "success" {
		t.Fatalf("train a executions = %+v", execs)
	}

	// fr 2: reuse train a and eval, rerun train b → b's v2.
	sub2 := submitTwo(t, s, "fr-2", "running",
		[]Member{{RunID: "tk-a0", Step: "train"}, {RunID: "tk-a1", Step: "train"}, {RunID: "tk-e0", Step: "eval"}},
		NewRun{Run: Run{ID: "tk-b2", Step: "train", CellKey: "kb", Template: "train"}, Table: "T", CellParams: cell("b"), Exec: "b"},
	)
	if sub2.FlowRun.Seq != 2 || sub2.New[0].Run.Version != 2 {
		t.Fatalf("seq %d, b version %d", sub2.FlowRun.Seq, sub2.New[0].Run.Version)
	}
	fr2, _ := s.GetFlowRun(ctx, "fr-2")
	if fr2.Status != "running" || fr2.TotalRuns != 4 {
		t.Fatalf("flow run 2 = %+v", fr2)
	}
	runs, _ := s.FlowRunRuns(ctx, "fr-2")
	if len(runs) != 4 {
		t.Fatalf("members = %d", len(runs))
	}
	if ids, _ := s.FlowRunsOfRun(ctx, "tk-a0"); strings.Join(ids, ",") != "fr-1,fr-2" {
		t.Fatalf("tk-a0 belongs to %v", ids)
	}
	execs, _ = s.Executions(ctx, fr.FlowID, "T", "", "kb")
	if len(execs) != 2 || execs[0].RunIDs[0] != "tk-b2" || execs[1].Status != "failed" {
		t.Fatalf("b executions newest first: %+v", execs)
	}

	shown := func() string {
		rs, err := s.ListRuns(ctx, RunFilter{ExperimentID: exp, LiveOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range rs {
			ids = append(ids, r.ID)
		}
		return strings.Join(ids, ",")
	}
	if got := shown(); got != "tk-a0,tk-a1,tk-b2" {
		t.Fatalf("latest versions = %s", got)
	}
	if err := s.SelectFlowRun(ctx, exp, "fr-1"); err != nil {
		t.Fatal(err)
	}
	if got := shown(); got != "tk-a0,tk-a1,tk-b0" {
		t.Fatalf("selected fr-1 = %s", got)
	}
	if id, err := s.ResolveRunRef(ctx, exp+"/#2@v1"); err != nil || id != "tk-b0" {
		t.Fatalf("#2@v1 = %s %v", id, err)
	}
	if id, err := s.ResolveRunRef(ctx, exp+"/#2"); err != nil || id != "tk-b0" {
		t.Fatalf("#2 (shown) = %s %v", id, err)
	}
	cells, _ := s.ListCells(ctx, exp)
	if len(cells) != 2 || cells[1].LastVersion != 2 || cells[0].Params["model"] != "a" {
		t.Fatalf("cells = %+v", cells)
	}
	e, _ := s.GetExperiment(ctx, exp)
	if e.Description != "训练" || strings.Join(e.Tags, ",") != "train" || e.SelectedFR != "fr-1" {
		t.Fatalf("table = %+v", e)
	}
}

func TestInsertFlowRunRollsBackOnStatusFailure(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	// Fail the final status update after all members have been written.
	if _, err := s.DB().Exec(`CREATE TRIGGER fail_status BEFORE UPDATE OF status ON flow_runs
		BEGIN SELECT RAISE(ABORT, 'status write failed'); END`); err != nil {
		t.Fatal(err)
	}
	sub := &FlowRunSubmission{ProjectID: seedProject(t, s, "p"), ProjectName: "p", FlowName: "f",
		FlowRun: FlowRun{ID: "fr-a", Target: "local", SpecJSON: "{}"},
		New:     []NewRun{{Run: Run{ID: "tk-a", Step: "s", ProjectName: "p", Status: "pending"}}}}
	if err := s.InsertFlowRun(ctx, sub); err == nil || !strings.Contains(err.Error(), "status write failed") {
		t.Fatalf("initial status failure: %v", err)
	}
	if fr, err := s.GetFlowRun(ctx, "fr-a"); err != nil || fr != nil {
		t.Fatalf("failed submission persisted a flow run: %+v, %v", fr, err)
	}
	if _, err := s.DB().Exec("DROP TRIGGER fail_status"); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertFlowRun(ctx, sub); err != nil {
		t.Fatalf("retry should succeed with the same IDs: %v", err)
	}
}

func TestLegacyDatabaseIsRefused(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB().Exec(`CREATE TABLE tasks (id TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(); err != ErrLegacyDatabase {
		t.Fatalf("migrate = %v", err)
	}
}
