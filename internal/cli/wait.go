package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gliese129/runq-lab/internal/api"
	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/spf13/cobra"
)

// ── runq wait (approach/wait-global-flag v2, approach/wait-contract) ──
//
// Waiting is its own command, not a mode of ps/show: an agent waiting for
// "step 119" or "something failed" wants the reason it woke up, not the
// whole table again. The wait polls the local runq service, which answers
// from its store; the service keeps polling the scheduler on its own
// cadence, so waiting adds no SSH traffic. Conditions are written on what
// runq already knows (status, step) — never on remote files.

const (
	waitDefault  = 30 * time.Minute
	waitInterval = 5 * time.Second
)

var waitCmd = &cobra.Command{
	Use:   "wait <ex… | tk… | ex…/cell>...",
	Short: "Block until a version reaches a condition, one fails, or all finish",
	Long: `Block until what you name reaches a point, then print why in one line.

Returns when any --until condition holds, a watched version turns failed or
killed, every watched version has finished, or --max passes. Without --until
it also returns at any status change. An experiment (ex…) watches its
current versions; versions added by --into while waiting join the watch.

A condition is [version.]field op value:
  step>=119                 any watched version reaches step 119
  tk63b36ff5.step>=119      that version (an id prefix is enough)
  a1-base.status==success   the cell named a1-base
Fields: step (the step the version last reported), status. Ops: >= > <= < == !=
(status takes == and != only).

It prints the main reason (failed > until > finished > changed > timeout) and
every version behind any reason in that round. A named version must match
exactly one watched version. Errors reaching the service are retried until
--max. It exits 1 if the service stays unreachable to the end.
A running wait continues after its SSH session disconnects. To keep
the result after disconnecting, redirect its output to a file.

It reads the local runq service, so more waiters add no SSH to the cluster.`,
	Example: `  runq wait jb7817                           # next status change, a failure, or all done (max 30m)
  runq wait jb7817 --until 'step>=119' --max 8h --json
  runq wait tk63b36ff5 tk693acc28 --until 'tk63b36ff5.step>=119' --until 'tk693acc28.step>=10'`,
	Args: cobra.MinimumNArgs(1),
	RunE: runWaitCmd,
}

func init() {
	waitCmd.Flags().StringArray("until", nil, "return when this holds (repeatable; any one is enough), e.g. 'step>=119', 'tk63b3.status==success'")
	waitCmd.Flags().Duration("max", waitDefault, "give up after this long")
	addJSONFlags(waitCmd, "output JSON: outcome, the versions behind it, counts by status")
	waitCmd.GroupID = groupCore
	rootCmd.AddCommand(waitCmd)
}

// ── conditions ──

type waitCond struct {
	Expr   string
	Target string // "" = any watched version; "tk…" = id prefix; else a cell (run name)
	Field  string // "step" | "status"
	Op     string
	Num    float64
	Str    string
}

var condRe = regexp.MustCompile(`^(?:(.+)\.)?(step|status)\s*(>=|<=|==|!=|>|<|=)\s*(\S+)$`)

var taskStatuses = map[string]bool{"pending": true, "submitting": true, "submitted": true, "running": true,
	"success": true, "failed": true, "killed": true, "unknown": true, "lost": true, "paused": true}

func parseCond(expr string) (waitCond, error) {
	m := condRe.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil {
		return waitCond{}, fmt.Errorf("--until %q: want [version.]field op value, e.g. 'step>=119' or 'tk63b3.status==success' (fields: step, status)", expr)
	}
	c := waitCond{Expr: strings.TrimSpace(expr), Target: m[1], Field: m[2], Op: m[3]}
	if c.Op == "=" {
		c.Op = "=="
	}
	switch c.Field {
	case "step":
		n, err := strconv.ParseFloat(m[4], 64)
		if err != nil {
			return waitCond{}, fmt.Errorf("--until %q: step wants a number, got %q", expr, m[4])
		}
		c.Num = n
	case "status":
		if c.Op != "==" && c.Op != "!=" {
			return waitCond{}, fmt.Errorf("--until %q: status takes == or !=", expr)
		}
		if !taskStatuses[m[4]] {
			return waitCond{}, fmt.Errorf("--until %q: unknown status %q (pending, running, success, failed, killed, …)", expr, m[4])
		}
		c.Str = m[4]
	}
	return c, nil
}

func (c waitCond) targets(t backend.TaskView) bool {
	switch {
	case c.Target == "":
		return true
	case strings.HasPrefix(c.Target, "tk"):
		return strings.HasPrefix(t.ID, c.Target)
	}
	return t.RunName == c.Target
}

func (c waitCond) holds(t backend.TaskView) bool {
	if c.Field == "status" {
		return (t.Status == c.Str) == (c.Op == "==")
	}
	if t.CurrentStep == nil {
		return false
	}
	v := float64(*t.CurrentStep)
	switch c.Op {
	case ">=":
		return v >= c.Num
	case ">":
		return v > c.Num
	case "<=":
		return v <= c.Num
	case "<":
		return v < c.Num
	case "==":
		return v == c.Num
	}
	return v != c.Num
}

// ── the wait loop (approach/wait-contract) ──

// waitResult is how a wait ended.
type waitResult struct {
	// Outcome is the one main reason, by priority: "failed" (a watched
	// version turned failed/killed), "until" (a condition holds),
	// "finished" (all watched versions are done, or the versions an --until
	// names all ended without it), "changed" (a status changed; only
	// without --until), "timeout". Tasks lists every version behind any of
	// them in that round, so a failure next to a met condition is not lost.
	Outcome     string         `json:"outcome"`
	Matched     []string       `json:"matched,omitempty"` // the --until conditions that hold
	WaitedSec   int64          `json:"waited_seconds"`
	LastRefresh *int64         `json:"last_refresh"`    // unix; the service's last scheduler poll, null = unknown
	Tasks       []waitTaskJSON `json:"tasks,omitempty"` // the versions behind the outcome
	Counts      map[string]int `json:"counts"`          // watched versions by status
	max         time.Duration
	all         []waitTaskJSON
}

type waitTaskJSON struct {
	ID      string `json:"id"`
	RunName string `json:"run_name,omitempty"`
	Status  string `json:"status"`
	Step    *int   `json:"step,omitempty"`
}

// waiter polls fetch until an outcome or the budget runs out. now/after
// are injectable so tests run on a fake clock.
type waiter struct {
	max      time.Duration
	interval time.Duration
	// readTimeout caps one read, so a half-open connection (a lid closed
	// on the forward, a dropped VPN) fails and is retried instead of
	// hanging until --max. Reads may run a scheduler probe, hence the slack.
	readTimeout time.Duration
	conds       []waitCond
	now         func() time.Time
	after       func(time.Duration) <-chan time.Time
}

func newWaiter(max time.Duration, conds []waitCond) waiter {
	return waiter{max: max, interval: waitInterval, readTimeout: waitReadTimeout, conds: conds, now: wallNow, after: time.After}
}

// waitReadTimeout bounds a single read; see waiter.readTimeout.
const waitReadTimeout = 60 * time.Second

// wallNow is wall-clock time without the monotonic reading: --max means
// "until this time of day" on every machine, whether the laptop it runs
// on slept (the monotonic clock pauses) or a login node did not.
func wallNow() time.Time { return time.Now().Round(0) }

// errWaitFatal marks a read error that retrying cannot fix (an unknown or
// ambiguous id); every other read error is treated as transient — the
// local service restarting, a forwarded socket dropping with the VPN.
type errWaitFatal struct{ error }

func (e errWaitFatal) Unwrap() error { return e.error }

// wait runs from start (taken before the refs were resolved, so the
// budget covers that too). fetch gets a context bounded by readTimeout and
// the budget, so one stuck read neither hides an outage nor overruns --max.
func (w waiter) wait(ctx context.Context, start time.Time, fetch func(context.Context) ([]backend.TaskView, error)) (*waitResult, error) {
	deadline := start.Add(w.max)
	read := func() ([]backend.TaskView, error) {
		d := deadline
		if w.readTimeout > 0 {
			if end := w.now().Add(w.readTimeout); end.Before(d) {
				d = end
			}
		}
		rctx, cancel := context.WithDeadline(ctx, d)
		defer cancel()
		return fetch(rctx)
	}
	var first, cur []backend.TaskView
	var initial map[string]string
	var failingSince time.Time
	var lastErr error
	for {
		ts, err := read()
		switch {
		case err == nil:
			failingSince, lastErr = time.Time{}, nil
			if first == nil {
				first = ts
				if first == nil {
					first = []backend.TaskView{}
				}
				if err := w.checkTargets(first); err != nil {
					return nil, err
				}
				initial = statusByID(first)
			}
			cur = ts
			if err := w.checkStillWatched(cur); err != nil {
				return nil, err
			}
			if out, hit, matched := w.judge(initial, cur); out != "" {
				return w.result(out, start, cur, hit, matched), nil
			}
		case ctx.Err() != nil:
			return nil, fmt.Errorf("wait interrupted")
		case errors.As(err, new(errWaitFatal)):
			return nil, err
		case first != nil && errors.Is(err, context.DeadlineExceeded) && !w.now().Before(deadline):
			// the budget cut a slow read short: that is a timeout, not an
			// unreachable service
		default:
			if failingSince.IsZero() {
				failingSince = w.now()
			}
			// a read the budget cut short says less than the error before it
			if lastErr == nil || !errors.Is(err, context.DeadlineExceeded) {
				lastErr = err
			}
		}
		remaining := deadline.Sub(w.now())
		if remaining <= 0 {
			if lastErr != nil {
				return nil, fmt.Errorf("runq service unreachable since %s (%v); nothing seen since then", formatRefresh(failingSince, w.now()), lastErr)
			}
			return w.result("timeout", start, cur, w.progress(cur), nil), nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait interrupted")
		case <-w.after(min(w.interval, remaining)):
		}
	}
}

// checkTargets: a version an --until names must be exactly one watched
// version, as everywhere else in runq an ambiguous prefix is an error.
func (w waiter) checkTargets(first []backend.TaskView) error {
	for _, c := range w.conds {
		if c.Target == "" {
			continue
		}
		var ids []string
		for _, t := range first {
			if c.targets(t) {
				ids = append(ids, t.ID)
			}
		}
		switch len(ids) {
		case 0:
			return fmt.Errorf("--until %q: no watched version matches %q (use a tk… id prefix or a cell name)", c.Expr, c.Target)
		case 1:
		default:
			return fmt.Errorf("--until %q: %q matches %d watched versions (%s); use a longer prefix", c.Expr, c.Target, len(ids), strings.Join(ids, ", "))
		}
	}
	return nil
}

// checkStillWatched: a version an --until names can leave the watched set
// mid-wait when a newer version of its cell replaces it. Its condition
// then has nothing left to judge; saying so beats a "finished" that
// counts zero versions as all of them.
func (w waiter) checkStillWatched(cur []backend.TaskView) error {
	for _, c := range w.conds {
		if c.Target == "" {
			continue
		}
		found := false
		for _, t := range cur {
			if c.targets(t) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("--until %q: %q is no longer watched (a newer version of its cell replaced it); wait on the new version or the experiment", c.Expr, c.Target)
		}
	}
	return nil
}

func (w waiter) result(outcome string, start time.Time, cur, hit []backend.TaskView, matched []string) *waitResult {
	at := w.now()
	res := &waitResult{Outcome: outcome, Matched: matched, max: w.max, Counts: map[string]int{},
		WaitedSec: int64(at.Sub(start).Round(time.Second) / time.Second), LastRefresh: refreshOf(cur)}
	for _, t := range cur {
		res.Counts[t.Status]++
		res.all = append(res.all, waitTaskJSON{ID: t.ID, RunName: t.RunName, Status: t.Status, Step: t.CurrentStep})
	}
	for _, t := range hit {
		res.Tasks = append(res.Tasks, waitTaskJSON{ID: t.ID, RunName: t.RunName, Status: t.Status, Step: t.CurrentStep})
	}
	return res
}

// judge decides whether cur ends the wait, against the statuses seen at
// the start (a version that had already failed then is not news). It
// collects every reason of the round, then names the main one.
func (w waiter) judge(initial map[string]string, cur []backend.TaskView) (string, []backend.TaskView, []string) {
	var failed, met []backend.TaskView
	var matched []string
	for _, t := range cur {
		if (t.Status == "failed" || t.Status == "killed") && initial[t.ID] != t.Status {
			failed = append(failed, t)
		}
	}
	for _, c := range w.conds {
		ok := false
		for _, t := range cur {
			if c.targets(t) && c.holds(t) {
				ok = true
				met = appendTask(met, t)
			}
		}
		if ok {
			matched = append(matched, c.Expr)
		}
	}
	hit := failed
	for _, t := range met {
		hit = appendTask(hit, t)
	}
	switch {
	case len(failed) > 0:
		return "failed", hit, matched
	case len(matched) > 0:
		return "until", hit, matched
	}
	// Every condition can no longer come true: the versions it names have
	// all finished without it. Waiting on would only run into --max.
	if len(w.conds) > 0 {
		settled := true
		for _, c := range w.conds {
			n := 0
			for _, t := range cur {
				if c.targets(t) {
					n++
					settled = settled && store.IsTerminalTaskStatus(t.Status)
				}
			}
			settled = settled && n > 0 // no version left is not "all finished"
		}
		if settled {
			return "finished", w.progress(cur), nil
		}
	}
	done := true
	for _, t := range cur {
		done = done && store.IsTerminalTaskStatus(t.Status)
	}
	if done {
		return "finished", nil, nil
	}
	if len(w.conds) == 0 {
		var changed []backend.TaskView
		for _, t := range cur {
			if initial[t.ID] != t.Status {
				changed = append(changed, t)
			}
		}
		if len(changed) > 0 {
			return "changed", changed, nil
		}
	}
	return "", nil, nil
}

// progress is what a timeout shows: the versions the conditions name, so
// the agent sees how far they got.
func (w waiter) progress(cur []backend.TaskView) []backend.TaskView {
	var out []backend.TaskView
	for _, c := range w.conds {
		if c.Target == "" {
			continue
		}
		for _, t := range cur {
			if c.targets(t) {
				out = appendTask(out, t)
			}
		}
	}
	return out
}

func appendTask(ts []backend.TaskView, t backend.TaskView) []backend.TaskView {
	for _, x := range ts {
		if x.ID == t.ID {
			return ts
		}
	}
	return append(ts, t)
}

func statusByID(ts []backend.TaskView) map[string]string {
	m := make(map[string]string, len(ts))
	for _, t := range ts {
		m[t.ID] = t.Status
	}
	return m
}

// refreshOf is the honest freshness of a set: the oldest poll among
// unfinished versions (finished ones are no longer polled), else among all;
// nil when none carries one.
func refreshOf(ts []backend.TaskView) *int64 {
	var live, all []*int64
	for _, t := range ts {
		all = append(all, t.RefreshedAt)
		if !store.IsTerminalTaskStatus(t.Status) {
			live = append(live, t.RefreshedAt)
		}
	}
	for _, set := range [][]*int64{live, all} {
		var oldest *int64
		for _, at := range set {
			if at != nil && (oldest == nil || *at < *oldest) {
				oldest = at
			}
		}
		if oldest != nil {
			return oldest
		}
	}
	return nil
}

// ── command ──

func runWaitCmd(cmd *cobra.Command, args []string) error {
	start := wallNow() // the budget covers resolving the refs too
	// An SSH disconnect can hang up the terminal or close its output pipes.
	// Consume those signals for this command without cancelling the wait.
	sessionSignals := make(chan os.Signal, 1)
	signal.Notify(sessionSignals, syscall.SIGHUP, syscall.SIGPIPE)
	defer signal.Stop(sessionSignals)
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	max, _ := cmd.Flags().GetDuration("max")
	if max <= 0 {
		return fmt.Errorf("--max wants a positive duration like 10m or 8h")
	}
	exprs, _ := cmd.Flags().GetStringArray("until")
	var conds []waitCond
	for _, e := range exprs {
		c, err := parseCond(e)
		if err != nil {
			return err
		}
		conds = append(conds, c)
	}
	jsonOut, _ := cmd.Flags().GetBool("json")
	for _, ref := range args {
		if !isExperimentRef(ref) && !isVersionRef(ref) {
			return fmt.Errorf("runq wait takes experiments (ex…) and versions (tk…, ex…/cell), got %q", ref)
		}
	}
	return withBackend(cmd, func(be backend.Backend) error {
		// Refs resolve inside the first read, so a dropped service at the
		// start is retried like any other read.
		fetch := func(ctx context.Context) ([]backend.TaskView, error) {
			var out []backend.TaskView
			for _, ref := range args {
				if isExperimentRef(ref) {
					d, err := be.GetJob(ctx, ref)
					if err != nil {
						return nil, classifyWaitErr(err)
					}
					for _, t := range d.Tasks {
						if t.SupersededBy == "" { // history no longer counts
							out = appendTask(out, t)
						}
					}
					continue
				}
				t, err := be.GetTask(ctx, ref)
				if err != nil {
					return nil, classifyWaitErr(err)
				}
				out = appendTask(out, *t)
			}
			sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
			return out, nil
		}
		res, err := newWaiter(max, conds).wait(ctx, start, fetch)
		if err != nil {
			return err
		}
		if jsonOut {
			if wantDetail(cmd) {
				res.Tasks = res.all // --detail: every watched version, not just the ones behind the outcome
			}
			printJSON(res)
			return nil
		}
		res.print(os.Stdout)
		return nil
	})
}

// classifyWaitErr: an unknown or ambiguous id — any request the service
// refused (4xx) — will not fix itself; transport errors and 5xx may.
func classifyWaitErr(err error) error {
	var amb *store.AmbiguousRefError
	var apiErr *api.APIError
	switch {
	case backend.IsNotFound(err), errors.As(err, &amb):
		return errWaitFatal{err}
	case errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 &&
		apiErr.Status != http.StatusRequestTimeout && apiErr.Status != http.StatusTooManyRequests:
		return errWaitFatal{err}
	}
	return err
}

// ── output ──

func (r *waitResult) print(w io.Writer) {
	for _, t := range r.Tasks {
		line := utils.IDColor(t.ID)
		if t.RunName != "" {
			line += " " + t.RunName
		}
		line += " " + utils.StatusColor(t.Status)
		if t.Step != nil {
			line += fmt.Sprintf(" step %d", *t.Step)
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w, r.line())
}

// line is the one-line summary: why the wait ended, how long it took,
// what the watched versions are doing, and how fresh that is.
func (r *waitResult) line() string {
	waited := shortDuration(time.Duration(r.WaitedSec) * time.Second)
	var head string
	switch r.Outcome {
	case "until":
		head = fmt.Sprintf("%s after %s", strings.Join(r.Matched, ", "), waited)
	case "failed":
		n := 0
		for _, t := range r.Tasks {
			if t.Status == "failed" || t.Status == "killed" {
				n++
			}
		}
		head = fmt.Sprintf("%d version(s) failed after %s", n, waited)
		if len(r.Matched) > 0 {
			head += "; also " + strings.Join(r.Matched, ", ")
		}
	case "finished":
		head = fmt.Sprintf("finished after %s", waited)
		if len(r.Tasks) > 0 {
			head = fmt.Sprintf("finished without reaching the condition after %s", waited)
		}
	case "changed":
		head = fmt.Sprintf("status changed after %s", waited)
	default:
		head = fmt.Sprintf("nothing yet in %s", shortDuration(r.max))
	}
	refresh := "unknown"
	if r.LastRefresh != nil {
		refresh = formatRefresh(time.Unix(*r.LastRefresh, 0), time.Now())
	}
	return fmt.Sprintf("%s · %s · last refresh %s", head, countsLine(r.Counts), refresh)
}

func countsLine(c map[string]int) string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%d %s", c[k], k)
	}
	if len(parts) == 0 {
		return "nothing watched"
	}
	return strings.Join(parts, ", ")
}

// shortDuration renders 30m0s as 30m and 2h0m0s as 2h.
func shortDuration(d time.Duration) string {
	s := d.Round(time.Second).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func formatRefresh(t, now time.Time) string {
	if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return t.Format("15:04:05")
	}
	return t.Format("2006-01-02 15:04:05")
}

// ── the retired global --wait ──

// The old global --wait[=max] on ps/show stays parseable but hidden, so
// old habits get a one-line fix instead of "unknown flag".
const waitReplacement = "use `runq wait <ex…|tk…> [--until 'step>=N'] [--max 30m]`"

func checkWaitRetired(cmd *cobra.Command, _ []string) error {
	if f := cmd.Root().PersistentFlags().Lookup("wait"); f != nil && f.Changed {
		return fmt.Errorf("`--wait` was removed — %s", waitReplacement)
	}
	return nil
}

// joinWaitValue lets `--wait 10m` mean `--wait=10m`: with an optional
// value pflag would otherwise read 10m as a positional argument and fail
// on the argument count before the retirement message.
func joinWaitValue(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			return append(out, args[i:]...)
		}
		if args[i] == "--wait" && i+1 < len(args) {
			if _, err := time.ParseDuration(args[i+1]); err == nil {
				out = append(out, "--wait="+args[i+1])
				i++
				continue
			}
		}
		out = append(out, args[i])
	}
	return out
}
