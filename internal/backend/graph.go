package backend

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/store"
)

// The folded graph of a flow run (one node per step), search, and the
// table cells a draft's planned runs fill.

// foldSteps folds a flow run's runs by step: the submitted plan's steps
// (joins included), or — an imported flow run keeps no plan — the steps its
// rows name, with the edges read off its runs.
func foldSteps(ctx context.Context, st *store.Store, fr store.FlowRun, runs []store.Run, edges [][3]string, cells map[string]int, waiting map[string]bool) ([]StepView, error) {
	var spec flowRunSpec
	_ = json.Unmarshal([]byte(fr.SpecJSON), &spec)
	out := []StepView{}
	if spec.Plan != nil {
		for _, ps := range spec.Plan.Steps {
			out = append(out, StepView{Name: ps.Name, Kind: ps.Kind, Table: ps.Into, Upstream: ps.Upstream})
		}
	} else {
		rows, err := st.FlowRunSteps(ctx, fr.ID)
		if err != nil {
			return nil, err
		}
		at := map[string]int{}
		for _, r := range rows {
			at[r.Name] = len(out)
			out = append(out, StepView{Name: r.Name, Kind: r.Kind, Table: r.Table})
		}
		stepOf := map[string]string{}
		for _, r := range runs {
			stepOf[r.ID] = r.Step
			if _, ok := at[r.Step]; !ok {
				at[r.Step] = len(out)
				out = append(out, StepView{Name: r.Step, Kind: flow.KindRun})
			}
		}
		seen := map[[2]string]bool{}
		for _, e := range edges {
			down, up := stepOf[e[0]], stepOf[e[1]]
			_, member := stepOf[e[1]]
			if !member || down == up || seen[[2]string{down, up}] {
				continue
			}
			seen[[2]string{down, up}] = true
			out[at[down]].Upstream = append(out[at[down]].Upstream, up)
		}
	}
	byStep := map[string][]store.Run{}
	for _, r := range runs {
		byStep[r.Step] = append(byStep[r.Step], r)
	}
	for i := range out {
		sv := &out[i]
		mine := byStep[sv.Name]
		sv.Counts = countRuns(mine)
		seen := map[int]bool{}
		sharing := map[int64]int{} // scheduler job → its runs here
		for _, r := range mine {
			sharing[r.SchedJobID]++
			if r.ShardCount > 1 {
				sv.Shards = max(sv.Shards, r.ShardCount)
			}
			sv.Runs = append(sv.Runs, r.ID)
			if sv.ExperimentID == "" {
				sv.ExperimentID = r.ExperimentID
			}
			if r.FlowRunID != fr.ID {
				sv.Reused++
			}
			if waiting[r.ID] {
				sv.Waiting++
			}
			if n := cells[r.CellID]; n > 0 && !seen[n] {
				seen[n] = true
				sv.Cells = append(sv.Cells, n)
			}
			if r.Status == "running" && r.StartedAt != nil {
				if at := r.StartedAt.Unix(); sv.RunningSince == nil || at < *sv.RunningSince {
					sv.RunningSince = &at
				}
			}
		}
		sort.Ints(sv.Cells)
		if alone := sharing[0]; alone < len(mine) {
			delete(sharing, 0)
			sv.Jobs = len(sharing) + alone
		}
	}
	return out, nil
}

// waitingRuns are the pending runs with an upstream run that has not
// succeeded yet.
func waitingRuns(ctx context.Context, st *store.Store, runs []store.Run, edges [][3]string) (map[string]bool, error) {
	status := map[string]string{}
	for _, r := range runs {
		status[r.ID] = r.Status
	}
	out := map[string]bool{}
	for _, e := range edges {
		run, up := e[0], e[1]
		if status[run] != "pending" || out[run] {
			continue
		}
		s, known := status[up]
		if !known { // read from outside the flow run
			row, err := st.GetRun(ctx, up)
			if err != nil {
				return nil, err
			}
			if row != nil {
				s = row.Status
			}
			status[up] = s
		}
		if s != "success" {
			out[run] = true
		}
	}
	return out, nil
}

// tablesOf lists the tables runs belong to.
func tablesOf(runs []store.Run) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range runs {
		if r.ExperimentID != "" && !seen[r.ExperimentID] {
			seen[r.ExperimentID] = true
			out = append(out, r.ExperimentID)
		}
	}
	return out
}

// attachUpstreams adds the runs a flow run reads from outside itself.
func (m *MultiBackend) attachUpstreams(ctx context.Context, d *FlowRunDetail) error {
	member := map[string]bool{}
	for _, t := range d.Tasks {
		member[t.ID] = true
	}
	for _, e := range d.Edges {
		if member[e.Upstream] {
			continue
		}
		member[e.Upstream] = true
		row, err := m.store.GetRun(ctx, e.Upstream)
		if err != nil {
			return err
		}
		if row == nil { // cleaned since
			d.Upstreams = append(d.Upstreams, TaskView{ID: e.Upstream, Status: "unknown"})
			continue
		}
		d.Upstreams = append(d.Upstreams, m.storedTaskView(ctx, *row))
	}
	return nil
}

// StepsFor attaches the folded graph to the flow runs of a list that are
// live and, unless liveOnly, to the latest one of each flow.
func (m *MultiBackend) StepsFor(ctx context.Context, list []FlowRunSummary, liveOnly bool) error {
	latest := map[string]int{}
	for i, s := range list {
		k := s.Project + "\x00" + s.Section + "\x00" + s.Flow
		if j, ok := latest[k]; !ok || list[j].Seq < s.Seq {
			latest[k] = i
		}
	}
	want := map[int]bool{}
	for i, s := range list {
		if !store.IsTerminalFlowRunStatus(s.Status) {
			want[i] = true
		}
	}
	if !liveOnly {
		for _, i := range latest {
			want[i] = true
		}
	}
	for i := range want {
		fr, err := m.store.GetFlowRun(ctx, list[i].ID)
		if err != nil {
			return err
		}
		if fr == nil {
			continue
		}
		runs, err := m.store.FlowRunRuns(ctx, fr.ID)
		if err != nil {
			return err
		}
		edges, err := m.store.FlowRunEdges(ctx, fr.ID)
		if err != nil {
			return err
		}
		cells, err := m.store.CellOrdinals(ctx, tablesOf(runs))
		if err != nil {
			return err
		}
		waiting, err := waitingRuns(ctx, m.store, runs, edges)
		if err != nil {
			return err
		}
		if list[i].Steps, err = foldSteps(ctx, m.store, *fr, runs, edges, cells, waiting); err != nil {
			return err
		}
	}
	return nil
}

// Searcher finds runs, flow runs and tables by what a person has at hand.
type Searcher interface {
	Search(ctx context.Context, project, q string, limit int) (*SearchResult, error)
}

// Search — see store.Search.
func (m *MultiBackend) Search(ctx context.Context, project, q string, limit int) (*SearchResult, error) {
	hits, err := m.store.Search(ctx, project, q, limit)
	if err != nil {
		return nil, err
	}
	out := &SearchResult{Runs: []RunHit{}, FlowRuns: []FlowRunHit{}, Tables: []TableHit{}}
	for _, h := range hits.Runs {
		out.Runs = append(out.Runs, RunHit{ID: h.ID, FlowRunID: h.FlowRunID, Project: h.Project, Section: sectionOrUnsorted(h.Section),
			Flow: h.Flow, Step: h.Step, ExperimentID: h.ExperimentID, Table: h.Table, Cell: h.Cell, Status: h.Status,
			Target: h.Target, ExternalID: h.ExternalID, SchedName: h.SchedName, CreatedAt: h.CreatedAt.Unix()})
	}
	for _, h := range hits.FlowRuns {
		out.FlowRuns = append(out.FlowRuns, FlowRunHit{ID: h.ID, Project: h.Project, Section: sectionOrUnsorted(h.Section),
			Flow: h.Flow, Seq: h.Seq, Status: h.Status, Archived: h.Archived, CreatedAt: h.CreatedAt.Unix()})
	}
	for _, h := range hits.Tables {
		out.Tables = append(out.Tables, TableHit{ID: h.ID, Project: h.Project, Section: sectionOrUnsorted(h.Section), Flow: h.Flow, Name: h.Name, Archived: h.Archived, Cells: h.Cells, Match: h.Match})
	}
	return out, nil
}

// PlannedCell is the table cell a planned run fills: its number and the
// version it becomes, or — reused — the version the cell keeps.
type PlannedCell struct {
	Ordinal int `json:"ordinal"`
	Version int `json:"version"`
	// LastStatus is how the cell's latest version stands ("" = a new cell).
	LastStatus string `json:"last_status,omitempty"`
}

// plannedCells numbers the cells of a plan as a submit would: existing
// cells keep their #n, new ones follow in plan order.
func (m *MultiBackend) plannedCells(ctx context.Context, pf *plannedFlow) (map[string]PlannedCell, error) {
	out := map[string]PlannedCell{}
	tables := map[string]string{}
	if pf.flowID != "" {
		list, err := m.store.ListExperiments(ctx, "", pf.flowID, true)
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			tables[e.Name] = e.ID
		}
	}
	type table struct {
		cells map[string]PlannedCell
		next  int
	}
	known := map[string]*table{}
	for _, r := range pf.plan.Runs {
		if r.Into == "" {
			continue
		}
		t := known[r.Into]
		if t == nil {
			t = &table{cells: map[string]PlannedCell{}}
			if id := tables[r.Into]; id != "" {
				cells, err := m.store.ListCells(ctx, id)
				if err != nil {
					return nil, err
				}
				runs, err := m.store.ListRuns(ctx, store.RunFilter{ExperimentID: id})
				if err != nil {
					return nil, err
				}
				members, err := m.store.CellMembers(ctx, id)
				if err != nil {
					return nil, err
				}
				byCell := map[string][]store.Run{}
				for _, run := range runs {
					byCell[run.CellID] = append(byCell[run.CellID], run)
				}
				for _, c := range cells {
					pc := PlannedCell{Ordinal: c.Ordinal, Version: c.LastVersion}
					if vs := cellVersions(byCell[c.ID], members); len(vs) > 0 {
						pc.LastStatus = vs[len(vs)-1].Status
					}
					t.cells[c.ParamsKey] = pc
					t.next = max(t.next, c.Ordinal)
				}
			}
			known[r.Into] = t
		}
		pc, ok := t.cells[r.CellKey]
		if !ok {
			t.next++
			pc = PlannedCell{Ordinal: t.next}
			t.cells[r.CellKey] = pc
		}
		if r.Decision != flow.DecisionReuse {
			pc.Version++
		}
		out[r.Key] = pc
	}
	return out, nil
}
