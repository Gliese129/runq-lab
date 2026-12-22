package remote

import (
	"context"
	"errors"
	"fmt"
	"github.com/gliese129/runq-lab/internal/store"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/utils"
)

// submitCmdFileName is the rendered submit command, persisted at submit time
// next to run.sh. The launcher replays it verbatim, which makes launches
// deterministic after a pre-launch transport failure: the command is the one
// validated at submit time. Written 0o600: like run.sh it can embed
// project environment values.
const submitCmdFileName = "submit.cmd"

// Launcher adapts Backend to scheduler.Launcher for a remote lane.
// Launch hands one task to the external scheduler (sbatch/qsub/... rendered
// at submit time) and returns immediately; terminal states arrive later via
// reconcile → Scheduler.FinishTask.
type Launcher struct {
	b *Backend
}

// NewLauncher wraps a remote Backend in the scheduler.Launcher interface.
func NewLauncher(b *Backend) *Launcher { return &Launcher{b: b} }

// Kill forwards a cancel (scancel/qdel via kill_template) for the task.
// The task only becomes "killed" in the DB once the cancel succeeds.
func (l *Launcher) Kill(taskID string) error {
	_, err := l.b.Kill(context.Background(), taskID)
	if err != nil {
		opLog("KILL FAIL task=%s err=%v", taskID, err)
	}
	return err
}

// Launch replays the task's persisted submit.cmd and records the external id.
//
// Error contract:
//   - read/submit failure → plain error. The command never ran (or the
//     scheduler rejected it): no cluster job exists, retry is safe.
//   - id-parse or id-persist failure → wrapped scheduler.ErrLaunchUntracked.
//     A cluster job may exist untracked: the scheduler must NOT retry.
func (l *Launcher) Launch(ctx context.Context, t *scheduler.Task) error {
	// Pre-submit file operations are pure FS work: their failures are
	// transport-class (SSH down, workspace unreachable) — TRANSIENT, the
	// launch never happened.
	// A run with upstreams submits with their job ids filled in, waits in
	// runq's queue, or fails because one of them did (deps.go).
	// Runs packed with this one go out in the same command, as the pack's
	// leader (pack.go).
	u, err := l.b.launchUnit(ctx, t)
	if err != nil {
		return fmt.Errorf("%w: %v", scheduler.ErrLaunchTransient, err)
	}
	cmdFile, err := l.b.launchCommand(ctx, u)
	if err != nil {
		if !errors.Is(err, scheduler.ErrLaunchTransient) && !errors.Is(err, scheduler.ErrLaunchWaiting) {
			opLog("SUBMIT BLOCKED task=%s job=%s reason=%v", t.ID, t.JobID, err)
		}
		return err
	}
	cmdBytes, err := l.b.FS.ReadFile(cmdFile)
	if err != nil {
		return fmt.Errorf("%w: read %s: %v", scheduler.ErrLaunchTransient, cmdFile, err)
	}

	// The task ID is the durable, idempotent submission handle. A transport
	// recovery may confirm this execution, but never reset its evidence.
	handle := submitHandle(u.id)

	// The submit command has side effects, so it gets its own budget rather
	// than the default for reads: a slow scheduler is fine, a killed submission
	// is an unknown outcome someone has to untangle. It also leaves a receipt
	// (receipt.go) that settles that outcome if the session is lost anyway.
	ctx, cancel := context.WithTimeout(ctx, submitBudget)
	defer cancel()
	out, exitCode, rerr := l.b.shellRunClassified(ctx, receiptScript(u.dir, cmdFile, handle))
	if rerr != nil {
		// Two transport classes, split on FACTS not heuristics (RQ-74):
		//   - the command never started (session/dial failure) → TRANSIENT,
		//     retry is safe;
		//   - the command STARTED but the verdict was lost (connection died
		//     mid-flight) → outcome unknown: the scheduler may have accepted
		//     the job. Resubmitting risks a duplicate cluster job, so this
		//     maps to ErrLaunchUntracked and the task waits for reconcile.
		if errors.Is(rerr, rfs.ErrExecInterrupted) {
			opLog("SUBMIT INTERRUPTED task=%s job=%s err=%v\npartial output: %s", t.ID, t.JobID, rerr, out)
			return fmt.Errorf(
				"%w: submit command interrupted mid-flight — a cluster job may exist: %v\n%s%s\npartial output:\n%s",
				scheduler.ErrLaunchUntracked, rerr, launchReceiptMarker, receiptBase(u.dir), strings.TrimSpace(out))
		}
		opLog("SUBMIT TRANSPORT task=%s job=%s err=%v", t.ID, t.JobID, rerr)
		return fmt.Errorf("%w: %v", scheduler.ErrLaunchTransient, rerr)
	}
	if exitCode != 0 {
		// The scheduler RAN and said no — deterministic rejection; its own
		// words go into the permanent failure. The error carries the full
		// evidence (output + exit code + the rendered command that was run):
		// the scheduler persists it as the task's failure_detail (RQ-74), so
		// the death cause reaches `runq task show` / the dashboard verbatim
		// instead of living only in the oplog.
		opLog("SUBMIT REJECTED task=%s job=%s exit=%d\ncmd file: %s\noutput: %s", t.ID, t.JobID, exitCode, cmdFile, out)
		return fmt.Errorf(
			"submit %s rejected (exit %d):\n%s\n\nsubmit command (%s):\n%s",
			t.ID, exitCode, strings.TrimSpace(out), cmdFile, strings.TrimSpace(string(cmdBytes)))
	}

	extID, err := utils.ExtractSubmitID(out, l.b.Cfg.SubmitIDRegex)
	if err != nil {
		opLog("SUBMIT NOID task=%s job=%s\noutput: %s", t.ID, t.JobID, out)
		return fmt.Errorf(
			"%w: %s — check submit_id_regex (the cluster job may be running untracked and is not killable without its id): %v\noutput:\n%s",
			scheduler.ErrLaunchUntracked, t.ID, err, out)
	}

	// failure_detail: nil clears a transient "will retry" note from earlier
	// ticks (RQ-74) — the handoff has now succeeded, the wait is over.
	var updates []store.RunStatusUpdate
	for _, id := range u.runs {
		row, gerr := l.b.Store.GetRun(ctx, id)
		if gerr != nil || row == nil {
			return fmt.Errorf("%w: cannot load accepted attempt: %v", scheduler.ErrLaunchUntracked, gerr)
		}
		if isTerminal(row.Status) {
			continue
		}
		fields := store.ControllerTime(*row, "submitted_at", time.Now())
		fields["external_id"] = extID
		fields["failure_detail"] = nil
		store.FenceRunStatusUpdate(fields, *row)
		updates = append(updates, store.RunStatusUpdate{ID: id, Status: "pending", Fields: fields})
	}
	if uerr := l.b.Store.UpdateRunStatuses(ctx, updates); uerr != nil {
		return fmt.Errorf(
			"%w: record external id %s for %s: %v", scheduler.ErrLaunchUntracked, extID, t.ID, uerr)
	}
	opLog("SUBMIT OK task=%s job=%s ext=%s runs=%d", u.id, t.JobID, extID, len(u.runs))
	return nil
}

func submitHandle(taskID string) string { return taskID }

// compile-time interface check
var _ scheduler.Launcher = (*Launcher)(nil)
