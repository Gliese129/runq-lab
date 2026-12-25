package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/dashboard"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/spf13/cobra"
)

// ── runq ps ── the run layer: flow runs, or the runs of one.

var psCmd = &cobra.Command{
	Use:     "ps [fr-… | name]",
	Aliases: []string{"ls"},
	Short:   "What is running and what ended; with fr-…, each of its runs",
	Long: `Without an id, list flow runs, newest first (archived ones are left out). At
a terminal: the ones still going and the latest 20; --all lists every one. A
project's, section's or flow's name (or a part of a flow's) narrows the list.

With a flow run (or a run in it), list its runs: the step, the run id, its status and time, the
upstream runs it still waits on, and the table cell it fills with the params
that tell the cells apart. Pending runs of one step that wait on the same
thing share a line; --all gives each its own.`,
	Example: `  runq ps
  runq ps think-lang           # a project, a section, or a flow's name
  runq ps -p think-lang --json
  runq ps --fresh              # poll the targets that have something running first
  runq ps fr-1a2b
  runq ps fr-1a2b --all --fresh`,
	Args: cobra.MaximumNArgs(1),
	RunE: runPs,
}

func runPs(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool("json")
	return withBackend(cmd, func(be backend.Backend) error {
		ctx := cmd.Context()
		project, _ := cmd.Flags().GetString("project")
		var name string
		if len(args) == 1 {
			switch kindOf(args[0]) {
			case refName:
				name = args[0]
			case refProject:
				if project != "" {
					return fmt.Errorf("name the project once: %s or --project", args[0])
				}
				project = args[0]
			case refDraft:
				return fmt.Errorf("%s is a draft: nothing runs until it is submitted (runq show %s)", args[0], args[0])
			case refTable:
				return psTable(cmd, be, args[0])
			}
		}
		if len(args) == 1 && name == "" && kindOf(args[0]) != refProject {
			ref := args[0]
			if kindOf(ref) == refRun { // the flow run it is in
				v, err := be.GetTask(ctx, ref)
				if err != nil {
					return err
				}
				ref = v.FlowRunID
			}
			for _, f := range []string{"project", "target"} {
				if cmd.Flags().Changed(f) {
					return fmt.Errorf("--%s filters the list of flow runs; runq ps fr-… shows one whole", f)
				}
			}
			d, err := freshFlowRun(cmd, be, ref)
			if err != nil {
				return err
			}
			if jsonOut {
				printJSONOr(cmd, d.Tasks, func() any { return compactRuns(d.Tasks) })
				return nil
			}
			all, _ := cmd.Flags().GetBool("all")
			printRuns(os.Stdout, d, all)
			printDashboardLink(os.Stdout, d.FlowRun.URL)
			return nil
		}
		if project != "" { // an id or prefix works here too
			cfg, err := be.GetProject(ctx, project)
			if err != nil {
				return err
			}
			project = cfg.ProjectName
		}
		all, _ := cmd.Flags().GetBool("all")
		list := be.ListFlowRuns
		if all || name != "" {
			list = func(ctx context.Context, project string) ([]backend.FlowRunSummary, error) {
				return allFlowRuns(ctx, be, project)
			}
		}
		frs, err := freshFlowRuns(cmd, be, func() ([]backend.FlowRunSummary, error) {
			frs, err := list(ctx, project)
			if err != nil || name == "" {
				return frs, err
			}
			n := byName(frs, name)
			if len(n.runs) == 0 {
				if _, err := be.GetProject(ctx, name); err != nil { // a project with nothing run yet is no mistake
					return nil, noSuchName(ctx, be, frs, name)
				}
			}
			return n.runs, nil
		})
		if err != nil {
			return err
		}
		return listFlowRuns(cmd, be, frs, all)
	})
}

// psTable lists the flow runs that wrote a table.
func psTable(cmd *cobra.Command, be backend.Backend, ref string) error {
	v, err := resolveTable(cmd.Context(), be, ref)
	if err != nil {
		return err
	}
	frs, err := allFlowRuns(cmd.Context(), be, v.Project)
	if err != nil {
		return err
	}
	wrote := map[string]bool{}
	for _, f := range v.FlowRuns {
		wrote[f.ID] = true
	}
	return listFlowRuns(cmd, be, slices.DeleteFunc(frs, func(f backend.FlowRunSummary) bool { return !wrote[f.ID] }), true)
}

// recentRuns: a terminal shows what is going and this many of the latest.
const recentRuns = 20

func listFlowRuns(cmd *cobra.Command, be backend.Backend, frs []backend.FlowRunSummary, all bool) error {
	base := dashboardBase(cmd.Context(), be)
	for i := range frs {
		frs[i].URL = dashboard.FlowRunURL(base, frs[i].Project, frs[i].ID)
	}
	if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
		printJSONOr(cmd, frs, func() any { return compactFlowRuns(frs) })
		return nil
	}
	if !stdoutIsTerminal() {
		return printFlowRuns(os.Stdout, frs, 0)
	}
	shown := frs
	if !all {
		shown = nil
		for i, f := range frs {
			if i < recentRuns || store.IsActiveStatus(f.Status) {
				shown = append(shown, f)
			}
		}
	}
	if err := printFlowRuns(os.Stdout, shown, graphWidth()); err != nil {
		return err
	}
	if len(shown) < len(frs) {
		fmt.Println(utils.Dimf("older ones: runq ps --all"))
	}
	return nil
}

// freshFlowRuns lists flow runs. With --fresh, the targets that have live
// ones among them are polled first: -t's, or every target in the list.
func freshFlowRuns(cmd *cobra.Command, be backend.Backend, list func() ([]backend.FlowRunSummary, error)) ([]backend.FlowRunSummary, error) {
	frs, err := list()
	if err != nil {
		return nil, err
	}
	if fresh, _ := cmd.Root().PersistentFlags().GetBool("fresh"); !fresh {
		return frs, nil
	}
	var targets []string
	for _, f := range frs {
		if store.IsActiveStatus(f.Status) && !slices.Contains(targets, f.Target) {
			targets = append(targets, f.Target)
		}
	}
	if len(targets) == 0 {
		fmt.Fprintln(os.Stderr, "--fresh: no listed flow run is still going; nothing to refresh")
		return frs, nil
	}
	sort.Strings(targets)
	if !refreshTargets(cmd, be, targets) {
		return frs, nil
	}
	return list()
}

// freshFlowRun reads one flow run (by id or prefix), re-polled first with
// --fresh, and fills in the page URLs.
func freshFlowRun(cmd *cobra.Command, be backend.Backend, ref string) (*backend.FlowRunDetail, error) {
	ctx := cmd.Context()
	d, err := be.GetFlowRun(ctx, ref)
	if err != nil {
		return nil, err
	}
	if applyFresh(cmd, be, d.FlowRun.ID) {
		if d, err = be.GetFlowRun(ctx, d.FlowRun.ID); err != nil {
			return nil, err
		}
	}
	base := dashboardBase(ctx, be)
	d.FlowRun.URL = dashboard.FlowRunURL(base, d.FlowRun.Project, d.FlowRun.ID)
	for i := range d.Tasks {
		t := &d.Tasks[i]
		t.URL = dashboard.RunURL(base, t.Project, t.FlowRunID, t.ID)
	}
	return d, nil
}

// printFlowRuns is the list of flow runs, a line each. maxWidth > 0 shortens
// names and notes so that a line fits.
func printFlowRuns(w io.Writer, frs []backend.FlowRunSummary, maxWidth int) error {
	if len(frs) == 0 {
		fmt.Fprintln(w, "no flow runs")
		return nil
	}
	// The target is worth a column only when it tells lines apart.
	targets := map[string]bool{}
	for _, f := range frs {
		targets[f.Target] = true
	}
	rows := [][]string{{"FLOW RUN", "FLOW", "STATUS", "RUNS", "SUBMITTED", "PROJECT", "SECTION", "TARGET", "NOTE"}}
	for _, f := range frs {
		status, target := utils.StatusColor(f.Status), ""
		if f.Stale {
			status += utils.Dimf(" (stale)")
		}
		if len(targets) > 1 {
			target = f.Target
		}
		rows = append(rows, []string{utils.IDColor(f.ID), flowLabel(f), status, runsPhrase(f), shortTime(f.CreatedAt),
			f.Project, f.Section, target, strings.Join(strings.Fields(f.Note), " ")})
	}
	if maxWidth > 0 {
		const flow, project, section, note = 1, 5, 6, 8
		for _, least := range []int{44, 24} { // a readable flow name is worth more than the columns after it
			fitRows(rows, maxWidth, []int{note, section, project}, []int{flow, note}, map[int]int{flow: least, note: 16})
		}
	}
	return printRows(w, "", rows)
}

// runsPhrase says how a flow run's runs stand, as the dashboard does:
// "1 running · 1 waiting". Waiting: for an upstream run, not the scheduler.
func runsPhrase(f backend.FlowRunSummary) string {
	waiting := 0
	for _, st := range f.Steps {
		waiting += st.Waiting
	}
	c := f.Tasks
	var parts []string
	for _, p := range []struct {
		n    int
		word string
	}{{c.Running, "running"}, {c.Pending - waiting, "queued"}, {waiting, "waiting"}, {c.Completed, "done"}, {c.Failed - c.Killed, "failed"}, {c.Killed, "killed"}, {c.Unknown, "unknown"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.word))
		}
	}
	return strings.Join(parts, " · ")
}

// flowLabel names one run of a flow: "lang #3".
func flowLabel(f backend.FlowRunSummary) string { return fmt.Sprintf("%s #%d", f.Flow, f.Seq) }

func statusText(f backend.FlowRunSummary) string {
	s := utils.StatusColor(f.Status)
	// Not cancelled, but some of its runs were killed all the same (single
	// cells before the migration, a shared run another flow run's kill
	// stopped): done alone would hide that.
	if f.Status == "done" && f.Tasks.Killed > 0 {
		s += fmt.Sprintf(" (%d killed)", f.Tasks.Killed)
	}
	if f.Stale {
		s += utils.Dimf(" (stale)")
	}
	return s
}

// shortTime is a date a person scans: the year only when it is another one.
func shortTime(unix int64) string {
	if unix == 0 {
		return "-"
	}
	t := time.Unix(unix, 0)
	if t.Year() != time.Now().Year() {
		return t.Format("2006-01-02")
	}
	return t.Format("01-02 15:04")
}

// foldFrom: this many pending runs in a row that would read the same share
// one line.
const foldFrom = 3

// printRuns is the run table of a flow run.
func printRuns(w io.Writer, d *backend.FlowRunDetail, all bool) {
	fmt.Fprintf(w, "%s  %s\n\n", utils.IDColor(d.FlowRun.ID), flowRunLine(d.FlowRun))
	if len(d.Tasks) == 0 {
		fmt.Fprintln(w, "no runs left (cleaned)")
		return
	}
	waits := waitingOn(d)
	paramsOf := runParams(d)
	position := map[string]int{}
	for i, st := range d.Steps {
		position[st.Name] = i
	}
	runs := append([]backend.TaskView(nil), d.Tasks...)
	sort.SliceStable(runs, func(i, j int) bool {
		a, b := runs[i], runs[j]
		if position[a.Step] != position[b.Step] {
			return position[a.Step] < position[b.Step]
		}
		if a.Cell != b.Cell {
			return a.Cell < b.Cell
		}
		return a.ShardIndex < b.ShardIndex
	})
	rows := [][]string{{"STEP", "RUN", "STATUS", "TIME", "AT STEP", "JOB", "WAITS ON", "CELL", "PARAMS"}}
	for i := 0; i < len(runs); {
		t := runs[i]
		n := 1
		for !all && foldable(t) && i+n < len(runs) {
			u := runs[i+n]
			if !foldable(u) || u.Step != t.Step || u.Status != t.Status || u.Role != t.Role || waits[u.ID] != waits[t.ID] || u.Table != t.Table {
				break
			}
			n++
		}
		if n < foldFrom {
			n = 1
		}
		group := runs[i : i+n]
		i += n
		id := utils.IDColor(t.ID)
		params := paramsOf(group)
		if n > 1 {
			id = fmt.Sprintf("%d runs", n)
		}
		status := runStatus(t.Status, t.StatusSource, t.Provisional)
		if t.KillRequested {
			status += utils.Dimf(" (kill asked)")
		}
		if t.Role == "reused" {
			status += utils.Dimf(" (reused)")
		}
		step := ""
		if t.CurrentStep != nil {
			step = fmt.Sprint(*t.CurrentStep)
		}
		rows = append(rows, []string{t.Step, id, status, runTime(t), step, jobText(group), waits[t.ID], cellRange(group), params})
	}
	_ = printRows(w, "", rows)
	printRunFailures(w, runs, waits)
}

func runStatus(status, source string, provisional bool) string {
	label := utils.StatusColor(status)
	if source == "inferred" {
		label += utils.Dimf(" (inferred)")
	}
	if provisional {
		label += utils.Dimf(" (provisional)")
	}
	return label
}

// foldable: a run that has nothing of its own to show yet (a scheduler job
// id alone is not news: held jobs have one).
func foldable(t backend.TaskView) bool {
	return t.Status == "pending" && !t.KillRequested && (t.FailureDetail == "" || isWaiting(t))
}

// isWaiting: the executor notes on a pending run that it holds it for an
// upstream; the WAITS ON column already says so.
func isWaiting(t backend.TaskView) bool { return strings.HasPrefix(t.FailureDetail, "等 runq：") }

func flowRunLine(f backend.FlowRunSummary) string {
	s := fmt.Sprintf("%s/%s · project %s → %s · %s", f.Section, flowLabel(f), f.Project, f.Target, statusText(f))
	if f.Note != "" {
		s += " · " + strings.Join(strings.Fields(f.Note), " ")
	}
	return s
}

// waitingOn says, per run, which upstream runs are not through yet, folded
// by step ("votes", "train ×2"); a failed or killed upstream is named as
// such, since the run will not start.
func waitingOn(d *backend.FlowRunDetail) map[string]string {
	byID := map[string]backend.TaskView{}
	perStep := map[string]int{}
	for _, t := range d.Tasks {
		byID[t.ID] = t
		perStep[t.Step]++
	}
	out := map[string]string{}
	ups := map[string][]string{}
	for _, e := range d.Edges {
		ups[e.Run] = append(ups[e.Run], e.Upstream)
	}
	for _, t := range d.Tasks {
		if t.Status != "pending" && t.Status != "submitting" {
			continue
		}
		type key struct{ step, bad string }
		count := map[key]int{}
		first := map[key]string{}
		var order []key
		for _, id := range ups[t.ID] {
			u, ok := byID[id]
			if !ok { // a run of another flow run: it was there before
				continue
			}
			k := key{step: u.Step}
			switch u.Status {
			case "success":
				continue
			case "failed", "killed":
				k.bad = u.Status
			}
			if count[k]++; count[k] == 1 {
				order = append(order, k)
				first[k] = id
			}
		}
		var parts []string
		for _, k := range order {
			s := k.step
			if n := count[k]; n > 1 {
				s += fmt.Sprintf(" ×%d", n)
			} else if perStep[k.step] > 1 {
				s += " " + first[k]
			}
			if k.bad != "" {
				s += " (" + k.bad + ")"
			}
			parts = append(parts, s)
		}
		out[t.ID] = strings.Join(parts, ", ")
	}
	return out
}

// runParams returns what tells a group of runs apart within their step: a
// run's varying params, or for several runs the names that vary.
func runParams(d *backend.FlowRunDetail) func([]backend.TaskView) string {
	sets := map[string][]map[string]any{}
	for _, t := range d.Tasks {
		sets[t.Step] = append(sets[t.Step], t.Params)
	}
	names := map[string][]string{}
	for step, s := range sets {
		names[step] = withoutRunDirs(varying(s), s)
	}
	return func(group []backend.TaskView) string {
		t := group[0]
		out := pickParams(t.Params, names[t.Step])
		if len(group) > 1 {
			// what they share is worth saying, what differs is named
			var inGroup []map[string]any
			for _, g := range group {
				inGroup = append(inGroup, g.Params)
			}
			differ := varying(inGroup)
			var same []string
			for _, n := range names[t.Step] {
				if !slices.Contains(differ, n) {
					same = append(same, n)
				}
			}
			out = pickParams(t.Params, same)
			if by := withoutRunDirs(differ, inGroup); len(by) > 0 {
				out = strings.TrimSpace(out + " by " + strings.Join(by, " × "))
			}
		}
		if t.ShardCount > 1 && len(group) == 1 {
			out = strings.TrimSpace(out + fmt.Sprintf(" shard %d/%d", t.ShardIndex+1, t.ShardCount))
		}
		return out
	}
}

// cellRange places runs in their table: "训练 #1 v2", "评测 #1–6".
func cellRange(group []backend.TaskView) string {
	t := group[0]
	if t.Cell == 0 {
		return ""
	}
	last := group[len(group)-1].Cell
	if last != t.Cell {
		return fmt.Sprintf("%s #%d–%d", t.Table, t.Cell, last)
	}
	s := fmt.Sprintf("%s #%d", t.Table, t.Cell)
	if t.Version > 1 {
		s += fmt.Sprintf(" v%d", t.Version)
	}
	return s
}

func runTime(t backend.TaskView) string {
	if t.ElapsedSec == nil {
		return ""
	}
	s := humanSeconds(*t.ElapsedSec)
	if t.TimeEstimated {
		s = "≈" + s
	}
	return s
}

// humanSeconds is a duration at reading precision: 42s, 12m, 4h12m, 2d3h.
func humanSeconds(sec float64) string {
	s := int64(sec + 0.5)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	case s < 86400:
		return fmt.Sprintf("%dh%02dm", s/3600, s%3600/60)
	}
	return fmt.Sprintf("%dd%dh", s/86400, s%86400/3600)
}

// jobText is the scheduler's side: the job id (first–last for a folded
// group) and the scheduler's own state word.
func jobText(group []backend.TaskView) string {
	t := group[0]
	if last := group[len(group)-1].ExternalID; last != t.ExternalID {
		if t.ExternalID == "" || last == "" {
			return ""
		}
		return t.ExternalID + "–" + last
	}
	if t.ExternalID == "" {
		return ""
	}
	if t.NativeState != "" && t.NativeState != "unknown" && !store.IsTerminalTaskStatus(t.Status) {
		return t.ExternalID + " " + t.NativeState
	}
	return t.ExternalID
}

// printRunFailures lists, under the table, the runs that left evidence of
// why they did not run or stopped: a qsub rejection is readable here without
// opening the service's log. The headline says what the status means; the
// evidence is verbatim.
func printRunFailures(w io.Writer, runs []backend.TaskView, waits map[string]string) {
	const previewLines = 3
	// runs of a step that stopped for the same reason (an upstream failed)
	// are told once
	same := map[string]int{}
	key := func(t backend.TaskView) string { return t.Step + "\x00" + t.Status + "\x00" + t.FailureDetail }
	for _, t := range runs {
		same[key(t)]++
	}
	for _, t := range runs {
		if t.FailureDetail == "" || isWaiting(t) || (t.Status == "pending" && waits[t.ID] != "") || same[key(t)] == 0 {
			continue
		}
		who := utils.IDColor(t.ID) + " " + t.Step
		if n := same[key(t)]; n > 1 {
			who += fmt.Sprintf(" and %d more", n-1)
		}
		same[key(t)] = 0
		headline := "failed before running:"
		switch {
		case t.Status == "pending":
			headline = "not accepted yet, retrying; the last error:"
		case t.Status == "unknown":
			headline = "submitted, outcome unknown until the next sync:"
		case t.StartedAt != nil:
			headline = "failed:"
		}
		fmt.Fprintf(w, "\n%s %s\n", who, headline)
		lines := strings.Split(strings.TrimSpace(t.FailureDetail), "\n")
		for i, line := range lines {
			if i >= previewLines {
				fmt.Fprintf(w, "    … (all of it: runq show %s)\n", t.ID)
				break
			}
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
}

func init() {
	addJSONFlags(psCmd, "output JSON (flow runs, or with fr-… its runs)")
	psCmd.Flags().StringP("project", "p", "", "only this project's flow runs (name or pj-…)")
	psCmd.Flags().StringP("target", "t", "", "only flow runs on this target")
	psCmd.Flags().BoolP("all", "a", false, "list every flow run; with fr-…: a line per run, nothing folded")
	psCmd.GroupID = groupDaily
	rootCmd.AddCommand(psCmd)
}
