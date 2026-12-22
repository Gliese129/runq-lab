package cli

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/gliese129/runq-lab/internal/api"
	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/utils"
)

// ── names ──
//
// A person remembers what a thing is called, not its id. The commands that
// only read (ps, show, logs) take a flow's, project's or section's name too;
// the ones that change something take ids.

// allFlowRuns lists every flow run there is (the plain list stops at the
// newest 200).
func allFlowRuns(ctx context.Context, be backend.Backend, project string) ([]backend.FlowRunSummary, error) {
	if p, ok := be.(*api.Proxy); ok {
		return p.ListAllFlowRuns(ctx, project)
	}
	return be.ListFlowRuns(ctx, project)
}

// named are the flow runs a name stands for, newest first.
type named struct {
	what string // project | section | flow
	runs []backend.FlowRunSummary
}

// byName finds what a name stands for: a project, flow or section called
// exactly that, else the flows, else the projects with it in their name. runs
// is empty when nothing matches.
func byName(frs []backend.FlowRunSummary, name string) named {
	pick := func(match func(backend.FlowRunSummary) bool) []backend.FlowRunSummary {
		var out []backend.FlowRunSummary
		for _, f := range frs {
			if match(f) {
				out = append(out, f)
			}
		}
		return out
	}
	for _, n := range []named{
		{"project", pick(func(f backend.FlowRunSummary) bool { return strings.EqualFold(f.Project, name) })},
		{"flow", pick(func(f backend.FlowRunSummary) bool { return strings.EqualFold(f.Flow, name) })},
		{"section", pick(func(f backend.FlowRunSummary) bool { return strings.EqualFold(f.Section, name) })},
	} {
		if len(n.runs) > 0 {
			return n
		}
	}
	in := func(s string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(name)) }
	if runs := pick(func(f backend.FlowRunSummary) bool { return in(f.Flow) }); len(runs) > 0 {
		return named{"flow", runs}
	}
	return named{"project", pick(func(f backend.FlowRunSummary) bool { return in(f.Project) })}
}

// latest keeps the newest flow run of each flow.
func (n named) latest() []backend.FlowRunSummary {
	var out []backend.FlowRunSummary
	for _, f := range n.runs {
		if !slices.ContainsFunc(out, func(o backend.FlowRunSummary) bool {
			return o.Project == f.Project && o.Section == f.Section && o.Flow == f.Flow
		}) {
			out = append(out, f)
		}
	}
	return out
}

// noSuchName says that a name matches nothing, with the closest there are.
func noSuchName(ctx context.Context, be backend.Backend, frs []backend.FlowRunSummary, name string) error {
	var names []string
	if projects, err := be.ListProjects(ctx); err == nil {
		for _, p := range projects {
			names = append(names, p.Name)
		}
	}
	for _, f := range frs {
		names = append(names, f.Flow, f.Section)
	}
	msg := fmt.Sprintf("no project, flow or section is called %q", name)
	if like := utils.Closest(name, names, 5); len(like) > 0 {
		return fmt.Errorf("%s; close to it: %s", msg, strings.Join(like, ", "))
	}
	return fmt.Errorf("%s (runq ps lists flow runs, runq project ls projects)", msg)
}

// oneFlowRun turns a name into the latest run of the one flow it stands for;
// with several flows to choose from, the error lists them.
func oneFlowRun(ctx context.Context, be backend.Backend, command, name string) (string, error) {
	frs, err := allFlowRuns(ctx, be, "")
	if err != nil {
		return "", err
	}
	flows := byName(frs, name).latest()
	switch len(flows) {
	case 0:
		return "", noSuchName(ctx, be, frs, name)
	case 1:
		return flows[0].ID, nil
	}
	return "", severalFlows(command, name, flows)
}

func severalFlows(command, name string, flows []backend.FlowRunSummary) error {
	const listed = 10
	var b strings.Builder
	fmt.Fprintf(&b, "%q stands for %d flows; pick one (its latest run):", name, len(flows))
	for _, f := range flows[:min(listed, len(flows))] {
		fmt.Fprintf(&b, "\n  runq %s %s   %s", command, f.ID, flowLabel(f))
	}
	if n := len(flows) - listed; n > 0 {
		fmt.Fprintf(&b, "\n  and %d more: runq ps %q", n, name)
	}
	return fmt.Errorf("%s", b.String())
}

// logRun is the run of a flow run whose log one most likely wants: the only
// one going or failed, else the only one that ran. With several the error
// lists them.
func logRun(d *backend.FlowRunDetail) (string, error) {
	var look, ran []backend.TaskView
	for _, t := range d.Tasks {
		switch t.Status {
		case "running", "failed", "unknown":
			look = append(look, t)
			ran = append(ran, t)
		case "success", "killed":
			ran = append(ran, t)
		}
	}
	if len(look) == 0 {
		look = ran
	}
	switch len(look) {
	case 0:
		return "", fmt.Errorf("no run of %s has started yet (runq ps %s)", d.FlowRun.ID, d.FlowRun.ID)
	case 1:
		return look[0].ID, nil
	}
	const listed = 12
	slices.SortStableFunc(look, func(a, b backend.TaskView) int {
		return cmp.Compare(btoi(a.Status != "failed"), btoi(b.Status != "failed")) // failed first
	})
	params := runParams(d)
	rows := [][]string{}
	for _, t := range look[:min(listed, len(look))] {
		rows = append(rows, []string{"runq logs " + t.ID, t.Status, t.Step, params([]backend.TaskView{t})})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s has %d runs with a log; pick one:\n", d.FlowRun.ID, len(look))
	tt := &textTable{w: &b, indent: "  "}
	for _, r := range rows {
		fmt.Fprintf(tt, "%s\n", strings.Join(r, "\t"))
	}
	_ = tt.Flush()
	if n := len(look) - listed; n > 0 {
		fmt.Fprintf(&b, "  and %d more: runq ps %s", n, d.FlowRun.ID)
	}
	return "", fmt.Errorf("%s", strings.TrimRight(b.String(), "\n"))
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
