package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/gliese129/runq-lab/internal/utils"
)

// Run→run dependencies (approach/dag-execution). A run waits for its
// upstream runs; how depends on where they are:
//
//   - native: the target's submit_template has a [[... {{deps}} ...]]
//     segment and every unfinished upstream is already queued on the same
//     target. runq submits the run right away with the upstream job ids, and
//     the cluster moves the graph on while runq's computer is off. -hold_jid
//     (SGE/UGE) waits for the end, not for success, so run.sh reads each
//     upstream's status.json first and stops unless it says success.
//   - runq: no deps segment, a local executor, an upstream on another target
//     or not yet queued. The run stays in runq's queue and is submitted once
//     its upstreams succeed; while runq is offline this part pauses.
//   - blocked: an upstream failed or was killed. The run never starts.
//
// The graph itself (which run waits for which) belongs to the core model.
// This package needs only, per run, the list of its upstream runs.

// Upstream is one run that a run waits for.
type Upstream struct {
	RunID      string // tk-…
	TaskDir    string // its run directory on Target
	ExternalID string // its scheduler job id; "" while not queued
	Target     string
	Status     string // runq's last known status of it
}

// UpstreamSource gives the upstream runs of a run. The core model implements
// it; a Backend without one submits every run on its own (no dependencies).
type UpstreamSource interface {
	Upstreams(ctx context.Context, runID string) ([]Upstream, error)
}

// DepMode is how a run's dependencies are honored at launch.
type DepMode string

const (
	DepNone    DepMode = "none"    // nothing left to wait for: submit plain
	DepNative  DepMode = "native"  // submit now; the scheduler holds it on JobIDs
	DepRunq    DepMode = "runq"    // keep it in runq's queue for now
	DepBlocked DepMode = "blocked" // an upstream failed or was killed
)

// DepDecision is DecideDeps' verdict for one run.
type DepDecision struct {
	Mode   DepMode
	JobIDs []string // native: upstream scheduler job ids, in upstream order
	Reason string   // runq / blocked: shown on the run while it waits or fails
}

// DecideDeps decides how a run on cfg's target waits for ups. Only
// unfinished upstreams count: a finished one is not in the native dependency
// list (a Slurm afterok on a purged job is rejected), and a failed or killed
// one blocks the run.
func DecideDeps(cfg *config.TargetConfig, ups []Upstream) DepDecision {
	var bad []string
	var waiting []Upstream
	for _, u := range ups {
		switch {
		case u.Status == "success":
		case failedUpstream(u):
			bad = append(bad, fmt.Sprintf("%s（%s）", u.RunID, u.Status))
		default:
			waiting = append(waiting, u)
		}
	}
	if len(bad) > 0 {
		return DepDecision{Mode: DepBlocked, Reason: upstreamFailedPrefix + strings.Join(bad, ", ")}
	}
	if len(waiting) == 0 {
		return DepDecision{Mode: DepNone}
	}
	target := ""
	if cfg != nil {
		target = cfg.Name
	}
	if !cfg.SupportsDeps() {
		return DepDecision{Mode: DepRunq, Reason: fmt.Sprintf("%s上游 %s 未完成；%s 的调度器不支持依赖，上游成功后由 runq 提交", waitRunqPrefix, runIDs(waiting), target)}
	}
	var ids []string
	for _, u := range waiting {
		switch {
		case u.Target != "" && u.Target != target:
			return DepDecision{Mode: DepRunq, Reason: fmt.Sprintf("%s上游 %s 在 target %s，成功后由 runq 提交", waitRunqPrefix, u.RunID, u.Target)}
		case u.ExternalID == "":
			return DepDecision{Mode: DepRunq, Reason: fmt.Sprintf("%s上游 %s 还没交给调度器", waitRunqPrefix, u.RunID)}
		case !depIDRe.MatchString(u.ExternalID):
			return DepDecision{Mode: DepRunq, Reason: fmt.Sprintf("%s上游 %s 的作业号 %q 不能写进依赖，成功后由 runq 提交", waitRunqPrefix, u.RunID, u.ExternalID)}
		}
		if !slices.Contains(ids, u.ExternalID) {
			ids = append(ids, u.ExternalID)
		}
	}
	return DepDecision{Mode: DepNative, JobIDs: ids}
}

const (
	upstreamFailedPrefix = "上游失败："
	waitRunqPrefix       = "等 runq："
)

// depIDRe is what a scheduler job id may look like to be spliced into a
// submit command (digits, array ids, PBS server suffixes). Anything else is
// waited for by runq instead of risking the shell.
var depIDRe = regexp.MustCompile(`^[A-Za-z0-9._\[\]-]+$`)

func runIDs(ups []Upstream) string {
	ids := make([]string, len(ups))
	for i, u := range ups {
		ids[i] = u.RunID
	}
	return strings.Join(ids, ", ")
}

// ── submit commands with dependencies ──

// submitDepsCmdFileName is the run's submit command with the deps segment
// kept and the job ids left as depsToken; submit.cmd itself is rendered with
// the segment dropped. Launch fills the token with the job ids known by then
// and writes the result to submitLaunchCmdFileName, which the receipt runs.
const (
	submitDepsCmdFileName   = "submit.deps.cmd"
	submitLaunchCmdFileName = "submit.launch.cmd"
	depsToken               = "RUNQ_DEPS_TOKEN"
)

// WaitingError keeps a dispatched run in runq's queue: its upstreams have
// not finished and the scheduler cannot hold it for them. The scheduler
// requeues it without spending a retry; the reason shows on the run.
type WaitingError struct{ Reason string }

func (e *WaitingError) Error() string        { return e.Reason }
func (e *WaitingError) Is(target error) bool { return target == scheduler.ErrLaunchWaiting }

// launchCommand picks the submit command file of a run, or pack, about to
// launch. Without an UpstreamSource every run submits plain (submit.cmd).
func (b *Backend) launchCommand(ctx context.Context, u launchUnit) (string, error) {
	taskDir := u.dir
	plain := path.Join(taskDir, submitCmdFileName)
	if b.Upstreams == nil {
		return plain, nil
	}
	d, err := b.depDecision(ctx, u)
	if err != nil {
		return "", fmt.Errorf("%w: %v", scheduler.ErrLaunchTransient, err)
	}
	switch d.Mode {
	case DepBlocked:
		return "", errors.New(d.Reason)
	case DepRunq:
		return "", &WaitingError{Reason: d.Reason}
	case DepNone:
		return plain, nil
	}
	tmpl, err := b.FS.ReadFile(path.Join(taskDir, submitDepsCmdFileName))
	if errors.Is(err, fs.ErrNotExist) {
		// Prepared without its upstreams known: no deps variant to fill.
		return "", &WaitingError{Reason: fmt.Sprintf("%s上游作业 %s 未完成，成功后由 runq 提交", waitRunqPrefix, strings.Join(d.JobIDs, ", "))}
	}
	if err != nil {
		return "", fmt.Errorf("%w: read %s: %v", scheduler.ErrLaunchTransient, submitDepsCmdFileName, err)
	}
	cmd, err := fillDeps(string(tmpl), b.Cfg.DepsJoin(d.JobIDs))
	if err != nil {
		return "", err
	}
	out := path.Join(taskDir, submitLaunchCmdFileName)
	if err := b.FS.WriteFile(out, []byte(cmd), 0o600); err != nil {
		return "", fmt.Errorf("%w: write %s: %v", scheduler.ErrLaunchTransient, out, err)
	}
	return out, nil
}

// fillDeps puts the joined job ids where Prepare left depsToken.
func fillDeps(cmd, deps string) (string, error) {
	if !strings.Contains(cmd, depsToken) {
		return "", fmt.Errorf("%s has no dependency slot", submitDepsCmdFileName)
	}
	return strings.ReplaceAll(cmd, depsToken, deps), nil
}

// ── run.sh: upstream check, shards, packing ──

// RunExec is what one run adds to its run.sh beyond the plan: the upstream
// runs it must find successful before it starts, and its shard.
type RunExec struct {
	Upstreams []Upstream
	Shard     *Shard
	Pack      *PackRef
}

// Shard says which slice of a cell a run is: RUNQ_SHARD (0-based) of
// RUNQ_NUM_SHARDS. Each shard is its own run with its own directory and status.
type Shard struct{ Index, Count int }

// PackRef places a run in a pack: several runs of one scheduler job, run in
// order, each with its own directory, status and log. The leader's directory
// holds pack.sh and the pack's submit command.
type PackRef struct {
	ID     string
	Leader bool
}

// failedUpstream: the run can no longer succeed, nor can what waits for it.
func failedUpstream(u Upstream) bool { return u.Status == "failed" || u.Status == "killed" }

// checkedByRunSh: the run's own run.sh can read this upstream's status.json.
func checkedByRunSh(target string, u Upstream) bool {
	return u.TaskDir != "" && (u.Target == "" || u.Target == target)
}

// safeRunIDRe bounds what a run id may contain to be written into status.json
// by the shell (no JSON escaping there).
var safeRunIDRe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// upstreamCheckScript stops run.sh before anything else runs unless every
// same-target upstream left status "success". The failure reason lands in
// status.json as failure_detail. Upstreams on another target are not visible
// from here; runq submitted this run only after they succeeded.
// An upstream runq already knows to have succeeded is not read again: that is
// final, and an old run's files may be gone.
func upstreamCheckScript(target string, ups []Upstream) string {
	var s strings.Builder
	n := 0
	for _, u := range ups {
		if u.Status == "success" || !checkedByRunSh(target, u) {
			continue
		}
		if n == 0 {
			s.WriteString(`_runq_up_bad=
_runq_up() {
 _s=$(sed -n 's/.*"status":"\([a-z]*\)".*/\1/p' "$2" 2>/dev/null | head -n 1)
 [ "$_s" = success ] || _runq_up_bad="${_runq_up_bad:+$_runq_up_bad, }$1（${_s:-无 status}）"
}
`)
		}
		n++
		id := safeRunIDRe.ReplaceAllString(u.RunID, "_")
		fmt.Fprintf(&s, "_runq_up %s %s\n", utils.ShellQuote(id), utils.ShellQuote(path.Join(u.TaskDir, statusFileName)))
	}
	if n > 0 {
		s.WriteString(`if [ -n "$_runq_up_bad" ]; then _RUNQ_DETAIL="` + upstreamFailedPrefix + `$_runq_up_bad"; echo "runq: $_RUNQ_DETAIL" >&2; exit 1; fi` + "\n")
	}
	return s.String()
}

// packSkipEnv, set when pack.sh starts a member, makes its run.sh settle as
// killed without running: the pack was stopped before reaching it.
const packSkipEnv = "RUNQ_PACK_SKIP"

const packScriptName = "pack.sh"

// packSkippedDetail is the failure_detail of a packed run that never started.
const packSkippedDetail = "打包作业在轮到它之前被终止"

// packScript runs the members' run.sh one after another in one scheduler
// job. Each run.sh keeps its own log, status and done marker, so a failed
// member does not stop the next. A TERM to the job stops the member that is
// running; the members after it settle as killed without starting.
//
// It exits 0 whatever the members' results: their status.json carry those,
// and a run waiting for one member (Slurm/PBS afterok names the whole job)
// must not be cancelled because another one failed.
func packScript(memberRunSh []string) string {
	var s strings.Builder
	s.WriteString("#!/bin/sh\n# Generated by runq: one scheduler job, runs in order. Do not edit.\n")
	// A scheduler usually signals the whole job, member included. pack.sh
	// passes TERM on only when the member is still alive a moment later (the
	// scheduler signalled pack.sh alone): a second TERM landing while the
	// member settles could cut its status write short.
	s.WriteString(`_runq_stop=
_runq_fwd=
trap '_runq_stop=1' TERM INT HUP
_runq_member() {
 if [ -n "$_runq_stop" ]; then ` + packSkipEnv + `=1 sh "$1"; return; fi
 sh "$1" &
 _runq_child=$!
 while :; do
  wait "$_runq_child"
  [ -n "$_runq_stop" ] && kill -0 "$_runq_child" 2>/dev/null || break
  if [ -z "$_runq_fwd" ]; then
   _runq_fwd=1
   sleep 1
   kill -0 "$_runq_child" 2>/dev/null && kill -TERM "$_runq_child" 2>/dev/null
  fi
 done
}
`)
	for _, runsh := range memberRunSh {
		fmt.Fprintf(&s, "_runq_member %s\n", utils.ShellQuote(runsh))
	}
	s.WriteString(`[ -z "$_runq_stop" ] || exit 143` + "\nexit 0\n")
	return s.String()
}

// packUpstreams merges the members' upstreams into the pack's: a pack waits
// for everything any member waits for, minus the members themselves.
func packUpstreams(members []string, ups map[string][]Upstream) []Upstream {
	var out []Upstream
	seen := map[string]bool{}
	for _, m := range members {
		seen[m] = true
	}
	for _, m := range members {
		for _, u := range ups[m] {
			if !seen[u.RunID] {
				seen[u.RunID] = true
				out = append(out, u)
			}
		}
	}
	return out
}

// ── dispatch gate ──

// depRecheck is how long a "still waiting" verdict is trusted before the
// gate asks the UpstreamSource again; the dispatch loop ticks every second.
const depRecheck = 5 * time.Second

// depGate remembers which runs (packs) were found waiting and why, so the
// per-tick Ready check costs a map read for them.
type depGate struct {
	mu      sync.Mutex
	waiting map[string]depWait // by scheduler.Task.SlotKey
}

type depWait struct {
	until  time.Time
	reason string
}

// Ready implements scheduler.ReadyGate: a run that must stay in runq's queue
// for its upstreams is skipped by the dispatch loop instead of taking a slot
// and blocking the queue head. Blocked runs are ready: Launch fails them
// with the reason.
func (l *Launcher) Ready(t *scheduler.Task) (bool, string) {
	b := l.b
	if b.Upstreams == nil {
		return true, ""
	}
	g, key, now := &b.depGate, t.SlotKey(), time.Now()
	g.mu.Lock()
	if w, ok := g.waiting[key]; ok && now.Before(w.until) {
		g.mu.Unlock()
		return false, w.reason
	}
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var d DepDecision
	u, err := b.launchUnit(ctx, t)
	if err == nil {
		d, err = b.depDecision(ctx, u)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err == nil && d.Mode != DepRunq {
		delete(g.waiting, key)
		return true, ""
	}
	if g.waiting == nil {
		g.waiting = map[string]depWait{}
	}
	g.waiting[key] = depWait{until: now.Add(depRecheck), reason: d.Reason}
	return false, d.Reason
}

var _ scheduler.ReadyGate = (*Launcher)(nil)

// submissionExec reads what every new run waits for, its shard and its pack
// off the submission itself: what it is about to store.
func (b *Backend) submissionExec(ctx context.Context, sub *store.FlowRunSubmission, tasks []submitplan.PlannedTask) (func(submitplan.PlannedTask) RunExec, error) {
	fresh := make(map[string]Upstream, len(tasks))
	for _, t := range tasks {
		fresh[t.TaskID] = Upstream{RunID: t.TaskID, TaskDir: t.TaskDir, Target: b.Cfg.Name, Status: "pending"}
	}
	ups := map[string][]Upstream{}
	for _, in := range sub.Inputs {
		if in.Kind != store.InputRead && in.Kind != store.InputWait {
			continue // a detected path is a record, nothing waits for it
		}
		u, ok := fresh[in.UpstreamRunID]
		if !ok {
			row, err := b.Store.GetRun(ctx, in.UpstreamRunID)
			if err != nil {
				return nil, fmt.Errorf("read upstream run %s: %w", in.UpstreamRunID, err)
			}
			if row == nil {
				return nil, fmt.Errorf("upstream run %s is not recorded", in.UpstreamRunID)
			}
			u = Upstream{RunID: row.ID, TaskDir: row.TaskDir, ExternalID: row.ExternalID, Target: row.Target, Status: row.Status}
			fresh[row.ID] = u
		}
		if !slices.ContainsFunc(ups[in.RunID], func(have Upstream) bool { return have.RunID == u.RunID }) {
			ups[in.RunID] = append(ups[in.RunID], u)
		}
	}
	shards := map[string]*Shard{}
	for _, nr := range sub.New {
		if nr.Run.ShardCount > 1 {
			shards[nr.Run.ID] = &Shard{Index: nr.Run.ShardIndex, Count: nr.Run.ShardCount}
		}
	}
	packs := map[string]*PackRef{}
	for i, pack := range sub.Packs {
		for j, id := range pack {
			packs[id] = &PackRef{ID: strconv.Itoa(i), Leader: j == 0}
		}
	}
	return func(t submitplan.PlannedTask) RunExec {
		return RunExec{Upstreams: ups[t.TaskID], Shard: shards[t.TaskID], Pack: packs[t.TaskID]}
	}, nil
}

// StoreUpstreams answers the launcher's "what does this run wait for" from
// the edges the flow run stored at submission. A read and a wait edge mean
// the same here: start after it succeeded.
type StoreUpstreams struct{ Store *store.Store }

func (s StoreUpstreams) Upstreams(ctx context.Context, runID string) ([]Upstream, error) {
	rows, err := s.Store.RunUpstreams(ctx, runID)
	if err != nil {
		return nil, err
	}
	out := make([]Upstream, 0, len(rows))
	for _, u := range rows {
		out = append(out, Upstream{RunID: u.RunID, TaskDir: u.TaskDir, ExternalID: u.ExternalID, Target: u.Target, Status: u.Status})
	}
	return out, nil
}
