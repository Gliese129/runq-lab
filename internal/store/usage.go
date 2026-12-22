package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// FlowRunUsage is what a job's directory held when measured (see flow_run_usage).
// RunCount is the number of task directories the bytes are spread over.
type FlowRunUsage struct {
	FlowRunID  string
	Bytes      int64
	Files      int64
	RunCount   int
	MeasuredAt time.Time
}

// UpsertFlowRunUsage records a measurement, keeping the larger bytes/files of
// the old and new one (a job's footprint doesn't shrink when its
// checkpoints are cleaned).
func (s *Store) UpsertFlowRunUsage(ctx context.Context, u FlowRunUsage) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO flow_run_usage (flow_run_id, bytes, files, run_count, measured_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(flow_run_id) DO UPDATE SET
		 bytes = MAX(flow_run_usage.bytes, excluded.bytes),
		 files = MAX(flow_run_usage.files, excluded.files),
		 run_count = MAX(flow_run_usage.run_count, excluded.run_count),
		 measured_at = excluded.measured_at`,
		u.FlowRunID, u.Bytes, u.Files, u.RunCount, u.MeasuredAt.Unix())
	return err
}

// GetFlowRunUsage returns a job's measurement, nil when never measured.
func (s *Store) GetFlowRunUsage(ctx context.Context, jobID string) (*FlowRunUsage, error) {
	var u FlowRunUsage
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT flow_run_id, bytes, files, run_count, measured_at FROM flow_run_usage WHERE flow_run_id = ?`, jobID).
		Scan(&u.FlowRunID, &u.Bytes, &u.Files, &u.RunCount, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.MeasuredAt = time.Unix(at, 0)
	return &u, nil
}

// RunFootprint is the largest per-task usage among a project's measured
// jobs; bytes and files may come from different jobs (each names its own).
type RunFootprint struct {
	BytesPerRun    int64
	BytesFlowRunID string
	FilesPerRun    int64
	FilesFlowRunID string
	FlowRuns       int // measured jobs considered
}

// ProjectRunFootprint returns the project's largest per-task bytes and
// files, ok=false when none of its jobs has been measured.
func (s *Store) ProjectRunFootprint(ctx context.Context, project string) (RunFootprint, bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.flow_run_id, u.bytes, u.files, u.run_count
		FROM flow_run_usage u JOIN flow_runs j ON j.id = u.flow_run_id
		WHERE j.project_name = ? AND u.run_count > 0`, project)
	if err != nil {
		return RunFootprint{}, false, err
	}
	defer rows.Close()
	var fp RunFootprint
	for rows.Next() {
		var id string
		var bytes, files int64
		var n int
		if err := rows.Scan(&id, &bytes, &files, &n); err != nil {
			return RunFootprint{}, false, err
		}
		fp.FlowRuns++
		if b := bytes / int64(n); b > fp.BytesPerRun || fp.BytesFlowRunID == "" {
			fp.BytesPerRun, fp.BytesFlowRunID = b, id
		}
		if f := files / int64(n); f > fp.FilesPerRun || fp.FilesFlowRunID == "" {
			fp.FilesPerRun, fp.FilesFlowRunID = f, id
		}
	}
	return fp, fp.FlowRuns > 0, rows.Err()
}
