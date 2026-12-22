package remote

import (
	"context"
	"strings"

	"github.com/gliese129/runq-lab/internal/config"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/gliese129/runq-lab/internal/utils"
)

// testJob is a one-step flow run for lane tests: one run per lr value, the
// project's command rendered with each.
type testJob struct {
	Project string
	Name    string
	Command string // default: the project's
	LRs     []any
	Fixed   map[string]any
	Env     map[string]string
}

func (j testJob) request(proj *project.Config, external ...string) (FlowRunRequest, error) {
	frID := utils.GenerateFlowRunID()
	tmpl := j.Command
	if tmpl == "" {
		tmpl = proj.CmdTemplate
	}
	lrs := j.LRs
	if len(lrs) == 0 {
		lrs = []any{0.1}
	}
	name := j.Name
	if name == "" {
		name = "test"
	}
	sub := &store.FlowRunSubmission{ProjectName: proj.ProjectName, FlowName: name,
		FlowRun: store.FlowRun{ID: frID, SpecJSON: "{}"}}
	req := submitplan.Request{FlowRunID: frID, Flow: name, Project: proj.ProjectName}
	rules := flow.Rules{External: proj.ExternalParams(), Flags: proj.FlagParams()}
	for _, n := range external {
		rules.External[n] = true
	}
	for _, lr := range lrs {
		params := flow.Params{"lr": lr}
		for k, v := range j.Fixed {
			params[k] = v
		}
		if !strings.Contains(tmpl, "{{lr}}") && !strings.Contains(tmpl, "{{args}}") {
			delete(params, "lr")
		}
		cmd, err := rules.Render(tmpl, params)
		if err != nil {
			return FlowRunRequest{}, err
		}
		id := utils.GenerateRunID()
		sub.New = append(sub.New, store.NewRun{Run: store.Run{ID: id, Step: "s", CellKey: flow.CellKey(params), Template: tmpl, ShardCount: 1}, Exec: id})
		req.Runs = append(req.Runs, submitplan.RunSpec{RunID: id, Step: "s", Command: cmd, Params: params, Env: j.Env, ShardCount: 1})
	}
	return FlowRunRequest{Submission: sub, Plan: req, SharedParams: j.Fixed, FlowName: name}, nil
}

// prepareJob is PrepareFlowRun for a testJob; it fills the project id the
// store needs and returns the flow run id.
func prepareJob(b *Backend, ctx context.Context, j testJob, proj *project.Config, opts SubmitOpts) (string, []store.Run, error) {
	req, err := j.request(proj, config.HPCTemplateParamRefs(b.Cfg.SubmitTemplate)...)
	if err != nil {
		return "", nil, err
	}
	if proj.ID == "" {
		proj.ID = "pj-" + proj.ProjectName
	}
	req.Submission.ProjectID = proj.ID
	rows, err := b.PrepareFlowRun(ctx, req, proj, opts)
	if err == nil && len(rows) > 0 {
		req.Submission.ProjectID = proj.ID
	}
	return req.Submission.FlowRun.ID, rows, err
}

// previewJob is PreviewFlowRun for a testJob.
func previewJob(b *Backend, ctx context.Context, j testJob, proj *project.Config) (string, submitplan.Plan, error) {
	req, err := j.request(proj, config.HPCTemplateParamRefs(b.Cfg.SubmitTemplate)...)
	if err != nil {
		return "", submitplan.Plan{}, err
	}
	return b.PreviewFlowRun(ctx, req.Plan, proj)
}
