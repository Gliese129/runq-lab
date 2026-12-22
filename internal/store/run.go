package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Run maps to the `runs` table: one execution (tk-…). Unlike
// scheduler.Task (an in-memory scheduling object), Run is a pure
// data-transfer object whose field types mirror the DB schema.
type Run struct {
	ID string
	// FlowRunID is the flow run the run was born in; later flow runs that
	// reuse it list it as a member.
	FlowRunID string
	// Step is the flow step that made it.
	Step string
	// CellID is its cell ("" = in no table); ExperimentID is that cell's
	// table. Version is the cell's vN (shards of one execution share it),
	// given at insert from the cell's counter and never changed.
	CellID       string
	ExperimentID string
	Version      int
	// ShardIndex/ShardCount: the shard this run is of its execution.
	ShardIndex int
	ShardCount int
	// SchedJobID groups packed runs into one scheduler job (0 = its own).
	SchedJobID int64
	// CellKey hashes its experiment params: with the table (or, out of
	// every table, the flow and step) it is the run's identity for reuse.
	CellKey string
	// Template is the step's command template, as reuse compares it.
	Template      string
	ProjectName   string
	Command       string
	ParamsJSON    string // JSON-serialized parameter map
	GPUsNeeded    int
	GPUs          string // comma-separated GPU indices, e.g. "0,1,3"
	Status        string
	KillRequested bool
	PID           int
	StartTime     int64 // /proc starttime (Unix timestamp) for reclaim validation
	LogPath       string
	WorkingDir    string
	EnvJSON       string // JSON-serialized environment variable map
	Resumable     bool
	ExtraArgs     string
	UID           int // submitting user's UID
	Timeout       int // timeout in seconds, 0 = no timeout
	EnqueuedAt    time.Time
	StartedAt     *time.Time
	FinishedAt    *time.Time
	TimingJSON    string

	// L2-C: per-task workspace at <root>/<job_id>/<task_id>.
	// Holds params.json, wandb_config.json (optional), metrics.jsonl, checkpoints/.
	// Created by service.JobService.SubmitJob, read by SDK via RUNQ_TASK_DIR env.
	TaskDir string

	// Target is the compute target this task was submitted to (e.g. "local",
	// "tsubame"). Phase 1: MultiBackend routing key.
	Target string

	// L2-E: external attempt/job id returned by runqd or an HPC scheduler.
	// Set after handoff and used by refresh to map a task back to its execution
	// record for status and cancellation.
	ExternalID string

	// L2-E: provenance of Status — "" | wrapper | scheduler | inferred | runq |
	// submit | retry. Reconciliation applies the closed evidence-precedence matrix:
	// wrapper/runq terminals are hard; scheduler/submit/inferred evidence is
	// correctable only by an allowed stronger fact.
	StatusSource string

	// RQ-74: verbatim failure evidence for pre-run failures (submit rejection:
	// scheduler stderr + exit code + rendered command).
	// Empty for tasks that reached the run phase — those self-report through
	// logs/status.json. Cleared on requeue (a new attempt starts clean).
	FailureDetail string

	// Phase 2D: scheduler-native state token (e.g. "CONFIGURING", "COMPLETING").
	// Written by the probe layer before ParseSignal collapses it. Empty for
	// daemon tasks or when no probe has run yet.
	NativeState string
	// Phase 2D: scheduler queue (Slurm partition, PBS/SGE queue). Captured
	// from probe output when available.
	Queue string

	// RQ-75: semantic hash of the target config generation that OWNS this
	// task. Kill/log/refresh route to the owning lane (a retiring old
	// generation keeps tracking its tasks on the old endpoint). '' = legacy
	// row, adopted by the active lane.
	TargetGeneration string
	// Location is the filesystem the task's directory lives on, recorded
	// at submit: "ssh:<user>@<host>:<port>" or "local:<controller id>".
	// Who reads or writes its files (results, job.json, appends next to
	// it) follows it, not the lane generation — which a config edit that
	// moves no file (max_inflight) also changes. '' = not recorded.
	Location string
	// MaxInflightExempt is the slot policy captured when submit.cmd was rendered.
	MaxInflightExempt bool
	// SchedName is its scheduler job name ({{name}} of the submit template:
	// what qstat / squeue print), fixed at submit.
	SchedName string
}

// RunFilter holds optional filter criteria for ListRuns.
// Zero values mean "no filter".
type RunFilter struct {
	VisibleOnly bool // default user-facing lists hide archived jobs/projects

	// LiveOnly keeps the runs the tables show (shown_runs: per cell, the
	// selected flow run's or the latest version).
	LiveOnly bool
	// KillRequested selects versions with a durable, unsettled cancellation.
	KillRequested bool

	Status string // filter by status; empty = no filter
	// FlowRunID keeps a flow run's members (started or reused by it).
	FlowRunID string
	// ExperimentID keeps one table's runs.
	ExperimentID string
	Target       string // filter by target; empty = no filter
	Limit        int    // page size; 0 = no limit (D20: SQL-level pagination)
	Offset       int    // page start; only applied when Limit > 0
	// Scope confines the result to rows the querying LANE owns (RQ-75
	// generation isolation). nil = no ownership filter (user-facing list
	// views see everything).
	Scope *LaneScope
}

// allRunColumns lists every column in the tasks table.
// Defined once so SELECT and Scan stay in sync; adding a column means editing one place.
const allRunColumns = `id, flow_run_id, project_name, command, params_json,
	gpus_needed, gpus, status, retry_count, max_retry,
	pid, start_time, log_path, working_dir, env_json,
	resumable, extra_args, uid, timeout,
	enqueued_at, started_at, finished_at, task_dir, target, external_id, status_source, kill_requested,
	native_state, queue, failure_detail, target_generation, timing_json, step, cell_id, experiment_id, version,
	shard_index, shard_count, sched_job_id, cell_key, template, location, max_inflight_exempt, sched_name`

// scanTask reads one result row into a Run.
// Column order must match allRunColumns.
func scanRun(scanner interface{ Scan(dest ...any) error }) (*Run, error) {
	var t Run
	var (
		gpus          sql.NullString
		pid           sql.NullInt64
		startTime     sql.NullInt64
		logPath       sql.NullString
		workingDir    sql.NullString
		envJSON       sql.NullString
		resumable     int
		extraArgs     sql.NullString
		uid           sql.NullInt64
		timeout       sql.NullInt64
		enqueuedAt    int64
		startedAt     sql.NullInt64
		finishedAt    sql.NullInt64
		taskDir       sql.NullString
		externalID    sql.NullString
		statusSource  sql.NullString
		killRequested int
		nativeState   sql.NullString
		queue         sql.NullString
		failureDetail sql.NullString
		targetGen     sql.NullString
		timingJSON    sql.NullString
		cellID        sql.NullString
		schedJob      sql.NullInt64
		location      sql.NullString
	)

	var target sql.NullString
	err := scanner.Scan(
		&t.ID, &t.FlowRunID, &t.ProjectName, &t.Command, &t.ParamsJSON,
		&t.GPUsNeeded, &gpus, &t.Status, new(int), new(int),
		&pid, &startTime, &logPath, &workingDir, &envJSON,
		&resumable, &extraArgs, &uid, &timeout, &enqueuedAt, &startedAt, &finishedAt,
		&taskDir, &target, &externalID, &statusSource, &killRequested,
		&nativeState, &queue, &failureDetail, &targetGen, &timingJSON, &t.Step, &cellID, &t.ExperimentID, &t.Version,
		&t.ShardIndex, &t.ShardCount, &schedJob, &t.CellKey, &t.Template, &location, &t.MaxInflightExempt, &t.SchedName,
	)
	if err != nil {
		return nil, err
	}

	t.GPUs = gpus.String
	t.CellID = cellID.String
	t.SchedJobID = schedJob.Int64
	t.PID = int(pid.Int64)
	t.StartTime = startTime.Int64
	t.LogPath = logPath.String
	t.WorkingDir = workingDir.String
	t.EnvJSON = envJSON.String
	t.Resumable = resumable != 0
	t.ExtraArgs = extraArgs.String
	t.UID = int(uid.Int64)
	t.Timeout = int(timeout.Int64)
	t.EnqueuedAt = time.Unix(enqueuedAt, 0)
	t.StartedAt = unixToNullTime(startedAt)
	t.FinishedAt = unixToNullTime(finishedAt)
	t.TaskDir = taskDir.String
	t.Target = target.String
	if t.Target == "" {
		t.Target = "local"
	}
	t.ExternalID = externalID.String
	t.StatusSource = statusSource.String
	t.KillRequested = killRequested != 0
	t.NativeState = nativeState.String
	t.Queue = queue.String
	t.FailureDetail = failureDetail.String
	t.TargetGeneration = targetGen.String
	t.Location = location.String
	t.TimingJSON = timingJSON.String

	return &t, nil
}

// InsertRun adds one run to the flow run it names (born in it, out of
// every table unless it names its cell); a flow run that does not exist yet
// is made bare (ImportFlowRun). Submission goes through InsertFlowRun.
func (s *Store) InsertRun(ctx context.Context, t *Run) error {
	if t.FlowRunID != "" {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flow_runs WHERE id = ?`, t.FlowRunID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if err := s.ImportFlowRun(ctx, FlowRun{ID: t.FlowRunID, ProjectName: t.ProjectName, Target: t.Target, CreatedAt: t.EnqueuedAt}, nil); err != nil {
				return fmt.Errorf("make flow run %s: %w", t.FlowRunID, err)
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if err := insertRunTx(ctx, tx, t); err != nil {
		return err
	}
	if t.FlowRunID != "" {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO flow_run_members (flow_run_id, run_id, step, role) VALUES (?, ?, ?, 'new')`, t.FlowRunID, t.ID, t.Step); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE flow_runs SET total_runs = (SELECT COUNT(*) FROM flow_run_members WHERE flow_run_id = ?) WHERE id = ?`, t.FlowRunID, t.FlowRunID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// insertRunTx inserts a run row as given (its version already decided).
func insertRunTx(ctx context.Context, tx *sql.Tx, t *Run) error {
	initializeTaskTiming(t)
	if t.ShardCount < 1 {
		t.ShardCount = 1
	}
	query := `INSERT INTO runs (
		id, flow_run_id, project_name, command, params_json,
		gpus_needed, gpus, status, retry_count, max_retry,
		pid, start_time, log_path, working_dir, env_json,
		resumable, extra_args, uid, timeout,
		enqueued_at, started_at, finished_at, task_dir, target, external_id, status_source, kill_requested,
		native_state, queue, failure_detail, target_generation, timing_json, step, cell_id, experiment_id, version,
		shard_index, shard_count, sched_job_id, cell_key, template, location, max_inflight_exempt, sched_name
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	resumable := 0
	if t.Resumable {
		resumable = 1
	}
	killRequested := 0
	if t.KillRequested {
		killRequested = 1
	}

	_, err := tx.ExecContext(ctx, query,
		t.ID, t.FlowRunID, t.ProjectName, t.Command, t.ParamsJSON,
		t.GPUsNeeded, nullString(t.GPUs), t.Status, 0, 0,
		nullInt(t.PID), nullInt64(t.StartTime), nullString(t.LogPath),
		nullString(t.WorkingDir), nullString(t.EnvJSON),
		resumable, t.ExtraArgs, nullInt(t.UID), nullInt(t.Timeout),
		t.EnqueuedAt.Unix(),
		nullTimeToUnix(t.StartedAt), nullTimeToUnix(t.FinishedAt),
		nullString(t.TaskDir), targetOrDefault(t.Target), nullString(t.ExternalID), nullString(t.StatusSource), killRequested,
		nullString(t.NativeState), nullString(t.Queue), nullString(t.FailureDetail),
		t.TargetGeneration, nullString(t.TimingJSON), t.Step, nullString(t.CellID), t.ExperimentID, t.Version,
		t.ShardIndex, t.ShardCount, nullInt64(t.SchedJobID), t.CellKey, t.Template, t.Location, t.MaxInflightExempt, t.SchedName,
	)
	return err
}

// allowedStatusFields is the whitelist of column names that UpdateRunStatus
// accepts. Any key not in this set is rejected to prevent accidental SQL
// injection from future callers.
var allowedStatusFields = map[string]bool{
	"timing_json":       true,
	"pid":               true,
	"gpus":              true,
	"start_time":        true,
	"started_at":        true,
	"finished_at":       true,
	"log_path":          true,
	"working_dir":       true,
	"env_json":          true,
	"external_id":       true,
	"status_source":     true,
	"extra_args":        true,
	"native_state":      true,
	"target_generation": true,
	"queue":             true,
	"failure_detail":    true,
	"kill_requested":    true,
}

// ErrRunStatusConflict means a conditional task transition lost a race with
// another durable transition. Callers should reload the row rather than
// retrying an observation made against the old observation.
var ErrRunStatusConflict = errors.New("task status transition conflict")

const (
	expectedStatusField           = "__expected_status"
	expectedStatusSourceField     = "__expected_status_source"
	expectedTargetGenerationField = "__expected_target_generation"
	expectedExternalIDField       = "__expected_external_id"
)

// FenceRunStatusUpdate attaches the durable identity of the task execution
// that produced a transition. The metadata travels through lifecycle funnels
// in fields but is consumed as WHERE predicates by UpdateRunStatus; it is
// never written as task data.
func FenceRunStatusUpdate(fields map[string]any, expected Run) {
	fields[expectedStatusField] = expected.Status
	fields[expectedStatusSourceField] = expected.StatusSource
	fields[expectedTargetGenerationField] = expected.TargetGeneration
	fields[expectedExternalIDField] = expected.ExternalID
}

// CarryRunStatusFence preserves execution identity when lifecycle reducers
// replace evidence fields. A stronger verdict or generation still wins.
func CarryRunStatusFence(dst, src map[string]any) {
	for _, key := range []string{
		expectedStatusField,
		expectedStatusSourceField,
		expectedTargetGenerationField,
		expectedExternalIDField,
	} {
		if value, ok := src[key]; ok {
			dst[key] = value
		}
	}
}

// SetRunKillRequested durably records or clears user cancellation intent on
// an unsettled task. The conditional update prevents a racing request from
// attaching stale intent after the task has already settled.
//
// A request covers every unsettled run of the same scheduler job: cancelling
// the job is the only way to stop one of them. Clearing covers the run alone.
func (s *Store) SetRunKillRequested(ctx context.Context, taskID string, requested bool) (bool, error) {
	value := 0
	if requested {
		value = 1
	}
	settled, cutoff := SettledSQL(time.Now())
	result, err := s.db.ExecContext(ctx, `
		UPDATE runs SET kill_requested = ?1
		WHERE (id = ?2 OR (?1 = 1 AND sched_job_id = (SELECT sched_job_id FROM runs WHERE id = ?2)))
		AND NOT `+strings.Replace(settled, "?", "?3", 1), value, taskID, cutoff)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	var status string
	if err := s.db.QueryRowContext(ctx, `SELECT status FROM runs WHERE id = ?`, taskID).Scan(&status); err != nil {
		if err == sql.ErrNoRows {
			return false, fmt.Errorf("run %q not found", taskID)
		}
		return false, err
	}
	return false, nil
}

// UpdateRunStatus updates a task's status and any extra fields.
//
// fields is a map of column name → new value for additional columns to update.
// Only columns listed in allowedStatusFields are accepted; unknown keys return
// an error.
//
// Example:
//
//	store.UpdateRunStatus(ctx, id, "running", map[string]any{
//	    "pid": 12345, "gpus": "0,1", "started_at": time.Now().Unix(),
//	})
func (s *Store) UpdateRunStatus(ctx context.Context, taskID string, status string, fields map[string]any) error {
	return s.UpdateRunStatuses(ctx, []RunStatusUpdate{{ID: taskID, Status: status, Fields: fields}})
}

// RunStatusUpdate is one UpdateRunStatus call of a batch.
type RunStatusUpdate struct {
	ID     string
	Status string
	Fields map[string]any
}

// UpdateRunStatuses applies every update or none: the runs packed into one
// scheduler job are submitted, requeued and lost together.
func (s *Store) UpdateRunStatuses(ctx context.Context, updates []RunStatusUpdate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	for _, u := range updates {
		if err := updateRunStatusTx(ctx, tx, u.ID, u.Status, u.Fields); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func updateRunStatusTx(ctx context.Context, tx *sql.Tx, taskID string, status string, fields map[string]any) error {
	setClauses := []string{"status = ?"}
	args := []any{status}
	whereClauses := []string{"id = ?"}
	whereArgs := []any{taskID}
	fenced := false
	if status == "pending" || status == "submitting" || status == "unknown" {
		// Submission-phase statuses never replace a terminal one.
		whereClauses = append(whereClauses, "status NOT IN ('success', 'failed', 'killed')")
	} else if !IsTerminalTaskStatus(status) {
		// Settled is absorbing: a live status may replace only a
		// provisional terminal (see settled.go).
		settled, cutoff := SettledSQL(time.Now())
		whereClauses = append(whereClauses, "NOT "+settled)
		whereArgs = append(whereArgs, cutoff)
	}

	if expected, ok := fields[expectedStatusField]; ok {
		fenced = true
		whereClauses = append(whereClauses, "status = ?")
		whereArgs = append(whereArgs, expected)
	}
	if expected, ok := fields[expectedStatusSourceField]; ok {
		whereClauses = append(whereClauses, "COALESCE(status_source, '') = ?")
		whereArgs = append(whereArgs, expected)
	}
	if expected, ok := fields[expectedTargetGenerationField]; ok {
		whereClauses = append(whereClauses, "COALESCE(target_generation, '') = ?")
		whereArgs = append(whereArgs, expected)
	}
	if expected, ok := fields[expectedExternalIDField]; ok {
		whereClauses = append(whereClauses, "COALESCE(external_id, '') = ?")
		whereArgs = append(whereArgs, expected)
	}

	for col, val := range fields {
		switch col {
		case expectedStatusField, expectedStatusSourceField,
			expectedTargetGenerationField, expectedExternalIDField:
			continue
		}
		if !allowedStatusFields[col] {
			return fmt.Errorf("UpdateRunStatus: column %q not in whitelist", col)
		}
		setClauses = append(setClauses, col+" = ?")
		args = append(args, val)
	}

	query := fmt.Sprintf("UPDATE runs SET %s WHERE %s",
		strings.Join(setClauses, ", "), strings.Join(whereClauses, " AND "))
	args = append(args, whereArgs...)

	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		if fenced || len(whereClauses) > 1 {
			return fmt.Errorf("%w for task %q", ErrRunStatusConflict, taskID)
		}
		return fmt.Errorf("run %q not found", taskID)
	}
	if ext, ok := fields["external_id"]; ok {
		_, err = tx.ExecContext(ctx, `UPDATE sched_jobs SET external_id = COALESCE(?1, ''),
			status = CASE WHEN COALESCE(?1, '') = '' THEN 'pending' ELSE 'submitted' END
			WHERE id = (SELECT sched_job_id FROM runs WHERE id = ?2)`, ext, taskID)
	}
	return err
}

// PackRuns lists the runs of one scheduler job in the order it runs them.
// The first one's directory holds pack.sh and the submit command.
func (s *Store) PackRuns(ctx context.Context, schedJobID int64) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT %s FROM runs WHERE sched_job_id = ? ORDER BY rowid`, allRunColumns), schedJobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// ── Orphan marking ─────────────────────────────────────────────────────────
//
// A task is "orphaned" when its task_dir has been confirmed missing (deleted
// by the user, or purged by a cluster scratch policy). Marking is REVERSIBLE
// metadata — detection marks, only an explicit `runq clean --orphan` deletes.

// MarkRunOrphaned stamps orphaned_at (idempotent: keeps the first stamp).
func (s *Store) MarkRunOrphaned(ctx context.Context, taskID string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE runs SET orphaned_at = ? WHERE id = ? AND orphaned_at IS NULL",
		at.Unix(), taskID)
	return err
}

// ClearRunOrphaned removes the orphan mark (the directory reappeared —
// e.g. restored from backup, or the earlier observation was wrong).
func (s *Store) ClearRunOrphaned(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE runs SET orphaned_at = NULL WHERE id = ?", taskID)
	return err
}

// ListOrphanedRuns returns tasks currently marked orphaned, optionally
// scoped to one target.
func (s *Store) ListOrphanedRuns(ctx context.Context, target string) ([]Run, error) {
	query := fmt.Sprintf("SELECT %s FROM runs WHERE orphaned_at IS NOT NULL", allRunColumns)
	var args []any
	if target != "" {
		query += " AND target = ?"
		args = append(args, target)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Run
	for rows.Next() {
		t, serr := scanRun(rows)
		if serr != nil {
			return nil, serr
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// GetTask returns a single task by ID. Returns (nil, nil) if not found.
func (s *Store) GetRun(ctx context.Context, taskID string) (*Run, error) {
	query := fmt.Sprintf("SELECT %s FROM runs WHERE id = ?", allRunColumns)
	row := s.db.QueryRowContext(ctx, query, taskID)

	t, err := scanRun(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// ListTasks queries tasks with optional status/job filters.
func (s *Store) ListRuns(ctx context.Context, filter RunFilter) ([]Run, error) {
	var where []string
	var args []any

	if filter.Status != "" {
		where = append(where, "status = ?")
		args = append(args, filter.Status)
	}
	if filter.VisibleOnly {
		where = append(where, "EXISTS (SELECT 1 FROM flow_runs f JOIN projects p ON p.name = f.project_name WHERE f.id = runs.flow_run_id AND f.archived_at IS NULL AND p.archived_at IS NULL)")
	}
	if filter.FlowRunID != "" {
		where = append(where, "id IN (SELECT run_id FROM flow_run_members WHERE flow_run_id = ?)")
		args = append(args, filter.FlowRunID)
	}
	if filter.ExperimentID != "" {
		where = append(where, "experiment_id = ?")
		args = append(args, filter.ExperimentID)
	}
	if filter.LiveOnly {
		where = append(where, "id IN (SELECT run_id FROM shown_runs)")
	}
	if filter.KillRequested {
		settled, cutoff := SettledSQL(time.Now())
		where = append(where, "kill_requested = 1 AND NOT "+settled)
		args = append(args, cutoff)
	}
	if filter.Target != "" {
		where = append(where, "target = ?")
		args = append(args, filter.Target)
	}
	if filter.Scope != nil {
		cl, sargs := filter.Scope.whereClause()
		where = append(where, cl)
		args = append(args, sargs...)
	}

	query := fmt.Sprintf("SELECT %s FROM runs", allRunColumns)
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY enqueued_at ASC"
	if filter.Limit > 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, filter.Limit, filter.Offset)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Run
	for rows.Next() {
		t, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// CountTasks returns the number of tasks matching the filter (ignoring
// Limit/Offset) — the pagination envelope's `total` (D20).
func (s *Store) CountRuns(ctx context.Context, filter RunFilter) (int, error) {
	var where []string
	var args []any
	if filter.Status != "" {
		where = append(where, "status = ?")
		args = append(args, filter.Status)
	}
	if filter.VisibleOnly {
		where = append(where, "EXISTS (SELECT 1 FROM flow_runs f JOIN projects p ON p.name = f.project_name WHERE f.id = runs.flow_run_id AND f.archived_at IS NULL AND p.archived_at IS NULL)")
	}
	if filter.FlowRunID != "" {
		where = append(where, "id IN (SELECT run_id FROM flow_run_members WHERE flow_run_id = ?)")
		args = append(args, filter.FlowRunID)
	}
	if filter.ExperimentID != "" {
		where = append(where, "experiment_id = ?")
		args = append(args, filter.ExperimentID)
	}
	if filter.LiveOnly {
		where = append(where, "id IN (SELECT run_id FROM shown_runs)")
	}
	if filter.KillRequested {
		settled, cutoff := SettledSQL(time.Now())
		where = append(where, "kill_requested = 1 AND NOT "+settled)
		args = append(args, cutoff)
	}
	if filter.Target != "" {
		where = append(where, "target = ?")
		args = append(args, filter.Target)
	}
	query := "SELECT COUNT(*) FROM runs"
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// FlowRunTargets lists the distinct targets a flow run's members run on.
func (s *Store) FlowRunTargets(ctx context.Context, flowRunID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT target FROM runs WHERE id IN (SELECT run_id FROM flow_run_members WHERE flow_run_id = ?) AND target != '' ORDER BY target`, flowRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListRunsForFlowRuns returns the members of the given flow runs (each run
// once). Returns nil, nil for an empty input slice.
func (s *Store) ListRunsForFlowRuns(ctx context.Context, flowRunIDs []string) ([]Run, error) {
	if len(flowRunIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(flowRunIDs))
	args := make([]any, len(flowRunIDs))
	for i, id := range flowRunIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf("SELECT %s FROM runs WHERE id IN (SELECT run_id FROM flow_run_members WHERE flow_run_id IN (%s)) ORDER BY enqueued_at ASC",
		allRunColumns, strings.Join(placeholders, ","))
	return s.queryRuns(ctx, query, args...)
}

func (s *Store) queryRuns(ctx context.Context, query string, args ...any) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Run
	for rows.Next() {
		t, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// ListActiveRuns returns every nonterminal task, ordered by enqueue time.
// Called at daemon startup to rebuild the in-memory Queue.
func (s *Store) ListActiveRuns(ctx context.Context) ([]Run, error) {
	query := fmt.Sprintf(
		"SELECT %s FROM runs WHERE status IN %s ORDER BY enqueued_at ASC",
		allRunColumns, ActiveStatusesSQL(),
	)
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Run
	for rows.Next() {
		t, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// ListFinishedRunsBefore returns tasks in terminal states finished before the cutoff.
// Terminal states: success, failed, killed.
func (s *Store) ListFinishedRunsBefore(ctx context.Context, cutoff time.Time) ([]Run, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM runs
		 WHERE status IN ('success', 'failed', 'killed')
		   AND finished_at IS NOT NULL
		   AND finished_at < ?
		 ORDER BY finished_at ASC`, allRunColumns)

	rows, err := s.db.QueryContext(ctx, query, cutoff.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Run
	for rows.Next() {
		t, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// DeleteTask removes a single task by ID.
func (s *Store) DeleteRun(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM runs WHERE id = ?", taskID)
	return err
}

// ListArchivedRuns returns runs born in archived flow runs.
func (s *Store) ListArchivedRuns(ctx context.Context) ([]Run, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM runs WHERE flow_run_id IN (
			SELECT id FROM flow_runs WHERE archived_at IS NOT NULL
		) ORDER BY enqueued_at ASC`, allRunColumns)
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Run
	for rows.Next() {
		t, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// ListFinishedTasks returns all tasks in terminal states (no time filter).
func (s *Store) ListFinishedRuns(ctx context.Context) ([]Run, error) {
	query := fmt.Sprintf(
		`SELECT %s FROM runs
		 WHERE status IN ('success', 'failed', 'killed')
		 ORDER BY finished_at ASC`, allRunColumns)
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Run
	for rows.Next() {
		t, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// DeleteOrphanFlowRuns removes settled flow runs none of whose members
// remain.
func (s *Store) DeleteOrphanFlowRuns(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx,
		fmt.Sprintf(`DELETE FROM flow_runs WHERE status IN %s
		 AND NOT EXISTS (SELECT 1 FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE m.flow_run_id = flow_runs.id)`, TerminalFlowRunStatusesSQL()))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ── Helpers ──

// nullTimeToUnix converts *time.Time to sql.NullInt64 for DB writes.
func nullTimeToUnix(t *time.Time) sql.NullInt64 {
	if t == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.Unix(), Valid: true}
}

// unixToNullTime converts sql.NullInt64 back to *time.Time for DB reads.
func unixToNullTime(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := time.Unix(n.Int64, 0)
	return &t
}

// nullString converts an empty string to sql.NullString (stored as NULL rather than "").
func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

// nullInt converts 0 to sql.NullInt64 (PID=0 means not started → store NULL).
func nullInt(n int) sql.NullInt64 {
	if n == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(n), Valid: true}
}

// nullInt64 converts 0 to sql.NullInt64.
func nullInt64(n int64) sql.NullInt64 {
	if n == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: n, Valid: true}
}

// RunDirs lists the runs with a recorded directory of a project, or of one
// flow run's members when flowRunID is set — the fields that say which
// filesystem holds the directory (target, generation, location) and the
// directory. Used to find id-named directories on disk (markers).
func (s *Store) RunDirs(ctx context.Context, projectName, flowRunID string) ([]Run, error) {
	where, arg := "project_name = ?", projectName
	if flowRunID != "" {
		where, arg = "id IN (SELECT run_id FROM flow_run_members WHERE flow_run_id = ?)", flowRunID
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(target, ''), COALESCE(target_generation, ''), COALESCE(location, ''), task_dir FROM runs WHERE `+where+
		` AND task_dir IS NOT NULL AND task_dir != ''`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.Target, &r.TargetGeneration, &r.Location, &r.TaskDir); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FlowRunRuns lists a flow run's members in plan order (the order they
// were added at submit).
func (s *Store) FlowRunRuns(ctx context.Context, flowRunID string) ([]Run, error) {
	return s.queryRuns(ctx, fmt.Sprintf(`SELECT %s FROM runs r JOIN flow_run_members m ON m.run_id = r.id
		WHERE m.flow_run_id = ? ORDER BY m.rowid`, prefixed(allRunColumns, "r.")), flowRunID)
}
