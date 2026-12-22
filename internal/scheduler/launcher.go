package scheduler

import (
	"context"
	"errors"
)

// ErrLaunchUntracked is returned (wrapped) by remote launchers when the
// submission STARTED but its outcome is unknown: the submit command was
// interrupted mid-flight, or it succeeded but runq failed to record the
// external id. The task must NOT be retried — a retry could submit a second
// cluster job while the first may be running untracked. The scheduler marks
// such tasks `unknown` (RQ-74) with the error as visible evidence; reconcile
// settles them from facts (status.json marker / scheduler probe).
var ErrLaunchUntracked = errors.New("task launch outcome unknown")

// ErrLaunchTransient is returned (wrapped) by remote launchers when the
// submission NEVER REACHED the scheduler (transport/file layer: SSH down,
// runqd not yet listening, workspace unreadable). This is not the task's
// failure: it returns to pending without consuming retry budget and the next
// tick tries again. Contrast with a scheduler REJECTION (command ran, exit
// non-zero) — that is deterministic and fails the task permanently.
var ErrLaunchTransient = errors.New("scheduler unreachable")

// ErrLaunchWaiting is returned (wrapped) by launchers when a task cannot be
// handed off yet: it waits for upstream runs that the external scheduler
// cannot hold it for. Like a transient failure it returns to pending without
// spending retry budget; its message says what it waits for.
var ErrLaunchWaiting = errors.New("waiting for upstream runs")

// ReadyGate is optionally implemented by a Launcher whose tasks may have to
// wait for other tasks. The dispatch loop skips a pending task that is not
// ready, so a waiting task never holds up the ones behind it, and notes why
// on it (reason, "" = nothing to say). Ready must be cheap: it runs on every
// tick for the pending tasks ahead of the dispatched one. Launch still has
// the last word (it may return ErrLaunchWaiting).
type ReadyGate interface {
	Ready(t *Task) (ready bool, reason string)
}

// Launcher hands a task to a remote execution service and cancels it.
// Launch returns after handoff; reconcile later supplies the terminal
// transition through Scheduler.FinishTask.
//
// Tasks that share a SchedJobID are one scheduler job: Launch is called once
// for all of them (with any one), and a successful Kill of one stops them all.
type Launcher interface {
	Launch(ctx context.Context, t *Task) error

	// Kill reports whether the remote cancellation request was accepted.
	Kill(taskID string) error
}
