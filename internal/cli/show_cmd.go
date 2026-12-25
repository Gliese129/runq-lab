package cli

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/gliese129/runq-lab/internal/api"
	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/dashboard"
	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/spf13/cobra"
)

// ── runq show ── one entry point for everything that has an id.

var showCmd = &cobra.Command{
	Use:   "show <fr-… | tk-… | ex-… | dr-… | pj-… | name>",
	Short: "Anything by its id or name: a flow run, a run, a table, a project",
	Long: `Show anything by its id (a unique prefix is enough), or a project or the
latest run of a flow by its name (for a flow, a part of it will do):

  fr-…  a flow run: its graph with each step's state, its tables, what failed
  tk-…  a run: status, times, params, what failed; --inputs: the upstream runs
        and run directories it reads; --detail: everything, as JSON
  ex-…  a table: its cells (the params that tell them apart) and the flow runs
        that wrote into it
  dr-…  a draft, as runq draft printed it; --yaml: its flow file;
        --preview: the submit command and run.sh of its first run
  pj-…  a project (or its name): its settings and its tables

A run can also be named by its place in a table: ex-…/#3 is the run the table
shows for cell #3, ex-…/#3@v2 an older version.`,
	Example: `  runq show fr-1a2b
  runq show tk-5e6f
  runq show tk-5e6f --detail      # JSON with command, dirs, scheduler fields
  runq show tk-5e6f --inputs
  runq show 'ex-7c8d/#3@v2'
  runq show think-lang`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ref := args[0]
		kind := kindOf(ref)
		for flag, only := range map[string]refKind{"inputs": refRun, "yaml": refDraft, "preview": refDraft} {
			if cmd.Flags().Changed(flag) && kind != only {
				return fmt.Errorf("--%s goes with %s; %s is %s", flag, only, ref, kind)
			}
		}
		if kind == refDraft {
			return showDraft(cmd, ref)
		}
		return withBackend(cmd, func(be backend.Backend) error {
			switch kind {
			case refRun:
				if inputs, _ := cmd.Flags().GetBool("inputs"); inputs {
					return showInputs(cmd, be, ref)
				}
				return showRun(cmd, be, ref)
			case refFlowRun:
				return showFlowRun(cmd, be, ref)
			case refTable:
				return showTable(cmd, be, ref)
			case refProject:
				return showProject(cmd, be, ref)
			}
			return showName(cmd, be, ref)
		})
	},
}

// showName shows the project or the flow a name stands for; a section is
// the list of its flow runs.
func showName(cmd *cobra.Command, be backend.Backend, name string) error {
	ctx := cmd.Context()
	if _, err := be.GetProject(ctx, name); err == nil {
		return showProject(cmd, be, name)
	}
	frs, err := allFlowRuns(ctx, be, "")
	if err != nil {
		return err
	}
	n := byName(frs, name)
	if n.what == "section" {
		return listFlowRuns(cmd, be, n.runs, false)
	}
	if n.what == "project" && len(n.runs) > 0 { // a part of a project's name
		projects := map[string]bool{}
		for _, f := range n.runs {
			projects[f.Project] = true
		}
		if len(projects) == 1 {
			return showProject(cmd, be, n.runs[0].Project)
		}
		return fmt.Errorf("%q is a part of several projects' names: %s", name, strings.Join(slices.Sorted(maps.Keys(projects)), ", "))
	}
	fr, err := oneFlowRun(ctx, be, "show", name)
	if err != nil {
		return err
	}
	return showFlowRun(cmd, be, fr)
}

// ── fr- ──

func showFlowRun(cmd *cobra.Command, be backend.Backend, ref string) error {
	d, err := freshFlowRun(cmd, be, ref)
	if err != nil {
		return err
	}
	if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
		printJSONOr(cmd, d, func() any { return compactFlowRunDetail(d) })
		return nil
	}
	printFlowRun(os.Stdout, d, graphWidth())
	return nil
}

func printFlowRun(w io.Writer, d *backend.FlowRunDetail, maxWidth int) {
	f := d.FlowRun
	fmt.Fprintf(w, "%s  %s\n", utils.IDColor(f.ID), flowRunLine(f))
	facts := []string{"submitted " + shortTime(f.CreatedAt)}
	if f.FinishedAt != nil {
		facts = append(facts, "finished "+shortTime(*f.FinishedAt))
	}
	facts = append(facts, fmt.Sprintf("%d runs started, %d reused", f.New, f.Reused))
	if f.ParentFR != "" {
		facts = append(facts, "again from "+f.ParentFR)
	}
	if f.Archived {
		facts = append(facts, "archived")
	}
	fmt.Fprintf(w, "%s\n\n", strings.Join(facts, " · "))
	for _, l := range drawGraph(flowRunGraph(d), maxWidth-2) {
		fmt.Fprintln(w, "  "+l)
	}
	fmt.Fprintf(w, "\n%s %s\n", padRight("runs", 9), countsText(f.Tasks))
	for i, t := range tablesOf(d) {
		fmt.Fprintf(w, "%s %s %s\n", padRight(firstOnly(i, "tables"), 9), utils.IDColor(t.ID), t.Name)
	}
	printRunFailures(w, d.Tasks, waitingOn(d))
	printDashboardLink(w, f.URL)
}

// Status marks, as the dashboard draws them (approach/status-color-grammar).
var marks = []struct {
	mark, word string
	n          func(backend.TaskCountGroup) int
}{
	{"✓", "done", func(c backend.TaskCountGroup) int { return c.Completed }},
	{"●", "running", func(c backend.TaskCountGroup) int { return c.Running }},
	{"○", "pending", func(c backend.TaskCountGroup) int { return c.Pending }},
	{"✕", "failed", func(c backend.TaskCountGroup) int { return c.Failed - c.Killed }},
	{"■", "killed", func(c backend.TaskCountGroup) int { return c.Killed }},
	{"?", "unknown", func(c backend.TaskCountGroup) int { return c.Unknown }},
}

func countsText(c backend.TaskCountGroup) string {
	var parts []string
	for _, m := range marks {
		if n := m.n(c); n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d %s", m.mark, n, m.word))
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " · ")
}

// flowRunGraph folds a flow run to its steps, each with its state: "✓" when
// its runs are all there, "1✓ 2●" when they differ.
func flowRunGraph(d *backend.FlowRunDetail) []graphNode {
	var existing, nodes []graphNode
	stepOf := map[string]string{}
	for _, t := range d.Tasks {
		stepOf[t.ID] = t.Step
	}
	outside := map[string][]string{} // step → upstream runs of other flow runs
	known := map[string]bool{}
	for _, e := range d.Edges {
		if _, ok := stepOf[e.Upstream]; ok {
			continue
		}
		step := stepOf[e.Run]
		if !slices.Contains(outside[step], e.Upstream) {
			outside[step] = append(outside[step], e.Upstream)
		}
		if !known[e.Upstream] {
			known[e.Upstream] = true
			existing = append(existing, graphNode{id: e.Upstream, label: e.Upstream + " (existing)"})
		}
	}
	for _, st := range d.Steps {
		n := graphNode{id: st.Name, label: st.Name, ups: append(append([]string(nil), st.Upstream...), outside[st.Name]...)}
		if st.Kind == flow.KindJoin {
			n.label = "◇ " + st.Name
			nodes = append(nodes, n)
			continue
		}
		var state []string
		for _, m := range marks {
			switch k := m.n(st.Counts); {
			case k > 0 && k == st.Counts.Total:
				state = append(state, m.mark)
			case k > 0:
				state = append(state, fmt.Sprintf("%d%s", k, m.mark))
			}
		}
		if st.Counts.Total > 1 {
			n.label += fmt.Sprintf(" ×%d", st.Counts.Total)
		}
		if len(state) > 0 {
			n.label += " " + strings.Join(state, " ")
		}
		nodes = append(nodes, n)
	}
	return append(existing, nodes...)
}

// ── tk- ──

func showRun(cmd *cobra.Command, be backend.Backend, ref string) error {
	ctx := cmd.Context()
	v, err := be.GetTask(ctx, ref)
	if err != nil {
		return err
	}
	if applyFresh(cmd, be, v.FlowRunID) {
		if v, err = be.GetTask(ctx, v.ID); err != nil {
			return err
		}
	}
	v.URL = dashboard.RunURL(dashboardBase(ctx, be), v.Project, v.FlowRunID, v.ID)
	if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut || wantDetail(cmd) { // --detail is JSON anyway
		printJSONOr(cmd, v, func() any { return compactRunShow(*v) })
		return nil
	}
	flowName := ""
	if d, err := be.GetFlowRun(ctx, v.FlowRunID); err == nil {
		flowName = flowLabel(d.FlowRun)
	}
	printRun(os.Stdout, v, flowName, graphWidth())
	return nil
}

// printRun is one run for a person: what it is, how it stands, what it ran
// with, why it failed.
func printRun(w io.Writer, v *backend.TaskView, flowName string, maxWidth int) {
	status := runStatus(v.Status, v.StatusSource, v.Provisional)
	if v.KillRequested && !store.IsTerminalTaskStatus(v.Status) {
		status += utils.Dimf(" (kill asked)")
	}
	if v.Stale {
		status += utils.Dimf(" (stale)")
	}
	fmt.Fprintf(w, "%s  %s · %s\n", utils.IDColor(v.ID), v.Step, strings.TrimSpace(status+" "+runTime(*v)))
	line := func(name, text string) {
		if text != "" {
			fmt.Fprintf(w, "%s %s\n", padRight(name, 9), text)
		}
	}
	line("flow run", strings.TrimSpace(v.FlowRunID+"  "+flowName))
	line("cell", cellRange([]backend.TaskView{*v}))
	if v.ShardCount > 1 {
		line("shard", fmt.Sprintf("%d of %d", v.ShardIndex+1, v.ShardCount))
	}
	var when []string
	if v.QueueSec != nil {
		when = append(when, "queued "+humanSeconds(*v.QueueSec))
	}
	if v.StartedAt != nil {
		when = append(when, "started "+shortTime(*v.StartedAt))
	}
	if v.FinishedAt != nil {
		when = append(when, "finished "+shortTime(*v.FinishedAt))
	}
	line("time", strings.Join(when, " · "))
	line("job", jobText([]backend.TaskView{*v}))
	if v.CurrentStep != nil {
		line("at step", fmt.Sprint(*v.CurrentStep))
	}
	line("metrics", metricsLine(v.Metrics))
	// What the script gets, then what only the scheduler reads.
	var script, sched []string
	for _, k := range slices.Sorted(maps.Keys(v.Params)) {
		p := k + "=" + shortValue(v.Params[k])
		if v.ParamUse[k] == "scheduler" {
			sched = append(sched, p)
		} else {
			script = append(script, p)
		}
	}
	for i, l := range wrapWords(script, maxWidth-10) {
		line(firstOnly(i, "params"), l)
	}
	for i, l := range wrapWords(sched, maxWidth-10) {
		line(firstOnly(i, "scheduler"), l)
	}
	for _, name := range slices.Sorted(maps.Keys(v.Links)) {
		line(name, v.Links[name])
	}
	line("dir", v.TaskDir)
	if v.FailureDetail != "" {
		word := "why"
		if isWaiting(*v) {
			word = "waits"
		}
		for i, l := range strings.Split(strings.TrimSpace(v.FailureDetail), "\n") {
			line(firstOnly(i, word), l)
		}
	}
	if v.Status == "failed" || v.Status == "running" {
		line("output", "runq logs "+v.ID)
	}
	printDashboardLink(w, v.URL)
}

// metricsLine is the last value of a run's metrics, the first few by name.
func metricsLine(m map[string]float64) string {
	const listed = 6
	names := slices.Sorted(maps.Keys(m))
	var parts []string
	for _, k := range names[:min(listed, len(names))] {
		parts = append(parts, fmt.Sprintf("%s=%s", k, flow.FormatValue(m[k])))
	}
	if n := len(names) - listed; n > 0 {
		parts = append(parts, fmt.Sprintf("and %d more (--detail)", n))
	}
	return strings.Join(parts, " ")
}

// wrapWords joins words into lines of at most maxWidth.
func wrapWords(words []string, maxWidth int) []string {
	var lines []string
	for _, w := range words {
		if n := len(lines); n > 0 && displayWidth(lines[n-1])+1+displayWidth(w) <= maxWidth {
			lines[n-1] += " " + w
		} else {
			lines = append(lines, w)
		}
	}
	return lines
}

// inputJSON is one thing a run read or waited on, with what the upstream
// run is.
type inputJSON struct {
	backend.InputView
	Step      string `json:"step,omitempty"`
	Table     string `json:"table,omitempty"`
	Cell      int    `json:"cell,omitempty"`
	Status    string `json:"status,omitempty"`
	FlowRunID string `json:"flow_run_id,omitempty"`
}

// showInputs is `show tk-… --inputs`: the upstream runs, and the run
// directories its command names, as fixed at submit.
func showInputs(cmd *cobra.Command, be backend.Backend, ref string) error {
	ctx := cmd.Context()
	v, err := be.GetTask(ctx, ref)
	if err != nil {
		return err
	}
	x, ok := be.(backend.Experimenter)
	if !ok {
		return fmt.Errorf("this backend does not record what runs read")
	}
	ins, err := x.RunInputs(ctx, v.ID)
	if err != nil {
		return err
	}
	// Most upstreams are in the same flow run: one read covers them.
	known := map[string]backend.TaskView{}
	if d, err := be.GetFlowRun(ctx, v.FlowRunID); err == nil {
		for _, t := range d.Tasks {
			known[t.ID] = t
		}
	}
	out := make([]inputJSON, 0, len(ins))
	for _, in := range ins {
		j := inputJSON{InputView: in}
		if in.Upstream != "" {
			u, ok := known[in.Upstream]
			if !ok {
				if got, err := be.GetTask(ctx, in.Upstream); err == nil {
					u = *got
				}
			}
			j.Step, j.Table, j.Cell, j.Status, j.FlowRunID = u.Step, u.Table, u.Cell, u.Status, u.FlowRunID
		}
		out = append(out, j)
	}
	if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
		printJSON(map[string]any{"id": v.ID, "inputs": out})
		return nil
	}
	printInputs(os.Stdout, v, out)
	return nil
}

func printInputs(w io.Writer, v *backend.TaskView, ins []inputJSON) {
	place := "in no table"
	if v.Cell > 0 {
		place = cellRange([]backend.TaskView{*v})
	}
	fmt.Fprintf(w, "%s  %s · %s · %s · %s\n", utils.IDColor(v.ID), v.Step, place, v.FlowRunID, runStatus(v.Status, v.StatusSource, v.Provisional))
	if len(ins) == 0 {
		fmt.Fprintln(w, "reads no other run")
		return
	}
	rows := [][]string{{"HOW", "RUN", "STEP", "CELL", "FROM", "STATUS", "PATH"}}
	for _, in := range ins {
		what := map[string]string{"read": "reads", "wait": "waits for", "path": "names"}[in.Kind]
		path := in.TaskDir
		if in.Kind == "path" {
			path = in.Path
		}
		cell := ""
		if in.Cell > 0 {
			cell = fmt.Sprintf("%s #%d", in.Table, in.Cell)
		}
		from := in.FlowRunID
		if from == v.FlowRunID {
			from = "same flow run"
		}
		rows = append(rows, []string{what, utils.IDColor(in.Upstream), in.Step, cell, from, utils.StatusColor(in.Status), path})
	}
	_ = printRows(w, "  ", rows)
}

// ── ex- ──

func showTable(cmd *cobra.Command, be backend.Backend, ref string) error {
	v, err := resolveTable(cmd.Context(), be, ref)
	if err != nil {
		return err
	}
	url := dashboard.ExperimentURL(dashboardBase(cmd.Context(), be), v.Project, v.ID)
	if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
		printJSONOr(cmd, struct {
			*backend.ExperimentView
			URL string `json:"url,omitempty"`
		}{v, url}, func() any { return compactTable(v, url) })
		return nil
	}
	printTable(os.Stdout, v)
	printDashboardLink(os.Stdout, url)
	return nil
}

// printTable is the static ablation table (approach/cells-table-columns):
// which cells there are, by the params that differ; what they share is said
// once. No status: that belongs to the flow runs listed below it.
func printTable(w io.Writer, v *backend.ExperimentView) {
	head := fmt.Sprintf("%s  %s · %s/%s · project %s", utils.IDColor(v.ID), v.Name, v.Section, v.Flow, v.Project)
	if len(v.Tags) > 0 {
		head += " · tags " + strings.Join(v.Tags, " ")
	}
	if v.Archived {
		head += " · archived"
	}
	fmt.Fprintln(w, head)
	if v.Description != "" {
		fmt.Fprintln(w, v.Description)
	}
	sets := make([]map[string]any, len(v.Cells))
	for i, c := range v.Cells {
		sets[i] = c.Params
	}
	names := varying(sets)
	fmt.Fprintln(w)
	t := &textTable{w: w}
	fmt.Fprintf(t, "%s\n", strings.Join(append([]string{"CELL"}, names...), "\t"))
	for _, c := range v.Cells {
		id := fmt.Sprintf("#%d", c.Ordinal)
		row := []string{id}
		if id == v.BaselineCell {
			row[0] += " baseline"
		}
		for _, n := range names {
			s := "-"
			if val, ok := c.Params[n]; ok {
				s = shortValue(val)
			}
			row = append(row, s)
		}
		fmt.Fprintf(t, "%s\n", strings.Join(row, "\t"))
	}
	_ = t.Flush()
	if len(v.Cells) > 0 {
		var shared []string
		for k := range v.Cells[0].Params {
			if !slices.Contains(names, k) {
				shared = append(shared, k)
			}
		}
		if len(shared) > 0 {
			sort.Strings(shared)
			fmt.Fprintf(w, "every cell: %s\n", pickParams(v.Cells[0].Params, shared))
		}
	}
	fmt.Fprintln(w, "\nwritten by")
	rows := [][]string{{"", "", "", "", ""}}
	for _, f := range v.FlowRuns {
		shown := ""
		if f.ID == v.SelectedFlowRun {
			shown = "← the table shows this one"
		}
		rows = append(rows, []string{fmt.Sprintf("#%d", f.Seq), utils.IDColor(f.ID), shortTime(f.CreatedAt), strings.Join(strings.Fields(f.Note), " "), shown})
	}
	if len(rows) == 1 {
		fmt.Fprintln(w, "  no flow run (cleaned)")
		return
	}
	rt := &textTable{w: w, indent: "  "}
	for _, r := range dropEmpty(rows)[1:] {
		fmt.Fprintf(rt, "%s\n", strings.Join(r, "\t"))
	}
	_ = rt.Flush()
	if v.SelectedFlowRun == "" {
		fmt.Fprintln(w, "the table shows each cell's latest run")
	}
}

// ── pj- ──

// projectJSON is `show pj-… --json`: the project and its tables.
type projectJSON struct {
	ID          string             `json:"id"`
	ProjectName string             `json:"project_name"`
	WorkingDir  string             `json:"working_dir"`
	Target      string             `json:"target,omitempty"`
	Targets     []string           `json:"targets,omitempty"`
	Command     string             `json:"command,omitempty"`
	SourcePath  string             `json:"source_path,omitempty"`
	Experiments []projectTableJSON `json:"experiments"`
	URL         string             `json:"url,omitempty"`
}

type projectTableJSON struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Flow    string   `json:"flow"`
	Section string   `json:"section"`
	Tags    []string `json:"tags,omitempty"`
}

func showProject(cmd *cobra.Command, be backend.Backend, ref string) error {
	ctx := cmd.Context()
	cfg, err := be.GetProject(ctx, ref)
	if err != nil {
		return err
	}
	var tables []backend.ExperimentView
	if p, ok := be.(*api.Proxy); ok {
		if tables, err = p.ListExperiments(ctx, cfg.ProjectName); err != nil {
			return err
		}
	}
	url := dashboard.ProjectURL(dashboardBase(ctx, be), cfg.ProjectName)
	if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
		printJSONOr(cmd, struct {
			*project.Config
			Experiments []backend.ExperimentView `json:"experiments"`
			URL         string                   `json:"url,omitempty"`
		}{cfg, tables, url}, func() any {
			return compactProject(cfg, tables, url)
		})
		return nil
	}
	w := os.Stdout
	fmt.Fprintf(w, "%s  %s\n", utils.IDColor(cfg.ID), cfg.ProjectName)
	targets := cfg.Target
	for _, t := range cfg.Targets {
		if t != cfg.Target {
			targets += ", " + t
		}
	}
	for _, f := range [][2]string{{"target", strings.TrimPrefix(targets, ", ")}, {"dir", cfg.WorkingDir}, {"file", cfg.SourcePath}, {"command", cfg.CmdTemplate}} {
		if f[1] != "" {
			fmt.Fprintf(w, "%s %s\n", padRight(f[0], 9), strings.Join(strings.Fields(f[1]), " "))
		}
	}
	if len(tables) == 0 {
		fmt.Fprintln(w, "no tables yet")
	} else {
		rows := [][]string{{"TABLE", "NAME", "FLOW", "SECTION", "TAGS"}}
		for _, t := range tables {
			rows = append(rows, []string{utils.IDColor(t.ID), t.Name, t.Flow, t.Section, strings.Join(t.Tags, " ")})
		}
		fmt.Fprintln(w)
		_ = printRows(w, "", rows)
	}
	printDashboardLink(w, url)
	return nil
}

var dashboardCmd = &cobra.Command{
	Use:   "dashboard",
	Short: "Open the dashboard in the browser",
	Long: `Print the dashboard's URL and open it. The page of one flow run, run, table or
draft is linked from 'runq show', 'runq ps' and 'runq draft'. On a machine
without a browser the printed URL is the result.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return withBackend(cmd, func(be backend.Backend) error {
			base := dashboardBase(cmd.Context(), be)
			if base == "" {
				return fmt.Errorf("the runq service is not serving the dashboard UI (check `runq serve status`, or reinstall with the dashboard)")
			}
			fmt.Fprintln(cmd.OutOrStdout(), base)
			return openBrowser(cmd.Context(), cmd.ErrOrStderr(), base)
		})
	},
}

func init() {
	addJSONFlags(showCmd, "output JSON")
	showCmd.Flags().Bool("inputs", false, "with tk-…: the upstream runs and run directories it reads")
	showCmd.Flags().Bool("yaml", false, "with dr-…: its flow file")
	showCmd.Flags().Bool("preview", false, "with dr-…: the submit command and run.sh of its first run")
	showCmd.GroupID = groupDaily
	dashboardCmd.GroupID = groupSetup
	rootCmd.AddCommand(showCmd, dashboardCmd)
}
