package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/backend"
)

// fakeClock drives a waiter without real sleeps: every after() advances
// the clock by the requested duration and fires at once.
type fakeClock struct{ t time.Time }

func (c *fakeClock) waiter(max time.Duration, exprs ...string) waiter {
	var conds []waitCond
	for _, e := range exprs {
		cond, err := parseCond(e)
		if err != nil {
			panic(err)
		}
		conds = append(conds, cond)
	}
	return waiter{
		max:      max,
		interval: 5 * time.Second,
		conds:    conds,
		now:      func() time.Time { return c.t },
		after: func(d time.Duration) <-chan time.Time {
			c.t = c.t.Add(d)
			ch := make(chan time.Time, 1)
			ch <- c.t
			return ch
		},
	}
}

// v is one watched version: "running@87" is running at step 87.
func v(id, state string) backend.TaskView {
	t := backend.TaskView{ID: id, RunName: "cell-" + id}
	st, step, ok := strings.Cut(state, "@")
	t.Status = st
	if ok {
		var n int
		for _, r := range step {
			n = n*10 + int(r-'0')
		}
		t.CurrentStep = &n
	}
	return t
}

// script serves the given rounds of version states (tka, tkb, …), then
// repeats the last one.
func script(rounds ...[]string) (func(context.Context) ([]backend.TaskView, error), *int) {
	calls := 0
	return func(context.Context) ([]backend.TaskView, error) {
		r := rounds[min(calls, len(rounds)-1)]
		calls++
		out := make([]backend.TaskView, len(r))
		for i, st := range r {
			out[i] = v("tk"+string(rune('a'+i)), st)
		}
		return out, nil
	}, &calls
}

func TestWaitReturnsWhenStatusChanges(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, calls := script(
		[]string{"running", "pending"},
		[]string{"running", "pending"},
		[]string{"running", "running"},
	)
	res, err := c.waiter(30*time.Minute).wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "changed" || res.WaitedSec != 10 || *calls != 3 {
		t.Fatalf("got %+v after %d fetches, want changed after 10s / 3 fetches", res, *calls)
	}
	if len(res.Tasks) != 1 || res.Tasks[0].ID != "tkb" {
		t.Fatalf("changed should name only the version that moved, got %+v", res.Tasks)
	}
}

func TestWaitUntilStepIgnoresOtherChanges(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script(
		[]string{"running@100", "pending"},
		[]string{"running@110", "running@1"}, // a status change: not what we wait for
		[]string{"running@119", "running@3"},
	)
	res, err := c.waiter(time.Hour, "tka.step>=119").wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "until" || res.WaitedSec != 10 || !reflect.DeepEqual(res.Matched, []string{"tka.step>=119"}) {
		t.Fatalf("got %+v, want until after 10s", res)
	}
	if len(res.Tasks) != 1 || res.Tasks[0].ID != "tka" || *res.Tasks[0].Step != 119 {
		t.Fatalf("tasks = %+v, want just tka at step 119", res.Tasks)
	}
	if !strings.HasPrefix(res.line(), "tka.step>=119 after 10s · 2 running · last refresh ") {
		t.Fatalf("line = %q", res.line())
	}
}

func TestWaitUntilByCellNameAndAnyVersion(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script([]string{"running@5", "running@2"}, []string{"running@6", "success@9"})
	res, err := c.waiter(time.Hour, "cell-tkb.status==success").wait(context.Background(), c.t, fetch)
	if err != nil || res.Outcome != "until" || res.Tasks[0].ID != "tkb" {
		t.Fatalf("by cell name: got %+v, %v", res, err)
	}
	fetch, _ = script([]string{"running@5", "running@2"}, []string{"running@6", "running@8"})
	res, err = c.waiter(time.Hour, "step>=8").wait(context.Background(), c.t, fetch)
	if err != nil || res.Outcome != "until" || res.Tasks[0].ID != "tkb" {
		t.Fatalf("any version: got %+v, %v", res, err)
	}
}

func TestWaitReturnsOnNewFailureEvenWithUntil(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script(
		[]string{"failed", "running@3", "running@3"}, // tka failed before the wait: not news
		[]string{"failed", "running@4", "killed"},
	)
	res, err := c.waiter(time.Hour, "tkb.step>=100").wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "failed" || len(res.Tasks) != 1 || res.Tasks[0].ID != "tkc" {
		t.Fatalf("got %+v, want failed naming only tkc", res)
	}
}

func TestWaitEndsWhenTheNamedVersionFinishesShort(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script([]string{"running@50", "running@3"}, []string{"success@80", "running@4"})
	res, err := c.waiter(time.Hour, "tka.step>=119").wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "finished" || res.WaitedSec != 5 || len(res.Tasks) != 1 || *res.Tasks[0].Step != 80 {
		t.Fatalf("got %+v, want finished at once naming tka at step 80", res)
	}
	if !strings.HasPrefix(res.line(), "finished without reaching the condition after 5s") {
		t.Fatalf("line = %q", res.line())
	}
}

func TestWaitReturnsAtOnceWhenAlreadyFinished(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, calls := script([]string{"success", "failed", "killed"})
	res, err := c.waiter(30*time.Minute).wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "finished" || res.WaitedSec != 0 || *calls != 1 {
		t.Fatalf("got %+v after %d fetches, want finished at once", res, *calls)
	}
	if res.Counts["success"] != 1 || res.Counts["failed"] != 1 || res.Counts["killed"] != 1 {
		t.Fatalf("counts = %v", res.Counts)
	}
}

func TestWaitTimesOutWithProgressAndLastRefresh(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	c := &fakeClock{t: start}
	polled := start.Unix() - 40
	fetch := func(context.Context) ([]backend.TaskView, error) {
		t := v("tka", "running@87")
		t.RefreshedAt = &polled
		return []backend.TaskView{t, v("tkb", "running@3")}, nil
	}
	res, err := c.waiter(time.Minute, "tka.step>=119").wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "timeout" || res.WaitedSec != 60 || res.LastRefresh == nil || *res.LastRefresh != polled {
		t.Fatalf("got %+v, want timeout after 60s with last_refresh = the service's poll", res)
	}
	if len(res.Tasks) != 1 || res.Tasks[0].ID != "tka" || *res.Tasks[0].Step != 87 {
		t.Fatalf("a timeout shows how far the named versions got, got %+v", res.Tasks)
	}
	if line := res.line(); !strings.HasPrefix(line, "nothing yet in 1m · 2 running · last refresh ") {
		t.Fatalf("timeout line = %q", line)
	}
}

func TestWaitRejectsUntilNamingNoWatchedVersion(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script([]string{"running"})
	if _, err := c.waiter(time.Hour, "tkz.step>=1").wait(context.Background(), c.t, fetch); err == nil || !strings.Contains(err.Error(), "no watched version") {
		t.Fatalf("got %v, want an error naming the unmatched target", err)
	}
}

func TestWaitReportsAFailureNextToAMetCondition(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script([]string{"running@100", "running@3"}, []string{"running@119", "failed@4"})
	res, err := c.waiter(time.Hour, "tka.step>=119").wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "failed" || !reflect.DeepEqual(res.Matched, []string{"tka.step>=119"}) || len(res.Tasks) != 2 {
		t.Fatalf("got %+v, want failed as the main reason with both versions and the met condition", res)
	}
	if !strings.HasPrefix(res.line(), "1 version(s) failed after 5s; also tka.step>=119 · ") {
		t.Fatalf("line = %q", res.line())
	}
}

func TestWaitRejectsAnAmbiguousTarget(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script([]string{"running", "running"}) // tka, tkb
	if _, err := c.waiter(time.Hour, "tk.step>=1").wait(context.Background(), c.t, fetch); err == nil || !strings.Contains(err.Error(), "matches 2 watched versions") {
		t.Fatalf("got %v, want the ambiguity named", err)
	}
}

func TestWaitLastRefreshUnknownIsNull(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	fetch, _ := script([]string{"success"})
	res, err := c.waiter(time.Hour).wait(context.Background(), c.t, fetch)
	if err != nil || res.LastRefresh != nil {
		t.Fatalf("got %+v, %v; want last_refresh nil when no version carries one", res, err)
	}
	if !strings.HasSuffix(res.line(), "last refresh unknown") {
		t.Fatalf("line = %q", res.line())
	}
}

// A dropped service (VPN blip on a forwarded socket) is retried inside the
// budget, and the first good read stays the baseline.
func TestWaitRetriesTransientReadErrors(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	rounds := []any{errors.New("dial unix runq.sock: connection refused"), []string{"running@5", "failed"},
		io.EOF, io.EOF, []string{"running@119", "failed"}}
	calls := 0
	fetch := func(context.Context) ([]backend.TaskView, error) {
		r := rounds[min(calls, len(rounds)-1)]
		calls++
		if err, ok := r.(error); ok {
			return nil, err
		}
		var out []backend.TaskView
		for i, st := range r.([]string) {
			out = append(out, v("tk"+string(rune('a'+i)), st))
		}
		return out, nil
	}
	res, err := c.waiter(time.Hour, "tka.step>=119").wait(context.Background(), c.t, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "until" || calls != 5 || len(res.Tasks) != 1 {
		t.Fatalf("got %+v after %d reads; want until with tkb's old failure not counted", res, calls)
	}
}

func TestWaitGivesUpWhenTheServiceStaysUnreachable(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	calls := 0
	fetch := func(context.Context) ([]backend.TaskView, error) {
		calls++
		if calls == 1 {
			return []backend.TaskView{v("tka", "running")}, nil
		}
		return nil, io.EOF
	}
	_, err := c.waiter(time.Minute).wait(context.Background(), c.t, fetch)
	if err == nil || !strings.Contains(err.Error(), "unreachable since") {
		t.Fatalf("got %v, want the service named unreachable", err)
	}
}

func TestWaitDoesNotRetryAnUnknownID(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	calls := 0
	fetch := func(context.Context) ([]backend.TaskView, error) {
		calls++
		return nil, classifyWaitErr(fmt.Errorf("task %q: %w", "tkz", backend.ErrNotFound))
	}
	if _, err := c.waiter(time.Hour).wait(context.Background(), c.t, fetch); err == nil || calls != 1 {
		t.Fatalf("got %v after %d reads, want one read and the error", err, calls)
	}
}

// --max bounds each read, counted from before the refs were resolved.
func TestWaitBoundsReadsByTheBudget(t *testing.T) {
	start := time.Now().Add(-time.Second) // resolving took a second
	w := newWaiter(3*time.Second, nil)
	w.interval = 10 * time.Millisecond
	var deadlines []time.Time
	fetch := func(ctx context.Context) ([]backend.TaskView, error) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Fatal("read without a deadline")
		}
		deadlines = append(deadlines, d)
		if len(deadlines) == 1 {
			return []backend.TaskView{v("tka", "running")}, nil
		}
		<-ctx.Done() // a read that hangs until the budget ends
		return nil, ctx.Err()
	}
	began := time.Now()
	res, err := w.wait(context.Background(), start, fetch)
	if took := time.Since(began); took > 2500*time.Millisecond {
		t.Fatalf("wait took %v, want ≈2s (3s budget, 1s already spent)", took)
	}
	if err != nil || res.Outcome != "timeout" || !deadlines[0].Equal(start.Add(3*time.Second)) {
		t.Fatalf("got %+v, %v, deadline %v; want a timeout and the deadline at start+max", res, err, deadlines)
	}
}

// A read that hangs (a half-open forward after the lid closed) is cut by
// readTimeout and retried; when every later read hangs, --max ends in an
// unreachable error, never a timeout that passes off the first read's
// "running" as current.
func TestWaitStuckReadsEndUnreachableNotTimeout(t *testing.T) {
	w := newWaiter(time.Second, nil)
	w.interval = 10 * time.Millisecond
	w.readTimeout = 100 * time.Millisecond
	calls := 0
	fetch := func(ctx context.Context) ([]backend.TaskView, error) {
		calls++
		if calls == 1 {
			return []backend.TaskView{v("tka", "running")}, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	res, err := w.wait(context.Background(), wallNow(), fetch)
	if err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("got %+v, %v; want unreachable", res, err)
	}
	if calls < 3 {
		t.Fatalf("reads = %d, want the stuck read cut and retried", calls)
	}
}

// The version an --until names is replaced by a newer version of its cell
// mid-wait: an error, not "finished" next to a running count.
func TestWaitErrorsWhenTheNamedVersionIsReplaced(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	rounds := [][]backend.TaskView{
		{v("tka", "running@10"), v("tkb", "running@5")},
		{v("tkb", "running@6"), v("tkc", "running@1")}, // tka superseded by tkc
	}
	calls := 0
	fetch := func(context.Context) ([]backend.TaskView, error) {
		r := rounds[min(calls, len(rounds)-1)]
		calls++
		return r, nil
	}
	res, err := c.waiter(30*time.Minute, "tka.step>=100").wait(context.Background(), c.t, fetch)
	if err == nil || !strings.Contains(err.Error(), "no longer watched") {
		t.Fatalf("got %+v, %v; want a no-longer-watched error", res, err)
	}
}

func TestWaitHonorsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := waiter{max: time.Hour, interval: time.Second, now: time.Now,
		after: func(time.Duration) <-chan time.Time { return nil }} // never fires
	fetch, _ := script([]string{"running"})
	if _, err := w.wait(ctx, time.Now(), fetch); err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("cancelled wait: got %v, want interrupted", err)
	}
}

func TestParseCond(t *testing.T) {
	for expr, want := range map[string]waitCond{
		"step>=119":                    {Expr: "step>=119", Field: "step", Op: ">=", Num: 119},
		"tk63b3.step > 10":             {Expr: "tk63b3.step > 10", Target: "tk63b3", Field: "step", Op: ">", Num: 10},
		"a1.base.status=success":       {Expr: "a1.base.status=success", Target: "a1.base", Field: "status", Op: "==", Str: "success"},
		"ex12/a1-base.status!=running": {Expr: "ex12/a1-base.status!=running", Target: "ex12/a1-base", Field: "status", Op: "!=", Str: "running"},
	} {
		got, err := parseCond(expr)
		if err != nil || got != want {
			t.Errorf("%q: got %+v, %v; want %+v", expr, got, err, want)
		}
	}
	for _, bad := range []string{"loss<0.5", "step>=soon", "status>=running", "status==done", "step"} {
		if _, err := parseCond(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}
}

func TestGlobalWaitFlagIsRetired(t *testing.T) {
	defer func() {
		f := rootCmd.PersistentFlags().Lookup("wait")
		_ = f.Value.Set("")
		f.Changed = false
		rootCmd.SetArgs(nil)
	}()
	for _, args := range [][]string{{"ps", "--wait"}, joinWaitValue([]string{"ps", "jb1", "--wait", "10m"}), {"show", "jb1", "--wait=2h"}} {
		rootCmd.SetArgs(args)
		err := rootCmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "runq wait") {
			t.Errorf("%v: got %v, want the error naming runq wait", args, err)
		}
		f := rootCmd.PersistentFlags().Lookup("wait")
		_ = f.Value.Set("")
		f.Changed = false
	}
}

func TestLogsFollowsOnlyAtATerminal(t *testing.T) {
	for _, c := range []struct {
		noFollow bool
		timeout  time.Duration
		tty      bool
		want     bool
	}{
		{tty: true, want: true},
		{tty: false, want: false}, // agents / pipes: tail and exit
		{tty: true, noFollow: true, want: false},
		{tty: false, timeout: time.Minute, want: true}, // bounded follow anywhere
		{tty: false, timeout: time.Minute, noFollow: true, want: false},
	} {
		if got := logsFollow(c.noFollow, c.timeout, c.tty); got != c.want {
			t.Errorf("logsFollow(noFollow=%v, timeout=%v, tty=%v) = %v, want %v", c.noFollow, c.timeout, c.tty, got, c.want)
		}
	}
}

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{30 * time.Minute: "30m", 2 * time.Hour: "2h", 90 * time.Second: "1m30s", 10 * time.Second: "10s"} {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
