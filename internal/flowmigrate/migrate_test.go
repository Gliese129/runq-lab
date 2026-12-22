package flowmigrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/store"
)

// The schema as the last job/task release left it, from a real database.
//
//go:embed testdata/legacy_schema.sql
var legacySchema string

const (
	projOld = "pj0000000a"
	trainEx = "ex000000a1" // two submissions, a rerun cell, a scorer's records
	twinEx  = "ex000000a2" // same name and section as trainEx
	bareJob = "jb000000a3" // before rc6: no names at all
	evalEx  = "ex000000a4" // reads trainEx's directory; still queued
)

type oldTaskRow struct {
	id, job, name, params, command, status, external, superseded string
	seq, version                                                 int
	at                                                           int64
}

func legacyDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(legacySchema)
	exec(`INSERT INTO projects (name, id, config_json) VALUES ('p', ?, ?)`, projOld,
		`{"id":"`+projOld+`","project_name":"p","working_dir":"/w","command":"python train.py {{args}}","params":[{"name":"h_rt","scope":"scheduler"},{"name":"conc","scope":"infra"}]}`)
	exec(`INSERT INTO sections (id, project_id, name, created_at) VALUES ('sc00000001', ?, 'S', 1)`, projOld)
	exec(`INSERT INTO section_rules (project_id, section_id, kind, pattern) VALUES (?, 'sc00000001', 'name', '*x*')`, projOld)

	job := func(id, section, name, note, desc, status string, at int64, cfg string) {
		exec(`INSERT INTO jobs (id, project_name, description, note, config_json, status, total_tasks, target, created_at, finished_at, section_id) VALUES (?, 'p', ?, ?, ?, ?, 1, 'hpc', ?, ?, ?)`,
			id, desc, note, cfg, status, at, sql.NullInt64{Int64: at + 50, Valid: status != "pending"}, section)
	}
	batch := func(job string, seq int, at int64, name, command, cfg string) {
		exec(`INSERT INTO job_batches (job_id, seq, submitted_at, name, command, target, task_count, config_json) VALUES (?, ?, ?, ?, ?, 'hpc', 1, ?)`, job, seq, at, name, command, cfg)
	}
	task := func(r oldTaskRow) {
		var finished any
		if r.status != "pending" {
			finished = r.at + 20
		}
		exec(`INSERT INTO tasks (id, job_id, project_name, command, params_json, target, status, retry_count, max_retry, enqueued_at, finished_at, task_dir, log_path,
			external_id, run_name, batch_seq, superseded_by, version, location, target_generation)
			VALUES (?, ?, 'p', ?, ?, 'hpc', ?, 2, 3, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'ssh:u@h:22', 'gen')`,
			r.id, r.job, r.command, r.params, r.status, r.at, finished, "/w/.runq/"+projOld+"/"+r.job+"/"+r.id, "/w/.runq/"+projOld+"/"+r.job+"/"+r.id+".log",
			r.external, sql.NullString{String: r.name, Valid: r.name != ""}, r.seq, sql.NullString{String: r.superseded, Valid: r.superseded != ""}, r.version)
	}

	const trainCmd = "python train.py --lr {{lr}} --seed {{seed}}"
	trainCfg := `{"name":"train","baseline":"base","scheduler_params":["h_rt"],"source_path":"train.yaml"}`
	job(trainEx, "sc00000001", "train", "train", "Compared with "+bareJob+"; log in /w/"+bareJob+"/x", "partial", 100, trainCfg)
	batch(trainEx, 1, 100, "train", trainCmd, trainCfg)
	batch(trainEx, 2, 200, "train again", trainCmd, trainCfg)
	task(oldTaskRow{id: "tk000000b1", job: trainEx, name: "base", seq: 1, version: 1, at: 100, status: "failed", external: "11", superseded: "tk000000b3",
		params: `{"lr":1e-6,"seed":20261009,"h_rt":"1:00:00"}`, command: "python train.py --lr 0.000001 --seed 20261009"})
	// The same experiment params under another name: its own cell.
	task(oldTaskRow{id: "tk000000b2", job: trainEx, name: "twin", seq: 1, version: 1, at: 100, status: "success", external: "12",
		params: `{"lr":1e-6,"seed":20261009,"h_rt":"2:00:00"}`, command: "python train.py --lr 0.000001 --seed 20261009"})
	// The rerun differs only in external and infra params: the same cell.
	task(oldTaskRow{id: "tk000000b3", job: trainEx, name: "base", seq: 2, version: 4, at: 200, status: "success", external: "13",
		params: `{"lr":1e-6,"seed":20261009,"h_rt":"9:00:00","conc":8}`, command: "python train.py --lr 0.000001 --seed 20261009"})
	exec(`INSERT INTO cell_versions VALUES (?, 'base', 5), (?, 'twin', 1)`, trainEx, trainEx)
	exec(`INSERT INTO cell_picks VALUES (?, 'base', 'tk000000b3')`, trainEx)
	exec(`INSERT INTO job_usage VALUES (?, 1000, 10, 3, 400)`, trainEx)

	twinCfg := `{"name":"train"}`
	job(twinEx, "sc00000001", "train", "train", "", "killed", 300, twinCfg)
	batch(twinEx, 1, 300, "train", trainCmd, twinCfg)
	task(oldTaskRow{id: "tk000000b4", job: twinEx, name: "base", seq: 1, version: 1, at: 300, status: "killed", params: `{"lr":1,"seed":1}`, command: "python train.py --lr 1 --seed 1"})

	job(bareJob, "", "", "first try", "", "done", 50, `{"fixed_params":{"a":1}}`)
	batch(bareJob, 1, 50, "", "", `{"fixed_params":{"a":1}}`)
	task(oldTaskRow{id: "tk000000b5", job: bareJob, seq: 1, version: 1, at: 50, status: "success", params: `{"a":1,"m":"x"}`, command: "python train.py --a=1 --m=x"})
	task(oldTaskRow{id: "tk000000b6", job: bareJob, seq: 1, version: 1, at: 50, status: "success", params: `{"a":1,"m":"y"}`, command: "python train.py --a=1 --m=y"})

	dir := "/w/.runq/" + projOld + "/" + trainEx + "/tk000000b3/checkpoints/7"
	job(evalEx, "", "eval", "eval", "", "pending", 500, `{"name":"eval"}`)
	batch(evalEx, 1, 500, "eval", "python eval.py "+dir, `{"name":"eval"}`)
	task(oldTaskRow{id: "tk000000b7", job: evalEx, name: "e", seq: 1, version: 1, at: 500, status: "pending", external: "777", params: `{}`, command: "python eval.py " + dir})

	for _, id := range []string{"tk000000b1", "tk000000b3"} {
		exec(`INSERT INTO metric_summary VALUES (?, ?, 'loss', 0.1, 2, 0.5, 190, 7)`, id, trainEx)
		exec(`INSERT INTO task_links VALUES (?, 'wandb', 'http://w/`+id+`')`, id)
	}
	exec(`INSERT INTO metrics_ingest VALUES ('tk000000b3', 10, 10, 1), ('tk0000dead', 0, 0, 1)`)
	exec(`INSERT INTO file_ingest VALUES ('tk000000b3', 'results', 9, 9, 1, 0)`)
	exec(`INSERT INTO result_records VALUES ('tk000000b3', ?, 5, '{}', '{"acc":0.5}')`, trainEx)
	for _, src := range []string{"tk000000b3", "tk000000b3@scorer", "tk0000dead"} {
		exec(`INSERT INTO record_latest VALUES (?, ?, 'eval', '{}', 1, 5, '{"bench":"m"}', '{"acc":0.5}', '[]')`, src, trainEx)
		exec(`INSERT INTO record_schema VALUES (?, ?, 'eval', '["bench"]', '["acc"]', '', '{}')`, src, trainEx)
	}
	exec(`INSERT INTO source_observations VALUES ('tk000000b3', 6, 1, NULL, NULL)`)
	exec(`INSERT INTO views (project_name, name, spec_json, updated_at, section_id) VALUES ('p', 'v', ?, 77, 'sc00000001')`,
		`{"view":"v","project":"p","jobs":["`+trainEx+`"],"section":"eval","rows":["cell","bench"],"expect":{"cell":["base"],"bench":["m"]},"columns":[{"name":"Acc","value":"acc"}],"charts":[{"template":"compare","x":"bench","y":"Acc","color":"cell"}],"pivot":{"axis":"bench"}}`)
	exec(`INSERT INTO drafts (id, project_id, rev, status, config_json, source_path, created_at, updated_at) VALUES ('dr00000001', ?, 1, 'open', '{"name":"next"}', 'next.yaml', 1, 1)`, projOld)
	return path
}

func migrate(t *testing.T, from string) (string, *Report) {
	t.Helper()
	to := filepath.Join(t.TempDir(), "new.db")
	rep, err := Run(context.Background(), Options{From: from, To: to, Now: time.Unix(1000, 0)})
	if err != nil {
		t.Fatalf("migrate: %v\n%+v", err, rep)
	}
	return to, rep
}

func one(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var v sql.NullString
	if err := db.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

func TestMigrate(t *testing.T) {
	to, rep := migrate(t, legacyDB(t))
	st, err := store.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, db := context.Background(), st.DB()
	want := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %q, want %q", what, got, want)
		}
	}

	// Ids, names, sections.
	want("project id", one(t, db, `SELECT id || json_extract(config_json, '$.id') FROM projects`), "pj-0000000apj-0000000a")
	want("second table of one name", one(t, db, `SELECT name FROM experiments WHERE id = 'ex-000000a2'`), "train (2)")
	want("note names an unnamed job", one(t, db, `SELECT name FROM experiments WHERE id = 'ex-000000a3'`), "first try")
	want("description ids", one(t, db, `SELECT description FROM experiments WHERE id = 'ex-000000a1'`), "Compared with ex-000000a3; log in /w/"+bareJob+"/x")
	want("flow section", one(t, db, `SELECT s.name FROM flows f JOIN sections s ON s.id = f.section_id JOIN experiments e ON e.flow_id = f.id WHERE e.id = 'ex-000000a1'`), "S")

	// Cells: name + experiment params; versions kept, the counter too.
	cells, err := st.ListCells(ctx, "ex-000000a1")
	if err != nil || len(cells) != 2 {
		t.Fatalf("cells = %+v, %v", cells, err)
	}
	b1, _ := st.GetRun(ctx, "tk-000000b1")
	b3, _ := st.GetRun(ctx, "tk-000000b3")
	if b1 == nil || b3 == nil || b1.CellID != b3.CellID || b1.Version != 1 || b3.Version != 4 {
		t.Fatalf("rerun: %+v / %+v", b1, b3)
	}
	want("last version", one(t, db, `SELECT last_version FROM cells WHERE id = ?`, b3.CellID), "5")
	want("cell params", one(t, db, `SELECT params_json FROM cells WHERE id = ?`, b3.CellID), `{"cell":"base","lr":1e-6,"seed":20261009}`)
	want("baseline", one(t, db, `SELECT baseline_cell FROM experiments WHERE id = 'ex-000000a1'`), b3.CellID)
	want("cells of unnamed runs", one(t, db, `SELECT COUNT(*) FROM cells WHERE experiment_id = 'ex-000000a3'`), "2")
	want("shown", one(t, db, `SELECT group_concat(run_id) FROM (SELECT run_id FROM shown_runs WHERE experiment_id = 'ex-000000a1' ORDER BY run_id)`), "tk-000000b2,tk-000000b3")

	// Execution facts, and directories in the old spelling.
	want("task dir", b3.TaskDir, "/w/.runq/"+projOld+"/"+trainEx+"/tk000000b3")
	want("external id", b3.ExternalID, "13")
	want("location", b3.Location, "ssh:u@h:22")
	want("retries", one(t, db, `SELECT retry_count || '/' || max_retry FROM runs WHERE id = 'tk-000000b3'`), "2/3")
	want("no made-up timing", one(t, db, `SELECT COUNT(*) FROM runs WHERE timing_json IS NOT NULL`), "0")
	fr, err := st.GetFlowRun(ctx, b3.FlowRunID)
	if err != nil || fr.Seq != 2 || fr.Status != "done" || fr.Note != "train again" || fr.CreatedAt.Unix() != 200 || fr.FinishedAt == nil || fr.FinishedAt.Unix() != 220 {
		t.Errorf("second flow run = %+v, %v", fr, err)
	}

	// What the command reads is recorded, without an edge.
	want("input", one(t, db, `SELECT kind || ' ' || source || ' ' || path FROM run_inputs WHERE run_id = 'tk-000000b7'`),
		"path detected /w/.runq/"+projOld+"/"+trainEx+"/tk000000b3/checkpoints/7")
	if ups, err := st.RunUpstreams(ctx, "tk-000000b7"); err != nil || len(ups) != 0 {
		t.Errorf("upstreams = %v, %v", ups, err)
	}

	// Results.
	want("records", one(t, db, `SELECT group_concat(run_id) FROM (SELECT run_id FROM record_latest ORDER BY run_id)`), "tk-000000b3,tk-000000b3@scorer")
	want("metric owner", one(t, db, `SELECT DISTINCT experiment_id FROM metric_summary`), "ex-000000a1")
	want("usage per flow run", one(t, db, `SELECT COUNT(*) FROM flow_run_usage`), "2")

	// The saved view still shows the cell by its name.
	v, err := st.GetView(ctx, "p", "v")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v.Spec.Rows, []string{"param.cell", "bench"}) || v.Spec.Charts[0]["color"] != "param.cell" || v.Spec.Expect["param.cell"] == nil || v.UpdatedAt != 77 || v.InSection != "S" {
		t.Errorf("view = %+v", v)
	}
	in, err := st.ViewInput(ctx, v.Spec, nil)
	if err != nil || len(in.Records) != 2 || in.Records[0].Params["cell"] != "base" {
		t.Errorf("view input = %+v, %v", in.Records, err)
	}

	// Report.
	if len(rep.Live) != 1 || rep.Live[0].ExternalID != "777" || rep.Live[0].Run != "tk-000000b7" {
		t.Errorf("live = %+v", rep.Live)
	}
	if len(rep.Renamed) != 1 || len(rep.OpenDrafts) != 1 || len(rep.Pins) != 1 || rep.Pins[0].Lost || rep.DetectedInputs != 1 || len(rep.UnknownInputs) != 0 {
		t.Errorf("report = %+v", rep)
	}
	if rep.leftIn("record_latest") != 1 || rep.leftIn("metrics_ingest") != 1 {
		t.Errorf("left behind = %v", rep.LeftBehind)
	}
}

// The old model killed single cells. Such a submission was not cancelled: it
// keeps the status it had, also when the status is worked out again.
func TestMigratedKillsAreNotCancels(t *testing.T) {
	from := legacyDB(t)
	old, err := sql.Open("sqlite", from)
	if err != nil {
		t.Fatal(err)
	}
	for i, tk := range []struct{ id, job, status string }{
		{"tk000000c1", "ex000000c0", "success"}, {"tk000000c2", "ex000000c0", "killed"},
		{"tk000000c3", "ex000000c9", "success"}, {"tk000000c4", "ex000000c9", "failed"}, {"tk000000c5", "ex000000c9", "killed"},
	} {
		for _, q := range []string{
			`INSERT OR IGNORE INTO jobs (id, project_name, note, config_json, status, total_tasks, target, created_at, finished_at) VALUES ('` + tk.job + `', 'p', '` + tk.job + `', '{}', 'done', 2, 'hpc', 600, 700)`,
			`INSERT OR IGNORE INTO job_batches (job_id, seq, submitted_at, target, task_count, config_json) VALUES ('` + tk.job + `', 1, 600, 'hpc', 2, '{}')`,
			fmt.Sprintf(`INSERT INTO tasks (id, job_id, project_name, command, params_json, target, status, enqueued_at, finished_at, run_name, batch_seq, version)
				VALUES ('%s', '%s', 'p', 'x', '{"i":%d}', 'hpc', '%s', 600, 650, 'r%d', 1, 1)`, tk.id, tk.job, i, tk.status, i),
		} {
			if _, err := old.Exec(q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	old.Close()
	to, _ := migrate(t, from)
	st, err := store.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n := one(t, st.DB(), `SELECT COUNT(*) FROM flow_runs WHERE cancelled_at IS NOT NULL`); n != "0" {
		t.Errorf("%s migrated flow runs count as cancelled", n)
	}
	for run, want := range map[string]string{"tk-000000c1": "done", "tk-000000c3": "partial"} {
		r, err := st.GetRun(context.Background(), run)
		if err != nil || r == nil {
			t.Fatalf("%s: %+v, %v", run, r, err)
		}
		fr, err := st.GetFlowRun(context.Background(), r.FlowRunID)
		if err != nil || fr.Status != want {
			t.Errorf("%s migrated as %s, %v; want %s", r.FlowRunID, fr.Status, err, want)
		}
		if again, _, err := st.RefreshFlowRun(context.Background(), r.FlowRunID, false); err != nil || again != want {
			t.Errorf("%s worked out again: %s, %v; want %s", r.FlowRunID, again, err, want)
		}
	}
}

// A rebuilt flow file plans the same cells, so a later submission of the
// same flow finds what already ran.
func TestRebuiltSourceFindsWhatRan(t *testing.T) {
	to, rep := migrate(t, legacyDB(t))
	if len(rep.NoSource) != 0 {
		t.Errorf("no source: %v", rep.NoSource)
	}
	st, err := store.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fr, err := st.GetFlowRun(context.Background(), "fr-000000a1")
	if err != nil {
		t.Fatal(err)
	}
	var spec flowRunSpec
	if err := json.Unmarshal([]byte(fr.SpecJSON), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Migrated.Job != trainEx || spec.Migrated.RunNames["tk-000000b2"] != "twin" {
		t.Errorf("migrated = %+v", spec.Migrated)
	}
	f, err := flow.Parse([]byte(spec.Source), "")
	if err != nil {
		t.Fatalf("%v\n%s", err, spec.Source)
	}
	if !strings.Contains(spec.Source, "seed: 20261009") {
		t.Errorf("source:\n%s", spec.Source)
	}
	plan, err := flow.Expand(f, flow.Env{Rules: flow.Rules{External: map[string]bool{"h_rt": true}, Infra: map[string]bool{"conc": true}}})
	if err != nil {
		t.Fatal(err)
	}
	for i, wantRuns := range []int{2, 1} { // base ran twice, twin once
		r := plan.Runs[i]
		execs, err := st.Executions(context.Background(), fr.FlowID, r.Into, r.Step, r.CellKey)
		if err != nil || len(execs) != wantRuns || execs[0].Template != r.Template {
			t.Errorf("%s: executions = %+v, %v", r.Key, execs, err)
		}
	}
}

func dump(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var b strings.Builder
	var tables []string
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	for _, n := range tables {
		rows, err := db.Query(`SELECT * FROM ` + n)
		if err != nil {
			t.Fatal(err)
		}
		names, _ := rows.Columns()
		for rows.Next() {
			v, err := scanAny(rows, len(names))
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, n, v)
		}
		rows.Close()
	}
	return b.String()
}

func TestMigrateIsRepeatableAndLeavesTheOldDatabaseAlone(t *testing.T) {
	from := legacyDB(t)
	hash := func() [32]byte {
		raw, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(raw)
	}
	before := hash()
	a, _ := migrate(t, from)
	b, _ := migrate(t, from)
	if dump(t, a) != dump(t, b) {
		t.Error("two migrations of one database differ")
	}
	if hash() != before {
		t.Error("the old database changed")
	}
	if _, err := Run(context.Background(), Options{From: from, To: a}); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("overwriting: %v", err)
	}
	if _, err := Run(context.Background(), Options{From: a, To: filepath.Join(t.TempDir(), "x.db")}); err == nil {
		t.Error("migrated a database that is already migrated")
	}
}

// A run that cannot be placed stops the migration and leaves no file.
func TestMigrateFailsWhole(t *testing.T) {
	from := legacyDB(t)
	db, err := sql.Open("sqlite", from)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE tasks SET batch_seq = 9 WHERE id = 'tk000000b2'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	dir := t.TempDir()
	if _, err := Run(context.Background(), Options{From: from, To: filepath.Join(dir, "new.db")}); err == nil || !strings.Contains(err.Error(), "tk000000b2") {
		t.Errorf("err = %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// The check catches a value that did not arrive as it was.
func TestVerifyFindsADifference(t *testing.T) {
	ctx := context.Background()
	old, err := openOld(ctx, legacyDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	st, err := store.Open(filepath.Join(t.TempDir(), "new.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &migrator{ctx: ctx, old: old, st: st, rep: &Report{}}
	for _, f := range []func() error{m.load, m.copyProjects, m.jobs, m.copyData, m.views} {
		if err := f(); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{`UPDATE runs SET external_id = '99' WHERE id = 'tk-000000b3'`, `UPDATE metric_summary SET last = 0.6 WHERE run_id = 'tk-000000b1'`,
		`DELETE FROM run_links WHERE run_id = 'tk-000000b1'`} {
		if err := m.exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.verify(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(m.rep.Mismatches, "\n")
	for _, want := range []string{"tk-000000b3: external_id was 13, is 99", "metric_summary: the rows differ", "task_links → run_links: 1 rows, expected 2"} {
		if !strings.Contains(all, want) {
			t.Errorf("mismatches miss %q:\n%s", want, all)
		}
	}
}
