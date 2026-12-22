package remote

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/resource"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
)

// packCluster is a fake SGE-style scheduler: qsub hands out job ids, qstat
// lists the jobs a test says exist, qdel ends one.
type packCluster struct {
	mu      sync.Mutex
	subs    []string          // submit lines
	dels    []string          // cancelled ids
	jobs    map[string]string // id → signal
	refuse  string            // qsub's answer when it rejects
	lostSub bool              // the session dies while qsub runs
	noStart bool              // … before it could start
}

func (c *packCluster) run(_ context.Context, command string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	line := schedCmd(command)
	switch {
	case strings.HasPrefix(line, "qsub"):
		c.subs = append(c.subs, line)
		if c.refuse != "" {
			return c.refuse, fmt.Errorf("exit 1")
		}
		id := fmt.Sprint(900 + len(c.subs))
		c.jobs[id] = "pending"
		return "Your job " + id + " has been submitted", nil
	case strings.HasPrefix(line, "qdel"):
		id := strings.Trim(strings.TrimPrefix(line, "qdel "), "'")
		c.dels = append(c.dels, id)
		delete(c.jobs, id)
		return "", nil
	case line == "qstat":
		out := "1 running\n" // someone else's: the list is never empty
		for id, s := range c.jobs {
			out += id + " " + s + "\n"
		}
		return out, nil
	}
	return "", nil
}

func (c *packCluster) set(id, signal string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if signal == "" {
		delete(c.jobs, id)
		return
	}
	c.jobs[id] = signal
}

func (c *packCluster) submits() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.subs...)
}

// lossyFS loses the session of a submission, with or without running it.
type lossyFS struct {
	*testFS
	c *packCluster
}

func (f lossyFS) Exec(ctx context.Context, cmd string, args ...string) ([]byte, []byte, int, error) {
	f.c.mu.Lock()
	lost, noStart := f.c.lostSub, f.c.noStart
	f.c.mu.Unlock()
	if lost && len(args) > 1 && strings.HasPrefix(args[1], receiptScriptHeader) {
		if !noStart {
			_, _, _, _ = f.testFS.Exec(ctx, cmd, args...)
		}
		return nil, nil, -1, rfs.ErrExecInterrupted
	}
	return f.testFS.Exec(ctx, cmd, args...)
}

type packHarness struct {
	t     *testing.T
	b     *Backend
	c     *packCluster
	sched *scheduler.Scheduler
	q     *scheduler.Queue
	rows  []store.Run
}

// newPackHarness prepares n runs of one step, packed as given (indexes), on
// a lane with one submission slot, and queues them. edges: run → upstream.
func newPackHarness(t *testing.T, n int, packs [][]int, edges map[int]int) *packHarness {
	t.Helper()
	c := &packCluster{jobs: map[string]string{}}
	cfg := &config.TargetConfig{Name: "tsubame", SubmitTemplate: "qsub [[-hold_jid {{deps}}]] -N {{name}} {{run_sh}}",
		SubmitIDRegex: `Your job ([0-9]+)`, KillTemplate: "qdel {{ext_id}}", StatusListTemplate: "qstat"}
	b, proj, jobCfg := newTestBackend(t, cfg, c.run)
	b.FS = lossyFS{b.FS.(*testFS), c}
	proj.CmdTemplate = "echo {{lr}} > out"
	jobCfg.LRs = nil
	for i := 0; i < n; i++ {
		jobCfg.LRs = append(jobCfg.LRs, float64(i+1))
	}
	rows := preparePacked(t, b, proj, jobCfg, packs, edges)
	b.Upstreams = StoreUpstreams{b.Store}
	h := &packHarness{t: t, b: b, c: c, q: scheduler.NewQueue(), rows: rows}
	h.sched = scheduler.New(scheduler.Config{TickInterval: 2 * time.Millisecond}, h.q, resource.NewSlotAllocator(1), NewLauncher(b), b.Store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Finisher = h.sched
	for _, r := range rows {
		h.q.Push(rowToTask(r))
	}
	return h
}

func (h *packHarness) start() {
	h.sched.Start()
	h.t.Cleanup(h.sched.Shutdown)
}

func (h *packHarness) run(i int) store.Run {
	h.t.Helper()
	r, err := h.b.Store.GetRun(context.Background(), h.rows[i].ID)
	if err != nil || r == nil {
		h.t.Fatalf("run %d: %v", i, err)
	}
	return *r
}

func (h *packHarness) wait(what string, ok func() bool) {
	h.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
		if ok() {
			return
		}
	}
	h.t.Fatalf("timed out waiting until %s: %s", what, h.state())
}

func (h *packHarness) state() string {
	var s []string
	for i := range h.rows {
		r := h.run(i)
		s = append(s, fmt.Sprintf("%s/%s(%s) ext=%s %q", r.Status, r.StatusSource, h.q.StatusOf(r.ID), r.ExternalID, r.FailureDetail))
	}
	return strings.Join(s, "\n  ")
}

func (h *packHarness) probe() {
	h.t.Helper()
	if err := h.b.SchedulerProbe(context.Background(), 0); err != nil {
		h.t.Fatal(err)
	}
}

func (h *packHarness) want(i int, status, source, detail string) {
	h.t.Helper()
	if r := h.run(i); r.Status != status || r.StatusSource != source || r.FailureDetail != detail {
		h.t.Errorf("run %d: %s/%s %q, want %s/%s %q", i, r.Status, r.StatusSource, r.FailureDetail, status, source, detail)
	}
}

// A pack goes out as one job, holds one slot until its last run is over, and
// its runs settle one by one.
func TestPackIsOneJobAndItsRunsSettleOneByOne(t *testing.T) {
	h := newPackHarness(t, 4, [][]int{{0, 1, 2}}, nil)
	h.start()
	h.wait("the pack is out", func() bool { return h.run(2).ExternalID != "" })
	for i := 0; i < 3; i++ {
		if r := h.run(i); r.ExternalID != "901" || r.Status != "pending" || !strings.HasSuffix(r.SchedName, "-pack3") || r.SchedName != h.run(0).SchedName {
			t.Fatalf("packed run %d: %s ext=%q name=%q", i, r.Status, r.ExternalID, r.SchedName)
		}
	}
	var target, ext, status string
	if err := h.b.Store.DB().QueryRow(`SELECT target, external_id, status FROM sched_jobs WHERE id = ?`, h.run(0).SchedJobID).Scan(&target, &ext, &status); err != nil || target != "tsubame" || ext != "901" || status != "submitted" {
		t.Fatalf("sched_jobs: %s %s %s %v", target, ext, status, err)
	}

	// Really run the job's first member; the second has begun, the third waits.
	if out, err := exec.Command("sh", filepath.Join(h.rows[0].TaskDir, runScriptName)).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	writeStatus(t, h.rows[1].TaskDir, "running")
	h.c.set("901", "running")
	h.probe()
	h.want(0, "success", SourceWrapper, "")
	h.want(1, "running", SourceWrapper, "")
	h.want(2, "pending", SourceScheduler, "") // the job runs, this run does not yet
	time.Sleep(30 * time.Millisecond)
	if n := len(h.c.submits()); n != 1 {
		t.Fatalf("%d submissions: the slot was freed while the job still runs", n)
	}

	// The job hits its time limit during the second run.
	h.c.set("901", "")
	h.probe()
	h.want(1, "failed", SourceInferred, "")
	h.want(2, "failed", SourceInferred, packUnreachedDetail)
	h.wait("the next job takes the slot", func() bool { return h.run(3).ExternalID == "902" })
	if subs := h.c.submits(); len(subs) != 2 || !strings.Contains(subs[0], packScriptName) || !strings.Contains(subs[1], runScriptName) {
		t.Fatalf("submissions: %q", subs)
	}
}

// Stopping one packed run cancels the job once; a run that had already
// finished keeps its own result even if runq had not read it yet.
func TestKillingAPackedRunStopsTheJobOnce(t *testing.T) {
	h := newPackHarness(t, 3, [][]int{{0, 1, 2}}, nil)
	h.start()
	h.wait("the pack is out", func() bool { return h.run(2).ExternalID != "" })
	writeStatus(t, h.rows[0].TaskDir, "success")
	if err := h.sched.RequestKill(h.rows[2].ID); err != nil {
		t.Fatal(err)
	}
	for i := range h.rows {
		if !h.run(i).KillRequested {
			t.Errorf("run %d: the request does not cover the whole job", i)
		}
	}
	for i := range h.rows {
		if err := h.b.ReplayKill(context.Background(), h.rows[i].ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.c.dels) != 1 || h.c.dels[0] != "901" {
		t.Fatalf("cancelled %q, want the job once", h.c.dels)
	}
	h.want(0, "success", SourceWrapper, "")
	h.want(1, "killed", SourceRunq, "")
	h.want(2, "killed", SourceRunq, "")
}

func TestKillingAWaitingPackNeverSubmitsIt(t *testing.T) {
	h := newPackHarness(t, 3, [][]int{{1, 2}}, map[int]int{2: 0})
	// run 0 is never handed over: nothing to hold the pack on
	if err := h.b.Store.UpdateRunStatus(context.Background(), h.rows[0].ID, "unknown", map[string]any{"status_source": "submit"}); err != nil {
		t.Fatal(err)
	}
	_ = h.q.Complete(h.rows[0].ID, scheduler.StatusUnknown)
	h.start()
	h.wait("the pack says what it waits for", func() bool {
		return strings.HasPrefix(h.run(1).FailureDetail, "等 runq：上游 "+h.rows[0].ID) && h.run(2).FailureDetail != ""
	})
	if ok, err := h.sched.TryKillPending(h.rows[2].ID, "runq"); err != nil || !ok {
		t.Fatalf("kill: %v %v", ok, err)
	}
	time.Sleep(20 * time.Millisecond)
	h.want(1, "killed", SourceRunq, "")
	h.want(2, "killed", SourceRunq, "")
	if n := len(h.c.submits()); n != 0 {
		t.Fatalf("%d submissions after the kill", n)
	}
}

func TestRejectedPackFailsEveryRun(t *testing.T) {
	h := newPackHarness(t, 3, [][]int{{0, 1, 2}}, nil)
	h.c.refuse = "qsub: no such queue"
	h.start()
	h.wait("all failed", func() bool { return h.run(2).Status == "failed" })
	for i := range h.rows {
		if r := h.run(i); r.Status != "failed" || !strings.Contains(r.FailureDetail, "no such queue") {
			t.Errorf("run %d: %s %q", i, r.Status, r.FailureDetail)
		}
	}
	if n := len(h.c.submits()); n != 1 {
		t.Fatalf("%d submissions", n)
	}
}

// A lost session: the leader's receipt speaks for every run of the job.
func TestLostPackSubmissionSettlesFromTheLeadersReceipt(t *testing.T) {
	for _, started := range []bool{true, false} {
		t.Run(fmt.Sprintf("started=%v", started), func(t *testing.T) {
			h := newPackHarness(t, 3, [][]int{{0, 1, 2}}, nil)
			h.c.lostSub, h.c.noStart = true, !started
			h.start()
			h.wait("unknown", func() bool {
				return h.run(2).Status == "unknown" && h.q.StatusOf(h.rows[2].ID) == scheduler.StatusUnknown
			})
			h.c.mu.Lock()
			h.c.lostSub = false
			h.c.mu.Unlock()
			want := "901"
			if !started { // past the grace, so a missing receipt means it never began
				if _, err := h.b.Store.DB().Exec(`UPDATE runs SET timing_json = NULL, enqueued_at = 1000`); err != nil {
					t.Fatal(err)
				}
			}
			h.probe()
			h.wait("every run has the job id", func() bool {
				return h.run(0).ExternalID == want && h.run(1).ExternalID == want && h.run(2).ExternalID == want
			})
			if n := len(h.c.submits()); n != 1 {
				t.Fatalf("%d submissions, want 1", n)
			}
		})
	}
}

// One failed upstream stops only the run that reads it; the pack fails
// unsubmitted only when nothing in it can run.
func TestPackedRunsDoNotShareTheirUpstreamsFailure(t *testing.T) {
	ctx := context.Background()
	h := newPackHarness(t, 4, [][]int{{2, 3}}, map[int]int{2: 0, 3: 1})
	mark := func(i int, status string) {
		t.Helper()
		if err := h.b.Store.UpdateRunStatus(ctx, h.rows[i].ID, status, map[string]any{"status_source": "wrapper", "external_id": fmt.Sprint(700 + i)}); err != nil {
			t.Fatal(err)
		}
		writeStatus(t, h.rows[i].TaskDir, status)
	}
	decide := func() DepDecision {
		t.Helper()
		u, err := h.b.launchUnit(ctx, rowToTask(h.run(3)))
		if err != nil || u.id != h.rows[2].ID {
			t.Fatalf("unit %+v %v", u, err)
		}
		d, err := h.b.depDecision(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	mark(0, "failed")
	mark(1, "running")
	if d := decide(); d.Mode != DepNative || strings.Join(d.JobIDs, ",") != "701" {
		t.Fatalf("one upstream failed, one runs: %+v", d)
	}
	mark(1, "success")
	if d := decide(); d.Mode != DepNone {
		t.Fatalf("one upstream failed, one done: %+v", d)
	}
	_ = exec.Command("sh", filepath.Join(h.rows[2].TaskDir, packScriptName)).Run()
	if sf := readStatus(t, h.rows[2].TaskDir); sf.Status != "failed" || !strings.Contains(sf.FailureDetail, h.rows[0].ID) {
		t.Errorf("the run whose upstream failed: %+v", sf)
	}
	if sf := readStatus(t, h.rows[3].TaskDir); sf.Status != "success" {
		t.Errorf("the other one: %+v", sf)
	}
	if _, err := h.b.Store.DB().Exec(`UPDATE runs SET status = 'failed' WHERE id = ?`, h.rows[1].ID); err != nil {
		t.Fatal(err)
	}
	if d := decide(); d.Mode != DepBlocked || !strings.Contains(d.Reason, h.rows[0].ID) || !strings.Contains(d.Reason, h.rows[1].ID) {
		t.Fatalf("both failed: %+v", d)
	}
}

// sacct says COMPLETED for the job; that is not a result for a packed run.
func TestJobSuccessIsNotAPackedRunsSuccess(t *testing.T) {
	b := &Backend{}
	tk := store.Run{ID: "tk-1", SchedJobID: 1}
	pr, _, err := b.packObservation(context.Background(), tk, statusFile{Status: "running"}, ProbeResult{Signal: SchedSuccess, StartedAt: 5})
	if err != nil || pr.Signal != SchedGone || pr.StartedAt != 0 {
		t.Fatalf("%+v %v", pr, err)
	}
	alone := ProbeResult{Signal: SchedSuccess, StartedAt: 5}
	if pr, ended, _ := b.packObservation(context.Background(), store.Run{ID: "tk-2"}, statusFile{}, alone); pr.Signal != SchedSuccess || pr.StartedAt != 5 || ended {
		t.Fatalf("a run of its own: %+v", pr)
	}
}

func TestPackNeedsTheSameSchedulerParams(t *testing.T) {
	cfg := &config.TargetConfig{SubmitTemplate: "qsub -l h_rt={{param.h_rt}} {{run_sh}}"}
	tasks := []submitplan.PlannedTask{
		{Step: "eval", Params: map[string]any{"h_rt": "1:00:00", "lr": 1}, Timeout: 60},
		{Step: "eval", Params: map[string]any{"h_rt": "1:00:00", "lr": 2}, Timeout: 30},
		{Step: "eval", Params: map[string]any{"h_rt": "2:00:00", "lr": 3}},
	}
	if err := checkPacks(cfg, tasks, map[string][]int{"0": {0, 1}}); err != nil {
		t.Errorf("a param the scheduler never reads may differ: %v", err)
	}
	if err := checkPacks(cfg, tasks, map[string][]int{"0": {0, 2}}); err == nil || !strings.Contains(err.Error(), "h_rt=1:00:00 and h_rt=2:00:00") {
		t.Errorf("different time limits in one job: %v", err)
	}
	if a, b := packTimeout(tasks[:2]), packTimeout(tasks); a != 90 || b != 0 {
		t.Errorf("timeouts %d %d", a, b)
	}
}

// preparePacked is prepareJob with packs and edges, given as run indexes.
func preparePacked(t *testing.T, b *Backend, proj *project.Config, cfg testJob, packs [][]int, edges map[int]int) []store.Run {
	t.Helper()
	req, err := cfg.request(proj)
	if err != nil {
		t.Fatal(err)
	}
	proj.ID = "pj-" + proj.ProjectName
	req.Submission.ProjectID = proj.ID
	id := func(i int) string { return req.Submission.New[i].Run.ID }
	for _, p := range packs {
		var ids []string
		for _, i := range p {
			ids = append(ids, id(i))
		}
		req.Submission.Packs = append(req.Submission.Packs, ids)
	}
	for down, up := range edges {
		req.Submission.Inputs = append(req.Submission.Inputs, store.RunInput{RunID: id(down), Kind: store.InputRead, UpstreamRunID: id(up), Source: store.SourceRef})
	}
	rows, err := b.PrepareFlowRun(context.Background(), req, proj, SubmitOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packs {
		for j, i := range p {
			if _, err := os.Stat(filepath.Join(rows[i].TaskDir, submitCmdFileName)); (err == nil) != (j == 0) {
				t.Fatalf("only the pack's first run has a submit command: run %d %v", i, err)
			}
		}
	}
	return rows
}
