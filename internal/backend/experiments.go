package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/workspace"
)

// ListExperiments lists a project's tables (headers only: no cells).
func (m *MultiBackend) ListExperiments(ctx context.Context, projectRef string) ([]ExperimentView, error) {
	cfg, err := m.registry.Get(ctx, projectRef)
	if err != nil {
		return nil, err
	}
	list, err := m.store.ListExperiments(ctx, cfg.ProjectName, "", false)
	if err != nil {
		return nil, err
	}
	counts, err := m.store.CellCounts(ctx, cfg.ProjectName)
	if err != nil {
		return nil, err
	}
	out := make([]ExperimentView, 0, len(list))
	for _, e := range list {
		v := experimentHeader(e)
		v.CellCount = counts[e.ID]
		out = append(out, v)
	}
	return out, nil
}

func experimentHeader(e store.Experiment) ExperimentView {
	return ExperimentView{ID: e.ID, Project: e.ProjectName, Flow: e.Flow, Section: sectionOrUnsorted(e.Section),
		Name: e.Name, Description: e.Description, Tags: e.Tags, Archived: e.ArchivedAt != nil, SelectedFlowRun: e.SelectedFR}
}

// GetExperiment is a table's static ablation table: every cell with its
// params, the runs it shows and all its versions, and the flow runs that
// wrote into it.
func (m *MultiBackend) GetExperiment(ctx context.Context, ref string) (*ExperimentView, error) {
	e, err := m.store.ResolveExperimentRef(ctx, ref)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, fmt.Errorf("table %q: %w", ref, ErrNotFound)
	}
	v := experimentHeader(*e)
	v.Cells, v.FlowRuns = []CellView{}, []FlowRunSummary{}
	cells, err := m.store.ListCells(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	all, err := m.store.ListRuns(ctx, store.RunFilter{ExperimentID: e.ID})
	if err != nil {
		return nil, err
	}
	shown, err := m.store.ListRuns(ctx, store.RunFilter{ExperimentID: e.ID, LiveOnly: true})
	if err != nil {
		return nil, err
	}
	v.CellCount = len(cells)
	shownByCell := map[string][]string{}
	for _, r := range shown {
		shownByCell[r.CellID] = append(shownByCell[r.CellID], r.ID)
	}
	byCell := map[string][]store.Run{}
	for _, r := range all {
		byCell[r.CellID] = append(byCell[r.CellID], r)
	}
	members, err := m.store.CellMembers(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range cells {
		cv := CellView{ID: c.ID, Ordinal: c.Ordinal, Params: c.Params, Shown: shownByCell[c.ID]}
		cv.Versions = cellVersions(byCell[c.ID], members)
		v.Cells = append(v.Cells, cv)
		if c.ID == e.BaselineCell || (e.BaselineCell == "" && v.BaselineCell == "") {
			v.BaselineCell = fmt.Sprintf("#%d", c.Ordinal)
		}
	}
	frs, err := m.store.ExperimentFlowRuns(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	for _, fr := range frs {
		v.FlowRuns = append(v.FlowRuns, BuildFlowRunSummary(fr, nil))
	}
	return &v, nil
}

// TableRun is one run of a table as a script reads it: which cell and
// version it is, its params, and where its files are on Target.
type TableRun struct {
	ID            string         `json:"id"`
	FlowRunID     string         `json:"flow_run_id"`
	Step          string         `json:"step"`
	Cell          int            `json:"cell"`
	Version       int            `json:"version"`
	ShardIndex    int            `json:"shard_index"`
	ShardCount    int            `json:"shard_count"`
	Shown         bool           `json:"shown"` // the table shows it for its cell
	Status        string         `json:"status"`
	Params        map[string]any `json:"params"`
	Target        string         `json:"target"`
	TaskDir       string         `json:"task_dir"`
	OutputDir     string         `json:"output_dir"`
	CheckpointDir string         `json:"checkpoint_dir"`
	StartedAt     *int64         `json:"started_at"`
	FinishedAt    *int64         `json:"finished_at"`
}

// ExperimentRuns lists every run of a table, cell by cell, oldest version
// first.
func (m *MultiBackend) ExperimentRuns(ctx context.Context, ref string) ([]TableRun, error) {
	v, err := m.GetExperiment(ctx, ref)
	if err != nil {
		return nil, err
	}
	rows, err := m.store.ListRuns(ctx, store.RunFilter{ExperimentID: v.ID})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]store.Run, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	out := []TableRun{}
	listed := map[string]bool{}
	for _, c := range v.Cells {
		for _, ver := range c.Versions {
			for _, id := range ver.Runs {
				if listed[id] {
					continue // a shard a later version kept
				}
				listed[id] = true
				r := byID[id]
				t := TableRun{ID: id, FlowRunID: r.FlowRunID, Step: r.Step, Cell: c.Ordinal, Version: r.Version,
					ShardIndex: r.ShardIndex, ShardCount: max(r.ShardCount, 1), Shown: slices.Contains(c.Shown, id),
					Status: r.Status, Params: map[string]any{}, Target: r.Target, TaskDir: r.TaskDir}
				if err := json.Unmarshal([]byte(r.ParamsJSON), &t.Params); err != nil {
					return nil, fmt.Errorf("read the params of %s: %w", id, err)
				}
				if r.TaskDir != "" {
					t.OutputDir, t.CheckpointDir = workspace.OutputsDir(r.TaskDir), workspace.CheckpointsDir(r.TaskDir)
				}
				if r.StartedAt != nil {
					at := r.StartedAt.Unix()
					t.StartedAt = &at
				}
				if r.FinishedAt != nil {
					at := r.FinishedAt.Unix()
					t.FinishedAt = &at
				}
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// cellVersions groups a cell's runs into versions, oldest first, marking
// the ones whose command template differs from the version before. A version
// that ran only some shards again also holds the ones it kept (members: the
// runs of each flow run).
func cellVersions(runs []store.Run, members map[string]map[string]bool) []VersionView {
	byVersion := map[int]*VersionView{}
	var order []int
	for _, r := range runs {
		if byVersion[r.Version] == nil {
			byVersion[r.Version] = &VersionView{Version: r.Version, FlowRunID: r.FlowRunID, Status: "success", Template: r.Template}
			order = append(order, r.Version)
		}
	}
	byShard := slices.Clone(runs)
	slices.SortStableFunc(byShard, func(a, b store.Run) int { return a.ShardIndex - b.ShardIndex })
	shards := map[int]int{}
	for _, r := range runs {
		shards[r.Version] = r.ShardCount
	}
	for _, vv := range byVersion {
		for _, r := range byShard {
			kept := r.ShardCount > 1 && r.ShardCount == shards[vv.Version] && r.Version < vv.Version && members[vv.FlowRunID][r.ID]
			if r.Version == vv.Version || kept {
				vv.Runs = append(vv.Runs, r.ID)
				vv.Status = worseStatus(vv.Status, r.Status)
			}
		}
	}
	sort.Ints(order)
	out := make([]VersionView, 0, len(order))
	for i, n := range order {
		vv := *byVersion[n]
		vv.CommandChanged = i > 0 && vv.Template != out[i-1].Template
		out = append(out, vv)
	}
	return out
}

// worseStatus folds shard statuses: failed > killed > live > success.
func worseStatus(a, b string) string {
	rank := func(s string) int {
		switch s {
		case "failed":
			return 3
		case "killed":
			return 2
		case "success":
			return 0
		}
		return 1
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// SelectFlowRun sets the flow run a table shows ("" = latest).
func (m *MultiBackend) SelectFlowRun(ctx context.Context, ref, flowRunID string) error {
	e, err := m.store.ResolveExperimentRef(ctx, ref)
	if err != nil {
		return err
	}
	if flowRunID != "" {
		fr, err := m.store.ResolveFlowRunRef(ctx, flowRunID)
		if err != nil {
			return err
		}
		flowRunID = fr.ID
	}
	return m.store.SelectFlowRun(ctx, e.ID, flowRunID)
}

// RunInputs lists what a run read and waited on, each upstream with its
// directory.
func (m *MultiBackend) RunInputs(ctx context.Context, runRef string) ([]InputView, error) {
	id, err := m.store.ResolveRunRef(ctx, runRef)
	if err != nil {
		return nil, err
	}
	ins, err := m.store.RunInputs(ctx, id)
	if err != nil {
		return nil, err
	}
	ups, err := m.store.RunUpstreams(ctx, id)
	if err != nil {
		return nil, err
	}
	dir := map[string]string{}
	for _, u := range ups {
		dir[u.RunID] = u.TaskDir
	}
	out := make([]InputView, 0, len(ins))
	for _, in := range ins {
		out = append(out, InputView{Kind: in.Kind, Upstream: in.UpstreamRunID, TaskDir: dir[in.UpstreamRunID], Path: in.Path, Source: in.Source})
	}
	return out, nil
}
