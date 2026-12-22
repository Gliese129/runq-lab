package flow

import (
	"sort"
	"strings"
)

// Identity is what makes two runs "the same run" across submissions of one
// flow: the table and cell for a step with into:, the step and its
// experiment params otherwise.
type Identity struct {
	Table   string
	Step    string
	CellKey string
}

// IdentityOf is a planned run's identity.
func IdentityOf(r *PlannedRun) Identity {
	if r.Into != "" {
		return Identity{Table: r.Into, CellKey: r.CellKey}
	}
	return Identity{Step: r.Step, CellKey: r.CellKey}
}

// PriorExec is one earlier execution with an identity: its runs (one per
// shard), their combined status, the command template it ran and the runs
// it waited on.
type PriorExec struct {
	RunIDs    []string
	Status    string
	Template  string
	Upstreams []string
	// Shards are the same runs one by one, ordered by index.
	Shards []PriorShard
}

// PriorShard is one run of an execution: shard Index of Count.
type PriorShard struct {
	RunID  string
	Status string
	Index  int
	Count  int
}

// whole reports whether every shard is still there (runq clean may have
// taken some).
func (e *PriorExec) whole() bool {
	return len(e.Shards) == 0 || len(e.Shards) >= e.Shards[0].Count
}

// keep lists, by index, the shards that can stand while the others run
// again ("" = runs again); nil when the split is another one or none can.
func (e *PriorExec) keep(shards int, fresh map[string]bool) []string {
	if shards < 2 {
		return nil
	}
	out, any := make([]string, shards), false
	for _, s := range e.Shards {
		if s.Count != shards || s.Index >= shards {
			return nil
		}
		if Reusable(s.Status) && !fresh[s.RunID] {
			out[s.Index], any = s.RunID, true
		}
	}
	if !any {
		return nil
	}
	return out
}

// History answers what the flow ran before.
type History interface {
	// Executions of one identity, newest first.
	Executions(id Identity) ([]PriorExec, error)
}

// DecideOptions steer reuse.
type DecideOptions struct {
	// Fresh names earlier runs that must run again (rerun tk-…): an
	// execution holding one is never reused.
	Fresh map[string]bool
	// Shards is how many runs each step's run is split into. An execution
	// split the same way runs only its missing shards again.
	Shards map[string]int
}

// Notes on a fresh run.
const (
	NoteFailed          = "上一版失败"
	NoteKilled          = "上一版被终止"
	NoteCommandChanged  = "命令变了"
	NoteUpstreamChanged = "上游变了"
	NoteUpstreamNew     = "上游新跑"
	NoteRerun           = "重跑"
	NoteShardGone       = "有分片被删了"
)

// Reusable reports whether an execution in this status can stand for a
// new one: it succeeded, or it is still on its way.
func Reusable(status string) bool {
	switch status {
	case "success", "running", "pending", "submitting", "unknown":
		return true
	}
	return false
}

// Decide marks each run of the plan new or reused, in dependency order. A
// run is reused when an earlier execution has its identity, the same
// command template and the same upstream runs, and succeeded or still
// runs; infra and external params do not take part. A run whose upstream
// runs anew, be it one shard of it, runs anew.
func Decide(p *Plan, h History, opt DecideOptions) error {
	for _, r := range p.Runs {
		r.Decision, r.Reused, r.Kept, r.ReusedStatus, r.Note = DecisionNew, nil, nil, "", ""
		ups, ok := resolvedUpstreams(p, r)
		if !ok {
			r.Note = NoteUpstreamNew
			continue
		}
		if h == nil {
			continue
		}
		execs, err := h.Executions(IdentityOf(r))
		if err != nil {
			return err
		}
		var match *PriorExec
		for i := range execs {
			e := &execs[i]
			if e.Template == r.Template && sameSet(e.Upstreams, ups) {
				match = e
				break
			}
		}
		switch {
		case match == nil && len(execs) > 0:
			if execs[0].Template != r.Template {
				r.Note = NoteCommandChanged
			} else {
				r.Note = NoteUpstreamChanged
			}
		case match == nil:
		case anyIn(match.RunIDs, opt.Fresh):
			r.Note = NoteRerun
		case Reusable(match.Status) && match.whole():
			r.Decision = DecisionReuse
			r.Reused = append([]string(nil), match.RunIDs...)
			r.ReusedStatus = match.Status
		case match.Status == "killed":
			r.Note = NoteKilled
		case match.Status == "failed":
			r.Note = NoteFailed
		default:
			r.Note = NoteShardGone
		}
		if match != nil && r.Decision == DecisionNew {
			r.Kept = match.keep(opt.Shards[r.Step], opt.Fresh)
		}
	}
	return nil
}

// resolvedUpstreams is the run ids a run waits on, when every upstream is
// an existing or reused run; ok is false when one runs anew.
func resolvedUpstreams(p *Plan, r *PlannedRun) ([]string, bool) {
	var ids []string
	for _, e := range r.Upstreams {
		if e.RunID != "" {
			ids = append(ids, e.RunID)
			continue
		}
		up := p.Run(e.Key)
		if up == nil || up.Decision != DecisionReuse {
			return nil, false
		}
		ids = append(ids, up.Reused...)
	}
	return ids, true
}

func sameSet(a, b []string) bool {
	return strings.Join(uniqueSorted(a), "\n") == strings.Join(uniqueSorted(b), "\n")
}

func uniqueSorted(in []string) []string {
	set := map[string]bool{}
	for _, s := range in {
		set[s] = true
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func anyIn(ids []string, set map[string]bool) bool {
	for _, id := range ids {
		if set[id] {
			return true
		}
	}
	return false
}
