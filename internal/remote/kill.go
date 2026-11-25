package remote

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/utils"
)

// Kill cancels a job (all its tasks) or a single task. target is matched as a
// job id first, then as a task id.
//
// It is best-effort but NEVER lies: a task is marked "killed" only after its
// cancel command actually succeeds. Three cases per non-terminal task:
//
//   - already terminal → skipped (nothing to cancel).
//   - has external id → run kill_template; mark killed only on success.
//   - no external id → REFUSED: the submit id was lost, so we have no handle to
//     cancel and the cluster job may be running untracked. We will not record a
//     kill we did not perform — the user must check the cluster manually.
//
// Kill does not abort on the first problem: it cancels every task it can and
// returns how many were killed plus an error summarizing the ones it could not
// (so a single stuck task doesn't block cancelling the rest of a job).
func (b *Backend) Kill(ctx context.Context, target string) (killed int, err error) {
	return b.kill(ctx, target, false)
}

// ReplayKill honors only an intent still attached to the current task. Retry
// may have reset the attempt since the replay worker listed its pending work.
func (b *Backend) ReplayKill(ctx context.Context, taskID string) error {
	_, err := b.kill(ctx, taskID, true)
	return err
}

func (b *Backend) kill(ctx context.Context, target string, replay bool) (killed int, err error) {
	b.lifecycleMu.Lock()
	defer b.lifecycleMu.Unlock()
	tasks, jobID, rerr := b.resolveTargets(ctx, target)
	if rerr != nil {
		return 0, rerr
	}

	// Refresh the job aggregate on EVERY exit (incl. the error path) so the job
	// status reflects the tasks we did kill, without waiting for the next poll.
	// Named returns let a refresh error surface on the success path without
	// clobbering a real error from the loop.
	if jobID != "" {
		defer func() {
			if e := b.refreshJobStatus(ctx, jobID); e != nil && err == nil {
				err = fmt.Errorf("refresh job %s status: %w", jobID, e)
			}
		}()
	}

	var problems []string
	now := time.Now()
	for _, tk := range tasks {
		if replay && !tk.KillRequested {
			continue
		}
		// A terminal that is not settled (a guessed failure) may hide a
		// live job: its cancel is sent too. A cancel that fails means it
		// did end, as guessed — not a problem; one that succeeds proves
		// it was alive, and it is recorded killed.
		guessed := isTerminal(tk.Status) && !tk.Settled(now)
		if isTerminal(tk.Status) && !guessed {
			continue
		}
		if tk.ExternalID == "" && guessed {
			continue
		}
		if tk.ExternalID == "" {
			problems = append(problems, fmt.Sprintf(
				"%s: no external id (submit id was lost) — cannot cancel; check the cluster (e.g. squeue) manually", tk.ID))
			continue
		}

		cmd, rErr := utils.Render(b.Cfg.KillTemplate, map[string]string{"ext_id": tk.ExternalID})
		if rErr != nil {
			problems = append(problems, fmt.Sprintf("%s: render kill_template: %v", tk.ID, rErr))
			continue
		}
		out, code, xerr := b.shellRunClassified(ctx, cmd)
		if guessed && (xerr != nil || code != 0) {
			if !replay {
				continue
			}
			if xerr == nil {
				// A definitive rejection leaves the provisional result in
				// place, just as a direct kill does.
				if _, err := b.Store.SetTaskKillRequested(ctx, tk.ID, false); err != nil {
					return killed, err
				}
				if finisher, ok := b.Finisher.(interface{ ClearKillRequest(string) }); ok {
					finisher.ClearKillRequest(tk.ID)
				}
				continue
			}
		}
		if xerr == nil && code != 0 {
			xerr = fmt.Errorf("exit status %d", code)
		}
		if xerr != nil {
			opLog("KILL FAIL task=%s ext=%s\ncmd: %s\nerr: %v\noutput: %s", tk.ID, tk.ExternalID, cmd, xerr, out)
			problems = append(problems, fmt.Sprintf(
				"%s (ext id %s): cancel failed (may have already finished): %v %s",
				tk.ID, tk.ExternalID, xerr, strings.TrimSpace(out)))
			continue
		}
		opLog("KILL OK task=%s ext=%s cmd: %s", tk.ID, tk.ExternalID, cmd)

		// Route through the lifecycle funnel: with a Finisher wired this is
		// FinishTask (queue + slot bookkeeping); without one it is the same
		// direct DB write as before.
		d := Decision{Status: "killed", Source: SourceRunq}
		if uErr := b.persistDecision(ctx, tk, d,
			map[string]any{"finished_at": nowUnix(), "status_source": SourceRunq}); uErr != nil {
			return killed, fmt.Errorf("mark task %s killed: %w", tk.ID, uErr)
		}
		killed++
	}

	if len(problems) > 0 {
		return killed, fmt.Errorf("killed %d task(s); could not cancel %d:\n  %s",
			killed, len(problems), strings.Join(problems, "\n  "))
	}
	return killed, nil
}

// ReconcileKillTask looks for the missing handle or a wrapper verdict on
// one version. A receipt that may still produce an ID defers the cancellation.
func (b *Backend) ReconcileKillTask(ctx context.Context, taskID string) (ready bool, err error) {
	b.lifecycleMu.Lock()
	defer b.lifecycleMu.Unlock()
	tk, err := b.Store.GetTask(ctx, taskID)
	if err != nil || tk == nil {
		return false, err
	}
	if !tk.KillRequested || (b.Scope != nil && !b.Scope.OwnsTask(*tk)) {
		return false, nil
	}
	if tk.Status != "unknown" || tk.ExternalID != "" {
		return true, nil
	}
	fsys := rfs.WithContext(b.FS, ctx)
	if strings.Contains(tk.FailureDetail, launchReceiptMarker) {
		r, err := readSubmitReceipt(fsys, tk.TaskDir)
		if err != nil {
			return false, err
		}
		settled, err := b.applySubmitReceipt(ctx, *tk, r)
		if err != nil || (settled && r.finished) {
			return settled, err
		}
		if !r.finished && (r.started || time.Since(launchAttemptAt(*tk)) < receiptGrace) {
			return false, nil
		}
	}
	sf, err := readStatusObserved(fsys, tk.TaskDir)
	if err != nil || !isTerminal(sf.Status) {
		return err == nil, err
	}
	fields := observationTimeFields(*tk, sf, ProbeResult{})
	fields["status_source"] = SourceWrapper
	fields["finished_at"] = nowUnix()
	if sf.FinishedAt > 0 {
		fields["finished_at"] = sf.FinishedAt
	}
	return true, b.persistDecision(ctx, *tk, Decision{Status: sf.Status, Source: SourceWrapper}, fields)
}

// resolveTargets interprets target as a job id (returns all its tasks) or, if
// no such job, a single task id. The returned jobID is non-empty only for the
// job case, so the caller knows whether to refresh job aggregate status.
func (b *Backend) resolveTargets(ctx context.Context, target string) ([]store.TaskRow, string, error) {
	if job, err := b.Store.GetJob(ctx, target); err == nil && job != nil {
		tasks, err := b.Store.ListTasks(ctx, store.TaskFilter{JobID: target, Scope: b.Scope})
		if err != nil {
			return nil, "", err
		}
		return tasks, target, nil
	}

	tk, err := b.Store.GetTask(ctx, target)
	if err != nil {
		return nil, "", err
	}
	if tk == nil {
		return nil, "", fmt.Errorf("no job or task with id %q", target)
	}
	if b.Scope != nil && !b.Scope.OwnsTask(*tk) {
		return nil, "", fmt.Errorf("task %q belongs to target generation %q on %q, not this lane generation %q on %q",
			target, tk.TargetGeneration, tk.Location, b.Scope.Generation, b.Scope.Location)
	}
	return []store.TaskRow{*tk}, tk.JobID, nil
}
