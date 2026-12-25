package cli

import (
	"encoding/json"
	"io"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/views"
	"github.com/spf13/cobra"
)

// ── --json is compact; --detail is the full payload ──
//
// Agents read --json, and most of what the HTTP API returns is for the
// dashboard: every run's params, rendered commands, the flow file, scheduler
// fields, chart specs. The CLI keeps what an agent acts on — ids, names,
// statuses, counts, times, cell numbers, metrics, links —
// with the API's field names, so the compact form is a subset of the full
// one. --detail prints the API response as it is. The API stays whole.

const detailHelp = "with --json: the full payload (default: a compact summary)"

// addJSONFlags registers --json and --detail on a command.
func addJSONFlags(cmd *cobra.Command, jsonHelp string) {
	cmd.Flags().Bool("json", false, jsonHelp)
	cmd.Flags().Bool("detail", false, detailHelp)
}

func wantDetail(cmd *cobra.Command) bool {
	d, _ := cmd.Flags().GetBool("detail")
	return d
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

// flowRunJSON is one flow run.
type flowRunJSON struct {
	ID          string                 `json:"id"`
	Flow        string                 `json:"flow"`
	Seq         int                    `json:"seq"`
	Project     string                 `json:"project"`
	Section     string                 `json:"section"`
	Status      string                 `json:"status"`
	Target      string                 `json:"target"`
	Note        string                 `json:"note,omitempty"`
	ParentFR    string                 `json:"parent_flow_run,omitempty"`
	Runs        backend.TaskCountGroup `json:"runs"`
	New         int                    `json:"new"`
	Reused      int                    `json:"reused"`
	CreatedAt   int64                  `json:"created_at"`
	FinishedAt  *int64                 `json:"finished_at,omitempty"`
	RefreshedAt *int64                 `json:"refreshed_at,omitempty"`
	Stale       bool                   `json:"stale,omitempty"`
	URL         string                 `json:"url,omitempty"`
}

func compactFlowRun(f backend.FlowRunSummary) flowRunJSON {
	return flowRunJSON{ID: f.ID, Flow: f.Flow, Seq: f.Seq, Project: f.Project, Section: f.Section, Status: f.Status,
		Target: f.Target, Note: f.Note, ParentFR: f.ParentFR, Runs: f.Tasks, New: f.New, Reused: f.Reused,
		CreatedAt: f.CreatedAt, FinishedAt: f.FinishedAt, RefreshedAt: f.RefreshedAt, Stale: f.Stale, URL: f.URL}
}

func compactFlowRuns(frs []backend.FlowRunSummary) []flowRunJSON {
	out := make([]flowRunJSON, len(frs))
	for i, f := range frs {
		out[i] = compactFlowRun(f)
	}
	return out
}

// runJSON is one run. `runq show tk-…` adds its flow run, project, failure
// evidence and links.
type runJSON struct {
	ID            string             `json:"id"`
	FlowRunID     string             `json:"flow_run_id,omitempty"`
	Project       string             `json:"project,omitempty"`
	Step          string             `json:"step,omitempty"`
	ExperimentID  string             `json:"experiment_id,omitempty"`
	Table         string             `json:"table,omitempty"`
	Cell          int                `json:"cell,omitempty"`
	Version       int                `json:"version,omitempty"`
	ShardIndex    *int               `json:"shard_index,omitempty"` // only when sharded
	ShardCount    int                `json:"shard_count,omitempty"`
	Role          string             `json:"role,omitempty"`
	Status        string             `json:"status"`
	StatusSource  string             `json:"status_source,omitempty"`
	Provisional   bool               `json:"provisional,omitempty"`
	KillRequested bool               `json:"kill_requested,omitempty"`
	CurrentStep   *int               `json:"current_step,omitempty"`
	Metrics       map[string]float64 `json:"metrics,omitempty"`
	StartedAt     *int64             `json:"started_at,omitempty"`
	FinishedAt    *int64             `json:"finished_at,omitempty"`
	QueueSec      *float64           `json:"queue_seconds,omitempty"`
	SchedulerSec  *float64           `json:"scheduler_seconds,omitempty"`
	ElapsedSec    *float64           `json:"elapsed_seconds,omitempty"`
	ExitCode      *int               `json:"exit_code,omitempty"`
	FailureDetail string             `json:"failure_detail,omitempty"`
	Links         map[string]string  `json:"links,omitempty"`
	RefreshedAt   *int64             `json:"refreshed_at,omitempty"`
	Stale         bool               `json:"stale,omitempty"`
	URL           string             `json:"url,omitempty"`
}

func compactRun(t backend.TaskView) runJSON {
	r := runJSON{ID: t.ID, Step: t.Step, ExperimentID: t.ExperimentID, Table: t.Table, Cell: t.Cell, Version: t.Version,
		Role: t.Role, Status: t.Status, KillRequested: t.KillRequested,
		StatusSource: t.StatusSource, Provisional: t.Provisional,
		CurrentStep: t.CurrentStep, Metrics: t.Metrics, StartedAt: t.StartedAt, FinishedAt: t.FinishedAt,
		QueueSec: t.QueueSec, SchedulerSec: t.SchedulerSec, ElapsedSec: t.ElapsedSec, ExitCode: t.ExitCode,
		RefreshedAt: t.RefreshedAt, Stale: t.Stale, URL: t.URL}
	if t.ShardCount > 1 {
		r.ShardCount, r.ShardIndex = t.ShardCount, &t.ShardIndex
	}
	return r
}

func compactRuns(runs []backend.TaskView) []runJSON {
	out := make([]runJSON, 0, len(runs))
	for _, t := range runs {
		out = append(out, compactRun(t))
	}
	return out
}

// compactRunShow is `runq show tk-…`: one run, with what explains it.
func compactRunShow(t backend.TaskView) runJSON {
	r := compactRun(t)
	r.FlowRunID, r.Project = t.FlowRunID, t.Project
	r.FailureDetail, r.Links = t.FailureDetail, t.Links
	return r
}

// flowRunDetailJSON is `runq show fr-… --json`: the graph, folded (steps)
// and run by run (runs, edges).
type flowRunDetailJSON struct {
	FlowRun    flowRunJSON        `json:"flow_run"`
	Steps      []stepJSON         `json:"steps"`
	Runs       []runJSON          `json:"runs"`
	Edges      []backend.EdgeView `json:"edges,omitempty"`
	MetricKeys []string           `json:"metric_keys,omitempty"`
}

type stepJSON struct {
	Name         string                 `json:"name"`
	Kind         string                 `json:"kind"`
	ExperimentID string                 `json:"experiment_id,omitempty"`
	Table        string                 `json:"table,omitempty"`
	Upstream     []string               `json:"upstream,omitempty"`
	Counts       backend.TaskCountGroup `json:"counts"`
}

func compactFlowRunDetail(d *backend.FlowRunDetail) flowRunDetailJSON {
	out := flowRunDetailJSON{FlowRun: compactFlowRun(d.FlowRun), Steps: []stepJSON{}, Runs: compactRuns(d.Tasks), Edges: d.Edges, MetricKeys: d.MetricKeys}
	for _, st := range d.Steps {
		out.Steps = append(out.Steps, stepJSON{Name: st.Name, Kind: st.Kind, ExperimentID: st.ExperimentID, Table: st.Table, Upstream: st.Upstream, Counts: st.Counts})
	}
	return out
}

// draftJSON is a draft: what each cell does and why, and the checks that
// found something. A run's cell_params are the ones that tell the step's
// cells apart; commands, every param, run.sh and passed checks are --detail.
type draftJSON struct {
	Draft     backend.DraftView       `json:"draft"`
	Plan      planJSON                `json:"plan"`
	Jobs      []string                `json:"jobs,omitempty"` // how the runs become scheduler jobs, and how to regroup them
	Warnings  []string                `json:"warnings,omitempty"`
	Preflight []preflight.CheckResult `json:"preflight,omitempty"`
	URL       string                  `json:"url,omitempty"`
}

type planJSON struct {
	Steps []planStepJSON `json:"steps"`
	Runs  []planRunJSON  `json:"runs"`
}

type planStepJSON struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Into     string   `json:"into,omitempty"`
	Upstream []string `json:"upstream,omitempty"`
}

type planRunJSON struct {
	Key          string         `json:"key"`
	Step         string         `json:"step"`
	CellParams   map[string]any `json:"cell_params,omitempty"`
	Decision     string         `json:"decision"`
	Reused       []string       `json:"reused,omitempty"`
	ReusedStatus string         `json:"reused_status,omitempty"`
	Note         string         `json:"note,omitempty"`
	Kept         []string       `json:"kept,omitempty"` // per shard: the run that stands, "" = runs again
}

func compactDraft(res *backend.DraftResult, url string) draftJSON {
	out := draftJSON{Draft: res.Draft, Warnings: res.Warnings, URL: url, Plan: planJSON{Steps: []planStepJSON{}, Runs: []planRunJSON{}}}
	for _, c := range res.Preflight {
		if c.Status == "warning" {
			out.Preflight = append(out.Preflight, c)
		}
	}
	if res.Plan == nil {
		return out
	}
	out.Jobs = groupingLines(res)
	for _, st := range res.Plan.Steps {
		out.Plan.Steps = append(out.Plan.Steps, planStepJSON{Name: st.Name, Kind: st.Kind, Into: st.Into, Upstream: st.Upstream})
		var sets []map[string]any
		for _, key := range st.Runs {
			sets = append(sets, res.Plan.Run(key).CellParams)
		}
		names := varying(sets)
		for _, key := range st.Runs {
			r := res.Plan.Run(key)
			j := planRunJSON{Key: r.Key, Step: r.Step, Decision: r.Decision, Reused: r.Reused, ReusedStatus: r.ReusedStatus, Note: r.Note, Kept: r.Kept}
			for _, n := range names {
				if v, ok := r.CellParams[n]; ok {
					if j.CellParams == nil {
						j.CellParams = map[string]any{}
					}
					j.CellParams[n] = v
				}
			}
			out.Plan.Runs = append(out.Plan.Runs, j)
		}
	}
	return out
}

// tableJSON is `runq show ex-… --json`: the cells with their params and the
// runs the table shows; every version with its command is --detail.
type tableJSON struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Project         string        `json:"project"`
	Flow            string        `json:"flow"`
	Section         string        `json:"section"`
	Tags            []string      `json:"tags,omitempty"`
	BaselineCell    string        `json:"baseline_cell,omitempty"`
	SelectedFlowRun string        `json:"selected_flow_run,omitempty"`
	Cells           []cellJSON    `json:"cells"`
	FlowRuns        []flowRunJSON `json:"flow_runs"`
	URL             string        `json:"url,omitempty"`
}

type cellJSON struct {
	Ordinal int            `json:"ordinal"`
	Params  map[string]any `json:"params"`
	Shown   []string       `json:"shown,omitempty"`
}

func compactTable(v *backend.ExperimentView, url string) tableJSON {
	out := tableJSON{ID: v.ID, Name: v.Name, Project: v.Project, Flow: v.Flow, Section: v.Section, Tags: v.Tags,
		BaselineCell: v.BaselineCell, SelectedFlowRun: v.SelectedFlowRun, Cells: []cellJSON{}, FlowRuns: []flowRunJSON{}, URL: url}
	for _, c := range v.Cells {
		out.Cells = append(out.Cells, cellJSON{Ordinal: c.Ordinal, Params: c.Params, Shown: c.Shown})
	}
	out.FlowRuns = compactFlowRuns(v.FlowRuns)
	return out
}

func compactProject(cfg *project.Config, tables []backend.ExperimentView, url string) projectJSON {
	out := projectJSON{ID: cfg.ID, ProjectName: cfg.ProjectName, WorkingDir: cfg.WorkingDir, Target: cfg.Target, Targets: cfg.Targets,
		Command: cfg.CmdTemplate, SourcePath: cfg.SourcePath, Experiments: []projectTableJSON{}, URL: url}
	for _, t := range tables {
		out.Experiments = append(out.Experiments, projectTableJSON{ID: t.ID, Name: t.Name, Flow: t.Flow, Section: t.Section, Tags: t.Tags})
	}
	return out
}

type viewSummaryJSON struct {
	Project   string   `json:"project"`
	Name      string   `json:"name"`
	Title     string   `json:"title"`
	Tags      []string `json:"tags,omitempty"`
	InSection string   `json:"in_section,omitempty"`
}

func compactViewList(list []store.ViewSummary) []viewSummaryJSON {
	out := make([]viewSummaryJSON, len(list))
	for i, v := range list {
		out[i] = viewSummaryJSON{Project: v.Project, Name: v.Name, Title: v.Title, Tags: v.Tags, InSection: v.InSection}
	}
	return out
}

// viewJSON is a rendered view: its table (values and their text), the
// tables (ex-…, job_id in the view API) behind it and what needs attention; chart specs, formats and each
// cell's statistics are --detail.
type viewJSON struct {
	Name        string                `json:"name"`
	Title       string                `json:"title"`
	Tags        []string              `json:"tags,omitempty"`
	GeneratedAt int64                 `json:"generated_at"`
	Sources     []viewSourceJSON      `json:"sources"`
	Extra       []viewExtraJSON       `json:"extra,omitempty"`
	RowKeys     []string              `json:"row_keys"`
	Columns     []viewColumnJSON      `json:"columns"`
	Rows        []viewRowJSON         `json:"rows"`
	Legend      string                `json:"legend,omitempty"`
	Data        map[string]views.Data `json:"data,omitempty"`
}

type viewSourceJSON struct {
	JobID      string           `json:"job_id"`
	Note       string           `json:"note,omitempty"`
	Status     string           `json:"status"`
	Tasks      int              `json:"tasks"`
	Running    int              `json:"running"`
	Attention  []map[string]any `json:"attention,omitempty"`
	Incomplete bool             `json:"incomplete,omitempty"`
	Warnings   []string         `json:"warnings,omitempty"`
}

type viewExtraJSON struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type viewColumnJSON struct {
	Name  string `json:"name"`
	Group any    `json:"group,omitempty"`
	At    any    `json:"at,omitempty"`
}

type viewRowJSON struct {
	Key    map[string]any `json:"key"`
	Cells  []viewCellJSON `json:"cells"`
	State  string         `json:"state,omitempty"`
	TaskID string         `json:"task_id,omitempty"`
	JobID  string         `json:"job_id,omitempty"`
	Empty  bool           `json:"empty,omitempty"`
}

type viewCellJSON struct {
	Value     any    `json:"value"`
	Text      string `json:"text"`
	Rank      int    `json:"rank,omitempty"`
	DeltaText string `json:"delta_text,omitempty"`
}

func compactView(r *views.Result) viewJSON {
	out := viewJSON{Name: r.Name, Title: r.Title, Tags: r.Tags, GeneratedAt: r.GeneratedAt, RowKeys: r.RowKeys,
		Legend: r.Legend, Data: r.Data, Sources: []viewSourceJSON{}, Columns: []viewColumnJSON{}, Rows: []viewRowJSON{}}
	for _, s := range r.Sources {
		out.Sources = append(out.Sources, viewSourceJSON{JobID: s.JobID, Note: s.Note, Status: s.Status, Tasks: s.Tasks,
			Running: s.Running, Attention: s.Attention, Incomplete: s.Incomplete, Warnings: s.Warnings})
	}
	for _, e := range r.Extra {
		out.Extra = append(out.Extra, viewExtraJSON{Name: e.Name, Text: e.Text})
	}
	for _, c := range r.Columns {
		out.Columns = append(out.Columns, viewColumnJSON{Name: c.Name, Group: c.Group, At: c.At})
	}
	for _, row := range r.Rows {
		cr := viewRowJSON{Key: row.Key, State: row.State, TaskID: row.TaskID, JobID: row.JobID, Empty: row.Empty,
			Cells: make([]viewCellJSON, len(row.Cells))}
		for i, c := range row.Cells {
			cr.Cells[i] = viewCellJSON{Value: c.Value, Text: c.Text, Rank: c.Rank, DeltaText: c.DeltaText}
		}
		out.Rows = append(out.Rows, cr)
	}
	return out
}

// jobViewJSON is `runq view --experiment ex…`; the default specs are
// --spec (as YAML) or --detail.
type jobViewJSON struct {
	JobID string     `json:"job_id"`
	Views []viewJSON `json:"views"`
}

func compactJobView(v *views.JobView) jobViewJSON {
	out := jobViewJSON{JobID: v.JobID, Views: []viewJSON{}}
	for _, r := range v.Views {
		out.Views = append(out.Views, compactView(r))
	}
	return out
}

// printJSONOr prints full with --detail, else compact().
func printJSONOr(cmd *cobra.Command, full any, compact func() any) {
	if wantDetail(cmd) {
		printJSON(full)
		return
	}
	printJSON(compact())
}
