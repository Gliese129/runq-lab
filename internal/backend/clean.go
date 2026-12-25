package backend

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/utils"
)

// PerformClean removes tasks matching opts and cleans their on-disk artifacts.
// If opts.DryRun is true it returns a preview without deleting.
//
// fsFor resolves a task's exact target GENERATION to the filesystem its
// artifacts live on. A resolution error makes the action DB-only; it must
// never fall through to the client's local filesystem. nil means everything
// is local (single-lane callers and tests).
func PerformClean(ctx context.Context, st *store.Store, fsFor func(store.Run) (rfs.FS, error), opts CleanOptions) (*CleanResult, error) {
	tasks, reason, err := collectCleanTargets(ctx, st, opts)
	if err != nil {
		return nil, fmt.Errorf("query tasks: %w", err)
	}

	// Select settled versions only. Live work stays out silently, as
	// always. Report provisional outcomes and runs still used by others.
	type tagged struct {
		task   store.Run
		reason string
	}
	var unique []tagged
	var held []CleanSkip
	var ids []string
	seen := make(map[string]bool)
	for i, t := range tasks {
		if seen[t.ID] {
			continue // overlapping selectors
		}
		seen[t.ID] = true
		if opts.OlderThan != nil && (t.FinishedAt == nil || !t.FinishedAt.Before(*opts.OlderThan)) {
			continue
		}
		if why := cleanBlocker(t, &t); why != "" {
			if store.IsTerminalTaskStatus(t.Status) {
				held = append(held, CleanSkip{TaskID: t.ID, JobID: t.FlowRunID, Status: t.Status, Reason: why})
			}
			continue
		}
		unique = append(unique, tagged{t, reason[i]})
		ids = append(ids, t.ID)
	}

	users, err := store.CleanUsers(ctx, st.DB(), ids)
	if err != nil {
		return nil, err
	}
	if len(users) > 0 {
		safe := unique[:0]
		ids = ids[:0]
		for _, u := range unique {
			if len(users[u.task.ID]) > 0 {
				held = append(held, inUseSkip(u.task, users[u.task.ID]))
				continue
			}
			safe = append(safe, u)
			ids = append(ids, u.task.ID)
		}
		unique = safe
	}
	// Build preview from ledger stats, without SSH.
	stats, serr := st.TaskCleanStats(ctx, ids)
	if serr != nil {
		stats = map[string]store.TaskCleanStat{} // preview degrades, never blocks
	}
	resolveFS := func(task store.Run) (rfs.FS, error) {
		if fsFor == nil {
			return nil, nil // local semantics
		}
		return fsFor(task)
	}
	preview := make([]CleanPreviewItem, 0, len(unique))
	for _, u := range unique {
		fsys, ferr := resolveFS(u.task)
		action := CleanActionDBOnly
		if ferr == nil {
			action = classifyAction(u.task, fsys)
		}
		var finishedUnix *int64
		if u.task.FinishedAt != nil {
			ts := u.task.FinishedAt.Unix()
			finishedUnix = &ts
		}
		stat := stats[u.task.ID]
		preview = append(preview, CleanPreviewItem{
			TaskID:       u.task.ID,
			JobID:        u.task.FlowRunID,
			Project:      u.task.ProjectName,
			Status:       u.task.Status,
			FinishedAt:   finishedUnix,
			TaskDir:      u.task.TaskDir,
			Reason:       u.reason,
			Action:       action,
			Orphan:       u.reason == "orphan",
			MetricsBytes: stat.MetricsBytes,
		})
	}

	if opts.Checkpoints {
		rows := make([]store.Run, 0, len(unique))
		for _, u := range unique {
			rows = append(rows, u.task)
		}
		res := cleanCheckpoints(ctx, st, resolveFS, rows, preview, opts.DryRun)
		res.Skipped = append(held, res.Skipped...)
		return res, nil
	}

	if opts.DryRun || len(unique) == 0 {
		return &CleanResult{Preview: preview, Skipped: held}, nil
	}

	// ── Phase 1: DB mutations inside a transaction ──
	// All DB deletes happen first. File deletion is deferred until after
	// commit so a rollback never leaves orphaned DB rows pointing at
	// already-deleted workspaces.
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin clean tx: %w", err)
	}
	defer tx.Rollback()

	// A new submission may have appeared since preview. Recheck inside
	// the delete transaction, paired with InsertFlowRun's input check.
	users, err = store.CleanUsers(ctx, tx, ids)
	if err != nil {
		return nil, err
	}

	// Track which tasks had their DB row deleted so we can clean files
	// in phase 2.
	type dbDeleted struct {
		task   store.Run
		action CleanAction
	}
	var deleted []dbDeleted

	for i, u := range unique {
		if len(users[u.task.ID]) > 0 {
			held = append(held, inUseSkip(u.task, users[u.task.ID]))
			continue
		}
		// All-or-nothing by design: the DB record dies here, files die in
		// phase 2. The DELETE itself requires the row settled: settled is
		// absorbing (store.SettledSQL), so the files removed after commit
		// belong to a version no status write can revive.
		settled, cutoff := store.SettledSQL(time.Now())
		res, err := tx.ExecContext(ctx, "DELETE FROM runs WHERE id = ? AND "+settled, u.task.ID, cutoff)
		if err != nil {
			return nil, fmt.Errorf("delete task %q during clean: %w", u.task.ID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("count deleted task %q during clean: %w", u.task.ID, err)
		}
		if n == 0 {
			continue
		}
		deleted = append(deleted, dbDeleted{u.task, preview[i].Action})
	}
	if len(deleted) == 0 {
		return &CleanResult{Skipped: held}, nil
	}

	// Every flow run that held a deleted run loses it (and what it read);
	// a settled flow run left with no runs goes too (only the target's, with
	// a target filter).
	touched := map[string]bool{}
	for _, d := range deleted {
		rows, err := tx.QueryContext(ctx, `SELECT flow_run_id FROM flow_run_members WHERE run_id = ?`, d.task.ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			touched[id] = true
		}
		rows.Close()
		for _, q := range []string{`DELETE FROM flow_run_members WHERE run_id = ?`, `DELETE FROM run_inputs WHERE run_id = ?`} {
			if _, err := tx.ExecContext(ctx, q, d.task.ID); err != nil {
				return nil, fmt.Errorf("drop records of run %s during clean: %w", d.task.ID, err)
			}
		}
	}
	orphanSQL := fmt.Sprintf(`DELETE FROM flow_runs WHERE status IN %s AND NOT EXISTS (SELECT 1 FROM flow_run_members m WHERE m.flow_run_id = flow_runs.id)`,
		store.TerminalFlowRunStatusesSQL())
	var res sql.Result
	if opts.Target != "" {
		res, err = tx.ExecContext(ctx, orphanSQL+" AND target = ?", opts.Target)
	} else {
		res, err = tx.ExecContext(ctx, orphanSQL)
	}
	if err != nil {
		return nil, fmt.Errorf("delete empty flow runs during clean: %w", err)
	}
	deletedJobs := int64(0)
	if res != nil {
		if deletedJobs, err = res.RowsAffected(); err != nil {
			return nil, fmt.Errorf("count deleted flow runs during clean: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit clean tx: %w", err)
	}
	for id := range touched {
		if _, _, err := st.RefreshFlowRun(ctx, id, false); err != nil && !strings.Contains(err.Error(), "not found") {
			return nil, fmt.Errorf("refresh flow run %s after clean: %w", id, err)
		}
	}

	// ── Phase 2: file deletion (after successful commit) ──
	// Grouped by target: local dirs die via os.RemoveAll (exact freed
	// bytes); remote dirs die via ONE batched `rm -rf` per chunk over the
	// owning lane's Exec (freed bytes approximated from the ledger stats —
	// per-dir du over SSH isn't worth the round trips).
	var freedBytes int64
	var failures []string
	type remoteGroup struct {
		fs   rfs.FS
		rows []store.Run
	}
	remoteByGeneration := map[string]*remoteGroup{}
	for _, d := range deleted {
		if d.action != CleanActionAll {
			continue // db_only: nothing on disk
		}
		fsys, ferr := resolveFS(d.task)
		if ferr != nil {
			slog.Warn("clean: artifact generation unavailable after DB deletion",
				"task", d.task.ID, "generation", d.task.TargetGeneration, "error", ferr)
			failures = append(failures, fmt.Sprintf("task %s: target unavailable, %s left on disk: %v", d.task.ID, d.task.TaskDir, ferr))
			continue
		}
		if fsys != nil {
			if _, isLocal := fsys.(*rfs.LocalFS); !isLocal {
				key := d.task.Target + "\x00" + d.task.TargetGeneration
				group := remoteByGeneration[key]
				if group == nil {
					group = &remoteGroup{fs: fsys}
					remoteByGeneration[key] = group
				}
				group.rows = append(group.rows, d.task)
				continue
			}
		}
		cleaned, cerr := cleanTaskArtifacts(d.task)
		if cerr != nil {
			slog.Warn("clean: failed to remove task artifacts",
				"task", d.task.ID, "err", cerr)
			failures = append(failures, fmt.Sprintf("task %s: %v", d.task.ID, cerr))
		}
		freedBytes += cleaned
	}
	for _, group := range remoteByGeneration {
		freed, fails := cleanRemoteArtifacts(ctx, group.fs, group.rows, stats)
		freedBytes += freed
		failures = append(failures, fails...)
	}

	return &CleanResult{
		Tasks:      len(deleted),
		Jobs:       int(deletedJobs),
		FreedBytes: freedBytes,
		Failures:   failures,
		Skipped:    held,
	}, nil
}

func inUseSkip(t store.Run, users []string) CleanSkip {
	return CleanSkip{TaskID: t.ID, JobID: t.FlowRunID, Status: t.Status, Reason: "still in use by " + strings.Join(users, ", ")}
}

// cleanBlocker checks the selected version itself. In addition to having
// no remaining users (store.CleanUsers), it must be settled (store.IsSettled).
// Reconciliation may still revive an inferred outcome or submit failure.
// selected is the row as selected, current the row read again at act time
// (nil: gone). It returns why the task must be left alone, or "" when
// cleaning it is safe.
//
// The full clean acts with one DELETE per task, so it applies the rule as
// store.SettledSQL inside that statement (the row, once gone, cannot come
// back); the checkpoints clean keeps the row and re-reads it right before
// its rm. Settled is absorbing, so nothing can revive it in between.
func cleanBlocker(selected store.Run, current *store.Run) string {
	now := time.Now()
	switch {
	case current == nil:
		return "no longer exists"
	case !store.IsTerminalTaskStatus(current.Status):
		return "now " + current.Status
	case !current.Settled(now):
		return fmt.Sprintf("its %s outcome (%s) is not confirmed yet; it settles %s after it ended",
			current.Status, sourceOrNone(current.StatusSource), store.SettleGrace)
	case current.ExternalID != selected.ExternalID,
		current.TargetGeneration != selected.TargetGeneration,
		current.TaskDir != selected.TaskDir:
		return "changed since it was selected (another attempt or owner)"
	}
	return ""
}

func sourceOrNone(source string) string {
	if source == "" {
		return "no source"
	}
	return source
}

// collectCleanTargets gathers tasks matching the opts selectors.
// Returns parallel slices of tasks and their selection reasons.
func collectCleanTargets(ctx context.Context, st *store.Store, opts CleanOptions) ([]store.Run, []string, error) {
	var tasks []store.Run
	var reasons []string

	if opts.Orphan {
		// Only tasks already MARKED orphaned qualify (rfs.FS-based detection
		// with guardrails — see remote.DetectOrphans). Never stat paths here:
		// this code runs on the
		// client, where a remote target's path is unobservable and a blind
		// os.Stat would misclassify every remote task as orphaned.
		rows, err := st.ListOrphanedRuns(ctx, opts.Target)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			if store.IsActiveStatus(r.Status) {
				continue
			}
			tasks = append(tasks, r)
			reasons = append(reasons, "orphan")
		}
	}

	// Exact-set selector: the execute phase of the interactive clean flow.
	for _, id := range opts.TaskIDs {
		tk, err := st.GetRun(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if tk != nil {
			tasks = append(tasks, *tk)
			reasons = append(reasons, "selected")
		}
	}

	if opts.Archived {
		rows, err := st.ListArchivedRuns(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			tasks = append(tasks, r)
			reasons = append(reasons, "archived")
		}
	}

	if opts.JobID != "" {
		rows, err := st.ListRuns(ctx, store.RunFilter{FlowRunID: opts.JobID})
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			tasks = append(tasks, r)
			reasons = append(reasons, "job")
		}
	}

	if opts.TaskID != "" {
		t, err := st.GetRun(ctx, opts.TaskID)
		if err != nil {
			return nil, nil, err
		}
		if t != nil {
			tasks = append(tasks, *t)
			reasons = append(reasons, "task")
		}
	}

	// When only --older-than is given (no other selector), fall back to
	// finished-before-cutoff query — this preserves the original behavior.
	if !opts.Orphan && !opts.Archived && opts.JobID == "" && opts.TaskID == "" && opts.OlderThan != nil {
		rows, err := st.ListFinishedRunsBefore(ctx, *opts.OlderThan)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rows {
			tasks = append(tasks, r)
			reasons = append(reasons, "older-than")
		}
	}

	// Filter by target when specified — only keep tasks belonging to the
	// requested compute target so `clean --target X` cannot accidentally
	// delete tasks from other targets.
	if opts.Target != "" {
		var filtered []store.Run
		var filteredReasons []string
		for i, t := range tasks {
			if t.Target == opts.Target {
				filtered = append(filtered, t)
				filteredReasons = append(filteredReasons, reasons[i])
			}
		}
		tasks = filtered
		reasons = filteredReasons
	}

	return tasks, reasons, nil
}

// classifyAction DESCRIBES what deletion will touch (all vs db_only) —
// deletion itself is always all-or-nothing.
//
// Local dirs are stat'ed (cheap, exact). REMOTE dirs are NOT: a per-task
// SSH stat at preview time would violate the zero-touch selection
// contract — a remote task with a dir is assumed deletable; rm -rf on an
// already-gone dir is a harmless no-op.
func classifyAction(t store.Run, fsys rfs.FS) CleanAction {
	if t.TaskDir == "" {
		return CleanActionDBOnly
	}
	if fsys != nil {
		if _, isLocal := fsys.(*rfs.LocalFS); !isLocal {
			return CleanActionAll // remote: no stat at selection time
		}
	}
	if _, err := os.Stat(t.TaskDir); err != nil {
		return CleanActionDBOnly // dir missing — nothing to delete on disk
	}
	return CleanActionAll
}

// cleanRemoteArtifacts removes remote tasks' dirs + stray log files with
// batched `rm -rf --` over the lane's Exec (100 paths per invocation —
// command-line budget). Freed bytes are the LEDGER's estimate
// (checkpoints + metrics ingest size): honest enough for the summary
// line, and per-dir du over SSH would cost a round trip per task.
func cleanRemoteArtifacts(ctx context.Context, fsys rfs.FS, rows []store.Run, stats map[string]store.TaskCleanStat) (int64, []string) {
	var paths []string
	var failures []string
	freedOf := map[string]int64{} // path → ledger bytes, counted once its rm succeeds
	for _, t := range rows {
		// RQ-45: structural guard before anything reaches `rm -rf`.
		if t.TaskDir != "" {
			if err := utils.SafeDeletePath(t.TaskDir); err != nil {
				slog.Warn("clean: refusing suspicious path", "task", t.ID, "error", err)
				failures = append(failures, fmt.Sprintf("task %s: refused %s: %v", t.ID, t.TaskDir, err))
			} else {
				paths = append(paths, t.TaskDir)
				freedOf[t.TaskDir] = stats[t.ID].MetricsBytes
			}
		}
		if t.LogPath != "" && (t.TaskDir == "" || !strings.HasPrefix(t.LogPath, t.TaskDir)) {
			if err := utils.SafeDeletePath(t.LogPath); err != nil {
				slog.Warn("clean: refusing suspicious log path", "task", t.ID, "error", err)
				failures = append(failures, fmt.Sprintf("task %s: refused %s: %v", t.ID, t.LogPath, err))
			} else {
				paths = append(paths, t.LogPath)
			}
		}
	}
	var freed int64
	const batch = 100
	for start := 0; start < len(paths); start += batch {
		chunk := paths[start:min(start+batch, len(paths))]
		var sb strings.Builder
		sb.WriteString("rm -rf --")
		for _, p := range chunk {
			sb.WriteByte(' ')
			sb.WriteString(utils.ShellQuote(p))
		}
		_, stderr, code, err := fsys.Exec(ctx, "sh", "-c", sb.String())
		if err != nil || code != 0 {
			slog.Warn("clean: remote artifact removal failed",
				"paths", len(chunk), "exit", code, "err", err)
			failures = append(failures, fmt.Sprintf("rm of %d path(s) failed (exit %d): %v %s", len(chunk), code, err, strings.TrimSpace(string(stderr))))
			continue // which of them went is unknown: free nothing for the chunk
		}
		for _, p := range chunk {
			freed += freedOf[p]
		}
	}
	return freed, failures
}

// cleanTaskArtifacts removes the task's workspace directory and log file.
// Returns freed bytes and the first error encountered (if any).
func cleanTaskArtifacts(t store.Run) (int64, error) {
	var freed int64
	var firstErr error
	if t.TaskDir != "" {
		if err := utils.SafeDeletePath(t.TaskDir); err != nil {
			firstErr = err
		} else {
			size := dirSize(t.TaskDir)
			if err := os.RemoveAll(t.TaskDir); err != nil {
				firstErr = err
			} else {
				freed += size
			}
		}
	}
	if t.LogPath != "" && (t.TaskDir == "" || !strings.HasPrefix(t.LogPath, t.TaskDir)) {
		if err := utils.SafeDeletePath(t.LogPath); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else if info, err := os.Stat(t.LogPath); err == nil {
			logSize := info.Size()
			if err := os.Remove(t.LogPath); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				freed += logSize
			}
		}
	}
	return freed, firstErr
}

func dirSize(dir string) int64 {
	var total int64
	filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}
