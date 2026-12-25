package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/dashboard"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/remote"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// The commands against the real service code — HTTP API, drafts, store —
// over a unix socket, with a lane that writes runs down but starts nothing.

type fakeLane struct {
	*backend.UnavailableBackend
	st    *store.Store
	polls int
}

func (l *fakeLane) ForceRefresh(context.Context) (*backend.RefreshReceipt, error) {
	l.polls++
	return &backend.RefreshReceipt{Refreshed: true, RefreshedAt: time.Now().Unix()}, nil
}

func (l *fakeLane) FlowRunRoot(_ context.Context, proj *project.Config, frID string) (string, error) {
	return path.Join("/data", proj.ID, frID), nil
}

func (l *fakeLane) SubmitFlowRun(ctx context.Context, proj *project.Config, req remote.FlowRunRequest) (int, error) {
	root, _ := l.FlowRunRoot(ctx, proj, req.Submission.FlowRun.ID)
	byID := map[string]submitplan.RunSpec{}
	for _, r := range req.Plan.Runs {
		byID[r.RunID] = r
	}
	for i := range req.Submission.New {
		r := &req.Submission.New[i].Run
		params, _ := json.Marshal(byID[r.ID].Params)
		r.Command, r.ParamsJSON, r.Status, r.Target, r.TaskDir = byID[r.ID].Command, string(params), "pending", "fake", path.Join(root, r.ID)
	}
	return len(req.Submission.New), l.st.InsertFlowRun(ctx, req.Submission)
}

func (l *fakeLane) PreviewFlowRun(context.Context, *project.Config, submitplan.Request) (backend.PreviewResult, error) {
	return backend.PreviewResult{Preview: "warning: disk nearly full\ndata: /data\n\n── run.sh ──\necho hi\n"}, nil
}

func (l *fakeLane) SchedulerParamRefs() []string { return nil }

func (l *fakeLane) KillFlowRun(ctx context.Context, id string) error {
	if _, err := l.st.DB().ExecContext(ctx, `UPDATE runs SET status = 'killed' WHERE id IN (SELECT run_id FROM flow_run_members WHERE flow_run_id = ? AND kept = 0) AND status IN ('pending', 'running')`, id); err != nil {
		return err
	}
	_, _, err := l.st.RefreshFlowRun(ctx, id, false)
	return err
}

type testService struct {
	t    *testing.T
	st   *store.Store
	lane *fakeLane
}

const testFlow = `# a study
project: p
section: main
name: lang
params: {group: g1, pool: /data/pools/v1/pool.jsonl}
steps:
  prep: {command: "prep"}
  train:
    into: 训练
    sweep: {model: [a, b]}
    command: "train {{@prep}} {{model}}"
  eval:
    into: 评测
    sweep: {ckpt: "@train[*]", w: [1, 2, 3]}
    command: "eval {{ckpt}} {{w}}"
`

func newTestService(t *testing.T) *testService {
	t.Helper()
	// A short directory name fits Darwin's unix socket path limit.
	dir, err := os.MkdirTemp("", "rqcli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	st, err := store.Open(filepath.Join(dir, "runq.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lane := &fakeLane{UnavailableBackend: backend.NewUnavailableBackend(errors.New("fake")), st: st}
	m, err := backend.NewMultiBackend(map[string]backend.Backend{"fake": lane}, st, "fake")
	if err != nil {
		t.Fatal(err)
	}
	ui := filepath.Join(dir, "ui")
	_ = os.MkdirAll(ui, 0o755)
	_ = os.WriteFile(filepath.Join(ui, "index.html"), []byte("<html></html>"), 0o644)
	t.Setenv(dashboard.DashboardDirEnv, ui)
	srv := dashboard.NewServer(m, &config.GlobalConfig{Targets: []config.TargetConfig{{Name: "fake"}}})
	srv.SetDashboardURL("http://ui")
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: srv.Handler()}
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() { _ = hs.Close() })
	t.Setenv("RUNQ_SOCKET", sock)
	s := &testService{t: t, st: st, lane: lane}
	s.write(filepath.Join(dir, "project.yaml"), "project_name: p\nworking_dir: /w\ntarget: fake\nparams:\n  - {name: group, scope: external}\n")
	s.ok("project", filepath.Join(dir, "project.yaml"))
	s.ok("section", "create", "p", "main")
	return s
}

func (s *testService) write(p, text string) string {
	s.t.Helper()
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
	return p
}

// run executes one command line as the binary would.
func (s *testService) run(args ...string) (string, error) {
	s.t.Helper()
	resetFlags(rootCmd)
	rootCmd.SetArgs(args)
	defer rootCmd.SetArgs(nil)
	var err error
	out := captureStdout(s.t, func() {
		rootCmd.SetOut(os.Stdout)
		err = rootCmd.Execute()
	})
	return out, err
}

func (s *testService) ok(args ...string) string {
	s.t.Helper()
	out, err := s.run(args...)
	if err != nil {
		s.t.Fatalf("runq %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (s *testService) fails(want string, args ...string) {
	s.t.Helper()
	out, err := s.run(args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		s.t.Errorf("runq %s: got %v (%s), want an error saying %q", strings.Join(args, " "), err, out, want)
	}
}

// resetFlags undoes what an earlier Execute parsed: cobra keeps flag values
// between runs, a process does not.
func resetFlags(c *cobra.Command) {
	reset := func(f *pflag.Flag) {
		if list, ok := f.Value.(pflag.SliceValue); ok {
			_ = list.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	}
	c.Flags().VisitAll(reset)
	c.PersistentFlags().VisitAll(reset)
	for _, sub := range c.Commands() {
		resetFlags(sub)
	}
}

func (s *testService) setStatus(status, where string, args ...any) {
	s.t.Helper()
	if _, err := s.st.DB().Exec(`UPDATE runs SET status = ? WHERE `+where, append([]any{status}, args...)...); err != nil {
		s.t.Fatal(err)
	}
	rows, _ := s.st.DB().Query(`SELECT id FROM flow_runs`)
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, _, err := s.st.RefreshFlowRun(context.Background(), id, false); err != nil {
			s.t.Fatal(err)
		}
	}
}

func find(t *testing.T, out, pattern string) string {
	t.Helper()
	m := regexp.MustCompile(pattern).FindString(out)
	if m == "" {
		t.Fatalf("no %s in:\n%s", pattern, out)
	}
	return m
}

func mustContain(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

func mustLack(t *testing.T, out string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(out, w) {
			t.Errorf("output has %q:\n%s", w, out)
		}
	}
}

func TestSubmitChangedPlanRequiresReviewedRevision(t *testing.T) {
	s := newTestService(t)
	file := s.write(filepath.Join(t.TempDir(), "lang.yaml"), testFlow)
	first := find(t, s.ok("draft", file), `dr-[0-9a-f]+`)
	s.ok("submit", first)
	s.setStatus("success", "1=1")
	s.write(file, testFlow+"  probe: {command: echo}\n")
	out := s.ok("draft", file)
	mustContain(t, out, "1 to run, 9 reused")
	id := find(t, out, `dr-[0-9a-f]+`)
	s.setStatus("failed", "step='prep'")
	s.fails("runq show "+id, "submit", id)
	s.fails("--rev 2", "submit", id, "--rev", "1")
	s.fails("--rev 2", "submit", id)
	mustContain(t, s.ok("show", id), "10 to run, 0 reused", "runq submit "+id+" --rev 2")
	receipt := s.ok("submit", id, "--rev", "2")
	mustContain(t, receipt, "10 runs started")
	mustContain(t, s.ok("submit", id, "--rev", "2"), "already submitted "+find(t, receipt, `fr-[0-9a-f]+`))
}

// draft → submit → ps → show → draft --from → kill, as docs teach it.
func TestTheLoop(t *testing.T) {
	s := newTestService(t)
	file := s.write(filepath.Join(t.TempDir(), "lang.yaml"), testFlow)

	out := s.ok("draft", file, "--shard", "prep=2", "--pack", "eval=3")
	dr := find(t, out, `dr-[0-9a-f]+`)
	mustContain(t, out,
		"main/lang · project p → fake · 10 to run, 0 reused",
		"prep ─▶ train ×2 ─▶ eval ×6",
		"train → 训练  (2 cells: model)", "eval → 评测  (6 cells: model × w)",
		"run  model=a  an upstream runs anew", "$ eval {{@train#1}} 1",
		"prep: each split into 2 shards → 2 runs in 2 jobs", "eval: 3 runs per job → 6 runs in 2 jobs",
		"! disk nearly full", "http://ui/#/drafts/"+dr, "runq submit "+dr)
	mustLack(t, out, "run.sh")
	mustContain(t, s.ok("show", dr, "--preview"), "run.sh")
	if got := s.ok("show", dr, "--yaml"); got != testFlow {
		t.Errorf("show --yaml = %q", got)
	}
	out = s.ok("draft", "edit", dr, "--shard", "prep=1")
	mustContain(t, out, "9 to run", "eval: 3 runs per job") // the other step's grouping stays
	s.fails("nothing to change", "draft", "edit", dr)
	s.fails("the flow has no step", "draft", "edit", dr, "--pack", "nope=2")
	s.fails("draft changed since you read it", "submit", dr, "--rev", "1")

	out = s.ok("submit", dr, "--note", "first")
	fr := find(t, out, `fr-[0-9a-f]+`)
	mustContain(t, out, "submitted "+fr+" · 9 runs started, 0 reused", "训练", "评测", "http://ui/#/projects/p/"+fr)
	mustContain(t, s.ok("submit", dr), "already submitted "+fr)
	s.fails("that draft is gone", "show", dr)

	out = s.ok("ps")
	mustContain(t, out, fr, "lang #1", "main", "1 queued · 8 waiting", "first")
	mustLack(t, out, "FAIL", "dr-")

	out = s.ok("ps", fr[:7]) // a prefix is enough
	mustContain(t, out, "WAITS ON", "训练 #1", "model=a", "3 runs", "评测 #1–3", "model=a by w")
	mustLack(t, out, "/data/", "AT STEP", "JOB")
	if all := s.ok("ps", fr, "--all"); strings.Count(all, "tk-") < 9+2 { // 9 runs, and each train is waited on by name
		t.Errorf("--all lists every run:\n%s", all)
	}

	s.setStatus("success", "step = 'prep' OR (step = 'train' AND params_json LIKE '%\"a\"%')")
	s.setStatus("failed", "step = 'train' AND params_json LIKE '%\"b\"%'")
	out = s.ok("show", fr)
	mustContain(t, out, "prep ✓ ─▶ train ×2 1✓ 1✕ ─▶ eval ×6 ○", "✓ 2 done · ○ 6 pending · ✕ 1 failed", "ex-")
	mustContain(t, s.ok("ps", fr), "(failed)") // what the stuck evals wait on

	var runs []runJSON
	if err := json.Unmarshal([]byte(s.ok("ps", fr, "--json")), &runs); err != nil || len(runs) != 9 {
		t.Fatalf("ps --json: %v, %d runs", err, len(runs))
	}
	var evalRun, failed string
	for _, r := range runs {
		if r.Step == "eval" && evalRun == "" {
			evalRun = r.ID
		}
		if r.Status == "failed" {
			failed = r.ID
		}
	}
	mustContain(t, s.ok("show", evalRun, "--inputs"), "reads", "train", "训练 #1", "same flow run", "/data/")
	mustContain(t, s.ok("show", evalRun, "--json"), `"table": "评测"`, `"cell": 1`, `"url": "http://ui/#/projects/p/`+fr+"/"+evalRun)
	mustContain(t, s.ok("show", evalRun, "--detail"), `"command": "eval `)
	mustContain(t, s.ok("show", evalRun), evalRun+"  eval · ", "flow run  "+fr+"  lang #1", "cell      评测 #1", "scheduler group=g1", "http://ui/#/projects/p/"+fr+"/"+evalRun)

	ex := find(t, out, `ex-[0-9a-f]+`)
	out = s.ok("show", ex)
	mustContain(t, out, "训练 · main/lang", "#1 baseline  a", "#2           b", "every cell: pool=/data/pools/v1/pool.jsonl", "#1  "+fr)
	mustLack(t, out, "failed", "success", "group=") // static: no status, no external params
	if id := find(t, s.ok("show", ex+"/#2"), `tk-[0-9a-f]+`); id != failed {
		t.Errorf("ex-…/#2 = %s, want %s", id, failed)
	}
	mustContain(t, s.ok("show", "p"), "pj-", ex, "训练", "main")

	// Run the failed part again: the failed cell and what reads it.
	s.setStatus("success", "step = 'eval'")
	out = s.ok("draft", "--from", fr)
	mustContain(t, out, "4 to run, 5 reused · again from "+fr, "reuse  model=a", "succeeded", "run    model=b", "its last run failed")
	mustContain(t, s.ok("draft", "--from", fr, "--all"), "9 to run, 0 reused")
	out = s.ok("draft", "--from", fr, "--run", evalRun)
	mustContain(t, out, "asked to run again")
	out = s.ok("submit", find(t, s.ok("draft", "--from", fr), `dr-[0-9a-f]+`))
	fr2 := find(t, out, `fr-[0-9a-f]+`)
	mustContain(t, out, "4 runs started, 5 reused")
	mustContain(t, s.ok("ps", fr2), "(reused)", "训练 #2 v2")

	s.fails("is in "+fr, "kill", failed)
	s.fails("is a table", "kill", ex)
	mustContain(t, s.ok("kill", fr2), "stopping "+fr2+": 0 running, 4 pending")
	mustContain(t, s.ok("kill", fr2), "nothing left to stop")
	mustContain(t, s.ok("show", fr2), "■ 4 killed", "again from "+fr, "fake · killed\n")
	if line := find(t, s.ok("ps"), fr2+".*"); !strings.Contains(line, "  killed  ") || strings.Contains(line, "  done  ") {
		t.Errorf("a cancelled flow run is killed although 5 runs had succeeded: %s", line)
	}
	mustContain(t, s.ok("ps", "--json"), `"status": "killed"`)

	mustContain(t, s.ok("archive", fr2), "archived "+fr2)
	mustLack(t, s.ok("ps"), fr2)
	mustContain(t, s.ok("archive", fr2, "--restore"), "restored "+fr2)
}

func TestWrongIDsSayWhatTheCommandTakes(t *testing.T) {
	s := newTestService(t)
	for _, c := range [][]string{
		{"dr-12 is a draft", "ps", "dr-12"},
		{"runq logs 'ex-12/#1'", "logs", "ex-12"},
		{"logs takes a run", "logs", "pj-12"},
		{"kill takes a flow run (fr-…); lang is not an id", "kill", "lang"},
		{"wait takes flow runs (fr-…) and runs (tk-…); ex-12 is a table", "wait", "ex-12"},
		{"export takes a flow run", "export", "tk-12"},
		{"archive takes a flow run", "archive", "ex-12"},
		{"rename takes a project", "rename", "fr-12", "x"},
		{"name the table first", "tag", "fr-12", "eval"},
		{"--flow-run takes a flow run", "clean", "--flow-run", "ex-12", "--show"},
		{"--inputs goes with a run", "show", "fr-12", "--inputs"},
		{"runq draft --from fr-12", "draft", "fr-12"},
		{"use it with --from", "draft", "flow.yaml", "--all"},
		{"keeps the flow run's target", "draft", "--from", "fr-12", "-t", "x"},
		{"not both", "draft", "--from", "fr-12", "--all", "--run", "tk-1"},
		{"outside a terminal, submit takes a draft: runq draft flow.yaml", "submit", "flow.yaml"},
		{"write step=N", "draft", "flow.yaml", "--shard", "votes"},
		// Old ids and commands are simply not there (goal/no-compat-migrate).
		{`no project, flow or section is called "jb1234"`, "show", "jb1234"},
		{"unknown command", "job", "ls"},
		{"unknown flag: --wait", "ps", "--wait"},
	} {
		s.fails(c[0], c[1:]...)
	}
}

// ps, show and logs take what a person has at hand: a name, or an id of the
// neighbouring kind.
func TestReadingByNameAndNeighbour(t *testing.T) {
	s := newTestService(t)
	s.ok("section", "create", "p", "other")
	dir := t.TempDir()
	file := s.write(filepath.Join(dir, "lang.yaml"), testFlow)
	submit := func(file string) string {
		return find(t, s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	}
	mustContain(t, s.ok("ps", "p"), "no flow runs") // a project with nothing run yet
	fr := submit(file)
	tk := find(t, s.ok("ps", fr, "--all"), `tk-[0-9a-f]+`)
	ex := find(t, s.ok("show", fr), `ex-[0-9a-f]+`)
	mustContain(t, s.ok("ps", tk), fr+"  main/lang #1", "WAITS ON")
	mustContain(t, s.ok("ps", ex), fr, "1 queued · 8 waiting")
	for _, name := range []string{"p", "main", "lang", "LAN"} {
		mustContain(t, s.ok("ps", name), fr, "lang #1")
	}
	mustContain(t, s.ok("show", "lan"), fr+"  main/lang #1")
	s.fails("no run of "+fr+" has started yet", "logs", "lang")

	fr2 := submit(s.write(filepath.Join(dir, "lang2.yaml"), strings.Replace(strings.Replace(testFlow, "name: lang", "name: lang two", 1), "section: main", "section: other", 1)))
	mustContain(t, s.ok("show", "lang"), fr) // the exact name wins
	s.fails("runq show "+fr2, "show", "lan")
	mustLack(t, s.ok("ps", "other"), fr)
	mustContain(t, s.ok("show", "other"), fr2)
	s.fails(`no project, flow or section is called "lnag"; close to it: lang`, "ps", "lnag")

	s.setStatus("success", "step = 'prep'")
	s.setStatus("failed", "step = 'train'")
	s.fails("has 2 runs with a log; pick one", "logs", fr)
}

func TestFitRows(t *testing.T) {
	rows := func() [][]string {
		return [][]string{{"ID", "NAME", "SECTION", "NOTE"}, {"fr-1", strings.Repeat("名", 20), "lang-reward", strings.Repeat("n", 60)}, {"fr-2", "short", "main", ""}}
	}
	for _, c := range []struct {
		width int
		note  bool
		sect  bool
	}{{200, true, true}, {90, true, true}, {60, true, true}, {44, false, true}, {34, false, false}} {
		r := rows()
		fitRows(r, c.width, []int{3, 2}, []int{1, 3}, map[int]int{1: 20, 3: 10})
		var b strings.Builder
		_ = printRows(&b, "", r)
		for _, l := range strings.Split(b.String(), "\n") {
			if displayWidth(l) > c.width {
				t.Errorf("at %d columns a line takes %d: %s", c.width, displayWidth(l), l)
			}
		}
		if strings.Contains(b.String(), "NOTE") != c.note || strings.Contains(b.String(), "SECTION") != c.sect {
			t.Errorf("at %d columns:\n%s", c.width, b.String())
		}
	}
}

func TestSectionMoveNamesAFlow(t *testing.T) {
	s := newTestService(t)
	file := s.write(filepath.Join(t.TempDir(), "lang.yaml"), testFlow)
	fr := find(t, s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	s.ok("section", "create", "p", "other")
	mustContain(t, s.ok("section", "move", "other", fr), "flow main/lang → other")
	mustContain(t, s.ok("section", "move", "main", "other/lang", "--project", "p"), "flow other/lang → main")
	mustContain(t, s.ok("section", "move", "unsorted", find(t, s.ok("show", fr), `ex-[0-9a-f]+`)), "flow main/lang → unsorted")
	s.fails("needs --project", "section", "move", "main", "lang")
	s.fails("flows: unsorted/lang", "section", "move", "main", "nope", "--project", "p")
	// A rerun stays with the moved flow and finds its runs.
	mustContain(t, s.ok("draft", "--from", fr), "unsorted/lang", "0 to run, 9 reused", "none: nothing of "+fr+" failed", "--from "+fr+" --all")
}

// Runs two flow runs need go on when either is cancelled, unless --shared.
func TestKillStopsSharedRunsOnlyWhenAsked(t *testing.T) {
	s := newTestService(t)
	file := s.write(filepath.Join(t.TempDir(), "lang.yaml"), testFlow)
	fr := find(t, s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	s.setStatus("success", "step != 'eval'")
	fr2 := find(t, s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	mustContain(t, s.ok("kill", fr2), fr2+" has nothing of its own left to stop", "6 shared with "+fr+" keep going", "runq kill "+fr2+" --shared")
	mustContain(t, s.ok("kill", fr), "6 shared with "+fr2+" keep going")
	mustContain(t, s.ok("kill", fr2, "--shared"), "stopping "+fr2+": 0 running, 6 pending", fr+" loses the shared ones too")
	s.setStatus("killed", "status = 'killed'") // the service refreshes both
	mustContain(t, s.ok("show", fr2), "fake · killed\n")
	mustContain(t, s.ok("show", fr), "done (6 killed)")
}

// A cancelled flow run is over at once, whatever the runs it left to the
// other one do; when that one is cancelled too, nobody needs them.
func TestKillLeavesSharedRuns(t *testing.T) {
	s := newTestService(t)
	file := s.write(filepath.Join(t.TempDir(), "lang.yaml"), testFlow)
	fr := find(t, s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	s.setStatus("success", "step = 'prep'")
	s.setStatus("running", "step = 'train'")
	s.write(file, strings.Replace(testFlow, `"eval {{ckpt}}`, `"eval --v2 {{ckpt}}`, 1))
	fr2 := find(t, s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	mustContain(t, s.ok("kill", fr2), "stopping "+fr2+": 0 running, 6 pending", "2 shared with "+fr+" keep going")
	mustContain(t, s.ok("show", fr2), "fake · killed\n")
	mustContain(t, s.ok("show", fr), "fake · running\n")
	out := s.ok("kill", fr)
	mustContain(t, out, "stopping "+fr+": 2 running, 6 pending")
	if strings.Contains(out, "shared") {
		t.Errorf("a cancelled flow run still counts as needing its runs: %s", out)
	}
}

// A run being cancelled still says pending or running for a while; a draft
// made then must not lean on it.
func TestDraftDoesNotReuseRunsBeingCancelled(t *testing.T) {
	s := newTestService(t)
	file := s.write(filepath.Join(t.TempDir(), "lang.yaml"), testFlow)
	s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`))
	mustContain(t, s.ok("draft", file), "0 to run, 9 reused")
	if _, err := s.st.DB().Exec(`UPDATE runs SET kill_requested = 1 WHERE step = 'train'`); err != nil {
		t.Fatal(err)
	}
	mustContain(t, s.ok("draft", file), "8 to run, 1 reused", "its last run was killed")
}

func TestPsFreshRefreshesWhatIsLive(t *testing.T) {
	s := newTestService(t)
	mustContain(t, captureStderr(t, func() { s.ok("ps", "--fresh") }), "nothing to refresh")
	file := s.write(filepath.Join(t.TempDir(), "lang.yaml"), testFlow)
	s.ok("submit", find(t, s.ok("draft", file), `dr-[0-9a-f]+`))
	if s.lane.polls != 0 {
		t.Errorf("polled %d times with nothing running", s.lane.polls)
	}
	if e := captureStderr(t, func() { s.ok("ps", "--fresh") }); e != "" || s.lane.polls != 1 {
		t.Errorf("the target of the live flow run is polled once, without a word: %d polls, %q", s.lane.polls, e)
	}
}

func TestViewLsTakesAProject(t *testing.T) {
	s := newTestService(t)
	mustContain(t, s.ok("view", "ls", "p"), "no saved views")
	mustContain(t, s.ok("view", "ls", find(t, s.ok("project", "ls"), `pj-[0-9a-f]+`)), "no saved views")
	s.fails(`project "nope" not found`, "view", "ls", "nope")
	s.fails("different projects", "view", "ls", "p", "--project", "q")
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old }()
	fn()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestExportWritesTheFlowFileBack(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	plain := s.write(filepath.Join(dir, "lang.yaml"), testFlow)
	fr := find(t, s.ok("submit", find(t, s.ok("draft", plain), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	if got := s.ok("export", fr); got != testFlow {
		t.Errorf("an unchanged file comes back byte for byte:\n%s", got)
	}

	// What flags and the path decided is written down.
	bare := s.write(filepath.Join(dir, "bare.yaml"), strings.NewReplacer("project: p\n", "project: other  # ours\n", "section: main\n", "", "name: lang\n", "").Replace(testFlow))
	fr = find(t, s.ok("submit", find(t, s.ok("draft", bare, "-p", "p", "-s", "main"), `dr-[0-9a-f]+`)), `fr-[0-9a-f]+`)
	got := s.ok("export", fr)
	want := "# a study\nsection: main\nname: bare\nproject: p  # ours\n"
	if !strings.HasPrefix(got, want) {
		t.Errorf("export = %s\nwant it to start with\n%s", got, want)
	}
	out := filepath.Join(dir, "sub", "bare.yaml")
	_ = os.MkdirAll(filepath.Dir(out), 0o755)
	s.ok("export", fr, "-o", out)
	data, _ := os.ReadFile(out)
	mustLack(t, string(data), "name: bare") // the file's own name says it
	// and drafting what was exported is the same flow: everything reused
	mustContain(t, s.ok("draft", out), "0 to run, 9 reused")
}

func TestPinHeaderOnUnusualFiles(t *testing.T) {
	f := backend.FlowRunSummary{ID: "fr-1", Project: "p", Section: "KL 消融", Flow: "x", Target: "t2"}
	for _, src := range []string{
		"{project: q, steps: {a: {command: c}}}\n",
		"---\nproject: >-\n  q\nsteps: {a: {command: c}}\n",
		"project: q\ntarget: t1\nsteps: {a: {command: c}}",
	} {
		out, err := pinHeader(src, f, "t1")
		if err != nil {
			t.Fatal(err)
		}
		top, _, err := flowMapping(out)
		if err != nil {
			t.Fatalf("%q → %q: %v", src, out, err)
		}
		for k, want := range map[string]string{"project": "p", "section": "KL 消融", "name": "x", "target": "t2"} {
			if v := valueOf(top, k); v == nil || v.Value != want {
				t.Errorf("%q → %q: %s is not %s", src, out, k, want)
			}
		}
	}
}
