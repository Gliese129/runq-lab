package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
)

// FlowRun maps to the `flow_runs` table: one submission of a flow (fr-…),
// expanded into runs and the edges between them.
type FlowRun struct {
	ID          string
	FlowID      string
	Flow        string // the flow's name
	SectionID   string // the flow's section ("" = unsorted)
	Section     string
	ProjectName string
	Seq         int    // #n within the flow
	Status      string // pending / running / paused | done / failed / partial / killed (terminal)
	TotalRuns   int    // members, new and reused
	Target      string
	Note        string
	SpecJSON    string // the flow file as submitted and its expansion
	ParentFR    string // the flow run a rerun came from
	CreatedAt   time.Time
	FinishedAt  *time.Time
	// RefreshedAt is the last reconcile of its runs from the target (remote
	// lanes only). nil = never refreshed.
	RefreshedAt *time.Time
	// ArchivedAt: archive = hide from default lists; data untouched.
	ArchivedAt *time.Time
}

const allFlowRunColumns = `fr.id, fr.flow_id, f.name, f.section_id, COALESCE((SELECT name FROM sections WHERE sections.id = f.section_id), ''),
	fr.project_name, fr.seq, fr.status, fr.total_runs, fr.target, fr.note, fr.spec_json, COALESCE(fr.parent_fr, ''),
	fr.created_at, fr.finished_at, fr.refreshed_at, fr.archived_at`

const flowRunFrom = ` FROM flow_runs fr JOIN flows f ON f.id = fr.flow_id`

func scanFlowRun(scanner interface{ Scan(dest ...any) error }) (*FlowRun, error) {
	var (
		fr                            FlowRun
		created                       int64
		finished, refreshed, archived sql.NullInt64
	)
	if err := scanner.Scan(&fr.ID, &fr.FlowID, &fr.Flow, &fr.SectionID, &fr.Section,
		&fr.ProjectName, &fr.Seq, &fr.Status, &fr.TotalRuns, &fr.Target, &fr.Note, &fr.SpecJSON, &fr.ParentFR,
		&created, &finished, &refreshed, &archived); err != nil {
		return nil, err
	}
	fr.CreatedAt = time.Unix(created, 0)
	fr.FinishedAt = unixToNullTime(finished)
	fr.RefreshedAt = unixToNullTime(refreshed)
	fr.ArchivedAt = unixToNullTime(archived)
	return &fr, nil
}

func (s *Store) queryFlowRuns(ctx context.Context, where string, args ...any) ([]FlowRun, error) {
	q := "SELECT " + allFlowRunColumns + flowRunFrom
	if where != "" {
		q += " WHERE " + where
	}
	q += " ORDER BY fr.created_at DESC, fr.seq DESC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowRun
	for rows.Next() {
		fr, err := scanFlowRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *fr)
	}
	return out, rows.Err()
}

// GetFlowRun returns one flow run by id; (nil, nil) if not found.
func (s *Store) GetFlowRun(ctx context.Context, id string) (*FlowRun, error) {
	list, err := s.queryFlowRuns(ctx, "fr.id = ?", id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// FlowRunListOptions filter ListFlowRuns; zero values mean no filter.
type FlowRunListOptions struct {
	Project string
	FlowID  string
	Target  string // the flow run's target, or any of its members'
	// Archived: "" hides archived flow runs (and, without a project, those of
	// archived projects); "only" lists the archived ones; "all" lists both.
	Archived string
}

// ListFlowRuns lists flow runs, newest first.
func (s *Store) ListFlowRuns(ctx context.Context, opt FlowRunListOptions) ([]FlowRun, error) {
	var where []string
	var args []any
	if opt.Project != "" {
		where = append(where, "fr.project_name = ?")
		args = append(args, opt.Project)
	}
	if opt.FlowID != "" {
		where = append(where, "fr.flow_id = ?")
		args = append(args, opt.FlowID)
	}
	if opt.Target != "" {
		where = append(where, "(fr.target = ? OR fr.id IN (SELECT m.flow_run_id FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE r.target = ?))")
		args = append(args, opt.Target, opt.Target)
	}
	switch opt.Archived {
	case "only":
		where = append(where, "fr.archived_at IS NOT NULL")
	case "all":
	default:
		where = append(where, "fr.archived_at IS NULL")
		if opt.Project == "" {
			where = append(where, "NOT EXISTS (SELECT 1 FROM projects p WHERE p.name = fr.project_name AND p.archived_at IS NOT NULL)")
		}
	}
	return s.queryFlowRuns(ctx, strings.Join(where, " AND "), args...)
}

// MemberCount groups members by raw status and whether they were born in
// this flow run. The backend decides how those statuses appear in a summary.
type MemberCount struct {
	Status string
	New    bool
	Count  int
}

// FlowRunMemberCounts reads only the columns a list needs. Count a reused
// run in each flow run it belongs to, even across batches.
func (s *Store) FlowRunMemberCounts(ctx context.Context, ids []string) (map[string][]MemberCount, error) {
	out := make(map[string][]MemberCount, len(ids))
	for batch := range slices.Chunk(ids, 500) {
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT m.flow_run_id, r.status, r.flow_run_id = m.flow_run_id, COUNT(*)
			FROM flow_run_members m JOIN runs r ON r.id = m.run_id
			WHERE m.flow_run_id IN (?`+strings.Repeat(",?", len(batch)-1)+`)
			GROUP BY 1, 2, 3`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var c MemberCount
			if err := rows.Scan(&id, &c.Status, &c.New, &c.Count); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = append(out[id], c)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// TouchFlowRunRefreshedAt records that a reconcile pass completed for it.
func (s *Store) TouchFlowRunRefreshedAt(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE flow_runs SET refreshed_at = ? WHERE id = ?", at.Unix(), id)
	return err
}

// FlowRunsOfRun lists the flow runs a run is a member of (born in or
// reused by), oldest first.
func (s *Store) FlowRunsOfRun(ctx context.Context, runID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.flow_run_id FROM flow_run_members m JOIN flow_runs fr ON fr.id = m.flow_run_id
		WHERE m.run_id = ? ORDER BY fr.created_at, fr.seq`, runID)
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
	return out, rows.Err()
}

// RefreshFlowRun recomputes a flow run's status from its members.
// keepStatus leaves the status alone (a paused flow run stays paused). It
// returns the status and the members.
func (s *Store) RefreshFlowRun(ctx context.Context, id string, keepStatus bool) (string, []Run, error) {
	runs, err := s.FlowRunRuns(ctx, id)
	if err != nil {
		return "", nil, err
	}
	var current string
	var cancelled bool
	if err := s.db.QueryRowContext(ctx, `SELECT status, cancelled_at IS NOT NULL FROM flow_runs WHERE id = ?`, id).Scan(&current, &cancelled); err != nil {
		if err == sql.ErrNoRows {
			return "", nil, fmt.Errorf("flow run %q not found", id)
		}
		return "", nil, err
	}
	status := current
	if !keepStatus {
		settled := false
		if cancelled {
			kept, err := s.KeptRuns(ctx, id)
			if err != nil {
				return "", nil, err
			}
			settled = cancelSettled(runs, kept)
		}
		if settled {
			status = "killed"
		} else if status, err = ProjectFlowRunStatus(runs, cancelled); err != nil {
			return "", nil, err
		}
	}
	if err := writeFlowRunStatus(ctx, s.db, id, len(runs), status); err != nil {
		return "", nil, err
	}
	return status, runs, nil
}

type flowRunStatusWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func writeFlowRunStatus(ctx context.Context, db flowRunStatusWriter, id string, total int, status string) error {
	var finished any
	if IsTerminalFlowRunStatus(status) {
		finished = time.Now().Unix()
	}
	// Live again (a provisional terminal revived): no longer finished and
	// no longer archived — a hidden flow run must never hold live work.
	_, err := db.ExecContext(ctx, `UPDATE flow_runs SET total_runs = ?, status = ?,
		finished_at = CASE WHEN ? IS NULL THEN NULL ELSE COALESCE(finished_at, ?) END,
		archived_at = CASE WHEN ? IS NULL THEN NULL ELSE archived_at END WHERE id = ?`,
		total, status, finished, finished, finished, id)
	return err
}

// RefreshFlowRunsOfRun refreshes every flow run a run belongs to (its
// status moved).
func (s *Store) RefreshFlowRunsOfRun(ctx context.Context, runID string) error {
	ids, err := s.FlowRunsOfRun(ctx, runID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, _, err := s.RefreshFlowRun(ctx, id, false); err != nil {
			return err
		}
	}
	return nil
}

// targetOrDefault returns "local" when target is empty.
func targetOrDefault(target string) string {
	if target == "" {
		return "local"
	}
	return target
}

// ActiveStatuses is THE definition of "this run/flow run still has live
// work": queued, executing, pause-resumable, or outcome-unknown.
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

// ActiveStatusesSQL renders ActiveStatuses as a SQL IN(...) literal.
func ActiveStatusesSQL() string { return statusInSQL(ActiveStatuses) }

// TerminalFlowRunStatuses are the flow run statuses meaning "no live work
// remains":
//
//	killed  — the flow run was cancelled (or every run was killed)
//	done    — every run succeeded
//	failed  — no success, some failed
//	partial — successes and failures
var TerminalFlowRunStatuses = []string{"done", "failed", "partial", "killed"}

// IsTerminalFlowRunStatus reports whether s is one of TerminalFlowRunStatuses.
func IsTerminalFlowRunStatus(s string) bool {
	for _, t := range TerminalFlowRunStatuses {
		if s == t {
			return true
		}
	}
	return false
}

// TerminalFlowRunStatusesSQL renders TerminalFlowRunStatuses as SQL.
func TerminalFlowRunStatusesSQL() string { return statusInSQL(TerminalFlowRunStatuses) }

func statusInSQL(statuses []string) string {
	quoted := make([]string, len(statuses))
	for i, s := range statuses {
		quoted[i] = "'" + s + "'"
	}
	return "(" + strings.Join(quoted, ",") + ")"
}

// TerminalFlowRunStatus is a settled flow run's status from its runs'
// outcomes (callers have established every one is terminal;
// approach/settled-job-status). cancelled: someone stopped the whole flow
// run. It is then killed even though some runs had succeeded, unless all of
// them had: then there was nothing left to stop.
//
// Without a cancel, killed runs are ones stopped some other way (a single
// cell before the migration, another flow run's cancel of a shared run): they
// do not turn successes into a failure or a cancel. The zero-run edge
// resolves to "done".
func TerminalFlowRunStatus(cancelled bool, success, failed, killed int) string {
	switch {
	case cancelled && failed+killed > 0:
		return "killed"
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

// cancelSettled reports whether a cancelled flow run is over: every run it
// did not leave to another flow run has ended, not all of them well.
func cancelSettled(runs []Run, kept map[string]bool) bool {
	stopped := false
	for _, r := range runs {
		if kept[r.ID] {
			continue
		}
		if !IsTerminalTaskStatus(r.Status) {
			return false
		}
		stopped = stopped || r.Status != "success"
	}
	return stopped
}

// SharedRuns lists the live runs of a flow run that another flow run needs,
// each with those flow runs (ids, oldest first): one that has the run as a
// member, or a live run reading it. Cancelled flow runs need nothing. A run
// goes with what it depends on: its live upstreams, and the runs in the same
// scheduler job, which stop together.
func (s *Store) SharedRuns(ctx context.Context, id string) (map[string][]string, error) {
	active := ActiveStatusesSQL()
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT r.id, COALESCE(g.id, '') FROM flow_run_members m
		JOIN runs r ON r.id = m.run_id AND r.status IN `+active+`
		LEFT JOIN flow_runs g ON g.id != m.flow_run_id AND g.cancelled_at IS NULL AND EXISTS (
			SELECT 1 FROM flow_run_members gm JOIN runs x ON x.id = gm.run_id WHERE gm.flow_run_id = g.id AND (
				x.id = r.id
				OR (x.sched_job_id = r.sched_job_id AND x.status IN `+active+`)
				OR (x.status IN `+active+` AND x.id IN (SELECT run_id FROM run_inputs WHERE upstream_run_id = r.id))))
		WHERE m.flow_run_id = ? ORDER BY g.created_at, g.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	live, shared := map[string]bool{}, map[string][]string{}
	for rows.Next() {
		var run, other string
		if err := rows.Scan(&run, &other); err != nil {
			return nil, err
		}
		live[run] = true
		if other != "" {
			shared[run] = append(shared[run], other)
		}
	}
	if err := rows.Err(); err != nil || len(shared) == 0 {
		return shared, err
	}
	// with[a] = the live runs that have to go on for a to go on.
	with := map[string][]string{}
	links, err := s.db.QueryContext(ctx, `SELECT i.run_id, i.upstream_run_id FROM run_inputs i
			JOIN flow_run_members m ON m.run_id = i.run_id WHERE m.flow_run_id = ? AND i.upstream_run_id != ''
		UNION SELECT a.id, b.id FROM runs a JOIN runs b ON a.sched_job_id = b.sched_job_id AND a.id != b.id
			JOIN flow_run_members m ON m.run_id = a.id WHERE m.flow_run_id = ?`, id, id)
	if err != nil {
		return nil, err
	}
	defer links.Close()
	for links.Next() {
		var a, b string
		if err := links.Scan(&a, &b); err != nil {
			return nil, err
		}
		if live[a] && live[b] {
			with[a] = append(with[a], b)
		}
	}
	if err := links.Err(); err != nil {
		return nil, err
	}
	for changed := true; changed; {
		changed = false
		for a, others := range shared {
			for _, b := range with[a] {
				for _, o := range others {
					if !slices.Contains(shared[b], o) {
						shared[b] = append(shared[b], o)
						changed = true
					}
				}
			}
		}
	}
	return shared, nil
}

// KeepShared settles which runs a cancel of the flow run leaves going: the
// ones another flow run needs (SharedRuns), or none of them.
func (s *Store) KeepShared(ctx context.Context, id string, keep bool) error {
	var shared map[string][]string
	var err error
	if keep {
		if shared, err = s.SharedRuns(ctx, id); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE flow_run_members SET kept = 0 WHERE flow_run_id = ? AND kept != 0`, id); err != nil {
		return err
	}
	for run := range shared {
		if _, err := tx.ExecContext(ctx, `UPDATE flow_run_members SET kept = 1 WHERE flow_run_id = ? AND run_id = ?`, id, run); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// KeptRuns are the runs a cancel of the flow run left going (KeepShared).
func (s *Store) KeptRuns(ctx context.Context, id string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id FROM flow_run_members WHERE flow_run_id = ? AND kept = 1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var run string
		if err := rows.Scan(&run); err != nil {
			return nil, err
		}
		out[run] = true
	}
	return out, rows.Err()
}

// MarkFlowRunCancelled records that someone stopped the whole flow run. One
// with no live run to stop (none, or only kept ones) is left as it is.
func (s *Store) MarkFlowRunCancelled(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE flow_runs SET cancelled_at = COALESCE(cancelled_at, ?) WHERE id = ?
		AND EXISTS (SELECT 1 FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE m.flow_run_id = flow_runs.id AND m.kept = 0 AND r.status IN `+ActiveStatusesSQL()+`)`,
		time.Now().Unix(), id)
	return err
}

// UnmarkFlowRunCancelled takes the mark back after a cancel that failed
// before it reached any run: none was asked to stop, none was stopped.
func (s *Store) UnmarkFlowRunCancelled(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE flow_runs SET cancelled_at = NULL WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE m.flow_run_id = flow_runs.id AND m.kept = 0
			AND (r.kill_requested = 1 OR (r.status = 'killed' AND r.finished_at >= flow_runs.cancelled_at)))`, id)
	return err
}

// ProjectFlowRunStatus is the one projection from member runs to a flow
// run status; cancelled as in TerminalFlowRunStatus. Pause is an overlay
// callers keep themselves.
func ProjectFlowRunStatus(runs []Run, cancelled bool) (string, error) {
	var waiting, active, success, failed, killed int
	for _, r := range runs {
		switch r.Status {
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
			return "", fmt.Errorf("flow run status: run %q has invalid status %q", r.ID, r.Status)
		}
	}
	if waiting+active > 0 {
		if active+success+failed+killed > 0 {
			return "running", nil
		}
		return "pending", nil
	}
	return TerminalFlowRunStatus(cancelled, success, failed, killed), nil
}

// ArchiveFlowRun hides a settled flow run from default lists. It refuses
// one with a live member: kill it (or let it finish) first.
func (s *Store) ArchiveFlowRun(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE flow_runs SET archived_at = ? WHERE id = ? AND status NOT IN `+ActiveStatusesSQL()+`
		AND NOT EXISTS (SELECT 1 FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE m.flow_run_id = flow_runs.id AND r.status IN `+ActiveStatusesSQL()+`)`,
		time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var status string
	err = s.db.QueryRowContext(ctx, `SELECT status FROM flow_runs WHERE id = ?`, id).Scan(&status)
	if err == sql.ErrNoRows {
		return fmt.Errorf("flow run %q not found", id)
	}
	if err != nil {
		return err
	}
	if !IsActiveStatus(status) {
		status = "still running a run"
	}
	return fmt.Errorf("flow run %s is %s — kill it (or let it finish) before archiving", id, status)
}

// UnarchiveFlowRun shows an archived flow run again.
func (s *Store) UnarchiveFlowRun(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE flow_runs SET archived_at = NULL WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("flow run %q not found", id)
	}
	return nil
}

// DeleteFlowRun removes a flow run, its steps and members, and the runs it
// started that no other flow run reuses.
func (s *Store) DeleteFlowRun(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM runs WHERE flow_run_id = ?
		AND NOT EXISTS (SELECT 1 FROM flow_run_members m WHERE m.run_id = runs.id AND m.flow_run_id != ?)`, id, id); err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM flow_run_members WHERE flow_run_id = ?`, `DELETE FROM steps WHERE flow_run_id = ?`} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM flow_runs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("flow run %q not found", id)
	}
	return tx.Commit()
}

// prefixed qualifies a comma-separated column list with a table alias.
func prefixed(cols, alias string) string {
	parts := strings.Split(cols, ",")
	for i, p := range parts {
		parts[i] = alias + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

// FlowRunReusers lists the other flow runs that reuse runs born in this
// one: when those runs move, their statuses move too.
func (s *Store) FlowRunReusers(ctx context.Context, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT m.flow_run_id FROM flow_run_members m JOIN runs r ON r.id = m.run_id
		WHERE r.flow_run_id = ? AND m.flow_run_id != ?`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var fr string
		if err := rows.Scan(&fr); err != nil {
			return nil, err
		}
		out = append(out, fr)
	}
	return out, rows.Err()
}

// RefreshReusers refreshes every flow run reusing runs born in id.
func (s *Store) RefreshReusers(ctx context.Context, id string) error {
	ids, err := s.FlowRunReusers(ctx, id)
	if err != nil {
		return err
	}
	for _, fr := range ids {
		if _, _, err := s.RefreshFlowRun(ctx, fr, false); err != nil {
			return err
		}
	}
	return nil
}
