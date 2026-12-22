package scheduler

import (
	"context"
	"time"

	"github.com/gliese129/runq-lab/internal/store"
)

// tick is one iteration of the scheduling loop.
//
// Dispatch at most one task per tick. A full slot pool skips ordinary tasks
// while still admitting the oldest eligible exempt task.
func (s *Scheduler) tick() {
	hasSlot := s.slots.FreeCount() > 0
	gate, _ := s.launcher.(ReadyGate)
	for _, task := range s.queue.ListPending() {
		if !hasSlot && !task.MaxInflightExempt {
			continue
		}
		if s.isJobPaused(task.JobID) || s.killPending(task.ID) {
			continue
		}
		if gate != nil {
			if ready, reason := gate.Ready(task); !ready {
				if reason != "" {
					s.notePending(task, reason)
				}
				continue
			}
		}
		s.dispatch(task)
		return
	}
}

// dispatch acquires a slot for an ordinary task, persists pre-effect intent,
// publishes in-memory ownership, then launches the external command. The
// tasks packed with it go along: one slot, one command.
func (s *Scheduler) dispatch(task *Task) {
	// Serialize the pending→submitting publication with kill/retry/verdict
	// transitions. Without this gate, an API kill could observe pending while
	// dispatch concurrently started an external effect, then falsely settle
	// killed without cancelling that effect.
	s.finishMu.Lock()
	defer s.finishMu.Unlock()
	current := s.queue.Get(task.ID)
	if current == nil || current.Status != StatusPending || s.killPending(task.ID) {
		return
	}
	task = current
	pack := s.queue.livePack(task.ID)
	for _, t := range pack {
		if t.Status != StatusPending {
			return // its scheduler job is already out
		}
	}

	// Hold the read side through the external handoff. PauseJob takes the
	// write side, so once it returns every launch admitted before the pause
	// has already returned from Launcher.Launch, while later dispatches see
	// the published pause flag. RWMutex keeps unrelated handoffs parallel.
	s.dispatchMu.RLock()
	if s.isJobPaused(task.JobID) {
		s.dispatchMu.RUnlock()
		return
	}
	launchLeaseHeld := true
	defer func() {
		if launchLeaseHeld {
			s.dispatchMu.RUnlock()
		}
	}()

	if !task.MaxInflightExempt {
		if err := s.slots.Acquire(task.SlotKey()); err != nil {
			s.logger.Debug("submission slot unavailable", "task", task.ID, "free", s.slots.FreeCount())
			return
		}
	}

	// Persist the pre-effect submitting state before starting the external
	// command. A daemon crash after this point
	// is outcome-unknown, never safe-to-resubmit. Once the launcher records
	// the external id, the durable row moves back to pending (externally
	// queued) and reconcile owns later transitions.
	now := time.Now()
	dbCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	var err error
	updates := make([]store.RunStatusUpdate, len(pack))
	for i, t := range pack {
		var row *store.Run
		if row, err = s.store.GetRun(dbCtx, t.ID); err != nil {
			break
		}
		fields := map[string]any{"external_id": nil, "status_source": "submit", "failure_detail": nil, "started_at": nil}
		if row != nil {
			for k, v := range store.ControllerTime(*row, "dispatch_started_at", now) {
				fields[k] = v
			}
		}
		updates[i] = store.RunStatusUpdate{ID: t.ID, Status: string(StatusSubmitting), Fields: fields}
	}
	if err == nil {
		err = s.store.UpdateRunStatuses(dbCtx, updates)
	}

	cancel()
	if err != nil {
		s.logger.Error("persist submitting intent failed", "task", task.ID, "error", err)
		s.slots.Release(task.SlotKey())
		return
	}

	for _, t := range pack {
		s.transientNote.Delete(t.ID) // cleared from the row just now
	}

	if err := s.queue.markRunning(pack); err != nil {
		dbCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		rollbackErr := s.store.UpdateRunStatuses(dbCtx, statusUpdates(pack, StatusPending, map[string]any{
			"started_at": nil,
		}))
		cancel()
		if rollbackErr != nil {
			s.logger.Error("queue publication and submitting rollback failed; slot retained",
				"task", task.ID, "queue_error", err, "rollback_error", rollbackErr)
			return
		}
		s.logger.Error("mark running in queue failed; durable intent rolled back", "task", task.ID, "error", err)
		s.slots.Release(task.SlotKey())
		return
	}
	s.RefreshJobStatus(task.JobID)
	s.logger.Info("task handed to remote scheduler", "task", task.ID, "job", task.JobID)
	s.wg.Add(1)
	launchLeaseHeld = false // ownership transfers to the launch goroutine
	go func() {
		defer s.wg.Done()
		s.launchUnderDispatchLease(task)
	}()
}
