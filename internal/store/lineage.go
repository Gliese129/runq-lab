package store

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

// Upstream is one run a run waits on, as the executor needs it: where it
// lives, its scheduler job id and its status.
type Upstream struct {
	RunID      string
	Kind       string // read | wait
	TaskDir    string
	ExternalID string
	Target     string
	Status     string
}

// RunUpstreams lists the runs a run waits on (read and wait edges).
func (s *Store) RunUpstreams(ctx context.Context, runID string) ([]Upstream, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.upstream_run_id, i.kind, COALESCE(r.task_dir, ''), COALESCE(r.external_id, ''), r.target, r.status
		FROM run_inputs i JOIN runs r ON r.id = i.upstream_run_id
		WHERE i.run_id = ? AND i.kind IN ('read', 'wait') ORDER BY i.rowid`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Upstream
	for rows.Next() {
		var u Upstream
		if err := rows.Scan(&u.RunID, &u.Kind, &u.TaskDir, &u.ExternalID, &u.Target, &u.Status); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// RunInputs lists what a run read and waited on.
func (s *Store) RunInputs(ctx context.Context, runID string) ([]RunInput, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, kind, upstream_run_id, path, source FROM run_inputs WHERE run_id = ? ORDER BY rowid`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunInput
	for rows.Next() {
		var in RunInput
		if err := rows.Scan(&in.RunID, &in.Kind, &in.UpstreamRunID, &in.Path, &in.Source); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// FlowRunEdges lists the run → upstream edges among and out of a flow
// run's members: [run, upstream, kind].
func (s *Store) FlowRunEdges(ctx context.Context, flowRunID string) ([][3]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.run_id, i.upstream_run_id, i.kind FROM run_inputs i
		JOIN flow_run_members m ON m.run_id = i.run_id AND m.flow_run_id = ?
		WHERE i.kind IN ('read', 'wait') ORDER BY i.rowid`, flowRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][3]string
	for rows.Next() {
		var e [3]string
		if err := rows.Scan(&e[0], &e[1], &e[2]); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Execution is one earlier execution of an identity as reuse sees it: the
// runs one flow run holds for it, one per shard in order. They are the ones
// it started plus, when it ran only some shards again, the ones it kept.
type Execution struct {
	RunIDs    []string
	Status    string // combined: failed > killed > live > success
	Template  string
	Upstreams []string
	Shards    []ExecShard // the same runs, one by one
}

// ExecShard is one run of an execution.
type ExecShard struct {
	RunID  string
	Status string
	Index  int
	Count  int
}

// Executions lists a flow's earlier executions of one identity, newest
// first: the table and cell key for a step with into:, else the step and
// cell key. Flow runs that hold the same runs are one execution.
func (s *Store) Executions(ctx context.Context, flowID, table, step, cellKey string) ([]Execution, error) {
	// A run being cancelled is as good as killed: nothing new may lean on it.
	q := `SELECT r.rowid, r.id, m.flow_run_id, CASE WHEN r.kill_requested = 1 AND r.status IN ` + ActiveStatusesSQL() + ` THEN 'killed' ELSE r.status END,
		r.template, r.shard_index, r.shard_count
		FROM runs r JOIN flow_run_members m ON m.run_id = r.id `
	var args []any
	if table != "" {
		q += `JOIN experiments e ON e.id = r.experiment_id WHERE e.flow_id = ? AND e.name = ? AND r.cell_key = ?`
		args = []any{flowID, table, cellKey}
	} else {
		q += `JOIN flow_runs fr ON fr.id = r.flow_run_id WHERE fr.flow_id = ? AND r.step = ? AND r.cell_id IS NULL AND r.cell_key = ?`
		args = []any{flowID, step, cellKey}
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY r.shard_index, r.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type acc struct {
		Execution
		newest int64 // rowid of its latest run
	}
	byFR := map[string]*acc{}
	for rows.Next() {
		var rowid int64
		var sh ExecShard
		var fr, tmpl string
		if err := rows.Scan(&rowid, &sh.RunID, &fr, &sh.Status, &tmpl, &sh.Index, &sh.Count); err != nil {
			return nil, err
		}
		a, ok := byFR[fr]
		if !ok {
			a = &acc{Execution: Execution{Template: tmpl, Status: sh.Status}}
			byFR[fr] = a
		}
		a.newest = max(a.newest, rowid)
		a.RunIDs = append(a.RunIDs, sh.RunID)
		a.Shards = append(a.Shards, sh)
		a.Status = combineStatus(a.Status, sh.Status)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	seen := map[string]bool{}
	var accs []*acc
	for _, a := range byFR {
		if key := strings.Join(a.RunIDs, " "); !seen[key] {
			seen[key] = true
			accs = append(accs, a)
		}
	}
	sort.Slice(accs, func(i, j int) bool { return accs[i].newest > accs[j].newest })
	out := make([]Execution, 0, len(accs))
	for _, a := range accs {
		if a.Upstreams, err = s.upstreamsOf(ctx, a.RunIDs); err != nil {
			return nil, err
		}
		out = append(out, a.Execution)
	}
	return out, nil
}

// CellMembers lists, per flow run, the runs of a table it holds: the ones
// it started and the ones it reused.
func (s *Store) CellMembers(ctx context.Context, experimentID string) (map[string]map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.flow_run_id, m.run_id FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE r.experiment_id = ?`, experimentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var fr, run string
		if err := rows.Scan(&fr, &run); err != nil {
			return nil, err
		}
		if out[fr] == nil {
			out[fr] = map[string]bool{}
		}
		out[fr][run] = true
	}
	return out, rows.Err()
}

func (s *Store) upstreamsOf(ctx context.Context, runIDs []string) ([]string, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(runIDs)), ",")
	args := make([]any, len(runIDs))
	for i, id := range runIDs {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT upstream_run_id FROM run_inputs WHERE run_id IN (`+ph+`) AND kind IN ('read', 'wait')`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	sort.Strings(out)
	return out, rows.Err()
}

// combineStatus folds shard statuses: failed > killed > live > success.
func combineStatus(a, b string) string {
	rank := func(s string) int {
		switch s {
		case "failed":
			return 3
		case "killed":
			return 2
		case "success":
			return 0
		}
		return 1
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// ProjectRun returns a run of a project ({{@tk-…}}); (nil, nil) when the
// project has no such run.
func (s *Store) ProjectRun(ctx context.Context, project, runID string) (*Run, error) {
	r, err := s.GetRun(ctx, runID)
	if err != nil || r == nil || r.ProjectName != project {
		if err == sql.ErrNoRows {
			err = nil
		}
		return nil, err
	}
	return r, nil
}
