package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gliese129/runq-lab/internal/store"
)

// launchAsync hands a task to a remote launcher and returns. There is
// no verdict to evaluate here — the terminal state arrives later through
// FinishTask, fed by reconcile (.done marker / scheduler probe).
//
// Launch failures split three ways (the taxonomy matters):
//   - TRANSIENT (scheduler unreachable): not the task's failure — back to
//     pending, no retry budget consumed, next tick retries.
//   - UNTRACKED (submitted, id lost): leave in flight; reconcile heals via
//     status.json. Never retry (double submission).
//   - REJECTED (scheduler said no, exit != 0): deterministic — permanent
//     failure with the scheduler's own words in the error.
//
// launchAsync submits a remote task and settles the outcome against
// the kill flag. The kill × launch-outcome semantics (RQ-69) are:
//
//	outcome     │ no flag              │ flag set
//	────────────┼──────────────────────┼────────────────────────────────────
//	OK          │ await verdict        │ cancel late job (fallible!);
//	            │                      │ consume+killed on success,
//	            │                      │ RETAIN flag on cancel failure
//	transient   │ requeue (no attempt) │ consume+killed (never reached
//	            │                      │ the scheduler — settle honestly)
//	rejected    │ permanent failure    │ consume+killed (same reasoning)
//	untracked   │ await reconcile      │ RETAIN flag (a cluster job may be
//	            │                      │ running — we will not lie; the
//	            │                      │ verdict path settles it)
//
// Principles: a user kill wins over every path that would resubmit; a task
// is marked killed ONLY when no unmanaged remote job can exist (never
// submitted, or cancel confirmed); a retained flag is honored by the next
// lifecycle event (handleFailure / verdict) and cleared on any terminal
// transition, so it cannot outlive the attempt.
func (s *Scheduler) launchAsync(task *Task) {
	err := s.launcher.Launch(s.ctx, task)
	s.handleLaunchOutcome(task, err)
}

// launchUnderDispatchLease is the dispatch-loop entry point. The caller
// acquired dispatchMu.RLock before publishing the launch; release it as soon
// as the external handoff call returns so PauseJob can acknowledge without
// waiting for local outcome bookkeeping.
func (s *Scheduler) launchUnderDispatchLease(task *Task) {
	err := func() error {
		defer s.dispatchMu.RUnlock()
		return s.launcher.Launch(s.ctx, task)
	}()
	s.handleLaunchOutcome(task, err)
}

func (s *Scheduler) handleLaunchOutcome(task *Task, err error) {
	// The outcome is the scheduler job's: it holds for every task in it.
	pack := s.pack(task)
	switch {
	case err == nil:
		s.logger.Info("task submitted to remote scheduler", "task", task.ID, "job", task.JobID)
		// The handoff succeeded — the launcher cleared the DB-side transient
		// note together with the external-id write; drop the dedup entry so
		// a LATER transient failure (next attempt) is persisted again.
		for _, t := range pack {
			s.transientNote.Delete(t.ID)
		}
		if s.killPending(task.ID) {
			// Kill raced the submit: the external id exists only now.
			// Cancel is fallible — only a CONFIRMED cancel may settle
			// killed (the kill never lies); on failure the flag survives
			// for the next lifecycle event.
			if kerr := s.killViaLauncher(task.ID); kerr != nil {
				s.logger.Warn("late cancel failed — kill intent retained",
					"task", task.ID, "error", kerr)
				return
			}
			s.settleKilled(task, "late cancel confirmed")
		}
	case errors.Is(err, ErrLaunchTransient), errors.Is(err, ErrLaunchWaiting):
		if s.settleKilled(task, "transient launch — never reached the scheduler") {
			return
		}
		if errors.Is(err, ErrLaunchWaiting) {
			s.logger.Info("task waits for upstream runs, returned to queue", "task", task.ID, "reason", err)
		} else {
			s.logger.Warn("scheduler unreachable, task returned to queue",
				"task", task.ID, "error", err)
		}
		if !s.requeueTransient(task) {
			return
		}
		// RQ-74: the retry loop must not be silent — persist the transport
		// error on the (still pending) row so ps/dashboard can show WHY the
		// task keeps waiting. Deduplicated: SSH being down repeats the same
		// message every tick.
		for _, t := range pack {
			s.noteTransientFailure(t, err)
		}
	case errors.Is(err, ErrLaunchUntracked):
		// RQ-74: the submission started but its outcome was lost (mid-flight
		// disconnect, id parse/persist failure). A cluster job MAY exist, so
		// neither retry (double submit) nor fail (may be running) is honest —
		// the task becomes `unknown`, carrying the error verbatim, and waits
		// for reconcile to settle it from facts (status.json marker / probe).
		// If a kill is pending we keep the flag (no lying); the verdict path
		// settles it.
		s.logger.Error("task outcome unknown after launch", "task", task.ID, "error", err)
		s.markUnknown(task, err)
	default:
		if s.settleKilled(task, "rejected submission — no remote job") {
			return
		}
		s.logger.Error("submission rejected", "task", task.ID, "error", err)
		// RQ-74: the scheduler's own words (stderr + exit code + rendered
		// command, composed by the launcher) become the task's permanent
		// failure evidence — visible in task show / ps / dashboard, not
		// only in the daemon log.
		for _, t := range pack {
			s.FinishTaskNoRetry(t, map[string]any{
				"status_source":  "submit",
				"failure_detail": failureDetail(err),
			})
		}
	}
}

// markUnknown persists the `unknown` status (queue + DB) with the launch
// error as visible evidence. The submission slot stays held — a cluster job
// may exist. Reconcile is the only path out (verdict → FinishTask), plus
// user kill.
func (s *Scheduler) markUnknown(task *Task, cause error) {
	dbCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	// A verdict or kill that landed meanwhile wins: the store never moves
	// a terminal task to unknown (a submission-phase status).
	pack := s.pack(task)
	if err := s.store.UpdateRunStatuses(dbCtx, statusUpdates(pack, StatusUnknown, map[string]any{
		"status_source":  "submit",
		"failure_detail": failureDetail(cause),
	})); err != nil {
		s.logger.Error("persist unknown status failed; queue left running", "task", task.ID, "error", err)
		return
	}
	// The unknown evidence replaces any earlier transient note — drop the
	// dedup entry so a FUTURE transient failure with the same text (after a
	// manual retry) is not silently swallowed against a stale memory.
	for _, t := range pack {
		s.transientNote.Delete(t.ID)
		if err := s.queue.MarkUnknown(t.ID); err != nil {
			s.logger.Error("mark unknown in queue failed", "task", t.ID, "error", err)
		}
	}
}

// noteTransientFailure writes the transport error onto the still-pending row
// (failure_detail) so the wait is self-explaining, deduplicating identical
// messages across ticks. The note is cleared on a successful handoff
// (remote launcher persists failure_detail=nil with the external id) and on
// every terminal transition (completeTask defaults failure_detail to nil).
func (s *Scheduler) noteTransientFailure(task *Task, cause error) {
	detail := "submit not reaching the scheduler yet — will retry automatically:\n" + failureDetail(cause)
	if errors.Is(cause, ErrLaunchWaiting) {
		detail = failureDetail(cause) // "等 runq：…" — the wait is the whole story
	}
	s.notePending(task, detail)
}

// notePending writes why a pending task is not submitted yet onto its row,
// once per text.
func (s *Scheduler) notePending(task *Task, detail string) {
	if prev, ok := s.transientNote.Load(task.ID); ok && prev.(string) == detail {
		return
	}
	// Under finishMu, gated on the queue's CURRENT view: a user kill can
	// settle the task in the window between requeueTransient and this
	// write, and an unconditional UPDATE (status=pending) would resurrect
	// a killed row. The queue is the authority — only a still-pending
	// entry takes the note.
	s.finishMu.Lock()
	defer s.finishMu.Unlock()
	if qt := s.queue.Get(task.ID); qt == nil || qt.Status != StatusPending {
		return
	}
	dbCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if err := s.store.UpdateRunStatus(dbCtx, task.ID, string(StatusPending), map[string]any{
		"failure_detail": detail,
	}); err != nil {
		s.logger.Warn("persist transient note failed", "task", task.ID, "error", err)
		return
	}
	s.transientNote.Store(task.ID, detail)
}

// ResumeUnknown flips an unknown queue entry back to running: reconcile
// confirmed (wrapper facts) that a live cluster job exists behind an
// outcome-lost submission (RQ-74). Under finishMu so it cannot interleave
// with a concurrent verdict delivery; the DB write is the caller's
// (reconcile is the DB's writer on this lane — this only syncs the queue).
func (s *Scheduler) ResumeUnknown(taskID string) {
	s.finishMu.Lock()
	defer s.finishMu.Unlock()
	if err := s.queue.ResumeUnknown(taskID); err != nil {
		s.logger.Warn("resume unknown: queue sync failed", "task", taskID, "error", err)
	}
}

// ReopenTask follows the DB when reconcile revived a provisional terminal:
// the queue entry goes back to running and holds its slot again, so the
// task's real verdict later passes the staleness gate instead of being
// dropped (which left the DB live and the reconcile pass failing). A
// restart does not load terminal rows into the queue, so a task revived
// after one is missing there: it is restored from t, or its slot would be
// free and another task dispatched past max_inflight.
func (s *Scheduler) ReopenTask(t *Task) {
	s.finishMu.Lock()
	defer s.finishMu.Unlock()
	task := s.queue.Reopen(t.ID)
	if task == nil && s.queue.Get(t.ID) == nil {
		t.Status = StatusRunning
		t.FinishedAt = nil
		s.queue.Restore(t)
		task = t
	}
	if task == nil {
		return
	}
	if !task.MaxInflightExempt {
		s.slots.Reserve(task.SlotKey())
	}
	s.logger.Info("task reopened: live evidence after a provisional terminal", "task", task.ID)
}

// settleKilled consumes a pending kill flag and drives the task to killed.
// Returns false (and does nothing) when no kill was requested. Callers
// must have established that recording killed is HONEST at this point: no
// unmanaged remote job can exist (never submitted, or cancel confirmed).
//
// A kill request covers the whole scheduler job, and so does this.
func (s *Scheduler) settleKilled(task *Task, reason string) bool {
	if !s.killPending(task.ID) {
		return false
	}
	for _, t := range s.pack(task) {
		s.logger.Info("kill honored", "task", t.ID, "at", reason)
		if err := s.FinishTaskChecked(t, StatusKilled, map[string]any{"status_source": "runq"}); err != nil {
			// Intent and ownership remain durable. In particular, do not requeue a
			// task whose user cancellation could not be persisted.
			s.logger.Error("persist confirmed kill failed; intent retained", "task", t.ID, "error", err)
		}
	}
	return true
}

// pack returns the unfinished tasks of task's scheduler job, itself
// included (a task the queue does not know stands for itself).
func (s *Scheduler) pack(task *Task) []*Task {
	if s.queue.Get(task.ID) == nil {
		return []*Task{task}
	}
	return s.queue.livePack(task.ID)
}

// statusUpdates is one store update per task, each with its own copy of
// fields.
func statusUpdates(tasks []*Task, status TaskStatus, fields map[string]any) []store.RunStatusUpdate {
	out := make([]store.RunStatusUpdate, len(tasks))
	for i, t := range tasks {
		out[i] = store.RunStatusUpdate{ID: t.ID, Status: string(status), Fields: fields}
	}
	return out
}

func (s *Scheduler) killViaLauncher(taskID string) error {
	return s.launcher.Kill(taskID)
}

// RequeueUnknown returns an outcome-unknown task to the queue. Reconcile calls
// it once the task's submit receipt proves the submit command never started,
// so no cluster job can exist: this is the transient path, reached late. A task
// that has meanwhile left unknown is left alone.
func (s *Scheduler) RequeueUnknown(taskID string) {
	task := s.queue.Get(taskID)
	if task == nil {
		return
	}
	for _, t := range s.pack(task) {
		if s.queue.StatusOf(t.ID) != StatusUnknown {
			return // one of them shows the job did start
		}
	}
	if s.settleKilled(task, "submit never started — no remote job") {
		return
	}
	if s.requeueIf(task, StatusUnknown) {
		s.logger.Info("submit never started, task returned to queue", "task", taskID)
	}
}

// requeueTransient puts a remote task back to pending after a launch
// that provably never reached the scheduler. Persistence precedes queue
// publication and lease release; on a failed write the durable submitting
// intent remains active and restart will conservatively recover it as unknown.
func (s *Scheduler) requeueTransient(task *Task) bool {
	return s.requeueIf(task, "")
}

// requeueIf is requeueTransient for a task still in the given queue status
// ("" accepts any): the check and the requeue share finishMu, so a verdict
// that lands first wins.
func (s *Scheduler) requeueIf(task *Task, want TaskStatus) bool {
	s.finishMu.Lock()
	defer s.finishMu.Unlock()
	pack := s.pack(task)
	for _, t := range pack {
		if want != "" && s.queue.StatusOf(t.ID) != want {
			return false
		}
	}
	if len(pack) == 0 {
		return false
	}
	dbCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if err := s.store.UpdateRunStatuses(dbCtx, statusUpdates(pack, StatusPending, map[string]any{
		"external_id": nil,
		"started_at":  nil,
	})); err != nil {
		s.logger.Error("persist transient requeue failed; queue and lease retained",
			"task", task.ID, "error", err)
		return false
	}
	for _, t := range pack {
		if err := s.queue.RequeueTransient(t.ID); err != nil {
			s.logger.Error("transient queue requeue failed after durable rollback", "task", t.ID, "error", err)
			return false
		}
	}
	s.slots.Release(pack[0].SlotKey())
	// No attempt reached the execution service. Recompute the aggregate so a
	// lone task does not leave its job stuck in running after returning to
	// pending; other active tasks still keep the aggregate running.
	s.RefreshJobStatus(task.JobID)
	return true
}

// FinishTask drives a task to a terminal state through the shared lifecycle.
// StatusSuccess / StatusKilled persist immediately; StatusFailed goes through
// handleFailure, which requeues (retry) or permanently fails the task.
//
// extra carries additional DB fields to persist with the terminal transition
// (e.g. status_source, native_state, a wrapper-reported finished_at); nil is
// fine. Keys in extra override the defaults.
//
// This is the single funnel for task completion. Reconcile calls it when a
// terminal signal arrives from the remote scheduler; it releases the held
// submission slot only after the durable transition succeeds.
//
// Concurrency contract: sensors (marker scan, probe align, kill paths) may
// deliver verdicts concurrently, and a verdict computed from data
// read BEFORE a retry requeued the task is stale. finishMu serializes the
// check-then-act, and the queue's in-memory state is the authority on which
// attempt is current: verdicts are accepted only for tasks whose queue entry
// is running (in flight), plus the pending→killed case (user cancelling a
// task that was never handed off). Everything else is dropped.
func (s *Scheduler) FinishTask(task *Task, status TaskStatus, extra map[string]any) {
	_ = s.FinishTaskChecked(task, status, extra)
}

// FinishTaskChecked is the error-reporting lifecycle funnel for API paths
// that must not acknowledge a kill/retry transition unless it became durable.
func (s *Scheduler) FinishTaskChecked(task *Task, status TaskStatus, extra map[string]any) error {
	if s.finishTaskInner(task, status, extra) {
		return nil
	}
	return fmt.Errorf("task %s transition to %s was not applied", task.ID, status)
}

// FinishTaskNoRetry records a permanent failure that must NOT enter the
// retry policy — deterministic scheduler rejections (submission ran, exit
// non-zero): retrying replays the same answer and, with max_retry=-1
// (unlimited), becomes a log storm.
func (s *Scheduler) FinishTaskNoRetry(task *Task, extra map[string]any) {
	s.finishTaskInner(task, StatusFailed, extra)
}

func (s *Scheduler) finishTaskInner(task *Task, status TaskStatus, extra map[string]any) bool {
	s.finishMu.Lock()
	defer s.finishMu.Unlock()

	qt := s.queue.Get(task.ID)
	switch {
	case qt == nil:
		// Unmanaged row: not in this lane's queue (should not happen while
		// the daemon runs), but an edge restore gap must not lose wrapper
		// facts. Persist without retry or slot bookkeeping.
		s.logger.Warn("finish verdict for unmanaged task: persisting without lifecycle",
			"task", task.ID, "status", string(status))
		if status != StatusSuccess && status != StatusKilled {
			status = StatusFailed
		}
		transitioned := s.completeTask(task, status, extra)
		if transitioned {
			s.RefreshJobStatus(task.JobID)
		}
		return transitioned
	case qt.Status == StatusRunning:
		// In flight — accept. Attempt-level staleness is prevented by the
		// target lifecycle lock; this remains a queue-state backstop.
	case qt.Status == StatusUnknown:
		// Reconcile is allowed to heal an outcome-unknown submission.
	case qt.Status == StatusPending && status == StatusKilled:
		// Never handed off, user cancelled — accept.
	default:
		s.logger.Debug("finish verdict dropped: stale",
			"task", task.ID, "queue_status", string(qt.Status), "verdict", string(status))
		return false
	}
	// Kill wins over retry — the ONE verdict-side checkpoint (the launch-
	// side table lives on launchAsync). A failed verdict with a pending
	// kill settles killed instead of re-entering the retry policy; success
	// stands (facts win) and completeTask clears any leftover flag. Placed
	// AFTER the staleness gate on purpose: a stale attempt's verdict must
	// not consume a flag aimed at the current attempt.
	// A guessed failure (inferred) stays a guess: it becomes killed but
	// keeps its provisional source, so later evidence of a live process
	// can still correct it — runq never records a confirmed kill it did
	// not confirm.
	if status == StatusFailed && s.killPending(task.ID) {
		s.logger.Info("kill honored on failure verdict", "task", task.ID)
		status = StatusKilled
		merged := make(map[string]any, len(extra)+1)
		for k, v := range extra {
			merged[k] = v
		}
		if merged["status_source"] != "inferred" {
			merged["status_source"] = "runq"
		} else {
			// The background worker still owes this version a cancellation.
			// A provisional failure does not prove the external job is gone.
			merged["kill_requested"] = 1
		}
		extra = merged
	}
	var transitioned bool
	switch {
	case status == StatusSuccess || status == StatusKilled:
		transitioned = s.completeTask(task, status, extra)
		if transitioned {
			s.RefreshJobStatus(task.JobID)
		}
	default:
		transitioned = s.completeTask(task, StatusFailed, extra)
		if transitioned {
			s.RefreshJobStatus(task.JobID)
		}
	}
	if transitioned {
		s.releaseSlot(qt)
	}
	return transitioned
}

// releaseSlot frees a finished task's submission slot, unless others of its
// scheduler job are still in flight: the job holds the slot until it is over.
func (s *Scheduler) releaseSlot(task *Task) {
	if len(s.queue.livePack(task.ID)) == 0 {
		s.slots.Release(task.SlotKey())
	}
}

// completeTask persists a terminal status to DB, then updates the queue.
// extra fields are merged over the defaults (so a wrapper-reported
// finished_at wins over the wall clock).
func (s *Scheduler) completeTask(task *Task, status TaskStatus, extra map[string]any) bool {
	return s.completeTasks([]*Task{task}, status, extra)
}

// completeTasks is completeTask for tasks that end together: all or none.
func (s *Scheduler) completeTasks(tasks []*Task, status TaskStatus, extra map[string]any) bool {
	dbCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	fields := map[string]any{
		"finished_at":    time.Now().Unix(),
		"kill_requested": 0,
		// Stale scheduler-state tokens must not survive into a terminal row
		// ("Killed" + native_state "running" is a lie). A verdict that DOES
		// know the final native state passes it via extra and overrides.
		"native_state": nil,
		// Same honesty rule for pre-run failure evidence (RQ-74): a task
		// that reached a terminal through the run phase must not keep a
		// stale submit-era note ("retrying…" on a succeeded task). Verdicts
		// that carry real evidence (submit rejection) override via extra.
		"failure_detail": nil,
	}
	for k, v := range extra {
		fields[k] = v
	}
	if err := s.store.UpdateRunStatuses(dbCtx, statusUpdates(tasks, status, fields)); err != nil {
		// DB is the truth, the queue a view — the view must never run
		// ahead (review round 5 #2): a memory-terminal/DB-non-terminal
		// split would strand the task with no mechanism left to retry it.
		// Leaving the queue untouched keeps the verdict retryable (marker
		// rescan / probe / next sweep delivers it again).
		s.logger.Error("persist task completion failed — queue left unchanged, verdict will be redelivered",
			"task", tasks[0].ID, "status", status, "error", err)
		return false
	}
	for _, task := range tasks {
		s.transientNote.Delete(task.ID)
		if err := s.queue.Complete(task.ID, status); err != nil {
			s.logger.Error("complete in queue failed", "task", task.ID, "error", err)
		}
		// A kill flag never outlives the attempt it was aimed at: whatever the
		// terminal state (success beats a late kill; killed already consumed
		// it), leftover intent must not leak into a future manual retry.
		s.ClearKillRequest(task.ID)
	}
	return true
}

// handleFailure settles failure permanently. Legacy max_retry values have no effect.
func (s *Scheduler) handleFailure(task *Task, extra map[string]any) bool {
	if !s.completeTask(task, StatusFailed, extra) {
		return false
	}
	s.RefreshJobStatus(task.JobID)
	return true
}

// maxFailureDetailLen caps the persisted failure evidence. Scheduler stderr is
// normally a few lines; the cap only guards against a pathological submit
// command spewing megabytes into the DB row.
const maxFailureDetailLen = 8 << 10

// failureDetail renders an error as the task's persisted failure evidence
// (tasks.failure_detail, RQ-74), truncated to maxFailureDetailLen.
func failureDetail(err error) string {
	msg := err.Error()
	if len(msg) > maxFailureDetailLen {
		msg = msg[:maxFailureDetailLen] + "\n… (truncated)"
	}
	return msg
}
