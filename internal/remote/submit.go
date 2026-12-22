package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/gliese129/runq-lab/internal/workspace"
)

// SubmitOpts carries per-call submit options.
type SubmitOpts struct {
	// Preflight, when non-nil, receives the (warning-only) preflight report.
	Preflight *preflight.Report
}

// FlowRunRequest is one flow run to prepare: the store submission (flow,
// tables, steps, the new runs' identity fields, reused members, inputs),
// the new runs to plan, and the flow's shared params (setup_command).
type FlowRunRequest struct {
	Submission   *store.FlowRunSubmission
	Plan         submitplan.Request
	SharedParams map[string]any
	FlowName     string // the 0-<name> marker of the flow run directory
}

// Submit compiles the job into a Plan (shared kernel), then for each task:
// writes the workspace, generates run.sh, runs the submit template, extracts
// the external id, and persists the task row. The proj must already be resolved
// by the caller (from the HPC registry or a project file).
//
// Persistence order: job row first, then each task row after a successful
// submit. Unlike the daemon there is no atomic all-or-nothing — sbatch is an
// external side effect, so a mid-batch failure leaves the already-submitted
// tasks recorded and returns how many made it.
// renderSubmitCmd renders the submit template for one task. Task params are
// facts of the task — exposed as {{param.*}} so per-task scheduler knobs
// (walltime, queue, job name) can live in the sweep.
func renderSubmitCmd(tmpl string, t submitplan.PlannedTask, plan submitplan.Plan, runsh string) (string, error) {
	return utils.RenderSubmit(tmpl, submitTemplateVars(t, plan, runsh))
}

func submitTemplateVars(t submitplan.PlannedTask, plan submitplan.Plan, runsh string) map[string]string {
	vars := map[string]string{
		"run_sh":      runsh,
		"gpus":        strconv.Itoa(t.GPUsNeeded),
		"timeout":     strconv.Itoa(t.Timeout),
		"job_id":      plan.FlowRunID,
		"flow_run_id": plan.FlowRunID,
		"run_id":      t.TaskID,
		"step":        t.Step,
		"task_id":     t.TaskID,
		"task_dir":    t.TaskDir,
		"name":        t.Name,
		"project":     plan.Project,
		"log_path":    t.LogPath,
		// {{deps}} only lives in [[...]] segments: empty drops the segment.
		// Launch fills the real job ids into submit.deps.cmd (deps.go).
		utils.DepsVar: "",
	}
	for name, value := range t.Params {
		if value == nil {
			vars["param."+name] = "" // YAML null counts as unset for [[...]] segments
			continue
		}
		vars["param."+name] = fmt.Sprintf("%v", value)
	}
	return vars
}

// envPrelude assembles this lane's execution environment through THE
// single injection point (utils.EnvPrelude, Codex r2 #2): env_setup, the
// resolved HOME, the ambient .env and the merged env. run.sh, the
// preflight probe, setup_command and the SUBMIT COMMAND all render
// through this — a cluster whose qsub/sbatch comes from `module load`
// (env_setup) gets it on every surface, and export-then-command ordering
// means $TSUBAME_GROUP-style references in submit_template resolve from
// project config, not from whatever the login shell happens to export.
func (b *Backend) envPrelude(env map[string]string) utils.EnvPrelude {
	home, _ := b.homeDirCached() // "" on failure: prelude omits the export
	return utils.EnvPrelude{
		Home:     home,
		EnvSetup: b.Cfg.EnvSetup,
		EnvFile:  env["RUNQ_ENV_FILE"],
		Env:      env,
	}
}

// printPreflight prints the three-state report (one line per check) so
// skipped checks stay visible — "didn't check" must look different from
// "checked and passed".
func printPreflight(r preflight.Report) {
	fmt.Print(preflight.Format(r.Results))
}

// Prepare does everything up to (but NOT including) the external submission:
// plan, validate, one-shot setup, workspace files, run.sh, submit.cmd, then
// one atomic job+tasks ledger transaction. The returned rows are ready
// to be queued; the actual submission happens per task in Launcher.Launch.
//
// planDeps assembles the submitplan.Deps fields that Prepare and Preview
// MUST agree on (RQ-65 retest #1: preview forgot PreflightFS and checked
// TSUBAME paths on the Mac). Callers add only their true differences:
// JobID and Paths (real root vs placeholder).
//
// Checks run against the TARGET: paths/script via its FS, probes on its
// login node. The scope label is the honest caveat that the login-node
// env may still differ from compute nodes.
func (b *Backend) planDeps() submitplan.Deps {
	return submitplan.Deps{
		IDGen:                 utils.GenerateRunID,
		PreflightDisableLocal: b.Cfg.PreflightLocal != nil && !*b.Cfg.PreflightLocal,
		PreflightScope:        fmt.Sprintf("on %s login node", b.Cfg.Name),
		PreflightFS:           b.FS,
		PreflightEnvSetup:     b.Cfg.EnvSetup,
		SchedulerParams:       config.HPCTemplateParamRefs(b.Cfg.SubmitTemplate),
		DashboardBase:         dashboardBase(b.StorageCfg),
	}
}

// dashboardBase is the dashboard URL runq serves, or "" when it serves none.
func dashboardBase(cfg *config.GlobalConfig) string {
	// Same rule as the service: no dashboard block = on, at 127.0.0.1:8077.
	if cfg == nil || cfg.Dashboard != nil && !cfg.Dashboard.Enabled {
		return ""
	}
	listen := "127.0.0.1:8077"
	if cfg.Dashboard != nil && cfg.Dashboard.Listen != "" {
		listen = cfg.Dashboard.Listen
	}
	return utils.DashboardBase(listen)
}

// WorkspaceRoot is THE single decision point for where this target puts a
// project's data (storage contract): <data_path>/<pj…>/ when the target sets
// data_path, else <working_dir>/.runq/<pj…>/. Both are paths on the TARGET's
// filesystem, composed as POSIX and materialized via b.FS. The global
// data_path is a legacy fallback for local targets only. Prepare (real
// submit) and preview ALL call this — preview computing its own root is how
// dry-run ends up confirming a path the submit never uses.
//
// materialize=false is the read-only twin (preview): same branch, nothing
// created. materialize=true creates the directory, its 0-<name> marker and,
// for data_path roots, a <working_dir>/.runq/<pj…> convenience link.
func (b *Backend) WorkspaceRoot(ctx context.Context, proj *project.Config, materialize bool) (string, error) {
	id := proj.ID
	if id == "" {
		id = proj.ProjectName // unregistered config (tests, legacy callers)
	}
	root := b.Cfg.StorageRoot()
	if root == "" && b.Cfg.SSH == nil && b.StorageCfg != nil {
		root = b.StorageCfg.DataPath
	}
	linked := root != ""
	if root == "" {
		root = path.Join(proj.WorkingDir, ".runq")
	}
	projRoot := path.Join(root, id)
	if !materialize {
		return projRoot, nil
	}
	if err := b.FS.MkdirAll(projRoot, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", projRoot, err)
	}
	_ = workspace.WriteMarker(ctx, b.FS, projRoot, proj.ProjectName)
	if linked && proj.WorkingDir != "" {
		link := path.Join(proj.WorkingDir, ".runq", id)
		script := "mkdir -p " + utils.ShellQuote(path.Dir(link)) + " && { test -e " + utils.ShellQuote(link) + " -a ! -L " + utils.ShellQuote(link) + " || ln -sfn " + utils.ShellQuote(projRoot) + " " + utils.ShellQuote(link) + "; }"
		_, _, _, _ = b.FS.Exec(ctx, "sh", "-c", script)
	}
	return projRoot, nil
}

// FlowRunRoot is where a flow run's run directories live on this target:
// <project root>/<fr-…>.
func (b *Backend) FlowRunRoot(ctx context.Context, proj *project.Config, flowRunID string, materialize bool) (string, error) {
	root, err := b.WorkspaceRoot(ctx, proj, materialize)
	if err != nil {
		return "", err
	}
	return path.Join(root, flowRunID), nil
}

// PrepareFlowRun does everything up to (but NOT including) the external
// submission: plan, validate, one-shot setup, run directories, run.sh,
// submit.cmd, then one atomic store transaction for the flow run. The
// returned rows are the new runs, ready to be queued; the submission
// itself happens per run in Launcher.Launch.
func (b *Backend) PrepareFlowRun(ctx context.Context, req FlowRunRequest, proj *project.Config, opts SubmitOpts) ([]store.Run, error) {
	reg := project.NewRegistry(b.Store.DB()).WithFSRouter(func(target string) rfs.FS {
		if target == b.Cfg.Name {
			return b.FS
		}
		return nil
	})
	if _, gerr := reg.Get(ctx, proj.ProjectName); gerr != nil {
		if aerr := reg.Add(ctx, *proj); aerr != nil {
			return nil, fmt.Errorf("register project %q: %w", proj.ProjectName, aerr)
		}
	}
	if proj.ID == "" {
		if got, gerr := reg.GetCached(ctx, proj.ProjectName); gerr == nil {
			proj.ID = got.ID
		}
	}
	if err := reg.RequireSubmittable(ctx, proj.ProjectName); err != nil {
		return nil, err
	}
	sub := req.Submission
	frID := sub.FlowRun.ID
	frRoot, err := b.FlowRunRoot(ctx, proj, frID, false)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	deps := b.planDeps()
	deps.Paths = submitplan.Paths{WorkspaceRoot: frRoot, LogRoot: frRoot}
	plan, err := submitplan.Build(ctx, req.Plan, proj, deps)
	if err != nil {
		return nil, err
	}
	b.addShellSyntax(ctx, &plan)
	printPreflight(plan.Preflight)
	if opts.Preflight != nil {
		*opts.Preflight = plan.Preflight
	}
	exec, err := b.submissionExec(ctx, sub, plan.Tasks)
	if err != nil {
		return nil, err
	}
	exs, packs, err := planExec(plan.Tasks, exec)
	if err != nil {
		return nil, err
	}
	if err := checkPacks(b.Cfg, plan.Tasks, packs); err != nil {
		return nil, err
	}
	// Fail fast on the submit template before anything persists.
	if _, err := renderSubmitCmd(b.Cfg.SubmitTemplate, plan.Tasks[0], plan, "<run_sh>"); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, submitTemplateParamHint)
	}
	if err := submitplan.RunSetup(ctx, proj, req.SharedParams, b.FS, b.envPrelude(plan.Env)); err != nil {
		return nil, err
	}
	if _, err := b.FlowRunRoot(ctx, proj, frID, true); err != nil {
		return nil, fmt.Errorf("prepare workspace root: %w", err)
	}
	if err := b.FS.MkdirAll(frRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create flow run directory: %w", err)
	}
	_ = workspace.WriteMarker(ctx, b.FS, frRoot, req.FlowName)

	now := time.Now()
	byID := make(map[string]store.Run, len(plan.Tasks))
	var rows []store.Run
	for i, t := range plan.Tasks {
		ex := exs[i]
		if err := workspace.EnsureTaskDirs(ctx, b.FS, t.Env); err != nil {
			return nil, fmt.Errorf("prepare directories for %s: %w", t.TaskID, err)
		}
		if err := workspace.WriteFS(b.FS, t.TaskDir, t.Params, plan.Wandb, plan.Name); err != nil {
			return nil, fmt.Errorf("prepare workspace for %s: %w", t.TaskID, err)
		}
		runsh := path.Join(t.TaskDir, runScriptName)
		if err := b.FS.WriteFile(runsh, []byte(b.buildRunScriptWith(t, plan, ex)), 0o755); err != nil {
			return nil, fmt.Errorf("write run.sh for %s: %w", t.TaskID, err)
		}
		var renderedParams []string
		if ex.Pack == nil || ex.Pack.Leader { // a pack's other runs ride on its leader's job
			var members []submitplan.PlannedTask
			if ex.Pack != nil {
				for _, j := range packs[ex.Pack.ID] {
					members = append(members, plan.Tasks[j])
				}
			}
			if renderedParams, err = b.writeSubmitCmds(t, plan, runsh, ex, members, exs, packs); err != nil {
				return nil, err
			}
		}
		row := planToRun(t, plan, now, b.Cfg.Name, b.generation())
		row.Location = b.Location
		row.MaxInflightExempt = slices.ContainsFunc(b.Cfg.MaxInflightExemptParams, func(param string) bool {
			return slices.Contains(renderedParams, param)
		})
		byID[row.ID] = row
	}
	// One scheduler job has one name and one slot policy: its leader's.
	for _, members := range packs {
		lead := byID[plan.Tasks[members[0]].TaskID]
		for _, j := range members {
			row := byID[plan.Tasks[j].TaskID]
			row.SchedName = packName(plan.Tasks[members[0]], len(members))
			row.MaxInflightExempt = lead.MaxInflightExempt
			byID[row.ID] = row
		}
	}
	// Merge the execution fields into the submission's runs (which carry
	// the identity: step, cell key, template, shard, table).
	for i := range sub.New {
		r := &sub.New[i].Run
		exec, ok := byID[r.ID]
		if !ok {
			return nil, fmt.Errorf("run %s was not planned", r.ID)
		}
		exec.Step, exec.CellKey, exec.Template = r.Step, r.CellKey, r.Template
		exec.ShardIndex, exec.ShardCount, exec.SchedJobID = r.ShardIndex, r.ShardCount, r.SchedJobID
		*r = exec
	}
	if err := b.Store.InsertFlowRun(ctx, sub); err != nil {
		return nil, fmt.Errorf("persist flow run %s: %w", frID, err)
	}
	for _, nr := range sub.New {
		rows = append(rows, nr.Run)
	}
	return rows, nil
}

// writeSubmitCmds renders and persists a run's submit commands: submit.cmd,
// which the launcher replays verbatim so retries re-run exactly what was
// validated here, and, when the target's scheduler can hold the run for its
// upstreams, submit.deps.cmd with the job ids left for Launch. A pack leader
// submits pack.sh, which runs every member in order. 0o600: commands may
// embed env values.
func (b *Backend) writeSubmitCmds(t submitplan.PlannedTask, plan submitplan.Plan, runsh string, ex RunExec,
	members []submitplan.PlannedTask, exs []RunExec, packs map[string][]int) ([]string, error) {
	vars := submitTemplateVars(t, plan, runsh)
	ups := ex.Upstreams
	if len(members) > 0 {
		memberRunSh := make([]string, len(members))
		memberIDs := make([]string, len(members))
		memberUps := map[string][]Upstream{}
		for i, m := range members {
			memberRunSh[i] = path.Join(m.TaskDir, runScriptName)
			memberIDs[i] = m.TaskID
		}
		for _, j := range packs[ex.Pack.ID] {
			memberUps[plan.Tasks[j].TaskID] = exs[j].Upstreams
		}
		packSh := path.Join(t.TaskDir, packScriptName)
		if err := b.FS.WriteFile(packSh, []byte(packScript(memberRunSh)), 0o755); err != nil {
			return nil, fmt.Errorf("write %s for %s: %w", packScriptName, t.TaskID, err)
		}
		packVars(vars, t, members)
		ups = packUpstreams(memberIDs, memberUps)
	}
	prelude := b.envPrelude(plan.Env).Render()
	cmd, renderedParams, err := utils.RenderSubmitWithParams(b.Cfg.SubmitTemplate, vars)
	if err != nil {
		return nil, fmt.Errorf("render submit_template for %s: %w", t.TaskID, err)
	}
	if err := b.FS.WriteFile(path.Join(t.TaskDir, submitCmdFileName), []byte(prelude+cmd), 0o600); err != nil {
		return nil, fmt.Errorf("write submit.cmd for %s: %w", t.TaskID, err)
	}
	if len(ups) > 0 && b.Cfg.SupportsDeps() {
		vars[utils.DepsVar] = depsToken
		depsCmd, err := utils.RenderSubmit(b.Cfg.SubmitTemplate, vars)
		if err != nil {
			return nil, fmt.Errorf("render submit_template with dependencies for %s: %w", t.TaskID, err)
		}
		if err := b.FS.WriteFile(path.Join(t.TaskDir, submitDepsCmdFileName), []byte(prelude+depsCmd), 0o600); err != nil {
			return nil, fmt.Errorf("write %s for %s: %w", submitDepsCmdFileName, t.TaskID, err)
		}
	}
	return renderedParams, nil
}

// planExec asks exec for every run's RunExec and groups packs (pack id →
// member indexes, in plan order). Each pack needs exactly one leader, its
// first run: that is the one the launcher looks for.
func planExec(tasks []submitplan.PlannedTask, exec func(submitplan.PlannedTask) RunExec) ([]RunExec, map[string][]int, error) {
	exs := make([]RunExec, len(tasks))
	packs := map[string][]int{}
	if exec == nil {
		return exs, packs, nil
	}
	for i, t := range tasks {
		exs[i] = exec(t)
		if p := exs[i].Pack; p != nil {
			if p.Leader != (len(packs[p.ID]) == 0) {
				return nil, nil, fmt.Errorf("pack %s: its first run must be its leader", p.ID)
			}
			packs[p.ID] = append(packs[p.ID], i)
		}
	}
	return exs, packs, nil
}

// packVars turns a leader's submit variables into its pack's.
func packVars(vars map[string]string, lead submitplan.PlannedTask, members []submitplan.PlannedTask) {
	vars["run_sh"] = path.Join(lead.TaskDir, packScriptName)
	vars["name"] = packName(lead, len(members))
	vars["timeout"] = strconv.Itoa(packTimeout(members))
}

// packName is the scheduler job name of a pack of n runs led by t.
func packName(t submitplan.PlannedTask, n int) string { return fmt.Sprintf("%s-pack%d", t.Name, n) }

// homeDirCached resolves the login node's absolute $HOME once per lane
// (RQ-76 ①). Resolution happens where sshd sets HOME correctly; the value
// is then baked into run.sh so the COMPUTE node — whose scheduler may
// strip the environment (--export=NONE) — still expands `~` right.
// Failure is remembered and non-fatal: run.sh simply skips the export
// (most schedulers do pass HOME; restoration is belt and suspenders).
func (b *Backend) homeDirCached() (string, error) {
	b.homeOnce.Do(func() {
		fsys := b.FS
		if fsys == nil {
			fsys = rfs.NewLocalFS() // tests / legacy local lanes
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		stdout, stderr, code, err := fsys.Exec(ctx, "sh", "-c", `printf %s "$HOME"`)
		if err != nil {
			b.homeErr = err
			return
		}
		if code != 0 {
			b.homeErr = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(string(stderr)))
			return
		}
		home := strings.TrimSpace(string(stdout))
		if !strings.HasPrefix(home, "/") {
			b.homeErr = fmt.Errorf("resolved HOME %q is not absolute", home)
			return
		}
		b.homeDir = home
	})
	return b.homeDir, b.homeErr
}

// buildRunScript assembles the wrapper script. The script SKELETON is glue; the
// security-sensitive part — escaping every env value — is delegated to
// utils.ShellQuote. The user's command (t.Command, already env-activation
// wrapped by the kernel) is embedded verbatim, exactly as the daemon would exec
// it.
func (b *Backend) buildRunScript(t submitplan.PlannedTask, plan submitplan.Plan) string {
	return b.buildRunScriptWith(t, plan, RunExec{})
}

// buildRunScriptWith is buildRunScript for a run with upstreams, a shard or
// a place in a pack (RunExec).
func (b *Backend) buildRunScriptWith(t submitplan.PlannedTask, plan submitplan.Plan, ex RunExec) string {
	env := workspace.TaskEnv(workspace.Identity{
		TaskID: t.TaskID, JobID: plan.FlowRunID, ExperimentID: t.Env["RUNQ_EXPERIMENT_ID"], Project: plan.Project, TaskDir: t.TaskDir,
		SweepKeys: plan.SweepKeys, JobName: plan.Name, WandbConfigured: plan.Wandb != nil,
	}, t.Env, t.WorkingDir)
	// A runqd-backed target injects RUNQ_SOCKET_PATH into the child process, so
	// its SDK calls should use that machine daemon. Traditional HPC schedulers
	// have no daemon on the compute node and retain the explicit no-daemon mode.
	if b.Cfg == nil || b.Cfg.Scheduler != "runq" {
		env["RUNQ_NO_DAEMON"] = "1"
	}
	// Done-marker dir: enables O(1) completion detection (one readdir instead
	// of N status.json reads). Only baked in when the target has a workspace
	// root; without it the daemon falls back to probe-only reconcile.
	if dir := b.doneDir(); dir != "" {
		env["RUNQ_DONE_DIR"] = dir
	}
	// runq binary on the target (absolute — batch environments have minimal
	// PATH): enables compute-node work at task end, currently the metrics
	// pyramid build. Absent = the step is skipped, everything else works.
	if b.Cfg.RunqBin != "" {
		env["RUNQ_BIN"] = b.Cfg.RunqBin
	}
	// A shard reads which slice of its cell it is from the environment.
	if ex.Shard != nil {
		env["RUNQ_SHARD"] = strconv.Itoa(ex.Shard.Index)
		env["RUNQ_NUM_SHARDS"] = strconv.Itoa(ex.Shard.Count)
	}

	var s strings.Builder
	s.WriteString("#!/bin/sh\n")
	s.WriteString("# Generated by runq hpc. Do not edit.\n")
	// Ambient env file: sourced FIRST, so the explicit exports below win
	// (precedence: .env < project/override env). Values are resolved on the
	// compute node at start time — never copied into this script.
	// runq owns log placement: all task output goes to the DB's log_path,
	// so `runq logs` / the dashboard work regardless of how the user's
	// submit_template routes -o/-e (those keep only scheduler-level noise).
	fmt.Fprintf(&s, "exec >> %s 2>&1\n", utils.ShellQuote(t.LogPath))
	// THE environment (utils.EnvPrelude — same injection point as the
	// preflight probe, setup_command and the submit command): HOME
	// restored from the login node (RQ-76 ①: batch shells may strip it;
	// with an absolute HOME exported first every `~` in env_setup / user
	// code expands natively), then env_setup, then the ambient .env, then
	// the explicit exports which must win. Placed after the log redirect
	// so env_setup output lands in the task log.
	fmt.Fprintf(&s, "STATUS_FILE=%s\n", utils.ShellQuote(path.Join(t.TaskDir, statusFileName)))
	for _, key := range []string{"RUNQ_DONE_DIR", "RUNQ_TASK_ID", "RUNQ_TASK_DIR"} {
		if env[key] != "" {
			fmt.Fprintf(&s, "export %s=%s\n", key, utils.ShellQuote(env[key]))
		}
	}
	s.WriteString(`_RUNQ_WRAPPER_START=$(date +%s)
_RUNQ_EXEC_START=0
_RUNQ_EXEC_FINISH=0
_RUNQ_ACTIVITY_PID=
_RUNQ_DETAIL=
_runq_status() {
 printf '{"time_version":1,"status":"%s","exit_code":%s,"wrapper_started_at":%s,"execution_started_at":%s,"execution_finished_at":%s,"started_at":%s,"finished_at":%s,"failure_detail":"%s"}\n' "$1" "$2" "$_RUNQ_WRAPPER_START" "$_RUNQ_EXEC_START" "$_RUNQ_EXEC_FINISH" "$_RUNQ_EXEC_START" "$3" "$_RUNQ_DETAIL" > "$STATUS_FILE.tmp" && mv "$STATUS_FILE.tmp" "$STATUS_FILE"
}
_runq_done() { if [ -n "$RUNQ_DONE_DIR" ]; then mkdir -p "$RUNQ_DONE_DIR" 2>/dev/null; : > "$RUNQ_DONE_DIR/$RUNQ_TASK_ID"; fi; }
_runq_finish() {
 code=$1
 trap - EXIT
 trap '' TERM INT HUP
 [ -z "$_RUNQ_ACTIVITY_PID" ] || kill "$_RUNQ_ACTIVITY_PID" 2>/dev/null || true
 _finish=$(date +%s)
 [ "$_RUNQ_EXEC_START" -eq 0 ] || _RUNQ_EXEC_FINISH=$_finish
 if [ "$code" -eq 0 ]; then _st=success; elif [ "$code" -eq 143 ]; then _st=killed; else _st=failed; fi
 _runq_status "$_st" "$code" "$_finish"
 if [ -n "$RUNQ_BIN" ]; then "$RUNQ_BIN" metrics-index build --task-dir "$RUNQ_TASK_DIR" >/dev/null 2>&1 || true; fi
 _runq_done
 exit "$code"
}
trap '_runq_finish $?' EXIT
trap 'exit 143' TERM INT HUP
_runq_status running 0 0
`)
	// Settle before any setup runs: a pack stopped before reaching this run,
	// or an upstream that did not succeed (-hold_jid waits for the end only).
	if ex.Pack != nil {
		fmt.Fprintf(&s, "if [ -n \"$%s\" ]; then _RUNQ_DETAIL=%s; exit 143; fi\n", packSkipEnv, utils.ShellQuote(packSkippedDetail))
	}
	s.WriteString(upstreamCheckScript(b.Cfg.Name, ex.Upstreams))
	s.WriteString("set -e\n")
	// Record wrapper entrance and arm exit capture before environment setup.
	s.WriteString(b.envPrelude(env).Render())
	// Check the compute node too: never let W&B silently fall back to /tmp.
	for _, key := range []string{"RUNQ_OUTPUT_DIR", "RUNQ_CHECKPOINT_DIR", "WANDB_DIR"} {
		if dir := env[key]; dir != "" {
			quoted := utils.ShellQuote(dir)
			fmt.Fprintf(&s, "mkdir -p %s\ntest -d %s && test -w %s && test -x %s || { echo %s >&2; exit 1; }\n", quoted, quoted, quoted, quoted, utils.ShellQuote("runq: directory "+key+" is not writable/searchable: "+dir))
		}
	}
	s.WriteString("set +e\n")
	// Activity sidecar: sample log file size + incremental line count every 60s
	// into 3-column activity.tsv {ts, bytes, lines}. The trap kills the sidecar
	// on exit. Byte count is O(1) (fstat); line count reads only the delta bytes
	// since the last sample (~1MB/60s typical), <10ms/tick.
	activityFile := utils.ShellQuote(path.Join(t.TaskDir, "activity.tsv"))
	logFileQuoted := utils.ShellQuote(t.LogPath)
	fmt.Fprintf(&s, "ACTIVITY_FILE=%s\n", activityFile)
	fmt.Fprintf(&s, "LOG_FILE=%s\n", logFileQuoted)
	s.WriteString("_RUNQ_PREV_BYTES=0\n")
	s.WriteString("_RUNQ_CUM_LINES=0\n")
	// A wrapper that is SIGKILLed or exec'd into the command never runs its trap,
	// so the sidecar also ends once the wrapper's pid ($$, not the subshell's) is
	// gone. exec keeps the pid, so an exec'd command is still sampled.
	s.WriteString("(while sleep 60 && kill -0 $$ 2>/dev/null; do\n")
	s.WriteString(`  _CUR=$(stat -c%s "$LOG_FILE" 2>/dev/null || echo 0)` + "\n")
	s.WriteString("  _D=$((_CUR - _RUNQ_PREV_BYTES))\n")
	s.WriteString(`  [ "$_D" -gt 0 ] && _RUNQ_CUM_LINES=$((_RUNQ_CUM_LINES + \` + "\n")
	s.WriteString(`    $(dd if="$LOG_FILE" bs=65536 skip=$_RUNQ_PREV_BYTES count=$_D \` + "\n")
	s.WriteString(`      iflag=skip_bytes,count_bytes 2>/dev/null | tr -cd '\n' | wc -c)))` + "\n")
	s.WriteString(`  printf '%s\t%s\t%s\n' "$(date +%s)" "$_CUR" "$_RUNQ_CUM_LINES" >> "$ACTIVITY_FILE"` + "\n")
	s.WriteString("  _RUNQ_PREV_BYTES=$_CUR\n")
	s.WriteString("done) &\n")
	s.WriteString("_RUNQ_ACTIVITY_PID=$!\n")
	// Tasks run from the project's working_dir (daemon/HPC parity) —
	// schedulers start jobs in $HOME, where relative script paths break.
	wd := utils.ShellQuote(t.WorkingDir)
	fmt.Fprintf(&s, "if cd %s; then\n", wd)
	s.WriteString("_RUNQ_EXEC_START=$(date +%s)\n_runq_status running 0 0\n")
	s.WriteString(t.Command + "\n")
	s.WriteString("code=$?\n")
	fmt.Fprintf(&s, "else\n  echo \"runq: cannot cd into working_dir %s\"\n  code=1\nfi\n", wd)
	s.WriteString("exit $code\n")
	return s.String()
}

// planToRun maps a PlannedTask to a store.Run. Status starts "pending";
// refresh advances it. EnvJSON holds the user/project env (not RUNQ_*,
// which live in run.sh).
func planToRun(t submitplan.PlannedTask, plan submitplan.Plan, now time.Time, target, generation string) store.Run {
	paramsJSON, _ := json.Marshal(t.Params)
	envJSON, _ := json.Marshal(t.Env)
	return store.Run{
		ID: t.TaskID, FlowRunID: plan.FlowRunID, ProjectName: plan.Project, Step: t.Step,
		Command: t.Command, ParamsJSON: string(paramsJSON), GPUsNeeded: t.GPUsNeeded,
		Status: "pending", LogPath: t.LogPath,
		WorkingDir: t.WorkingDir, EnvJSON: string(envJSON),
		UID: t.UID, Timeout: t.Timeout, EnqueuedAt: now,
		TaskDir: t.TaskDir, Target: target,
		ShardIndex: t.ShardIndex, ShardCount: t.ShardCount, SchedName: t.Name,
		// RQ-75: the row is born owned by the generation that will submit it.
		TargetGeneration: generation,
	}
}

// submitTemplateParamHint follows a missing-{{param.*}} render error,
// wherever the plan is rendered (draft preview or submit).
const submitTemplateParamHint = "Hint: every {{param.NAME}} in submit_template must be a param of the run — add it to the flow's params: (or the step's), or wrap the flag in [[...]] (e.g. [[-ar {{param.ar_id}}]]) to make it optional. Check with `runq draft <flow.yaml>`"
