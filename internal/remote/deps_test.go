package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/gliese129/runq-lab/internal/utils"
)

// renderPreset renders a preset's submit_template the way Prepare does, with
// placeholder values for every var and param it references.
func renderPreset(t *testing.T, name, deps string) string {
	t.Helper()
	cfg, err := config.HPCPreset(name)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"run_sh": "run.sh", "gpus": "1", "name": "n", "task_dir": "d", utils.DepsVar: deps}
	for _, p := range config.HPCTemplateParamRefs(cfg.SubmitTemplate) {
		vars["param."+p] = "x"
	}
	out, err := utils.RenderSubmit(cfg.SubmitTemplate, vars)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

func TestPresetDependencyFragments(t *testing.T) {
	ids := []string{"101", "102"}
	for _, tc := range []struct{ preset, want string }{
		{"sge", "qsub -hold_jid '101,102' -l gpu="},
		{"tsubame", "[[-ar]] -hold_jid '101,102' -l"},
		{"slurm", "sbatch --dependency=afterok:'101:102' --kill-on-invalid-dep=yes --gpus="},
		{"", "sbatch --dependency=afterok:'101:102' --kill-on-invalid-dep=yes --gpus="},
		{"pbs", "qsub -W depend=afterok:'101:102' -l ngpus="},
		{"abci", "-W depend=afterok:'101:102' -q"},
	} {
		cfg, _ := config.HPCPreset(tc.preset)
		if !cfg.SupportsDeps() {
			t.Errorf("preset %q: no {{deps}} segment", tc.preset)
			continue
		}
		got := renderPreset(t, tc.preset, cfg.DepsJoin(ids))
		want := strings.Replace(tc.want, "[[-ar]] ", "-ar 'x' ", 1) // tsubame renders its -ar segment too
		if !strings.Contains(got, want) {
			t.Errorf("preset %q with deps: %q lacks %q", tc.preset, got, want)
		}
		plain := renderPreset(t, tc.preset, "")
		if strings.Contains(plain, "hold_jid") || strings.Contains(plain, "depend") || strings.Contains(plain, "  ") {
			t.Errorf("preset %q without deps: %q", tc.preset, plain)
		}
	}
	if cfg, _ := config.HPCPreset("runq"); cfg.SupportsDeps() {
		t.Error("runqd has no dependency flag: runq must hold its downstream runs")
	}
}

func TestDecideDeps(t *testing.T) {
	sge, _ := config.HPCPreset("sge")
	sge.Name = "tsubame"
	plain := &config.TargetConfig{Name: "local", SubmitTemplate: "runqd submit {{run_sh}}"}
	up := func(id, ext, target, status string) Upstream {
		return Upstream{RunID: id, ExternalID: ext, Target: target, Status: status, TaskDir: "/d/" + id}
	}
	for _, tc := range []struct {
		name   string
		cfg    *config.TargetConfig
		ups    []Upstream
		mode   DepMode
		ids    []string
		reason string
	}{
		{"no upstreams", sge, nil, DepNone, nil, ""},
		{"all succeeded", sge, []Upstream{up("tk-a", "1", "tsubame", "success")}, DepNone, nil, ""},
		{"queued upstreams", sge, []Upstream{up("tk-a", "1", "tsubame", "running"), up("tk-b", "2", "", "pending"), up("tk-c", "3", "tsubame", "success")}, DepNative, []string{"1", "2"}, ""},
		{"same job twice", sge, []Upstream{up("tk-a", "7", "tsubame", "pending"), up("tk-b", "7", "tsubame", "pending")}, DepNative, []string{"7"}, ""},
		{"failed upstream", sge, []Upstream{up("tk-a", "1", "tsubame", "running"), up("tk-b", "2", "tsubame", "failed"), up("tk-c", "3", "tsubame", "killed")}, DepBlocked, nil, "上游失败：tk-b（failed）, tk-c（killed）"},
		{"no deps support", plain, []Upstream{up("tk-a", "1", "local", "running")}, DepRunq, nil, "等 runq："},
		{"other target", sge, []Upstream{up("tk-a", "1", "abci", "running")}, DepRunq, nil, "在 target abci"},
		{"not yet queued", sge, []Upstream{up("tk-a", "", "tsubame", "pending")}, DepRunq, nil, "还没交给调度器"},
		{"unsafe id", sge, []Upstream{up("tk-a", "1;rm", "tsubame", "pending")}, DepRunq, nil, "不能写进依赖"},
	} {
		d := DecideDeps(tc.cfg, tc.ups)
		if d.Mode != tc.mode || strings.Join(d.JobIDs, ",") != strings.Join(tc.ids, ",") || !strings.Contains(d.Reason, tc.reason) {
			t.Errorf("%s: got %+v, want mode %s ids %v reason ~%q", tc.name, d, tc.mode, tc.ids, tc.reason)
		}
	}
}

func readStatus(t *testing.T, dir string) statusFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, statusFileName))
	if err != nil {
		t.Fatal(err)
	}
	var sf statusFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatalf("status.json %s: %v", raw, err)
	}
	return sf
}

func writeStatus(t *testing.T, dir, status string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"time_version":1,"status":"` + status + `","exit_code":0,"wrapper_started_at":1,"execution_started_at":1,"execution_finished_at":2,"started_at":1,"finished_at":2,"failure_detail":""}`
	if err := os.WriteFile(filepath.Join(dir, statusFileName), []byte(body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func plannedRun(dir, id, command string) submitplan.PlannedTask {
	return submitplan.PlannedTask{TaskID: id, TaskDir: dir, LogPath: filepath.Join(dir, "task.log"), WorkingDir: dir, Command: command}
}

func TestRunShStopsUnlessEveryUpstreamSucceeded(t *testing.T) {
	root := t.TempDir()
	writeStatus(t, filepath.Join(root, "a"), "success")
	writeStatus(t, filepath.Join(root, "b"), "failed")
	_ = os.MkdirAll(filepath.Join(root, "c"), 0o755) // killed before it ever started: no status.json
	writeStatus(t, filepath.Join(root, "e"), "running")
	ups := func(ids ...string) []Upstream {
		var out []Upstream
		for _, id := range ids {
			out = append(out, Upstream{RunID: "tk-" + id, TaskDir: filepath.Join(root, id), Target: "tsubame"})
		}
		return out
	}
	b := &Backend{Cfg: &config.TargetConfig{Name: "tsubame"}}
	for _, tc := range []struct {
		name, status, detail string
		ups                  []Upstream
		ran                  bool
	}{
		{"all success", "success", "", ups("a"), true},
		{"failed and missing", "failed", "上游失败：tk-b（failed）, tk-c（无 status）", ups("a", "b", "c"), false},
		{"still running", "failed", "上游失败：tk-e（running）", ups("e"), false},
		// another target's run dir is not visible here: runq checked it before submitting
		{"other target skipped", "success", "", []Upstream{{RunID: "tk-x", TaskDir: "/nowhere", Target: "abci"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			script := b.buildRunScriptWith(plannedRun(dir, "tk-d", "touch ran"), submitplan.Plan{FlowRunID: "j"}, RunExec{Upstreams: tc.ups})
			_ = exec.Command("sh", "-c", script).Run()
			sf := readStatus(t, dir)
			if sf.Status != tc.status || sf.FailureDetail != tc.detail {
				t.Fatalf("status %q detail %q, want %q %q", sf.Status, sf.FailureDetail, tc.status, tc.detail)
			}
			_, err := os.Stat(filepath.Join(dir, "ran"))
			if ran := err == nil; ran != tc.ran {
				t.Fatalf("command ran=%v, want %v", ran, tc.ran)
			}
			if !tc.ran && sf.ExecutionStartedAt != 0 {
				t.Fatalf("a run stopped by its upstreams must not count as executed: %+v", sf)
			}
		})
	}
}

func TestWrapperFailureDetailReachesTheRun(t *testing.T) {
	fields := map[string]any{}
	wrapperFailureDetail(fields, Decision{Status: "failed", Source: SourceWrapper}, statusFile{FailureDetail: "上游失败：tk-b（failed）"})
	if fields["failure_detail"] != "上游失败：tk-b（failed）" {
		t.Fatalf("fields %v", fields)
	}
	fields = map[string]any{}
	wrapperFailureDetail(fields, Decision{Status: "success", Source: SourceWrapper}, statusFile{FailureDetail: "x"})
	if _, ok := fields["failure_detail"]; ok {
		t.Fatal("a successful run carries no failure detail")
	}
}

func TestJoinStepExpandsToEveryUpstreamJob(t *testing.T) {
	// aux-cache and solvability gather in ready (no command); train waits for
	// @ready; eval waits for train and @ready.
	nodes, err := ExpandJoins([]GraphNode{
		{ID: "aux-cache"},
		{ID: "solvability"},
		{ID: "ready", Join: true, Upstreams: []string{"aux-cache", "solvability"}},
		{ID: "ready2", Join: true, Upstreams: []string{"ready"}},
		{ID: "train", Upstreams: []string{"ready2"}},
		{ID: "eval", Upstreams: []string{"train", "ready", "aux-cache"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, n := range nodes {
		got[n.ID] = strings.Join(n.Upstreams, ",")
	}
	if len(nodes) != 4 || got["train"] != "aux-cache,solvability" || got["eval"] != "train,aux-cache,solvability" {
		t.Fatalf("expanded %v", got)
	}

	ext := map[string]string{"aux-cache": "101", "solvability": "102"}
	var ups []Upstream
	for _, id := range strings.Split(got["train"], ",") {
		ups = append(ups, Upstream{RunID: id, ExternalID: ext[id], Status: "pending"})
	}
	for _, preset := range []string{"sge", "slurm"} {
		cfg, _ := config.HPCPreset(preset)
		d := DecideDeps(cfg, ups)
		cmd := renderPreset(t, preset, cfg.DepsJoin(d.JobIDs))
		want := map[string]string{"sge": "-hold_jid '101,102'", "slurm": "afterok:'101:102'"}[preset]
		if d.Mode != DepNative || !strings.Contains(cmd, want) {
			t.Errorf("%s: %+v → %q, want %q", preset, d, cmd, want)
		}
	}

	if _, err := ExpandJoins([]GraphNode{{ID: "j", Join: true, Upstreams: []string{"k"}}, {ID: "k", Join: true, Upstreams: []string{"j"}}}); err == nil {
		t.Error("a cycle of joins must be rejected")
	}
	if _, err := ExpandJoins([]GraphNode{{ID: "a", Upstreams: []string{"ghost"}}}); err == nil {
		t.Error("an unknown upstream must be rejected")
	}
}

func TestTopoOrder(t *testing.T) {
	order, err := TopoOrder([]GraphNode{
		{ID: "eval", Upstreams: []string{"train", "data"}},
		{ID: "train", Upstreams: []string{"data"}},
		{ID: "data"},
		{ID: "other"},
	})
	if err != nil || strings.Join(order, ",") != "data,train,eval,other" {
		t.Fatalf("order %v err %v", order, err)
	}
	if _, err := TopoOrder([]GraphNode{{ID: "a", Upstreams: []string{"b"}}, {ID: "b", Upstreams: []string{"a"}}}); err == nil {
		t.Fatal("cycle accepted")
	}
}

// packRuns writes three member run.sh files (shards 0..2 of one cell) and the
// pack.sh that runs them.
func packRuns(t *testing.T, commands []string) (string, []string) {
	t.Helper()
	root := t.TempDir()
	b := &Backend{Cfg: &config.TargetConfig{Name: "tsubame"}}
	var dirs, runsh []string
	for i, c := range commands {
		dir := filepath.Join(root, "tk-"+string(rune('a'+i)))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		ex := RunExec{Shard: &Shard{Index: i, Count: len(commands)}, Pack: &PackRef{ID: "pk", Leader: i == 0}}
		script := b.buildRunScriptWith(plannedRun(dir, filepath.Base(dir), c), submitplan.Plan{FlowRunID: "j"}, ex)
		p := filepath.Join(dir, runScriptName)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		dirs, runsh = append(dirs, dir), append(runsh, p)
	}
	pack := filepath.Join(dirs[0], packScriptName)
	if err := os.WriteFile(pack, []byte(packScript(runsh)), 0o755); err != nil {
		t.Fatal(err)
	}
	return pack, dirs
}

func TestPackedShardsKeepTheirOwnDirsAndStatus(t *testing.T) {
	cmd := `echo "$RUNQ_SHARD/$RUNQ_NUM_SHARDS" > shard; echo "log of $RUNQ_TASK_ID"`
	pack, dirs := packRuns(t, []string{cmd, cmd + "; exit 3", cmd})
	// exit 0: a scheduler that waits for the job's success (afterok) must not
	// cancel what waits for a member that did succeed
	if err := exec.Command("sh", pack).Run(); err != nil {
		t.Fatalf("a failed member must not fail the whole job: %v", err)
	}
	for i, want := range []string{"success", "failed", "success"} {
		sf := readStatus(t, dirs[i])
		if sf.Status != want {
			t.Errorf("member %d: status %q, want %q", i, sf.Status, want)
		}
		shard, _ := os.ReadFile(filepath.Join(dirs[i], "shard"))
		if got := strings.TrimSpace(string(shard)); got != []string{"0/3", "1/3", "2/3"}[i] {
			t.Errorf("member %d: shard %q", i, got)
		}
		log, _ := os.ReadFile(filepath.Join(dirs[i], "task.log"))
		if !strings.Contains(string(log), "log of "+filepath.Base(dirs[i])) || strings.Count(string(log), "log of") != 1 {
			t.Errorf("member %d: log %q", i, log)
		}
	}
}

func TestStoppedPackSettlesMembersItNeverReached(t *testing.T) {
	for _, tc := range []struct {
		name  string
		group bool // the scheduler signals every process of the job, or pack.sh alone
	}{{"whole job", true}, {"pack.sh alone", false}} {
		t.Run(tc.name, func(t *testing.T) {
			// started is touched only once sleep runs, so the signal cannot slip
			// in before it; wait lets run.sh take TERM at once.
			pack, dirs := packRuns(t, []string{"sleep 30 & touch started; wait", "touch ran", "touch ran"})
			c := exec.Command("sh", pack)
			c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL) })
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(filepath.Join(dirs[0], "started")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("first member never started")
				}
				time.Sleep(20 * time.Millisecond)
			}
			target := c.Process.Pid
			if tc.group {
				target = -target
			}
			_ = syscall.Kill(target, syscall.SIGTERM)
			_ = c.Wait()
			if sf := readStatus(t, dirs[0]); sf.Status != "killed" {
				t.Errorf("running member: %+v", sf)
			}
			for _, d := range dirs[1:] {
				sf := readStatus(t, d)
				if sf.Status != "killed" || sf.FailureDetail != packSkippedDetail || sf.ExecutionStartedAt != 0 {
					t.Errorf("unreached member %s: %+v", filepath.Base(d), sf)
				}
				if _, err := os.Stat(filepath.Join(d, "ran")); err == nil {
					t.Errorf("unreached member %s ran", filepath.Base(d))
				}
			}
		})
	}
}

// The submission's own edges drive everything: the downstream run checks its upstream in run.sh, waits while the upstream has
// no job id, and submits with it once it has one.
func TestSubmissionEdgesBecomeDependencies(t *testing.T) {
	cfg := &config.TargetConfig{Name: "tsubame", SubmitTemplate: "qsub [[-hold_jid {{deps}}]] -N {{name}} {{run_sh}}", SubmitIDRegex: `Your job ([0-9]+)`, KillTemplate: "qdel {{ext_id}}"}
	var submitted []string
	runner := func(ctx context.Context, command string) (string, error) {
		submitted = append(submitted, schedCmd(command))
		return fmt.Sprintf("Your job %d (\"x\") has been submitted", 700+len(submitted)), nil
	}
	b, proj, jobCfg := newTestBackend(t, cfg, runner)
	jobCfg.LRs = []any{0.1, 0.2}
	req, err := jobCfg.request(proj)
	if err != nil {
		t.Fatal(err)
	}
	proj.ID = "pj-" + proj.ProjectName
	req.Submission.ProjectID = proj.ID
	up, down := req.Submission.New[0].Run.ID, req.Submission.New[1].Run.ID
	req.Submission.Inputs = []store.RunInput{{RunID: down, Kind: store.InputRead, UpstreamRunID: up, Source: store.SourceRef}}
	rows, err := b.PrepareFlowRun(context.Background(), req, proj, SubmitOpts{})
	if err != nil {
		t.Fatal(err)
	}
	runsh, err := os.ReadFile(filepath.Join(rows[1].TaskDir, runScriptName))
	if err != nil || !strings.Contains(string(runsh), filepath.Join(rows[0].TaskDir, statusFileName)) {
		t.Fatalf("run.sh does not check its upstream (%v):\n%s", err, runsh)
	}
	b.Upstreams = StoreUpstreams{b.Store}
	l := NewLauncher(b)
	task := func(r store.Run) *scheduler.Task {
		return &scheduler.Task{ID: r.ID, JobID: r.FlowRunID, TaskDir: r.TaskDir}
	}
	if ready, why := l.Ready(task(rows[1])); ready || !strings.Contains(why, "等 runq：上游 "+up) {
		t.Fatalf("downstream before its upstream is queued: ready=%v %q", ready, why)
	}
	if err := b.Store.UpdateRunStatus(context.Background(), up, "pending", map[string]any{"external_id": "701"}); err != nil {
		t.Fatal(err)
	}
	b.depGate.waiting = nil
	if err := l.Launch(context.Background(), task(rows[1])); err != nil {
		t.Fatal(err)
	}
	if last := submitted[len(submitted)-1]; !strings.Contains(last, "-hold_jid '701'") {
		t.Fatalf("submitted %q", last)
	}
}
