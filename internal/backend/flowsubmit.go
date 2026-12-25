package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/remote"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/gliese129/runq-lab/internal/workspace"
)

// flowLane is what a target lane offers a flow run submission.
type flowLane interface {
	FlowRunRoot(ctx context.Context, proj *project.Config, flowRunID string) (string, error)
	SubmitFlowRun(ctx context.Context, proj *project.Config, req remote.FlowRunRequest) (int, error)
	PreviewFlowRun(ctx context.Context, proj *project.Config, req submitplan.Request) (PreviewResult, error)
	SchedulerParamRefs() []string
}

// plannedFlow is a flow file expanded and decided for one project and
// target: everything a preview shows and a submit writes.
type plannedFlow struct {
	file       *flow.File
	plan       *flow.Plan
	project    *project.Config
	target     string
	generation string
	sectionID  string
	section    string
	flowID     string // "" = the flow is new
	warnings   []string
}

// flowRunSpec is what a flow run keeps of its submission (spec_json): the
// flow file as submitted, its expansion, the grouping, and which runs
// each planned run became.
type flowRunSpec struct {
	Source     string              `json:"source"`
	SourcePath string              `json:"source_path,omitempty"`
	Plan       *flow.Plan          `json:"plan"`
	Shards     map[string]int      `json:"shards,omitempty"`
	Pack       map[string]int      `json:"pack,omitempty"`
	Runs       map[string][]string `json:"runs"` // plan key → run ids (one per shard)
}

func decodeFlowRunSpec(raw string) (*flowRunSpec, error) {
	var s flowRunSpec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, fmt.Errorf("read flow run spec: %w", err)
	}
	if s.Source == "" {
		return nil, fmt.Errorf("the flow run keeps no flow file to run again")
	}
	return &s, nil
}

// rerunShards translates IDs in the source submission into logical shard
// selections. A later submission may already have superseded those IDs.
func (s *flowRunSpec) rerunShards(selected map[string]bool) (map[flow.Identity][]bool, error) {
	if len(selected) == 0 {
		return nil, nil
	}
	if s.Plan == nil {
		return nil, fmt.Errorf("no stored plan to locate the selected runs")
	}
	fresh := make(map[flow.Identity][]bool)
	for _, run := range s.Plan.Runs {
		if run == nil {
			return nil, fmt.Errorf("missing run in the stored plan")
		}
		ids := s.Runs[run.Key]
		for index, id := range ids {
			if !selected[id] {
				continue
			}
			key := flow.IdentityOf(run)
			if fresh[key] == nil {
				fresh[key] = make([]bool, len(ids))
			} else if len(fresh[key]) != len(ids) {
				return nil, fmt.Errorf("inconsistent shard counts for %s in the stored plan", run.Key)
			}
			fresh[key][index] = true
			delete(selected, id)
		}
	}
	for id := range selected {
		return nil, fmt.Errorf("run %s is not a member", id)
	}
	return fresh, nil
}

// changeSincePreview allows additional reuse, but never swaps out an
// already selected input or adds unreviewed work, even at equal totals.
func (p *plannedFlow) changeSincePreview(next *plannedFlow) string {
	if p.target != next.target {
		return fmt.Sprintf("target changed from %s to %s", p.target, next.target)
	}
	if p.generation != next.generation {
		return fmt.Sprintf("target %s configuration changed", p.target)
	}
	if p.sectionID != next.sectionID || p.project.ID != next.project.ID || (p.flowID != "" && p.flowID != next.flowID) {
		return "project, section or flow changed"
	}
	before, _ := p.plan.Counts()
	after, _ := next.plan.Counts()
	if after > before {
		return fmt.Sprintf("new runs increased from %d to %d", before, after)
	}
	if after > 0 && !reflect.DeepEqual(executionConfig(*p.project), executionConfig(*next.project)) {
		return "project execution settings changed"
	}
	if len(p.plan.Runs) != len(next.plan.Runs) {
		return "the set of runs changed"
	}
	for i, old := range p.plan.Runs {
		run := next.plan.Runs[i]
		if old.Key != run.Key || flow.IdentityOf(old) != flow.IdentityOf(run) || old.Template != run.Template ||
			old.Command != run.Command || !slices.Equal(old.Upstreams, run.Upstreams) {
			return fmt.Sprintf("command or inputs changed for %s", old.Key)
		}
		if old.Decision == flow.DecisionReuse && !slices.Equal(old.Reused, run.Reused) {
			return fmt.Sprintf("reused runs changed for %s", old.Key)
		}
		ids := run.Kept
		if run.Decision == flow.DecisionReuse {
			ids = run.Reused
		}
		for j, id := range old.Kept {
			if id != "" && (j >= len(ids) || ids[j] != id) {
				return fmt.Sprintf("reused shard %d changed for %s", j+1, old.Key)
			}
		}
	}
	return ""
}

// Registration metadata and advisory checks cannot change a submission.
// The selected target and actual command templates are compared above.
func executionConfig(cfg project.Config) project.Config {
	cfg.SourcePath, cfg.SourceSHA, cfg.CmdTemplate = "", "", ""
	cfg.Targets, cfg.Preflight = nil, nil
	return cfg
}

// planDraft parses, expands and decides a draft's flow file.
func (m *MultiBackend) planDraft(ctx context.Context, d *draft) error {
	f, err := flow.Parse([]byte(d.req.Source), d.req.SourcePath)
	if err != nil {
		return err
	}
	if d.req.Project != "" {
		f.Project = d.req.Project
	}
	if d.req.Section != "" {
		f.Section = d.req.Section
	}
	if d.req.Target != "" {
		f.Target = d.req.Target
	}
	pf, err := m.planFlow(ctx, f, d.decide)
	if err != nil {
		return err
	}
	d.planned = pf
	return nil
}

// planFlow resolves the project, section and target of a flow file, then
// expands it and decides which runs are reused.
func (m *MultiBackend) planFlow(ctx context.Context, f *flow.File, decide flow.DecideOptions) (*plannedFlow, error) {
	if len(m.snapshot()) == 0 {
		return nil, noTargetConfiguredError()
	}
	proj, err := m.registry.Get(ctx, f.Project)
	if err != nil {
		return nil, err
	}
	f.Project = proj.ProjectName
	target := f.Target
	if target == "" {
		target = proj.Target
	}
	if target == "" {
		return nil, fmt.Errorf("no target: set target: in the flow file or the project")
	}
	if err := m.validateProjectTarget(proj, target); err != nil {
		return nil, fmt.Errorf("invalid target: %w", err)
	}
	be, err := m.resolve(target)
	if err != nil {
		return nil, err
	}
	lane, ok := be.(flowLane)
	if !ok {
		return nil, fmt.Errorf("target %s cannot run flows", target)
	}
	pf := &plannedFlow{file: f, project: proj, target: target}
	if g, ok := be.(interface{ Generation() string }); ok {
		pf.generation = g.Generation()
	}
	if strings.TrimSpace(f.Section) != "" {
		if pf.sectionID, err = m.store.ResolveSection(ctx, proj.ProjectName, f.Section); err != nil {
			return nil, err
		}
		pf.section = strings.TrimSpace(f.Section)
	} else {
		sid, rule, err := m.store.MatchSection(ctx, proj.ProjectName, f.Name, f.SourcePathOrEmpty())
		if err != nil {
			return nil, err
		}
		pf.sectionID = sid
		if rule != nil {
			pf.section = rule.Section
		}
	}
	if existing, err := m.store.FindFlow(ctx, proj.ID, pf.sectionID, f.Name); err != nil {
		return nil, err
	} else if existing != nil {
		pf.flowID = existing.ID
	}
	external := proj.ExternalParams()
	for _, name := range lane.SchedulerParamRefs() {
		external[name] = true
	}
	env := flow.Env{
		Rules:          flow.Rules{External: external, Infra: proj.InfraParams(), Flags: proj.FlagParams()},
		DefaultCommand: proj.CmdTemplate,
		Run: func(id string) (*flow.PriorRun, error) {
			r, err := m.store.ProjectRun(ctx, proj.ProjectName, id)
			if err != nil || r == nil {
				return nil, err
			}
			return &flow.PriorRun{ID: r.ID, Step: r.Step, TaskDir: r.TaskDir, Status: r.Status}, nil
		},
	}
	plan, err := flow.Expand(f, env)
	if err != nil {
		return nil, err
	}
	plan.Project, plan.Target = proj.ProjectName, target
	var h flow.History
	if pf.flowID != "" {
		h = flowHistory{ctx: ctx, st: m.store, flowID: pf.flowID}
	}
	if err := flow.Decide(plan, h, decide); err != nil {
		return nil, err
	}
	pf.plan = plan
	for _, st := range plan.Steps {
		if strings.Contains(strings.ToLower(st.Name+" "+st.Into), "smoke") && st.Into != "" {
			pf.warnings = append(pf.warnings, fmt.Sprintf("step %s writes table %q with \"smoke\" in its name: a smoke check usually runs outside runq, or as a step without into:", st.Name, st.Into))
		}
	}
	return pf, nil
}

// flowHistory answers reuse questions from the store.
type flowHistory struct {
	ctx    context.Context
	st     *store.Store
	flowID string
}

func (h flowHistory) Executions(id flow.Identity) ([]flow.PriorExec, error) {
	execs, err := h.st.Executions(h.ctx, h.flowID, id.Table, id.Step, id.CellKey)
	if err != nil {
		return nil, err
	}
	out := make([]flow.PriorExec, len(execs))
	for i, e := range execs {
		out[i] = flow.PriorExec{RunIDs: e.RunIDs, Status: e.Status, Template: e.Template, Upstreams: e.Upstreams}
		for _, s := range e.Shards {
			out[i].Shards = append(out[i].Shards, flow.PriorShard(s))
		}
	}
	return out, nil
}

// laneFor returns the flow lane of a planned flow's target.
func (m *MultiBackend) laneFor(pf *plannedFlow) (flowLane, error) {
	be, err := m.resolve(pf.target)
	if err != nil {
		return nil, err
	}
	lane, ok := be.(flowLane)
	if !ok {
		return nil, fmt.Errorf("target %s cannot run flows", pf.target)
	}
	return lane, nil
}

// assembled is a planned flow turned into concrete runs for one flow run
// id: run ids for every new planned run (one per shard), the store
// submission and the plan request for the lane.
type assembled struct {
	sub     *store.FlowRunSubmission
	request submitplan.Request
	spec    flowRunSpec
}

// assemble gives a planned flow its run ids and directories and renders
// every new run's command. root is the flow run's directory on its target.
func (m *MultiBackend) assemble(ctx context.Context, d *draft, frID, root string) (*assembled, error) {
	pf := d.planned
	plan := pf.plan
	runIDs := map[string][]string{} // every run of the execution, by shard
	started := map[string]bool{}    // the ones this submission starts
	dirOf := map[string]string{}
	for _, r := range plan.Runs {
		if r.Decision == flow.DecisionReuse {
			runIDs[r.Key] = r.Reused
			continue
		}
		ids := make([]string, r.Shards)
		copy(ids, r.Kept)
		for i := range ids {
			if ids[i] == "" {
				ids[i] = utils.GenerateRunID()
				started[ids[i]] = true
				dirOf[ids[i]] = workspace.TaskDir(root, ids[i])
			}
		}
		runIDs[r.Key] = ids
	}
	runDir := func(id string) (string, error) {
		if dir, ok := dirOf[id]; ok {
			return dir, nil
		}
		row, err := m.store.GetRun(ctx, id)
		if err != nil {
			return "", err
		}
		if row == nil || row.TaskDir == "" {
			return "", fmt.Errorf("run %s has no directory", id)
		}
		dirOf[id] = row.TaskDir
		return row.TaskDir, nil
	}
	resolveTarget := func(target string) ([]string, error) {
		if flow.IsRunID(target) {
			return []string{target}, nil
		}
		ids, ok := runIDs[target]
		if !ok {
			return nil, fmt.Errorf("plan has no run %s", target)
		}
		return ids, nil
	}
	dirs := func(target string) (string, error) {
		ids, err := resolveTarget(target)
		if err != nil {
			return "", err
		}
		out := make([]string, len(ids))
		for i, id := range ids {
			if out[i], err = runDir(id); err != nil {
				return "", err
			}
		}
		return strings.Join(out, " "), nil
	}

	var tableNames []string
	for _, st := range plan.Steps {
		if st.Into != "" {
			tableNames = append(tableNames, st.Into)
		}
	}
	tableIDs, err := m.store.PlanTableIDs(ctx, pf.project.ID, pf.sectionID, plan.Flow, tableNames)
	if err != nil {
		return nil, err
	}
	cells, err := m.plannedCells(ctx, pf)
	if err != nil {
		return nil, err
	}
	labels := runLabels(plan)
	sub := &store.FlowRunSubmission{ProjectID: pf.project.ID, ProjectName: pf.project.ProjectName, SectionID: pf.sectionID,
		FlowName: plan.Flow, SourcePath: d.req.SourcePath,
		FlowRun: store.FlowRun{ID: frID, Target: pf.target, ParentFR: d.parentFR}}
	for _, st := range plan.Steps {
		sub.Steps = append(sub.Steps, store.StepRow{Name: st.Name, Kind: st.Kind, Table: st.Into})
		if st.Into == "" {
			continue
		}
		spec := store.TableSpec{ID: tableIDs[st.Into], Name: st.Into, Description: st.Description, Tags: st.Tags}
		if b := plan.Run(st.Baseline); b != nil {
			spec.BaselineKey = b.CellKey
		}
		sub.Tables = append(sub.Tables, spec)
	}
	req := submitplan.Request{FlowRunID: frID, Flow: plan.Flow, Project: pf.project.ProjectName}
	known := map[string]bool{}
	for _, ids := range runIDs {
		for _, id := range ids {
			known[id] = true
		}
	}
	for _, r := range plan.Runs {
		if r.Decision == flow.DecisionReuse {
			for _, id := range r.Reused {
				sub.Reused = append(sub.Reused, store.Member{RunID: id, Step: r.Step, Role: "reused"})
			}
			continue
		}
		st := plan.Step(r.Step)
		cmd, err := flow.Finalize(r.Command, dirs)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Key, err)
		}
		params, err := flow.FinalizeParams(r.Params, dirs)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Key, err)
		}
		ids := runIDs[r.Key]
		var inputs []store.RunInput
		edgeIDs := map[string]bool{}
		for _, e := range r.Upstreams {
			target := e.RunID
			if target == "" {
				target = e.Key
			}
			ups, err := resolveTarget(target)
			if err != nil {
				return nil, err
			}
			kind := store.InputWait
			if e.Read {
				kind = store.InputRead
			}
			for _, up := range ups {
				edgeIDs[up] = true
				inputs = append(inputs, store.RunInput{Kind: kind, UpstreamRunID: up, Source: store.SourceRef})
			}
		}
		for _, p := range detectRunPaths(cmd) {
			if !edgeIDs[p.run] {
				inputs = append(inputs, store.RunInput{Kind: store.InputPath, Path: p.path, Source: store.SourceDetected})
			}
		}
		cell := cells[r.Key] // zero for a run in no table
		for i, id := range ids {
			if !started[id] {
				sub.Reused = append(sub.Reused, store.Member{RunID: id, Step: r.Step, Role: "reused"})
				continue
			}
			label := labels[r.Key]
			if len(ids) > 1 {
				label += fmt.Sprintf(" shard %d/%d", i+1, len(ids))
			}
			for _, in := range inputs {
				in.RunID = id
				sub.Inputs = append(sub.Inputs, in)
			}
			sub.New = append(sub.New, store.NewRun{
				Run: store.Run{ID: id, ProjectName: pf.project.ProjectName, Step: r.Step, CellKey: r.CellKey, Template: r.Template,
					ShardIndex: i, ShardCount: len(ids)},
				Table: r.Into, CellParams: r.CellParams, Exec: r.Key})
			req.Runs = append(req.Runs, submitplan.RunSpec{RunID: id, Step: r.Step, ExperimentID: tableIDs[r.Into],
				Cell: cell.Ordinal, Version: cell.Version, CellKey: r.CellKey, Label: label, CellParams: r.CellParams,
				Command: cmd, Params: params, Env: st.Env, GPUs: st.GPUs, Timeout: st.Timeout,
				ShardIndex: i, ShardCount: len(ids)})
		}
	}
	sub.Packs = packRuns(sub.New, d.pack)
	req.Packs = sub.Packs
	spec := flowRunSpec{Source: d.req.Source, SourcePath: d.req.SourcePath, Plan: plan, Shards: d.decide.Shards, Pack: d.pack, Runs: runIDs}
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	sub.FlowRun.SpecJSON = string(raw)
	return &assembled{sub: sub, request: req, spec: spec}, nil
}

// runLabels names each planned run by what tells it from the step's other
// runs: the experiment params that differ ("kl=0.1 seed=2"), or the step
// when it has a single run. It is the run's W&B name.
func runLabels(plan *flow.Plan) map[string]string {
	byStep := map[string][]*flow.PlannedRun{}
	for _, r := range plan.Runs {
		byStep[r.Step] = append(byStep[r.Step], r)
	}
	out := make(map[string]string, len(plan.Runs))
	for step, runs := range byStep {
		for _, r := range runs {
			var parts []string
			for _, k := range slices.Sorted(maps.Keys(r.CellParams)) {
				if slices.ContainsFunc(runs, func(o *flow.PlannedRun) bool {
					v, ok := o.CellParams[k]
					return !ok || !flow.SameValue(v, r.CellParams[k])
				}) {
					parts = append(parts, k+"="+flow.FormatValue(r.CellParams[k]))
				}
			}
			if out[r.Key] = strings.Join(parts, " "); len(parts) == 0 {
				out[r.Key] = step
			}
		}
	}
	return out
}

// packRuns groups each packed step's new runs, in plan order, N to a
// scheduler job. A group of one is a run with a job of its own.
func packRuns(runs []store.NewRun, pack map[string]int) [][]string {
	var out [][]string
	open := map[string]int{} // step → its unfilled group in out
	for _, nr := range runs {
		n := pack[nr.Run.Step]
		if n < 2 {
			continue
		}
		i, ok := open[nr.Run.Step]
		if !ok || len(out[i]) == n {
			i = len(out)
			out = append(out, nil)
			open[nr.Run.Step] = i
		}
		out[i] = append(out[i], nr.Run.ID)
	}
	return slices.DeleteFunc(out, func(g []string) bool { return len(g) < 2 })
}

// runPathRe finds paths into a run directory written out in a command. Runs
// migrated from the job model keep their directories, named without a hyphen.
var runPathRe = regexp.MustCompile(`[^\s'"]*/tk-?([0-9a-f]{8})(?:/[^\s'"]*)?`)

type runPath struct{ path, run string }

// detectRunPaths lists the run directories a command names literally
// (.runq/…/tk-… paths): recorded as detected inputs, never stat'ed.
func detectRunPaths(cmd string) []runPath {
	var out []runPath
	seen := map[string]bool{}
	for _, m := range runPathRe.FindAllStringSubmatch(cmd, -1) {
		if !seen[m[0]] {
			seen[m[0]] = true
			out = append(out, runPath{path: m[0], run: "tk-" + m[1]})
		}
	}
	return out
}

// previewPlanned renders the target side of a draft's new runs.
func (m *MultiBackend) previewPlanned(ctx context.Context, d *draft) (PreviewResult, error) {
	lane, err := m.laneFor(d.planned)
	if err != nil {
		return PreviewResult{}, err
	}
	frID := utils.GenerateFlowRunID()
	root, err := lane.FlowRunRoot(ctx, d.planned.project, frID)
	if err != nil {
		return PreviewResult{}, err
	}
	a, err := m.assemble(ctx, d, frID, root)
	if err != nil {
		return PreviewResult{}, err
	}
	return lane.PreviewFlowRun(ctx, d.planned.project, a.request)
}

// submitPlanned writes a draft's flow run and hands its new runs to the
// target lane. SubmitDraft holds the routing lease from replanning.
func (m *MultiBackend) submitPlanned(ctx context.Context, d *draft, note string) (*DraftSubmitResult, error) {
	pf := d.planned
	lane, err := m.laneFor(pf)
	if err != nil {
		return nil, err
	}
	if src := projectSourceTarget(pf.project); pf.target != src {
		m.projectSyncMu.Lock()
		_, syncErr := m.syncProjectTo(pf.project, src, pf.target)
		m.projectSyncMu.Unlock()
		if syncErr != nil {
			return nil, fmt.Errorf("sync project %q from %q to %q: %w", pf.project.ProjectName, src, pf.target, syncErr)
		}
	}
	frID := utils.GenerateFlowRunID()
	root, err := lane.FlowRunRoot(ctx, pf.project, frID)
	if err != nil {
		return nil, err
	}
	a, err := m.assemble(ctx, d, frID, root)
	if err != nil {
		return nil, err
	}
	a.sub.FlowRun.Note = note
	a.sub.FlowRun.CreatedAt = time.Now()
	reused := len(a.sub.Reused)
	if len(a.sub.New) == 0 {
		// Everything is reused: a flow run that only names earlier runs.
		if err := m.store.InsertFlowRun(ctx, a.sub); err != nil {
			return nil, err
		}
		return &DraftSubmitResult{FlowRunID: frID, Reused: reused}, nil
	}
	n, err := lane.SubmitFlowRun(ctx, pf.project, remote.FlowRunRequest{
		Submission: a.sub, Plan: a.request, SharedParams: pf.file.Params, FlowName: pf.plan.Flow})
	if err != nil {
		return nil, err
	}
	return &DraftSubmitResult{FlowRunID: frID, NewRuns: n, Reused: reused}, nil
}
