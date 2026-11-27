package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	"github.com/gliese129/runq-lab/internal/utils"
)

//go:embed schema.sql
var schemaSQL string

// Migrate executes schema.sql against the database, then runs idempotent
// ALTER TABLE steps for columns that were added to existing tables in later
// versions (CREATE TABLE IF NOT EXISTS does NOT add columns to pre-existing
// tables, so each new column needs explicit handling here).
//
// All steps are safe to run repeatedly. They run without a deadline: an
// upgrade of a large database (or a slow machine) must finish its
// migration, never stop half-way on a timeout and leave the service down.
func (s *Store) Migrate() error {
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}
	if err := s.addMissingColumns(ctx); err != nil {
		return err
	}
	if err := s.archiveLegacyMetrics(ctx); err != nil {
		return err
	}
	return s.recomputeSettledJobs(ctx)
}

// archiveLegacyMetrics preserves raw metric points created by releases before
// the streaming summary/pyramid design. Current code no longer reads or writes
// this table, but deleting it during startup would make an otherwise routine
// binary upgrade destructive. Renaming is an O(1) SQLite schema operation, so
// even databases with millions of historical points remain cheap to upgrade.
//
// New databases never create either table. If a prior/manual migration already
// created the archive, leave any additional `metrics` table untouched too: an
// ambiguous duplicate is safer than discarding user data.
func (s *Store) archiveLegacyMetrics(ctx context.Context) error {
	hasMetrics, err := tableExists(ctx, s.db, "metrics")
	if err != nil {
		return fmt.Errorf("inspect legacy metrics table: %w", err)
	}
	if !hasMetrics {
		return nil
	}
	hasArchive, err := tableExists(ctx, s.db, "metrics_legacy_v1")
	if err != nil {
		return fmt.Errorf("inspect legacy metrics archive: %w", err)
	}
	if hasArchive {
		return nil
	}
	if _, err := s.db.ExecContext(ctx,
		`ALTER TABLE metrics RENAME TO metrics_legacy_v1`); err != nil {
		return fmt.Errorf("archive legacy metrics: %w", err)
	}
	return nil
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var exists int
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM sqlite_master
			WHERE type = 'table' AND name = ?
		)`, name).Scan(&exists)
	return exists == 1, err
}

// settledStatusMigration names the one-time recompute of settled jobs
// (store_migrations): bump it when the terminal rule changes again.
const settledStatusMigration = "settled-status-shown-versions-v1"

// recomputeSettledJobs re-derives, once, the status of every settled job
// with the rule live updates use (refreshJobTx: each cell's shown version —
// pinned, else the latest — and TerminalJobStatus). It replaces the old
// reclassifyDoneJobs, which ran at every start and counted every version
// of a job, history included: a rerun that fixed a failure left the job
// "partial" again after the next restart.
//
// Only settled jobs are touched, and only to another settled status: a job
// whose versions would make it live again, has no tasks, or holds a task
// status outside the known vocabulary keeps what it has (the live
// aggregator owns those). Runs once per database (store_migrations).
func (s *Store) recomputeSettledJobs(ctx context.Context) error {
	var done int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM store_migrations WHERE name = ?`, settledStatusMigration).Scan(&done); err != nil {
		return fmt.Errorf("read store_migrations: %w", err)
	}
	if done > 0 {
		return nil
	}
	if _, err := s.RecomputeSettledJobs(ctx); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO store_migrations (name, applied_at) VALUES (?, strftime('%s','now'))`, settledStatusMigration)
	return err
}

// SettledChange is one settled job whose status a recompute changed.
type SettledChange struct {
	JobID, Name, Project, From, To string
}

// RecomputeSettledJobs applies the live rule to every settled job (see
// recomputeSettledJobs) and returns what changed.
func (s *Store) RecomputeSettledJobs(ctx context.Context) ([]SettledChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(note, ''), project_name, status FROM jobs WHERE status IN `+TerminalJobStatusesSQL()+` ORDER BY created_at`)
	if err != nil {
		return nil, fmt.Errorf("list settled jobs: %w", err)
	}
	type settled struct{ id, name, project, status string }
	var jobs []settled
	for rows.Next() {
		var j settled
		if err := rows.Scan(&j.id, &j.name, &j.project, &j.status); err != nil {
			rows.Close()
			return nil, err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	var changes []SettledChange
	for _, j := range jobs {
		// A row this code cannot read keeps its status: an upgrade must
		// never stop the service over one old job.
		status, err := s.recomputeSettledJob(ctx, j.id)
		if err != nil {
			continue
		}
		if status != "" && status != j.status {
			changes = append(changes, SettledChange{JobID: j.id, Name: j.name, Project: j.project, From: j.status, To: status})
		}
	}
	return changes, nil
}

// recomputeSettledJob refreshes one settled job in a transaction and keeps
// the result only when it is settled too; "" = left as it was.
func (s *Store) recomputeSettledJob(ctx context.Context, jobID string) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	tasks, err := jobTasksTx(ctx, tx, jobID)
	if err != nil {
		return "", err
	}
	if len(tasks) == 0 {
		return "", nil
	}
	for _, t := range tasks {
		if !IsTerminalTaskStatus(t.Status) {
			return "", nil
		}
	}
	status, _, err := refreshJobTx(ctx, tx, jobID, false)
	if err != nil || !IsTerminalJobStatus(status) {
		return "", nil // unknown vocabulary or live again: not ours to settle
	}
	return status, tx.Commit()
}

// addMissingColumns is the home for "tables already existed in an older schema,
// add this column" steps. Each addColumnIfMissing call is a no-op if the column
// is already present, so this is safe across daemon upgrades.
func (s *Store) addMissingColumns(ctx context.Context) error {
	// L2-C: task_dir holds the per-task workspace at <root>/<job_id>/<task_id>.
	// Without this, daemon restart can't locate the metrics.jsonl from reclaimed tasks.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "task_dir", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.task_dir: %w", err)
	}
	// RQ-75: lane-generation ownership. '' (pre-upgrade rows) is adopted by
	// the target's ACTIVE lane.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "target_generation", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("add tasks.target_generation: %w", err)
	}
	// Task execution timeouts predate the explicit migration list. Existing
	// databases whose tasks table was created before this column was added must
	// be upgraded before the normal task SELECT list can be queried.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "timeout", "INTEGER"); err != nil {
		return fmt.Errorf("add tasks.timeout: %w", err)
	}
	// L2-E: external_id holds the runqd attempt id or HPC scheduler job id so
	// refresh can map a task back to its execution record.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "external_id", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.external_id: %w", err)
	}
	// L2-E: status_source records where a task's status came from (wrapper /
	// scheduler / inferred / runq / submit / retry). Lets refresh treat "inferred"
	// terminals as correctable while hard terminals are final.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "status_source", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.status_source: %w", err)
	}
	// Durable K2 intent: a restart must not forget cancellation that raced a
	// remote submission or an external scheduler response.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "kill_requested", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("add tasks.kill_requested: %w", err)
	}
	if err := addColumnIfMissing(ctx, s.db, "tasks", "max_inflight_exempt", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("add tasks.max_inflight_exempt: %w", err)
	}
	// note: user-supplied experiment note (--note flag or job.yaml note: field).
	if err := addColumnIfMissing(ctx, s.db, "jobs", "note", "TEXT"); err != nil {
		return fmt.Errorf("add jobs.note: %w", err)
	}
	// orphaned_at: set when the task's task_dir has been confirmed missing
	// (rfs.FS-based detection with guardrails; see remote.DetectOrphans).
	// Reversible metadata — detection marks, only `runq clean --orphan`
	// deletes. NULL = not orphaned.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "orphaned_at", "INTEGER"); err != nil {
		return fmt.Errorf("add tasks.orphaned_at: %w", err)
	}
	// refreshed_at: last reconcile of job state from external sources.
	// HPC mode only (hpc.Refresh is the sole writer); always NULL in daemon
	// mode — the daemon is the source of truth, there is nothing to reconcile.
	if err := addColumnIfMissing(ctx, s.db, "jobs", "refreshed_at", "INTEGER"); err != nil {
		return fmt.Errorf("add jobs.refreshed_at: %w", err)
	}
	// archived_at: archive = hide from default lists, keep everything.
	// Lives in its own column (NOT config_json) so project.yaml sync and
	// job config rewrites can never clobber it.
	if err := addColumnIfMissing(ctx, s.db, "jobs", "archived_at", "INTEGER"); err != nil {
		return fmt.Errorf("add jobs.archived_at: %w", err)
	}
	// tags: labels that cut across sections (JSON list; NULL = none).
	if err := addColumnIfMissing(ctx, s.db, "jobs", "tags", "TEXT"); err != nil {
		return fmt.Errorf("add jobs.tags: %w", err)
	}
	if err := addColumnIfMissing(ctx, s.db, "projects", "archived_at", "INTEGER"); err != nil {
		return fmt.Errorf("add projects.archived_at: %w", err)
	}
	// Phase 1: target column for MultiBackend routing. Every job and task
	// records which compute target it was submitted to (e.g. "local",
	// "tsubame"). Defaults to "local" for pre-Phase-1 rows.
	if err := addColumnIfMissing(ctx, s.db, "jobs", "target", "TEXT NOT NULL DEFAULT 'local'"); err != nil {
		return fmt.Errorf("add jobs.target: %w", err)
	}
	if err := addColumnIfMissing(ctx, s.db, "tasks", "target", "TEXT NOT NULL DEFAULT 'local'"); err != nil {
		return fmt.Errorf("add tasks.target: %w", err)
	}
	// Phase 2D: HPC scheduler native state (e.g. Slurm CONFIGURING, COMPLETING).
	// Preserved from probe output before ParseSignal collapses it to a signal enum.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "native_state", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.native_state: %w", err)
	}
	// Phase 2D: scheduler queue/partition (Slurm partition, PBS/SGE queue).
	if err := addColumnIfMissing(ctx, s.db, "tasks", "queue", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.queue: %w", err)
	}
	// RQ-74: failure_detail carries the verbatim evidence for failures that
	// happen BEFORE the task runs (submit rejection: scheduler stderr + exit
	// code + rendered command). The run phase self-reports through logs and
	// status.json; this column extends the same honesty to the birth phase so
	// the death cause is visible in `runq task show` / the dashboard instead
	// of only in daemon logs.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "failure_detail", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.failure_detail: %w", err)
	}
	if err := addColumnIfMissing(ctx, s.db, "tasks", "timing_json", "TEXT"); err != nil {
		return err
	}
	// rc6: immutable project ids. The name stays the join key (renames
	// cascade it); the id names storage directories and survives renames.
	if err := addColumnIfMissing(ctx, s.db, "projects", "id", "TEXT"); err != nil {
		return fmt.Errorf("add projects.id: %w", err)
	}
	if err := s.backfillProjectIDs(ctx); err != nil {
		return err
	}
	// rc6 run names: the row's name within its job.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "run_name", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.run_name: %w", err)
	}
	// rc6 drafts: the draft a job was submitted from.
	if err := addColumnIfMissing(ctx, s.db, "jobs", "draft_id", "TEXT"); err != nil {
		return fmt.Errorf("add jobs.draft_id: %w", err)
	}
	// rc6 sections: NULL = unsorted.
	if err := addColumnIfMissing(ctx, s.db, "jobs", "section_id", "TEXT"); err != nil {
		return fmt.Errorf("add jobs.section_id: %w", err)
	}
	// Views filed under a project section: NULL = project-level.
	if err := addColumnIfMissing(ctx, s.db, "views", "section_id", "TEXT"); err != nil {
		return fmt.Errorf("add views.section_id: %w", err)
	}
	// Appends (--into): the batch a task came from, and the rerun that
	// replaced a failed one.
	if err := addColumnIfMissing(ctx, s.db, "tasks", "batch_seq", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return fmt.Errorf("add tasks.batch_seq: %w", err)
	}
	if err := addColumnIfMissing(ctx, s.db, "tasks", "superseded_by", "TEXT"); err != nil {
		return fmt.Errorf("add tasks.superseded_by: %w", err)
	}
	// Unused since job_snapshots keeps one hash per (job, target,
	// generation); kept so older databases still open.
	if err := addColumnIfMissing(ctx, s.db, "jobs", "job_json_hash", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("add jobs.job_json_hash: %w", err)
	}
	// Result rows from a runq.stats series name their index axes; a
	// section's schema keeps each metric's kind, unit and better.
	if err := addColumnIfMissing(ctx, s.db, "record_latest", "index_json", "TEXT NOT NULL DEFAULT '[]'"); err != nil {
		return fmt.Errorf("add record_latest.index_json: %w", err)
	}
	if err := addColumnIfMissing(ctx, s.db, "record_schema", "kinds_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return fmt.Errorf("add record_schema.kinds_json: %w", err)
	}
	// Version numbers persisted per task (see TaskRow.Version).
	if err := addColumnIfMissing(ctx, s.db, "tasks", "version", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("add tasks.version: %w", err)
	}
	// Where a task's files live, recorded at submit; '' for earlier rows,
	// which keep generation ownership (store.LaneScope.ReadsFiles).
	if err := addColumnIfMissing(ctx, s.db, "tasks", "location", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("add tasks.location: %w", err)
	}
	// Drafts expire instead of being capped per project: NULL until
	// backfilled, 0 = kept until discarded. Drafts open at upgrade get a
	// fresh day, so none vanish on the first start.
	if err := addColumnIfMissing(ctx, s.db, "drafts", "expires_at", "INTEGER"); err != nil {
		return fmt.Errorf("add drafts.expires_at: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE drafts SET expires_at = ? WHERE expires_at IS NULL`,
		time.Now().Add(DraftTTL).Unix()); err != nil {
		return fmt.Errorf("backfill drafts.expires_at: %w", err)
	}
	if err := s.backfillFirstBatches(ctx); err != nil {
		return err
	}
	return s.backfillVersions(ctx)
}

// backfillProjectIDs gives every pre-rc6 project an id, then enforces
// uniqueness.
func (s *Store) backfillProjectIDs(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM projects WHERE id IS NULL OR id = ''`)
	if err != nil {
		return fmt.Errorf("list projects without id: %w", err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	for _, n := range names {
		if _, err := s.db.ExecContext(ctx, `UPDATE projects SET id = ? WHERE name = ?`, utils.GenerateProjectID(), n); err != nil {
			return fmt.Errorf("backfill id for project %q: %w", n, err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_id ON projects(id)`); err != nil {
		return fmt.Errorf("index projects.id: %w", err)
	}
	return nil
}

// addColumnIfMissing inspects the table via PRAGMA table_info and only runs
// ALTER TABLE ... ADD COLUMN when the column is absent. SQLite's ALTER TABLE
// only supports a small subset of changes; ADD COLUMN with a simple type is fine.
//
// Cannot use IF NOT EXISTS in ALTER TABLE prior to SQLite 3.35; the pragma
// pre-check works on every version.
func addColumnIfMissing(ctx context.Context, db *sql.DB, table, column, colType string) error {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("pragma table_info(%s): %w", table, err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid       int
			name      string
			ctypeStr  string
			notnull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctypeStr, &notnull, &dfltValue, &pk); err != nil {
			return fmt.Errorf("scan table_info(%s): %w", table, err)
		}
		if name == column {
			return nil // already present
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colType)
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("%s: %w", stmt, err)
	}
	return nil
}
