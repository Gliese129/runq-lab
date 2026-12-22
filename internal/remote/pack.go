package remote

import (
	"context"
	"fmt"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
)

// A pack is one scheduler job that runs several runs of a step one after
// another (draft --pack). The job is submitted, lost, requeued and cancelled
// as one; each run keeps its own directory, status.json and verdict. The
// first run (store.PackRuns order) is the leader: its directory holds
// pack.sh and the submit command.

// packUnreachedDetail is the failure_detail of a packed run whose scheduler
// job ended (time limit, node failure) before its turn.
const packUnreachedDetail = "调度器作业在轮到它之前就结束了（超出时限、节点故障或在集群上被终止）"

// launchUnit is what one Launch submits: the directory holding the submit
// command and the runs the scheduler job will run.
type launchUnit struct {
	id, dir string // the run submitted as (a pack's leader)
	runs    []string
}

func (b *Backend) launchUnit(ctx context.Context, t *scheduler.Task) (launchUnit, error) {
	u := launchUnit{id: t.ID, dir: t.TaskDir, runs: []string{t.ID}}
	if t.SchedJobID == 0 {
		return u, nil
	}
	rows, err := b.Store.PackRuns(ctx, t.SchedJobID)
	if err != nil {
		return u, fmt.Errorf("read the runs packed with %s: %w", t.ID, err)
	}
	if len(rows) == 0 {
		return u, fmt.Errorf("scheduler job %d of %s holds no runs", t.SchedJobID, t.ID)
	}
	u = launchUnit{id: rows[0].ID, dir: rows[0].TaskDir}
	for _, r := range rows {
		u.runs = append(u.runs, r.ID)
	}
	return u, nil
}

// depDecision is DecideDeps for a launch unit. A pack waits for everything
// its runs wait for. A run whose own upstream failed does not hold back the
// others: its run.sh finds that out and stops it alone. Only when run.sh
// cannot see the upstream (another target), or every run is blocked, is the
// whole pack blocked.
func (b *Backend) depDecision(ctx context.Context, u launchUnit) (DepDecision, error) {
	byRun := make(map[string][]Upstream, len(u.runs))
	for _, id := range u.runs {
		ups, err := b.Upstreams.Upstreams(ctx, id)
		if err != nil {
			return DepDecision{}, fmt.Errorf("read upstream runs of %s: %w", id, err)
		}
		byRun[id] = ups
	}
	if len(u.runs) == 1 {
		return DecideDeps(b.Cfg, byRun[u.id]), nil
	}
	var going []string
	for _, id := range u.runs {
		d := DecideDeps(b.Cfg, byRun[id])
		if d.Mode != DepBlocked {
			going = append(going, id)
			continue
		}
		for _, up := range byRun[id] {
			if failedUpstream(up) && !checkedByRunSh(b.Cfg.Name, up) {
				return d, nil
			}
		}
	}
	if len(going) == 0 {
		return DecideDeps(b.Cfg, packUpstreams(u.runs, byRun)), nil
	}
	return DecideDeps(b.Cfg, packUpstreams(going, byRun)), nil
}

// checkPacks rejects a pack whose runs ask the scheduler for different
// things: one job has one time limit, one queue, one node type.
func checkPacks(cfg *config.TargetConfig, tasks []submitplan.PlannedTask, packs map[string][]int) error {
	for _, members := range packs {
		lead := tasks[members[0]]
		for _, j := range members[1:] {
			t := tasks[j]
			for _, p := range config.HPCTemplateParamRefs(cfg.SubmitTemplate) {
				if a, c := fmt.Sprint(lead.Params[p]), fmt.Sprint(t.Params[p]); a != c {
					return fmt.Errorf("step %s cannot be packed this way: one scheduler job would hold runs with %s=%s and %s=%s; pack fewer runs per job, or give them the same %s",
						t.Step, p, a, p, c, p)
				}
			}
			if t.GPUsNeeded != lead.GPUsNeeded {
				return fmt.Errorf("step %s cannot be packed this way: one scheduler job would hold runs that need %d and %d GPUs", t.Step, lead.GPUsNeeded, t.GPUsNeeded)
			}
		}
	}
	return nil
}

// previewPacks checks the packs of a plan that is only previewed and returns
// the one its first run leads (nil = none).
func (b *Backend) previewPacks(req submitplan.Request, plan submitplan.Plan) ([]submitplan.PlannedTask, error) {
	index := make(map[string]int, len(plan.Tasks))
	for i, t := range plan.Tasks {
		index[t.TaskID] = i
	}
	packs := map[string][]int{}
	for _, pack := range req.Packs {
		for _, id := range pack {
			i, ok := index[id]
			if !ok {
				return nil, fmt.Errorf("packed run %s is not planned", id)
			}
			packs[pack[0]] = append(packs[pack[0]], i)
		}
	}
	if err := checkPacks(b.Cfg, plan.Tasks, packs); err != nil {
		return nil, err
	}
	var first []submitplan.PlannedTask
	for _, i := range packs[plan.Tasks[0].TaskID] {
		first = append(first, plan.Tasks[i])
	}
	return first, nil
}

// packTimeout is the {{timeout}} of a pack: its runs go one after another,
// so their limits add up. 0 = no limit, as soon as one has none.
func packTimeout(members []submitplan.PlannedTask) int {
	sum := 0
	for _, m := range members {
		if m.Timeout <= 0 {
			return 0
		}
		sum += m.Timeout
	}
	return sum
}

// packObservation is the scheduler's word on a packed run's job, reread for
// the run itself. The job running does not mean this run is; the job having
// ended well does not mean this run did. ended reports that the job is over,
// had started, and never got to this run.
func (b *Backend) packObservation(ctx context.Context, tk store.Run, sf statusFile, pr ProbeResult) (out ProbeResult, ended bool, err error) {
	if tk.SchedJobID == 0 {
		return pr, false, nil
	}
	// The job's start and end are not this run's.
	pr.StartedAt, pr.FinishedAt = 0, 0
	switch {
	case pr.Signal == SchedRunning && sf.Status == "":
		pr.Signal = SchedPending
	case pr.Signal == SchedSuccess:
		pr.Signal = SchedGone
	}
	if sf.Status != "" || pr.Signal != SchedGone && pr.Signal != SchedFailed && pr.Signal != SchedKilled {
		return pr, false, nil
	}
	rows, err := b.Store.PackRuns(ctx, tk.SchedJobID)
	if err != nil {
		return pr, false, err
	}
	for _, r := range rows {
		if r.StatusSource == SourceWrapper {
			return pr, true, nil
		}
	}
	return pr, false, nil
}

// receiptDir is where the submission of tk's scheduler job left its receipt.
func (b *Backend) receiptDir(ctx context.Context, tk store.Run) (string, error) {
	if tk.SchedJobID == 0 {
		return tk.TaskDir, nil
	}
	rows, err := b.Store.PackRuns(ctx, tk.SchedJobID)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return tk.TaskDir, nil
	}
	return rows[0].TaskDir, nil
}

// settleCancelled records a confirmed cancellation of tk's scheduler job on
// every run it stopped, and returns their ids. Runs of a pack finish between
// two looks at their files, so each one's own verdict is read first: a run
// that had already ended keeps it.
func (b *Backend) settleCancelled(ctx context.Context, tk store.Run) (killed []string, err error) {
	killedNow := func() map[string]any {
		return map[string]any{"finished_at": nowUnix(), "status_source": SourceRunq}
	}
	if tk.SchedJobID == 0 {
		return []string{tk.ID}, b.persistDecision(ctx, tk, Decision{Status: "killed", Source: SourceRunq}, killedNow())
	}
	rows, err := b.Store.PackRuns(ctx, tk.SchedJobID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, r := range rows {
		if r.Settled(now) {
			continue
		}
		sf, serr := readStatusObserved(rfs.WithContext(b.FS, ctx), r.TaskDir)
		if serr == nil && (sf.Status == "success" || sf.Status == "failed") {
			if err := b.persistWrapperVerdict(ctx, r, sf); err != nil {
				return killed, err
			}
			continue
		}
		if err := b.persistDecision(ctx, r, Decision{Status: "killed", Source: SourceRunq}, killedNow()); err != nil {
			return killed, err
		}
		killed = append(killed, r.ID)
	}
	return killed, nil
}

// persistWrapperVerdict records the terminal status a run's own files report.
func (b *Backend) persistWrapperVerdict(ctx context.Context, tk store.Run, sf statusFile) error {
	fields := observationTimeFields(tk, sf, ProbeResult{})
	fields["status_source"] = SourceWrapper
	fields["finished_at"] = nowUnix()
	if sf.FinishedAt > 0 {
		fields["finished_at"] = sf.FinishedAt
	}
	d := Decision{Status: sf.Status, Source: SourceWrapper}
	wrapperFailureDetail(fields, d, sf)
	return b.persistDecision(ctx, tk, d, fields)
}
