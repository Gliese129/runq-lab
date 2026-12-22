package remote

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/gliese129/runq-lab/internal/utils"
)

// PreviewFlowRun renders what WOULD be submitted for a flow run's new runs
// — the data location, preflight, the representative run.sh (first run)
// and its submit command — with zero side effects: nothing written,
// nothing persisted, nothing queued.
func (b *Backend) PreviewFlowRun(ctx context.Context, req submitplan.Request, proj *project.Config) (string, submitplan.Plan, error) {
	if req.FlowRunID == "" {
		req.FlowRunID = utils.GenerateFlowRunID()
	}
	root, err := b.WorkspaceRoot(ctx, proj, false)
	if err != nil {
		return "", submitplan.Plan{}, err
	}
	frRoot := path.Join(root, req.FlowRunID)
	deps := b.planDeps()
	deps.Paths = submitplan.Paths{WorkspaceRoot: frRoot, LogRoot: frRoot}
	plan, err := submitplan.Build(ctx, req, proj, deps)
	if err != nil {
		return "", submitplan.Plan{}, err
	}
	b.addShellSyntax(ctx, &plan)
	var s strings.Builder
	for _, w := range b.diskWarnings(ctx, proj, root, len(plan.Tasks)) {
		fmt.Fprintf(&s, "warning: %s\n", w)
	}
	fmt.Fprintf(&s, "data: %s/ (preview id; the flow run gets its own at submit)\n\n", frRoot)
	s.WriteString(preflight.Format(plan.Preflight.Results))
	t := plan.Tasks[0]
	runsh := path.Join(t.TaskDir, runScriptName)
	pack, err := b.previewPacks(req, plan)
	if err != nil {
		return "", submitplan.Plan{}, err
	}
	vars, what := submitTemplateVars(t, plan, runsh), fmt.Sprintf("run 1 of %d", len(plan.Tasks))
	if len(pack) > 0 {
		packVars(vars, t, pack)
		what = fmt.Sprintf("runs 1–%d of %d, one scheduler job", len(pack), len(plan.Tasks))
	}
	cmd, err := utils.RenderSubmit(b.Cfg.SubmitTemplate, vars)
	if err != nil {
		return "", submitplan.Plan{}, fmt.Errorf("render submit_template: %w\n%s", err, submitTemplateParamHint)
	}
	fmt.Fprintf(&s, "\n── submit command (%s, step %s) ──\n%s%s\n", what, t.Step, b.envPrelude(plan.Env).Render(), cmd)
	fmt.Fprintf(&s, "\n── run.sh (run 1 of %d) ──\n%s", len(plan.Tasks), b.buildRunScript(t, plan))
	return s.String(), plan, nil
}
