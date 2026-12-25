package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/utils"
	"golang.org/x/term"
)

// graphWidth is how wide a run graph may be: the terminal's width, or a
// generous fixed one for a captured stdout.
func graphWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 40 {
		return w - 2
	}
	return 160
}

// printDraft prints what submitting a draft would do: the header, the run
// graph, every step's cells with their decision, the grouping, the checks.
func printDraft(w io.Writer, res *backend.DraftResult, maxWidth int) {
	v := res.Draft
	from := ""
	if v.ParentFR != "" {
		from = " · again from " + v.ParentFR
	}
	fmt.Fprintf(w, "%s rev %d  %s/%s · project %s → %s · %d to run, %d reused%s\n",
		utils.IDColor(v.ID), v.Rev, v.Section, v.Flow, v.Project, v.Target, v.New, v.Reused, from)
	if res.Plan != nil {
		fmt.Fprintln(w)
		for _, l := range drawGraph(planGraph(res.Plan), maxWidth-2) {
			fmt.Fprintln(w, "  "+l)
		}
		fmt.Fprintln(w)
		for _, st := range res.Plan.Steps {
			if st.Kind == flow.KindRun {
				printPlanStep(w, res.Plan, st)
			}
		}
		fmt.Fprintln(w)
		grouping := groupingLines(res)
		for i, l := range grouping {
			fmt.Fprintf(w, "%s %s\n", padRight(firstOnly(i, "jobs"), 9), l)
		}
	}
	printChecks(w, res)
	fmt.Fprintf(w, "%s %s, or when the runq service restarts\n", padRight("expires", 9), time.Unix(v.ExpiresAt, 0).Format("15:04"))
}

func firstOnly(i int, label string) string {
	if i == 0 {
		return label
	}
	return ""
}

// planGraph folds a plan to its steps: one node each, joins included, plus
// one per run the project already had ({{@tk-…}}).
func planGraph(p *flow.Plan) []graphNode {
	var existing, nodes []graphNode
	known := map[string]bool{}
	for _, st := range p.Steps {
		n := graphNode{id: st.Name, label: st.Name, ups: append([]string(nil), st.Upstream...)}
		edges := append([]flow.Edge(nil), st.Members...)
		reused := 0
		for _, key := range st.Runs {
			r := p.Run(key)
			edges = append(edges, r.Upstreams...)
			if r.Decision == flow.DecisionReuse {
				reused++
			}
		}
		switch {
		case st.Kind == flow.KindJoin:
			n.label = "◇ " + st.Name
			edges = joinOnly(p, st)
		default:
			if len(st.Runs) > 1 {
				n.label += fmt.Sprintf(" ×%d", len(st.Runs))
			}
			if reused == len(st.Runs) {
				n.label += " (reused)"
			} else if reused > 0 {
				n.label += fmt.Sprintf(" (%d reused)", reused)
			}
			edges = withoutJoined(p, st, edges)
		}
		for _, e := range edges {
			if e.RunID == "" || slices.Contains(n.ups, e.RunID) {
				continue
			}
			n.ups = append(n.ups, e.RunID)
			if !known[e.RunID] {
				known[e.RunID] = true
				existing = append(existing, graphNode{id: e.RunID, label: e.RunID + " (existing)"})
			}
		}
		nodes = append(nodes, n)
	}
	return append(existing, nodes...)
}

// joinOnly is what a join waits on itself: not what reaches it through
// another join, which is drawn there.
func joinOnly(p *flow.Plan, st *flow.PlanStep) []flow.Edge { return withoutJoined(p, st, st.Members) }

// withoutJoined drops edges to existing runs that a step only has because it
// waits on a join: the drawing shows them on the join.
func withoutJoined(p *flow.Plan, st *flow.PlanStep, edges []flow.Edge) []flow.Edge {
	joined := map[string]bool{}
	for _, up := range st.Upstream {
		if us := p.Step(up); us != nil && us.Kind == flow.KindJoin {
			for _, e := range us.Members {
				if e.RunID != "" {
					joined[e.RunID] = true
				}
			}
		}
	}
	var out []flow.Edge
	for _, e := range edges {
		// a run the step also reads itself keeps its own line
		if joined[e.RunID] && !e.Read {
			continue
		}
		out = append(out, e)
	}
	return out
}

// foldAbove: a step lists its cells one by one up to this many; beyond it,
// cells with the same decision and reason share a line.
const foldAbove = 8

func printPlanStep(w io.Writer, p *flow.Plan, st *flow.PlanStep) {
	var runs []*flow.PlannedRun
	var params []map[string]any
	for _, key := range st.Runs {
		r := p.Run(key)
		runs = append(runs, r)
		params = append(params, r.CellParams)
	}
	names := varying(params)
	head := st.Name
	if st.Into != "" {
		head += " → " + st.Into
		if len(runs) > 1 {
			head += fmt.Sprintf("  (%d cells: %s)", len(runs), shape(params))
		}
	} else if len(runs) > 1 {
		head += fmt.Sprintf("  (%d runs: %s, in no table)", len(runs), shape(params))
	} else {
		head += "  (in no table)"
	}
	fmt.Fprintln(w, head)
	type line struct{ what, which, why string }
	var lines []line
	count := map[line]int{}
	for _, r := range runs {
		l := line{what: "run", why: decisionReason(r)}
		if r.Decision == flow.DecisionReuse {
			l.what = "reuse"
		}
		if len(runs) > foldAbove {
			if count[l]++; count[l] > 1 {
				continue
			}
			lines = append(lines, l)
			continue
		}
		l.which = pickParams(r.CellParams, names)
		if len(r.Reused) > 0 {
			l.why = strings.TrimSpace(strings.Join(r.Reused, " ") + " " + l.why)
		}
		lines = append(lines, l)
	}
	rows := [][]string{{"", "", ""}}
	for _, l := range lines {
		which := l.which
		if n := count[l]; n > 0 {
			which = plural(n, "cell")
		}
		rows = append(rows, []string{l.what, which, l.why})
	}
	t := &textTable{w: w, indent: "  "}
	for _, r := range dropEmpty(rows)[1:] {
		io.WriteString(t, strings.Join(r, "\t")+"\n")
	}
	_ = t.Flush()
	for _, r := range runs { // one rendered command stands for the step
		if r.Decision != flow.DecisionReuse {
			fmt.Fprintf(w, "  %s\n", utils.Dimf("$ %s", strings.Join(strings.Fields(r.Command), " ")))
			break
		}
	}
}

// reasons puts the plan's notes in the CLI's words.
var reasons = map[string]string{
	flow.NoteFailed:          "its last run failed",
	flow.NoteKilled:          "its last run was killed",
	flow.NoteCommandChanged:  "the command changed",
	flow.NoteUpstreamChanged: "it reads other upstream runs than before",
	flow.NoteUpstreamNew:     "an upstream runs anew",
	flow.NoteRerun:           "asked to run again",
	flow.NoteShardGone:       "a shard of its last run was deleted",
	flow.NoteShardChanged:    "the shard count changed",
}

// decisionReason says why a cell runs, or the state of the earlier run that
// stands for it (same command, same upstream runs: that is what reuse means).
func decisionReason(r *flow.PlannedRun) string {
	if r.Decision == flow.DecisionReuse {
		switch r.ReusedStatus {
		case "success":
			return "succeeded"
		case "":
			return ""
		}
		return "still " + r.ReusedStatus
	}
	if r.Note == "" {
		return "not run before"
	}
	why := r.Note
	if s, ok := reasons[r.Note]; ok {
		why = s
	}
	if len(r.Kept) > 0 {
		why += fmt.Sprintf(" · %d of %d shards again", r.Starts(len(r.Kept)), len(r.Kept))
	}
	return why
}

// groupingLines says how the new runs become scheduler jobs.
func groupingLines(res *backend.DraftResult) []string {
	var out []string
	runs, jobs := 0, 0
	most, mostRuns := "", 0 // the step with the most new runs
	for _, st := range res.Plan.Steps {
		shards, pack := max(res.Draft.Shards[st.Name], 1), max(res.Draft.Pack[st.Name], 1)
		fresh, n := 0, 0
		for _, key := range st.Runs {
			if r := res.Plan.Run(key); r.Decision != flow.DecisionReuse {
				fresh++
				n += r.Starts(shards)
			}
		}
		j := (n + pack - 1) / pack
		runs, jobs = runs+n, jobs+j
		if fresh > mostRuns {
			most, mostRuns = st.Name, fresh
		}
		if (shards == 1 && pack == 1) || fresh == 0 {
			continue
		}
		var how []string
		if shards > 1 {
			split := fmt.Sprintf("each split into %d shards", shards)
			if n < fresh*shards {
				split += " (only the missing ones run)"
			}
			how = append(how, split)
		}
		if pack > 1 {
			how = append(how, fmt.Sprintf("%d runs per job", pack))
		}
		out = append(out, fmt.Sprintf("%s: %s → %s in %s", st.Name, strings.Join(how, ", "), plural(n, "run"), plural(j, "job")))
	}
	switch {
	case runs == 0 && res.Draft.ParentFR != "":
		return []string{fmt.Sprintf("none: nothing of %s failed. runq draft --from %s --all runs everything again, --run tk-… one run", res.Draft.ParentFR, res.Draft.ParentFR)}
	case runs == 0:
		return []string{"none: every run is reused"}
	case len(out) == 0:
		out = []string{fmt.Sprintf("%d, one per run", jobs),
			fmt.Sprintf("a run too long for one job: runq draft edit %s --shard %s=4 splits each into 4", res.Draft.ID, most)}
		if mostRuns > 1 {
			out = append(out, fmt.Sprintf("many short runs: --pack %s=%d puts %d in one job", most, min(mostRuns, 4), min(mostRuns, 4)))
		}
		return out
	}
	return append([]string{fmt.Sprintf("%d for %d runs", jobs, runs)}, out...)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// printChecks: what needs attention in full, what passed as a count.
func printChecks(w io.Writer, res *backend.DraftResult) {
	warnings := append([]string(nil), res.Warnings...)
	for _, l := range strings.Split(res.Preview, "\n") {
		if msg, ok := strings.CutPrefix(l, "warning: "); ok { // the lane's own (disk space)
			warnings = append(warnings, msg)
		}
	}
	sort.Strings(warnings)
	count := map[string]int{}
	var attention []preflight.CheckResult
	var skipped []string
	for _, c := range res.Preflight {
		count[c.Status]++
		switch c.Status {
		case "warning":
			attention = append(attention, c)
		case "skipped":
			skipped = append(skipped, c.Name)
		}
	}
	var parts []string
	if n := count["passed"]; n > 0 {
		parts = append(parts, fmt.Sprintf("✓ %d passed", n))
	}
	if n := len(attention) + len(warnings); n > 0 {
		parts = append(parts, fmt.Sprintf("! %d to look at", n))
	}
	if len(skipped) > 0 {
		parts = append(parts, "- not checked: "+strings.Join(skipped, ", "))
	}
	if len(parts) == 0 {
		parts = []string{"nothing to check"}
	}
	fmt.Fprintf(w, "%s %s\n", padRight("checks", 9), strings.Join(parts, " · "))
	for _, m := range warnings {
		fmt.Fprintf(w, "  ! %s\n", m)
	}
	for _, l := range strings.Split(strings.TrimRight(preflight.Format(attention), "\n"), "\n") {
		if l != "" {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
}
