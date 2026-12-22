package submitplan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	posixpath "path"
	"sort"
	"strconv"
	"strings"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/gliese129/runq-lab/internal/workspace"
)

// Paths are backend-selected roots. Build only joins below these roots; it does
// not decide where daemon or HPC deployments should place their files.
type Paths struct {
	WorkspaceRoot string
	LogRoot       string
}

type Deps struct {
	IDGen func() string // run ids when a RunSpec has none (tests)
	Paths Paths
	// PreflightDisableLocal skips env activation on the target — wired
	// from hpc `preflight_local: false` for strict login nodes.
	PreflightDisableLocal bool
	// PreflightScope labels where target checks ran (e.g. "on login node").
	PreflightScope string
	// PreflightFS is the filesystem preflight checks run against — the
	// TARGET's rfs.FS for remote targets. nil = local os.
	PreflightFS rfs.FS
	// PreflightEnvSetup is the target's env_setup fragment.
	PreflightEnvSetup string
	// SchedulerParams are param names consumed by the HPC submit_template
	// ({{param.*}}): they stay out of {{args}}.
	SchedulerParams []string
	// DashboardBase is the dashboard's base URL when runq serves one ("" =
	// none): each run gets RUNQ_RESULTS_URL, its table's results page.
	DashboardBase string
}

// Request is one flow run's new runs, ready to plan: commands already
// rendered (refs are upstream directories), params resolved.
type Request struct {
	FlowRunID string
	Flow      string // the flow's name (W&B group)
	Project   string
	Runs      []RunSpec
	// Packs are the groups of run ids that share one scheduler job.
	Packs [][]string
}

// RunSpec is one new run.
type RunSpec struct {
	RunID        string
	Step         string
	ExperimentID string // its table ("" = none)
	// Cell (its number), Version and CellKey say which cell it fills; CellKey is
	// set for a run in no table too. Label tells it from the step's other
	// runs. CellParams are its experiment-scope params.
	Cell       int
	Version    int
	CellKey    string
	Label      string
	CellParams flow.Params
	Command    string
	Params     flow.Params
	Env        map[string]string // the step's env, over the project's
	GPUs       *int
	Timeout    string
	ShardIndex int
	ShardCount int
}

type Plan struct {
	EffectiveConfig *project.Config `json:"effective_config"`
	// SchedulerParams are the params only the scheduler reads.
	SchedulerParams []string `json:"scheduler_params,omitempty"`
	// InfraParams are the params declared scope: infra.
	InfraParams []string `json:"infra_params,omitempty"`

	FlowRunID string               `json:"flow_run_id"`
	Project   string               `json:"project"`
	Name      string               `json:"name"` // the flow's name
	Wandb     *project.WandbConfig `json:"wandb"`
	Tasks     []PlannedTask        `json:"tasks"`
	SweepKeys []string             `json:"sweep_keys"` // params that vary across runs (sorted)
	// Preflight is the warning-only report; it never aborts Build.
	Preflight preflight.Report `json:"preflight"`
	// Env is the project-level environment (project environment + the
	// reserved RUNQ_ENV_FILE): what setup_command and the submit prelude
	// export. Each run adds its step env and RUNQ_* identity on top.
	Env map[string]string `json:"env"`
}

// PlannedTask is one run as the target submits it.
type PlannedTask struct {
	TaskID        string            `json:"task_id"` // the run id (tk-…)
	Step          string            `json:"step"`
	Name          string            `json:"name"` // scheduler job name ({{name}} in submit_template), pre-sanitized
	Command       string            `json:"command"`
	Params        flow.Params       `json:"params"`
	Env           map[string]string `json:"env"`
	GPUsNeeded    int               `json:"gpus_needed"`
	Timeout       int               `json:"timeout"`
	LogPath       string            `json:"log_path"`
	WorkingDir    string            `json:"working_dir"`
	UID           int               `json:"uid"`
	TaskDir       string            `json:"task_dir"`
	CheckpointDir string            `json:"checkpoint_dir"`
	OutputDir     string            `json:"output_dir"`
	WandbDir      string            `json:"wandb_dir"`
	ShardIndex    int               `json:"shard_index"`
	ShardCount    int               `json:"shard_count"`
}

// validateChoices enforces every nonempty choices list: a value outside the
// project's Choices list is a submit-time error. Comparison is on the
// string form (choices are stored as strings; params may be typed).
func validateChoices(proj *project.Config, tasks []flow.Params) error {
	for _, def := range proj.Params {
		if len(def.Choices) == 0 {
			continue
		}
		allowed := make(map[string]bool, len(def.Choices))
		for _, c := range def.Choices {
			allowed[c] = true
		}
		for _, params := range tasks {
			v, present := params[def.Name]
			if !present {
				continue
			}
			s := flow.FormatValue(v)
			if !allowed[s] {
				return fmt.Errorf(
					"param %q: value %q is not among its choices (%s)",
					def.Name, s, strings.Join(def.Choices, ", "))
			}
		}
	}
	return nil
}

// validateParamTypes is the last line of defense for the param value
// chain (feedback group 2): an int/float param whose value cannot parse
// — the canonical case is the string "None" replayed from an old job
// config — is rejected AT SUBMIT with the param named, instead of
// argparse rejecting the task hours later on a compute node.
func validateParamTypes(proj *project.Config, tasks []flow.Params) error {
	for _, def := range proj.Params {
		if def.Type != "int" && def.Type != "float" && def.Type != "bool" {
			continue
		}
		for _, params := range tasks {
			v, present := params[def.Name]
			if !present {
				continue
			}
			s := strings.TrimSpace(flow.FormatValue(v))
			var ok bool
			switch def.Type {
			case "int":
				_, err := strconv.ParseInt(s, 10, 64)
				ok = err == nil
			case "float":
				_, err := strconv.ParseFloat(s, 64)
				ok = err == nil
			case "bool":
				switch strings.ToLower(s) {
				case "true", "false", "1", "0", "yes", "no", "y", "n", "on", "off":
					ok = true
				}
			}
			if !ok {
				hint := ""
				if s == "None" || s == "" {
					hint = " — an unset optional param must be OMITTED, not sent as " + strconv.Quote(s)
				}
				return fmt.Errorf("param %q (%s) got non-%s value %q%s",
					def.Name, def.Type, def.Type, s, hint)
			}
		}
	}
	return nil
}

// resolveEnvFile applies the project's env_file semantics: nil = auto-use
// <working_dir>/.env when present; "" = disabled; other = required path.
// Existence questions go to fsys — the TARGET's filesystem (RQ-65): the
// .env lives next to the code, and the code lives on the target.
func resolveEnvFile(proj *project.Config, fsys rfs.FS) (string, error) {
	if proj.EnvFile == nil {
		auto := posixpath.Join(proj.WorkingDir, ".env")
		if _, err := fsys.Stat(auto); err == nil {
			return auto, nil
		}
		return "", nil
	}
	// Pre-rc6 registrations may still carry env_file (see
	// project.NormalizeLegacy): .env is the default anyway; anything else
	// would change what runs if ignored, so it stops the submit.
	cp := *proj
	if _, err := project.NormalizeLegacy(&cp); err != nil {
		return "", fmt.Errorf("project %s: %w; then run: runq project <project.yaml>", proj.ProjectName, err)
	}
	cp.EnvFile = nil
	return resolveEnvFile(&cp, fsys)
}

// Build compiles one flow run's new runs plus the resolved project into a
// backend-neutral plan. It has no persistent side effects.
func Build(ctx context.Context, req Request, proj *project.Config, d Deps) (Plan, error) {
	if proj == nil {
		return Plan{}, fmt.Errorf("project config is nil")
	}
	if len(req.Runs) == 0 {
		return Plan{}, fmt.Errorf("nothing to run: every run is reused")
	}
	idGen := d.IDGen
	if idGen == nil {
		idGen = utils.GenerateRunID
	}
	schedParams := make(map[string]bool, len(d.SchedulerParams))
	for _, n := range d.SchedulerParams {
		schedParams[n] = true
	}
	for _, def := range proj.Params {
		if def.IsExternal() {
			schedParams[def.Name] = true
		}
	}
	infraParams := proj.InfraParams()

	env := make(map[string]string)
	for k, v := range proj.Environment {
		env[k] = v
	}
	fsys := d.PreflightFS
	if fsys == nil {
		fsys = rfs.NewLocalFS()
	}
	if _, err := fsys.Stat(proj.WorkingDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Plan{}, fmt.Errorf("working_dir %q does not exist on target", proj.WorkingDir)
		}
		return Plan{}, fmt.Errorf("stat working_dir %q: %w", proj.WorkingDir, err)
	}
	envFile, err := resolveEnvFile(proj, fsys)
	if err != nil {
		return Plan{}, err
	}
	if envFile != "" {
		env["RUNQ_ENV_FILE"] = envFile
	}

	params := make([]flow.Params, len(req.Runs))
	for i, r := range req.Runs {
		params[i] = r.Params
		// Storage contract: runq owns where run data lives.
		for _, k := range workspace.RunqDirVars {
			if _, ok := r.Env[k]; ok {
				return Plan{}, fmt.Errorf("step %s sets %s in env, but runq owns it (it points into the run directory). Remove it: set data_path on the target to move all run data, or pass your own path to the script as a flag", r.Step, k)
			}
		}
	}
	for _, k := range workspace.RunqDirVars {
		if _, ok := env[k]; ok {
			return Plan{}, fmt.Errorf("%s is set in the project environment, but runq owns it (it points into the run directory)", k)
		}
	}
	if err := validateChoices(proj, params); err != nil {
		return Plan{}, err
	}
	if err := validateParamTypes(proj, params); err != nil {
		return Plan{}, err
	}

	pf := preflight.DefaultPreflight()
	pf.DisableLocal = d.PreflightDisableLocal
	pf.Scope = d.PreflightScope
	pf.ExcludeParams = schedParams
	pf.FS = d.PreflightFS
	pf.Env = env
	pf.EnvSetup = d.PreflightEnvSetup
	pf.DataDir = d.Paths.WorkspaceRoot
	pfReport, err := pf.Run(ctx, proj, req.Runs[0].Command, params)
	if err != nil {
		return Plan{}, err
	}

	// What was swept, for W&B tags: a run's walltime or the directory of the
	// run it reads is not.
	swept := make([]flow.Params, len(req.Runs))
	for i, r := range req.Runs {
		if swept[i] = r.CellParams; swept[i] == nil {
			swept[i] = params[i]
		}
	}
	sweepKeys := varyingKeys(swept)
	callerUID := os.Getuid()
	tasks := make([]PlannedTask, 0, len(req.Runs))
	for _, r := range req.Runs {
		id := r.RunID
		if id == "" {
			id = idGen()
		}
		gpus := proj.Defaults.GPUsPerTask
		if r.GPUs != nil {
			gpus = *r.GPUs
		}
		if gpus < 0 {
			gpus = 0
		}
		timeoutStr := proj.Defaults.Timeout
		if r.Timeout != "" {
			timeoutStr = r.Timeout
		}
		var timeoutSec int
		if timeoutStr != "" {
			dur, err := utils.ParseHumanDuration(timeoutStr)
			if err != nil {
				return Plan{}, fmt.Errorf("step %s: invalid timeout %q: %w", r.Step, timeoutStr, err)
			}
			timeoutSec = int(dur.Seconds())
		}
		runEnv := cloneEnv(env)
		for k, v := range r.Env {
			runEnv[k] = v
		}
		cmd := utils.WrapCommand(proj.PythonEnv.Type, proj.PythonEnv.Path, proj.PythonEnv.Name, r.Command, proj.WorkingDir)
		taskDir := workspace.TaskDir(d.Paths.WorkspaceRoot, id)
		name := flow.RenderJobName(proj.JobName, r.Params, map[string]string{
			"project": req.Project, "flow_run_id": req.FlowRunID, "run_id": id, "step": r.Step,
		})
		t := PlannedTask{
			TaskID: id, Step: r.Step, Name: name, Command: cmd, Params: r.Params,
			GPUsNeeded: gpus, Timeout: timeoutSec,
			LogPath:    posixpath.Join(d.Paths.LogRoot, id+".log"),
			WorkingDir: proj.WorkingDir, UID: callerUID, TaskDir: taskDir,
			ShardIndex: r.ShardIndex, ShardCount: max(r.ShardCount, 1),
		}
		t.Env = workspace.TaskEnv(workspace.Identity{TaskID: id, JobID: req.FlowRunID, ExperimentID: r.ExperimentID, Project: req.Project,
			TaskDir: taskDir, SweepKeys: sweepKeys, JobName: req.Flow, Step: r.Step,
			Cell: r.Cell, Version: r.Version, CellKey: r.CellKey, RunName: r.Label, WandbConfigured: proj.Wandb != nil,
			ResultsURL: resultsURL(d.DashboardBase, req.Project, r.ExperimentID)}, runEnv, proj.WorkingDir)
		t.CheckpointDir = t.Env["RUNQ_CHECKPOINT_DIR"]
		t.OutputDir = t.Env["RUNQ_OUTPUT_DIR"]
		t.WandbDir = t.Env["WANDB_DIR"]
		tasks = append(tasks, t)
	}
	return Plan{
		EffectiveConfig: proj, SchedulerParams: sortedNames(schedParams), InfraParams: sortedNames(infraParams),
		FlowRunID: req.FlowRunID, Project: req.Project, Name: req.Flow, Wandb: proj.Wandb,
		Tasks: tasks, SweepKeys: sweepKeys, Preflight: pfReport, Env: cloneEnv(env),
	}, nil
}

func sortedNames(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// varyingKeys are the params whose value differs between runs (sorted).
func varyingKeys(params []flow.Params) []string {
	first := map[string]any{}
	vary := map[string]bool{}
	seen := map[string]int{}
	for _, p := range params {
		for k, v := range p {
			seen[k]++
			if f, ok := first[k]; !ok {
				first[k] = v
			} else if !flow.SameValue(f, v) {
				vary[k] = true
			}
		}
	}
	for k, n := range seen {
		if n != len(params) {
			vary[k] = true
		}
	}
	return sortedNames(vary)
}

func cloneEnv(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// resultsURL is a table's Results tab ("" without a dashboard or a table).
func resultsURL(base, project, experimentID string) string {
	if experimentID == "" {
		return ""
	}
	page := utils.DashboardPage(base, "projects", project, experimentID)
	if page == "" || project == "" {
		return ""
	}
	return page + "?tab=results"
}
