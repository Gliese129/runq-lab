package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/tags"
)

// JobRow maps to the `jobs` table in SQLite.
type JobRow struct {
	ID          string
	ProjectName string
	Description string
	Name        string // display name; stored in the legacy `note` column
	// SectionID is the job's section ("" = unsorted); Section is its name.
	SectionID string
	Section   string
	DraftID   string // the draft it was submitted from ("" = direct submit)
	// Tags cut across sections (kind of run, benchmark); normalized
	// (tags.Normalize), stored as a JSON list.
	Tags       []string
	ConfigJSON string // serialized job.JobConfig (kept for UI to display original sweep config)
	Status     string // pending / running / paused | done / failed / partial / killed (terminal)
	TotalTasks int
	// Target is the compute target this job was submitted to (e.g. "local",
	// "tsubame"). Phase 1: MultiBackend routing key.
	Target     string
	CreatedAt  time.Time
	FinishedAt *time.Time
	// LastSubmittedAt is the newest submission's time (an --into append
	// moves it); CreatedAt for a job submitted once.
	LastSubmittedAt time.Time
	// RefreshedAt is the last time this job's state was reconciled from
	// external sources (HPC mode only — hpc.Refresh is its sole writer).
	// nil = never refreshed, or not applicable (daemon mode: the daemon IS
	// the source of truth, there is no reconcile concept).
	RefreshedAt *time.Time
	// ArchivedAt: archive = hide from default lists; data untouched. Lives
	// in its own column so config rewrites can never clobber it.
	ArchivedAt *time.Time
}

// TouchJobRefreshedAt records that a reconcile pass completed for this job.
func (s *Store) TouchJobRefreshedAt(ctx context.Context, jobID string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE jobs SET refreshed_at = ? WHERE id = ?", at.Unix(), jobID)
	return err
}

// InsertJob inserts a single job row.
func (s *Store) InsertJob(ctx context.Context, j *JobRow) error {
	query := `INSERT INTO jobs (id, project_name, description, note, config_json, status, total_tasks, target, created_at, section_id, draft_id, tags)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := s.db.ExecContext(ctx, query,
		j.ID, j.ProjectName, j.Description, j.Name, j.ConfigJSON,
		j.Status, j.TotalTasks, targetOrDefault(j.Target), j.CreatedAt.Unix(), nullIfEmpty(j.SectionID), nullIfEmpty(j.DraftID), tagsJSON(j.Tags),
	)
	if err != nil {
		return err
	}
	return insertBatch(ctx, s.db, firstBatch(j))
}

// InsertJobTx inserts a job row within an existing transaction.
func (s *Store) InsertJobTx(ctx context.Context, tx *sql.Tx, j *JobRow) error {
	query := `INSERT INTO jobs (id, project_name, description, note, config_json, status, total_tasks, target, created_at, section_id, draft_id, tags)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := tx.ExecContext(ctx, query,
		j.ID, j.ProjectName, j.Description, j.Name, j.ConfigJSON,
		j.Status, j.TotalTasks, targetOrDefault(j.Target), j.CreatedAt.Unix(), nullIfEmpty(j.SectionID), nullIfEmpty(j.DraftID), tagsJSON(j.Tags),
	)
	if err != nil {
		return err
	}
	return insertBatch(ctx, tx, firstBatch(j))
}

// InsertJobWithTasks atomically inserts a job and all its tasks in a single transaction.
// If any step fails the entire batch is rolled back — no orphan job rows.
func (s *Store) InsertJobWithTasks(ctx context.Context, job *JobRow, tasks []TaskRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() // no-op after successful Commit

	if err := s.InsertJobTx(ctx, tx, job); err != nil {
		return fmt.Errorf("insert job %s: %w", job.ID, err)
	}

	for i := range tasks {
		if err := s.InsertTaskTx(ctx, tx, &tasks[i]); err != nil {
			return fmt.Errorf("insert task %s: %w", tasks[i].ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// GetJob returns a single job by ID. Returns (nil, nil) if not found.
func (s *Store) GetJob(ctx context.Context, jobID string) (*JobRow, error) {
	query := fmt.Sprintf("SELECT %s FROM jobs WHERE id = ?", allJobColumns)
	row := s.db.QueryRowContext(ctx, query, jobID)

	j, err := scanJob(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return j, nil
}

// ListJobs lists jobs, optionally filtered by project name and/or target.
// Empty strings = no filter for that field.
func (s *Store) ListJobs(ctx context.Context, projectName, target string) ([]JobRow, error) {
	query := fmt.Sprintf("SELECT %s FROM jobs", allJobColumns)
	var where []string
	var args []any
	if projectName != "" {
		where = append(where, "project_name = ?")
		args = append(args, projectName)
	}
	if target != "" { // the job's first target, or any of its submissions'
		where = append(where, "(target = ? OR id IN (SELECT job_id FROM tasks WHERE target = ?))")
		args = append(args, target, target)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []JobRow
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *j)
	}
	return result, rows.Err()
}

// DeleteJob removes a job and all its tasks from DB.
// Tasks are deleted first to satisfy the foreign key constraint.
func (s *Store) DeleteJob(ctx context.Context, jobID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, "DELETE FROM tasks WHERE job_id = ?", jobID); err != nil {
		return fmt.Errorf("delete tasks: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM job_batches WHERE job_id = ?", jobID); err != nil {
		return fmt.Errorf("delete batches: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM cell_picks WHERE job_id = ?", jobID); err != nil {
		return fmt.Errorf("delete cell picks: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM cell_versions WHERE job_id = ?", jobID); err != nil {
		return fmt.Errorf("delete cell versions: %w", err)
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM jobs WHERE id = ?", jobID)
	if err != nil {
		return fmt.Errorf("delete job: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("job %q not found", jobID)
	}
	return tx.Commit()
}

// allJobColumns lists every column in the jobs table.
// Defined once so SELECT and Scan stay in sync.
const allJobColumns = `id, project_name, description, note, config_json, status, total_tasks, target, created_at, finished_at, refreshed_at, archived_at, section_id, (SELECT name FROM sections WHERE sections.id = jobs.section_id), draft_id, tags,
	(SELECT MAX(submitted_at) FROM job_batches WHERE job_batches.job_id = jobs.id)`

// scanJob reads one result row into a JobRow.
// Column order must match allJobColumns.
func scanJob(scanner interface{ Scan(dest ...any) error }) (*JobRow, error) {
	var j JobRow
	var (
		// description and note are nullable TEXT in the schema; production
		// writers always bind a value, but legacy / hand-written rows can be
		// NULL — scan through NullString like every other nullable column.
		description sql.NullString
		note        sql.NullString
		target      sql.NullString
		createdAt   int64
		finishedAt  sql.NullInt64
		refreshedAt sql.NullInt64
		archivedAt  sql.NullInt64
		sectionID   sql.NullString
		section     sql.NullString
		draftID     sql.NullString
		tagList     sql.NullString
		lastSubmit  sql.NullInt64
	)

	err := scanner.Scan(
		&j.ID, &j.ProjectName, &description, &note, &j.ConfigJSON,
		&j.Status, &j.TotalTasks, &target, &createdAt, &finishedAt, &refreshedAt, &archivedAt,
		&sectionID, &section, &draftID, &tagList, &lastSubmit,
	)
	if err != nil {
		return nil, err
	}

	j.Description = description.String
	j.Name = note.String
	j.SectionID, j.Section, j.DraftID = sectionID.String, section.String, draftID.String
	j.Target = target.String
	if j.Target == "" {
		j.Target = "local"
	}
	j.CreatedAt = time.Unix(createdAt, 0)
	j.FinishedAt = unixToNullTime(finishedAt)
	j.RefreshedAt = unixToNullTime(refreshedAt)
	j.ArchivedAt = unixToNullTime(archivedAt)
	j.LastSubmittedAt = j.CreatedAt
	if lastSubmit.Valid && lastSubmit.Int64 > createdAt {
		j.LastSubmittedAt = time.Unix(lastSubmit.Int64, 0)
	}
	if tagList.String != "" {
		_ = json.Unmarshal([]byte(tagList.String), &j.Tags)
	}
	return &j, nil
}

// tagsJSON is how a tag list is stored: NULL when empty, else a JSON list.
func tagsJSON(t []string) any {
	if len(t) == 0 {
		return nil
	}
	raw, _ := json.Marshal(t)
	return string(raw)
}

// targetOrDefault returns "local" when target is empty.
func targetOrDefault(target string) string {
	if target == "" {
		return "local"
	}
	return target
}

// ActiveStatuses is THE definition of "this task/job still has live work":
// queued, executing, pause-resumable, or outcome-unknown. Every guard that
// asks "is it safe to hide/forget this?" must use it — the paused-archivable
// inconsistency (GUI said no, CLI said yes) existed precisely because this
// list was inlined in three places. Mirrors the frontend's statusGrammar
// single-source philosophy (U3), backend edition.
var ActiveStatuses = []string{"pending", "submitting", "running", "paused", "unknown"}

// IsActiveStatus reports whether s is one of ActiveStatuses.
func IsActiveStatus(s string) bool {
	for _, a := range ActiveStatuses {
		if s == a {
			return true
		}
	}
	return false
}

// ActiveStatusesSQL renders ActiveStatuses as a SQL IN(...) literal — the
// values are compile-time constants, never user input.
func ActiveStatusesSQL() string {
	return statusInSQL(ActiveStatuses)
}

// TerminalJobStatuses is THE set of job statuses meaning "no live work
// remains" — the complement of ActiveStatuses. The terminal outcome is
// split (RQ status-semantics extension):
//
//	done    — every task succeeded
//	killed  — zero successes and every task was user-killed (a human
//	          decision, distinct from failure)
//	failed  — zero successes otherwise (incl. failed+killed mixes)
//	partial — some succeeded, some didn't
//
// Every SQL guard that used to check status = 'done' must use this set.
var TerminalJobStatuses = []string{"done", "failed", "partial", "killed"}

// IsTerminalJobStatus reports whether s is one of TerminalJobStatuses.
func IsTerminalJobStatus(s string) bool {
	for _, t := range TerminalJobStatuses {
		if s == t {
			return true
		}
	}
	return false
}

// TerminalJobStatusesSQL renders TerminalJobStatuses as a SQL IN(...)
// literal — compile-time constants, never user input.
func TerminalJobStatusesSQL() string {
	return statusInSQL(TerminalJobStatuses)
}

// statusInSQL quotes a compile-time status list as a SQL "(...)" literal.
func statusInSQL(statuses []string) string {
	quoted := make([]string, len(statuses))
	for i, s := range statuses {
		quoted[i] = "'" + s + "'"
	}
	return "(" + strings.Join(quoted, ",") + ")"
}

// TerminalJobStatus is a settled job's status from its cells' shown
// versions (callers have established that every one is terminal):
//
//	every shown version succeeded, or some succeeded and the rest were
//	killed                         → done (a killed cell is a person's
//	                                 decision, not a fault)
//	every one killed               → killed
//	no success, some failed        → failed
//	successes and real failures    → partial
//
// The zero-task edge resolves to "done" (vacuously complete).
func TerminalJobStatus(success, failed, killed int) string {
	switch {
	case failed == 0 && (success > 0 || killed == 0):
		return "done"
	case failed == 0:
		return "killed"
	case success == 0:
		return "failed"
	default:
		return "partial"
	}
}

// Counts reports whether a version counts toward its job's status and
// counts: its cell's selected version, or any version still live (a newer
// version of a pinned cell runs while the pin stays selected). One rule for
// the job status (ProjectJobStatus) and every count shown with it.
func (t TaskRow) Counts() bool {
	return t.SupersededBy == "" || !IsTerminalTaskStatus(t.Status)
}

// ProjectJobStatus is the single lifecycle projection from task rows to a job
// status. Pause remains an orthogonal job-level overlay: callers that hold a
// pause intent keep "paused" instead of applying this projection. Every
// version still queued or running keeps the job live; how it ended is read
// from the selected versions only (the others carry superseded_by).
func ProjectJobStatus(tasks []TaskRow) (string, error) {
	var waiting, active, success, failed, killed int
	for _, task := range tasks {
		if !task.Counts() {
			continue
		}
		switch task.Status {
		case "pending", "paused":
			waiting++
		case "submitting", "running", "unknown":
			active++
		case "success":
			success++
		case "failed":
			failed++
		case "killed":
			killed++
		default:
			return "", fmt.Errorf("project job status: task %q has invalid status %q", task.ID, task.Status)
		}
	}
	if waiting+active > 0 {
		// A job with only never-started work is pending. Any active or
		// already-finished attempt means the job has started and is running.
		if active+success+failed+killed > 0 {
			return "running", nil
		}
		return "pending", nil
	}
	return TerminalJobStatus(success, failed, killed), nil
}

// ── Archive ──
//
// Archive hides a job from default lists; nothing else changes (rows,
// workspace files and logs stay). Reversible via Unarchive. NOTE: ListJobs
// deliberately returns archived rows too (the {{version}} family scan must
// see every note ever used) — visibility filtering belongs to the listing
// methods below.

// ArchiveJob refuses active jobs: hiding something that is still holding
// GPUs/queue slots is how tasks get forgotten. Kill it first. paused counts
// as active — it is resumable, and a hidden-but-resumable job is the same
// forgotten-state hazard (matches the GUI, which only offers Archive on
// terminal jobs).
//
// The check and the write are one statement: no version may be live at the
// moment of archiving (a reconcile may revive one between a read and a
// write); a version that revives later unarchives the job (refreshJobTx).
func (s *Store) ArchiveJob(ctx context.Context, jobID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET archived_at = ? WHERE id = ? AND status NOT IN `+ActiveStatusesSQL()+`
		AND NOT EXISTS (SELECT 1 FROM tasks WHERE job_id = jobs.id AND status IN `+ActiveStatusesSQL()+`)`, time.Now().Unix(), jobID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var status string
	err = s.db.QueryRowContext(ctx, `SELECT status FROM jobs WHERE id = ?`, jobID).Scan(&status)
	if err == sql.ErrNoRows {
		return fmt.Errorf("job %q not found", jobID)
	}
	if err != nil {
		return err
	}
	if !IsActiveStatus(status) {
		status = "still running a version"
	}
	return fmt.Errorf("job %s is %s — kill it (or let it finish) before archiving", jobID, status)
}

func (s *Store) UnarchiveJob(ctx context.Context, jobID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET archived_at = NULL WHERE id = ?`, jobID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("job %q not found", jobID)
	}
	return nil
}

// ListJobsVisible is the default listing: directly-archived jobs are hidden;
// with no project scope, jobs of archived projects are hidden too (cascade).
// Inside an explicit project scope the cascade does not apply — you navigated
// there on purpose. target filters by compute target; empty = no filter.
func (s *Store) ListJobsVisible(ctx context.Context, projectName, target string) ([]JobRow, error) {
	query := `SELECT j.id, j.project_name, j.description, j.note, j.config_json, j.status, j.total_tasks, j.target, j.created_at, j.finished_at, j.refreshed_at, j.archived_at, j.section_id, (SELECT name FROM sections WHERE sections.id = j.section_id), j.draft_id, j.tags,
		(SELECT MAX(submitted_at) FROM job_batches WHERE job_batches.job_id = j.id)
		FROM jobs j`
	var where []string
	var args []any
	if projectName != "" {
		where = append(where, "j.project_name = ?")
		args = append(args, projectName)
	}
	where = append(where, "j.archived_at IS NULL")
	if target != "" {
		where = append(where, "j.target = ?")
		args = append(args, target)
	}
	if projectName == "" {
		query += ` JOIN projects p ON p.name = j.project_name`
		where = append(where, "p.archived_at IS NULL")
	}
	query += " WHERE " + strings.Join(where, " AND ")
	query += " ORDER BY j.created_at DESC"
	return s.queryJobs(ctx, query, args...)
}

// ListJobsArchived returns the explicitly-archived jobs (cascade-hidden jobs
// of an archived project are NOT included — they come back with the project).
// target filters by compute target; empty = no filter.
func (s *Store) ListJobsArchived(ctx context.Context, projectName, target string) ([]JobRow, error) {
	query := fmt.Sprintf("SELECT %s FROM jobs WHERE archived_at IS NOT NULL", allJobColumns)
	var args []any
	if projectName != "" {
		query += ` AND project_name = ?`
		args = append(args, projectName)
	}
	if target != "" {
		query += ` AND target = ?`
		args = append(args, target)
	}
	query += " ORDER BY created_at DESC"
	return s.queryJobs(ctx, query, args...)
}

func (s *Store) queryJobs(ctx context.Context, query string, args ...any) ([]JobRow, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []JobRow
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *j)
	}
	return result, rows.Err()
}

// RenameJob sets a job's display name. ref is a job id or a unique id
// prefix; the resolved id is returned. The id (and its directory) never
// change — the name is a label.
func (s *Store) RenameJob(ctx context.Context, ref, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("job name must not be empty")
	}
	id, err := s.jobIDForLabel(ctx, ref)
	if err != nil {
		return "", err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET note = ? WHERE id = ?`, name, id); err != nil {
		return "", fmt.Errorf("rename job %s: %w", id, err)
	}
	return id, nil
}

// SetJobTags replaces a job's tags (normalized; an empty list clears them).
// ref is a job id or a unique id prefix; the resolved id and the stored
// tags are returned. Like the name, tags are labels: nothing on disk moves.
func (s *Store) SetJobTags(ctx context.Context, ref string, list []string) (string, []string, error) {
	norm, err := tags.Normalize(list)
	if err != nil {
		return "", nil, err
	}
	id, err := s.jobIDForLabel(ctx, ref)
	if err != nil {
		return "", nil, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET tags = ? WHERE id = ?`, tagsJSON(norm), id); err != nil {
		return "", nil, fmt.Errorf("tag job %s: %w", id, err)
	}
	return id, norm, nil
}

// jobIDForLabel resolves a job id or unique id prefix for a label change.
func (s *Store) jobIDForLabel(ctx context.Context, ref string) (string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM jobs WHERE id = ? OR id LIKE ? ORDER BY id`, ref, ref+"%")
	if err != nil {
		return "", err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return "", err
		}
		if id == ref {
			ids = []string{id}
			break
		}
		ids = append(ids, id)
	}
	rows.Close()
	switch {
	case len(ids) == 0:
		return "", fmt.Errorf("job %q not found", ref)
	case len(ids) > 1:
		return "", fmt.Errorf("job %q is ambiguous: %s", ref, strings.Join(ids, ", "))
	}
	return ids[0], nil
}

// JobSnapshotHash is the hash of the job.json copy last published for the
// job by the lane (target, generation); "" = never published there.
func (s *Store) JobSnapshotHash(ctx context.Context, jobID, target, generation string) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx, `SELECT hash FROM job_snapshots WHERE job_id = ? AND target = ? AND generation = ?`,
		jobID, target, generation).Scan(&h)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return h, err
}

// SetJobSnapshotHash records the hash of the job.json copy just published by
// the lane (target, generation).
func (s *Store) SetJobSnapshotHash(ctx context.Context, jobID, target, generation, hash string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO job_snapshots (job_id, target, generation, hash) VALUES (?, ?, ?, ?)
		ON CONFLICT(job_id, target, generation) DO UPDATE SET hash = excluded.hash`,
		jobID, target, generation, hash)
	return err
}
