package flowmigrate

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/store"
)

// A pipeline as it was submitted before flows: preparation, then training
// held on its job; a second training on the same preparation, held on the
// first one only for its place in the queue.
func pipelineDB(t *testing.T) string {
	t.Helper()
	path := legacyDB(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	add := func(job, task, name, cmd, hold, status, external, params string, at int64) {
		t.Helper()
		env := "{}"
		if hold != "" {
			env = `{"RUNQ_HOLD_JID":"` + hold + `","KEEP":"1"}`
		}
		cfg := `{"name":"` + name + `","overrides":{"env":` + env + `,"gpus_per_task":4}}`
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT OR IGNORE INTO jobs (id, project_name, config_json, status, target, created_at) VALUES (?, 'p', ?, ?, 'hpc', ?)`, []any{job, cfg, status, at}},
			{`INSERT INTO job_batches (job_id, seq, submitted_at, name, command, target, config_json) SELECT ?, COUNT(*) + 1, ?, ?, ?, 'hpc', ? FROM job_batches WHERE job_id = ?`, []any{job, at, name, cmd, cfg, job}},
			{`INSERT INTO tasks (id, job_id, project_name, command, params_json, target, status, enqueued_at, task_dir, external_id, run_name, batch_seq, version, env_json, location)
				SELECT ?, ?, 'p', ?, ?, 'hpc', ?, ?, ?, ?, ?, MAX(seq), 1, ?, 'ssh:u@h:22' FROM job_batches WHERE job_id = ?`, []any{task, job, cmd, params, status, at, "/w/" + job + "/" + task, external, task, env, job}},
			{`INSERT INTO job_usage VALUES (?, 100, 1, 1, 9) ON CONFLICT DO NOTHING`, []any{job}},
		} {
			if _, err := db.Exec(q.sql, q.args...); err != nil {
				t.Fatalf("%s: %v", q.sql, err)
			}
		}
	}
	add("ex000000c1", "tk000000d1", "prepare", "python prepare.py", "", "running", "901", `{"n":1}`, 600)
	add("ex000000c2", "tk000000d2", "fit", "python fit.py", "901", "pending", "902", `{"n":1}`, 610)
	add("ex000000c2", "tk000000d3", "fit", "python fit.py", "902", "pending", "903", `{"n":2}`, 620)
	return path
}

const pipelinePlan = `
chain:
  - table: ex-000000c2
    name: pipeline
    steps: [prepare, train]
    flow_runs:
      - {prepare: tk-000000d1, train: tk-000000d2}
      - {prepare: tk-000000d1, train: tk-000000d3}
    queue_only: [tk-000000d3]
`

func tidyPipeline(t *testing.T, plan string) (*store.Store, *TidyReport, error) {
	t.Helper()
	from, _ := migrate(t, pipelineDB(t))
	to := filepath.Join(t.TempDir(), "x.db")
	rep, err := Tidy(context.Background(), from, to, tidyPlan(t, plan))
	if err != nil {
		return nil, rep, err
	}
	st, err := store.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, rep, nil
}

type storeHistory struct {
	st   *store.Store
	flow string
}

func (h storeHistory) Executions(id flow.Identity) ([]flow.PriorExec, error) {
	execs, err := h.st.Executions(context.Background(), h.flow, id.Table, id.Step, id.CellKey)
	var out []flow.PriorExec
	for _, e := range execs {
		out = append(out, flow.PriorExec{RunIDs: e.RunIDs, Status: e.Status, Template: e.Template, Upstreams: e.Upstreams})
	}
	return out, err
}

func TestChainMakesOneFlowRunPerAttempt(t *testing.T) {
	st, rep, err := tidyPipeline(t, pipelinePlan)
	if err != nil {
		t.Fatalf("%v\n%+v", err, rep)
	}
	ctx, db := context.Background(), st.DB()
	for _, c := range []struct{ what, q, want string }{
		{"flow runs", `SELECT group_concat(fr.id || ' #' || fr.seq || ' ' || fr.status || ' ' || fr.created_at) FROM (SELECT * FROM flow_runs ORDER BY seq) fr JOIN flows f ON f.id = fr.flow_id WHERE f.name = 'pipeline'`,
			"fr-000000c2 #1 running 600," + derivedID("fr", "ex000000c2", "2") + " #2 running 620"},
		{"the preparation's flow and table", `SELECT (SELECT COUNT(*) FROM flows WHERE name = 'prepare') + (SELECT COUNT(*) FROM experiments WHERE name = 'prepare')`, "0"},
		{"members", `SELECT group_concat(run_id || ' ' || step || ' ' || role) FROM (SELECT m.* FROM flow_run_members m JOIN flow_runs fr ON fr.id = m.flow_run_id WHERE run_id LIKE 'tk-000000d%' ORDER BY fr.seq, m.run_id)`,
			"tk-000000d1 prepare new,tk-000000d2 train new,tk-000000d1 prepare reused,tk-000000d3 train new"},
		{"edges", `SELECT group_concat(run_id || '<' || upstream_run_id || ' ' || kind || ' ' || source) FROM run_inputs WHERE run_id LIKE 'tk-000000d%'`,
			"tk-000000d2<tk-000000d1 wait ref,tk-000000d3<tk-000000d1 wait ref"},
		{"usage", `SELECT SUM(bytes) || '/' || SUM(run_count) FROM flow_run_usage WHERE flow_run_id = 'fr-000000c2'`, "200/2"},
		{"environment that ran", `SELECT json_extract(env_json, '$.RUNQ_HOLD_JID') FROM runs WHERE id = 'tk-000000d2'`, "901"},
	} {
		if got := one(t, db, c.q); got != c.want {
			t.Errorf("%s = %q, want %q", c.what, got, c.want)
		}
	}
	// Both runs are unfinished: only their place changed.
	for id, ext := range map[string]string{"tk-000000d1": "901", "tk-000000d2": "902"} {
		r, err := st.GetRun(ctx, id)
		if err != nil || r.ExternalID != ext || r.Location != "ssh:u@h:22" || !strings.HasPrefix(r.TaskDir, "/w/ex000000c") {
			t.Errorf("run %s = %+v, %v", id, r, err)
		}
	}
	if ups, err := st.RunUpstreams(ctx, "tk-000000d2"); err != nil || len(ups) != 1 || ups[0].ExternalID != "901" {
		t.Errorf("upstreams = %+v, %v", ups, err)
	}
	if len(rep.Live) != 4 || len(rep.Chains) != 2 { // the fixture's own queued run too
		t.Errorf("report = %+v", rep)
	}

	// The flow file waits by step name, not by job id, and submitting it
	// again finds both runs.
	s := specOf(t, st, "fr-000000c2")
	if strings.Contains(s.Source, holdEnv) || !strings.Contains(s.Source, "@prepare") || !strings.Contains(s.Source, "KEEP") {
		t.Errorf("source:\n%s", s.Source)
	}
	if s.Tidied == nil || len(s.Tidied.Joined) != 1 || s.Tidied.Joined[0].Migrated.Job != "ex000000c1" || s.Tidied.Joined[0].Was.TableName != "prepare" {
		t.Errorf("tidied = %+v", s.Tidied)
	}
	f, err := flow.Parse([]byte(s.Source), "")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := flow.Expand(f, flow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	fr, err := st.GetFlowRun(ctx, "fr-000000c2")
	if err != nil {
		t.Fatal(err)
	}
	if err := flow.Decide(plan, storeHistory{st, fr.FlowID}, flow.DecideOptions{}); err != nil {
		t.Fatal(err)
	}
	var reused [][]string
	for _, r := range plan.Runs {
		reused = append(reused, r.Reused)
	}
	if want := [][]string{{"tk-000000d1"}, {"tk-000000d2"}}; !reflect.DeepEqual(reused, want) {
		t.Errorf("reused = %v, want %v", reused, want)
	}
}

// Cancelling a flow run stops the runs born in it and leaves those it
// reused, so each run has to be born where it was really started.
func TestChainRunsBelongWhereTheyStarted(t *testing.T) {
	st, _, err := tidyPipeline(t, pipelinePlan)
	if err != nil {
		t.Fatal(err)
	}
	second := derivedID("fr", "ex000000c2", "2")
	for fr, want := range map[string]string{"fr-000000c2": "tk-000000d1,tk-000000d2", second: "tk-000000d3"} {
		if got := one(t, st.DB(), `SELECT group_concat(id) FROM (SELECT id FROM runs WHERE flow_run_id = ? ORDER BY id)`, fr); got != want {
			t.Errorf("runs born in %s = %s, want %s", fr, got, want)
		}
	}
	if got := one(t, st.DB(), `SELECT COUNT(*) FROM flow_runs WHERE cancelled_at IS NOT NULL`); got != "0" {
		t.Errorf("%s flow runs marked cancelled", got)
	}
}

func TestChainRefusesACancelledFlowRun(t *testing.T) {
	from, _ := migrate(t, pipelineDB(t))
	st, err := store.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkFlowRunCancelled(context.Background(), "fr-000000c1"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	_, err = Tidy(context.Background(), from, filepath.Join(t.TempDir(), "x.db"), tidyPlan(t, pipelinePlan))
	if err == nil || !strings.Contains(err.Error(), "was cancelled as a whole") {
		t.Errorf("err = %v", err)
	}
}

func TestChainRefusesWhatWasNotDeclared(t *testing.T) {
	for _, c := range []struct{ name, plan, want string }{
		{"a hold on another job", strings.Replace(pipelinePlan, "    queue_only: [tk-000000d3]\n", "", 1), "waited for job 902"},
		{"a real hold called queue only", strings.Replace(pipelinePlan, "[tk-000000d3]", "[tk-000000d2, tk-000000d3]", 1), "waited for the step before it"},
		{"no hold at all", `chain: [{table: ex-000000c2, steps: [a, b], flow_runs: [{a: tk-000000b7, b: tk-000000d2}]}]`, "waited for job 901"},
		{"the attempt that started the preparation left out", strings.Replace(pipelinePlan, "      - {prepare: tk-000000d1, train: tk-000000d2}\n", "", 1), "never said"},
		{"the wrong last step", `chain: [{table: ex-000000c2, steps: [train, prepare], flow_runs: [{train: tk-000000d2, prepare: tk-000000d1}]}]`, "only the last step fills"},
	} {
		if _, _, err := tidyPipeline(t, c.plan); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
