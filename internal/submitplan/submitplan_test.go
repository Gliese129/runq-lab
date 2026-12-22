package submitplan

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/project"
)

func twoRuns() Request {
	gpus := 2
	return Request{FlowRunID: "fr-1", Flow: "lang", Project: "proj", Runs: []RunSpec{
		{RunID: "tk-a", Step: "train", ExperimentID: "ex-1", Command: "python train.py --lr 0.1", Params: flow.Params{"lr": 0.1},
			Env: map[string]string{"B": "step"}, GPUs: &gpus, Timeout: "2h"},
		{RunID: "tk-b", Step: "train", ExperimentID: "ex-1", Command: "python train.py --lr 0.2", Params: flow.Params{"lr": 0.2},
			ShardIndex: 1, ShardCount: 2},
	}}
}

func TestBuildPlansEveryRun(t *testing.T) {
	workDir := t.TempDir()
	proj := &project.Config{ProjectName: "proj", WorkingDir: workDir,
		Defaults:    project.Defaults{GPUsPerTask: 1, Timeout: "1h"},
		Environment: map[string]string{"A": "project", "B": "project"},
		Wandb:       &project.WandbConfig{Project: "wandb-proj"}}
	root := filepath.Join(workDir, ".runq", "fr-1")
	plan, err := Build(context.Background(), twoRuns(), proj, Deps{Paths: Paths{WorkspaceRoot: root, LogRoot: root}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.FlowRunID != "fr-1" || plan.Name != "lang" || len(plan.Tasks) != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	a, b := plan.Tasks[0], plan.Tasks[1]
	if a.TaskID != "tk-a" || a.TaskDir != filepath.Join(root, "tk-a") || a.LogPath != filepath.Join(root, "tk-a.log") {
		t.Errorf("paths: %+v", a)
	}
	if a.GPUsNeeded != 2 || a.Timeout != 7200 || b.GPUsNeeded != 1 || b.Timeout != 3600 {
		t.Errorf("resources: a=%d/%d b=%d/%d", a.GPUsNeeded, a.Timeout, b.GPUsNeeded, b.Timeout)
	}
	if a.Env["A"] != "project" || a.Env["B"] != "step" || b.Env["B"] != "project" {
		t.Errorf("env: a=%v b=%v", a.Env, b.Env)
	}
	if plan.Env["B"] != "project" {
		t.Errorf("plan env is the project's: %v", plan.Env)
	}
	if a.Env["RUNQ_FLOW_RUN_ID"] != "fr-1" || a.Env["RUNQ_RUN_ID"] != "tk-a" || a.Env["RUNQ_EXPERIMENT_ID"] != "ex-1" {
		t.Errorf("identity env: %v", a.Env)
	}
	if b.ShardIndex != 1 || b.ShardCount != 2 || a.ShardCount != 1 {
		t.Errorf("shards: a=%d/%d b=%d/%d", a.ShardIndex, a.ShardCount, b.ShardIndex, b.ShardCount)
	}
	if strings.Join(plan.SweepKeys, ",") != "lr" {
		t.Errorf("sweep keys = %v", plan.SweepKeys)
	}
	if a.Name != "rq-tk-a" {
		t.Errorf("scheduler name = %q", a.Name)
	}
}

func TestBuildRefusesRunqDirsInEnv(t *testing.T) {
	proj := &project.Config{ProjectName: "proj", WorkingDir: t.TempDir()}
	req := twoRuns()
	req.Runs[0].Env = map[string]string{"RUNQ_OUTPUT_DIR": "/x"}
	if _, err := Build(context.Background(), req, proj, Deps{}); err == nil || !strings.Contains(err.Error(), "runq owns it") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnvFileResolution(t *testing.T) {
	dir := t.TempDir()
	proj := &project.Config{ProjectName: "p", WorkingDir: dir}
	deps := Deps{Paths: Paths{WorkspaceRoot: dir, LogRoot: dir}}
	plan, err := Build(context.Background(), twoRuns(), proj, deps)
	if err != nil {
		t.Fatal(err)
	}
	if v := plan.Tasks[0].Env["RUNQ_ENV_FILE"]; v != "" {
		t.Errorf("no .env: key should be absent, got %q", v)
	}
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err = Build(context.Background(), twoRuns(), proj, deps)
	if err != nil {
		t.Fatal(err)
	}
	if v := plan.Tasks[0].Env["RUNQ_ENV_FILE"]; v != envPath {
		t.Errorf("got %q want %q", v, envPath)
	}
}

func TestStrictChoices(t *testing.T) {
	proj := &project.Config{ProjectName: "p", WorkingDir: t.TempDir(),
		Params: []project.ParamDef{{Name: "lr", Choices: []string{"0.1"}}}}
	if _, err := Build(context.Background(), twoRuns(), proj, Deps{}); err == nil || !strings.Contains(err.Error(), "not among its choices") {
		t.Fatalf("lr=0.2 is outside the choices: %v", err)
	}
}

func TestRenderSetupUsesSharedParams(t *testing.T) {
	out, err := renderSetup("download {{model}}", map[string]any{"model": "qwen"})
	if err != nil || out != "download qwen" {
		t.Fatalf("%q %v", out, err)
	}
	if _, err := renderSetup("download {{ckpt}}", nil); err == nil {
		t.Fatal("a param the flow does not share is refused")
	}
}
