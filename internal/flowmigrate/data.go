package flowmigrate

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/gliese129/runq-lab/internal/views"
)

// tableCopy moves one table's rows as they are, renaming columns and ids.
type tableCopy struct {
	from, to string // to: "" = the same name
	cols     []column
	owner    string // old column naming a run or result source; rows of runs that are gone stay behind
}

type column struct {
	from, to string
	kind     string // "" = as is, id = an id, source = "<task>@<producer>"
}

// cols parses "old>new:kind" specs (">new" and ":kind" optional).
func cols(specs ...string) []column {
	out := make([]column, len(specs))
	for i, s := range specs {
		name, kind, _ := strings.Cut(s, ":")
		from, to, ok := strings.Cut(name, ">")
		if !ok {
			to = from
		}
		out[i] = column{from: from, to: to, kind: kind}
	}
	return out
}

func (c tableCopy) target() string {
	if c.to == "" {
		return c.from
	}
	return c.to
}

func (c tableCopy) names(to bool) string {
	out := make([]string, len(c.cols))
	for i, col := range c.cols {
		out[i] = col.from
		if to {
			out[i] = col.to
		}
	}
	return strings.Join(out, ", ")
}

// dataTables are the tables that hold what runs reported.
var dataTables = []tableCopy{
	{from: "metric_summary", owner: "task_id", cols: cols("task_id>run_id:id", "job_id>experiment_id:id", "key", "min", "max", "last", "last_ts", "count")},
	{from: "metrics_ingest", owner: "task_id", cols: cols("task_id>run_id:id", "file_size", "parsed_offset", "final")},
	{from: "result_records", owner: "task_id", cols: cols("task_id>run_id:id", "job_id>experiment_id:id", "ts", "axes_json", "metrics_json")},
	{from: "task_links", to: "run_links", owner: "task_id", cols: cols("task_id>run_id:id", "name", "url")},
	{from: "file_ingest", owner: "task_id", cols: cols("task_id>run_id:id", "file", "file_size", "parsed_offset", "final", "dropped_count")},
	{from: "record_latest", owner: "task_id", cols: cols("task_id>run_id:source", "job_id>experiment_id:id", "section", "key_json", "step", "ts", "axes_json", "metrics_json", "index_json")},
	{from: "record_schema", owner: "source_id", cols: cols("source_id:source", "job_id>experiment_id:id", "section", "axes_json", "metrics_json", "warning", "kinds_json")},
	{from: "source_observations", owner: "source_id", cols: cols("source_id:source", "observed_at", "step", "last_output_at", "last_heartbeat_at")},
	{from: "target_generations", cols: cols("target", "generation", "config_json", "reason", "retired_at", "done_at")},
	{from: "sync_state", cols: cols("target", "resource", "last_success", "last_attempt", "last_error")},
}

// droppedTables have no place in the new model. A row in one of them is
// reported, except where the note says why it cannot matter.
var droppedTables = map[string]string{
	"drafts":             "草稿不再持久保存；已提交的草稿内容在流程运行的快照里",
	"job_snapshots":      "job.json 已经删掉，只是它的内容哈希",
	"cell_versions":      "并入 cells.last_version",
	"cell_picks":         "单格固定版本已取消；见“固定过的版本”",
	"checkpoints":        "v0.6.0 起不再写入",
	"consumers":          "consumer 已删除",
	"consumer_metrics":   "consumer 已删除",
	"source_file_ingest": "consumer 已删除",
	"store_migrations":   "旧库自己的迁移记录",
}

func (m *migrator) copyData() error {
	for _, c := range dataTables {
		if err := m.copyTable(c); err != nil {
			return fmt.Errorf("%s: %w", c.from, err)
		}
	}
	// A job's directory holds every submission's runs, so each of its flow
	// runs carries the job's measurement: bytes per run stay right, and
	// nothing is measured again.
	for _, j := range m.jobList {
		for _, b := range j.batches {
			if err := m.each(`SELECT bytes, files, task_count, measured_at FROM job_usage WHERE job_id = ?`, func(r *sql.Rows) error {
				var v [4]int64
				if err := r.Scan(&v[0], &v[1], &v[2], &v[3]); err != nil {
					return err
				}
				return m.exec(`INSERT INTO flow_run_usage (flow_run_id, bytes, files, run_count, measured_at) VALUES (?, ?, ?, ?, ?)`, b.frID, v[0], v[1], v[2], v[3])
			}, j.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyTable copies a table in one transaction. Rows of runs the old
// database no longer has are left behind and reported.
func (m *migrator) copyTable(c tableCopy) error {
	tx, err := m.st.DB().BeginTx(m.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(m.ctx, fmt.Sprintf(`INSERT INTO %s (%s) VALUES (?%s)`, c.target(), c.names(true), strings.Repeat(", ?", len(c.cols)-1)))
	if err != nil {
		return err
	}
	defer stmt.Close()
	if err := m.each(fmt.Sprintf(`SELECT %s FROM %s ORDER BY rowid`, c.names(false), c.from), func(r *sql.Rows) error {
		row, err := scanAny(r, len(c.cols))
		if err != nil {
			return err
		}
		if gone := m.goneOwner(c, row); gone != "" {
			m.rep.leftBehind(c.from, gone)
			return nil
		}
		m.renameRow(c, row)
		_, err = stmt.ExecContext(m.ctx, row...)
		return err
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// goneOwner is the run a row belongs to when the old database has no such
// run any more ("" = it has).
func (m *migrator) goneOwner(c tableCopy, row []any) string {
	if c.owner == "" {
		return ""
	}
	for i, col := range c.cols {
		if col.from == c.owner {
			id, _, _ := strings.Cut(fmt.Sprint(row[i]), "@")
			if _, ok := m.ids[id]; !ok {
				return id
			}
		}
	}
	return ""
}

func (m *migrator) renameRow(c tableCopy, row []any) {
	for i, col := range c.cols {
		s, ok := row[i].(string)
		if !ok {
			continue
		}
		switch col.kind {
		case "id":
			row[i] = NewID(s)
		case "source":
			row[i] = newSource(s)
		}
	}
}

func scanAny(r *sql.Rows, n int) ([]any, error) {
	row, ptr := make([]any, n), make([]any, n)
	for i := range row {
		ptr[i] = &row[i]
	}
	if err := r.Scan(ptr...); err != nil {
		return nil, err
	}
	for i, v := range row {
		if b, ok := v.([]byte); ok {
			row[i] = string(b)
		}
	}
	return row, nil
}

// views copies the saved views, pointing them at the tables' new ids and at
// the param that now holds the cell's name.
func (m *migrator) views() error {
	return m.each(`SELECT project_name, name, spec_json, source_path, templates_json, updated_at, section_id FROM views ORDER BY rowid`, func(r *sql.Rows) error {
		row, err := scanAny(r, 7)
		if err != nil {
			return err
		}
		name := fmt.Sprintf("%v/%v", row[0], row[1])
		spec, changed, err := m.rewriteView(row[2].(string))
		if err != nil {
			return fmt.Errorf("view %s: %w", name, err)
		}
		row[2] = spec
		templates := row[4].(string)
		for old, id := range m.ids {
			templates = strings.ReplaceAll(templates, old, id)
		}
		row[4] = templates
		if changed {
			path, _ := row[3].(string)
			m.rep.Views = append(m.rep.Views, ViewChange{View: name, SourcePath: path})
		}
		if err := m.exec(`INSERT INTO views (project_name, name, spec_json, source_path, templates_json, updated_at, section_id) VALUES (?, ?, ?, ?, ?, ?, ?)`, row...); err != nil {
			return err
		}
		return m.copyViewCache(row[0], row[1])
	})
}

func (m *migrator) copyViewCache(proj, view any) error {
	return m.each(`SELECT project_name, view_name, source, ran_at, updated_at, ok, json, stderr_tail FROM view_source_cache WHERE project_name = ? AND view_name = ?`, func(r *sql.Rows) error {
		row, err := scanAny(r, 8)
		if err != nil {
			return err
		}
		return m.exec(`INSERT INTO view_source_cache (project_name, view_name, source, ran_at, updated_at, ok, json, stderr_tail) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, row...)
	}, proj, view)
}

// rewriteView changes a view's spec: ids in the new spelling and, wherever
// a key names the cell, the param "cell".
func (m *migrator) rewriteView(raw string) (string, bool, error) {
	var s views.Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return "", false, err
	}
	const key = "param." + CellParam
	rename := func(k string) string {
		if k == views.CellKey {
			return key
		}
		return k
	}
	list := func(in []string) {
		for i := range in {
			in[i] = rename(in[i])
		}
	}
	list(s.Rows)
	s.Expect, s.Filter = renameKeys(s.Expect, rename), renameKeys(s.Filter, rename)
	s.Baseline, s.KeyFormats = renameKeys(s.Baseline, rename), renameKeys(s.KeyFormats, rename)
	if s.Pivot != nil {
		s.Pivot.Axis = rename(s.Pivot.Axis)
	}
	if s.Aggregate != nil {
		list(s.Aggregate.Over)
	}
	for _, c := range s.Charts {
		for slot, v := range c {
			switch v := v.(type) {
			case string:
				if slot != "template" {
					c[slot] = rename(v)
				}
			case []any:
				for i := range v {
					if str, ok := v[i].(string); ok {
						v[i] = rename(str)
					}
				}
			}
		}
	}
	switch jobs := s.Jobs.(type) {
	case []any:
		for i := range jobs {
			if id, ok := jobs[i].(string); ok {
				jobs[i] = NewID(id)
			}
		}
	}
	for i := range s.Extra {
		s.Extra[i].Job = NewID(s.Extra[i].Job)
	}
	s.Title, s.Legend = m.rewriteText(s.Title), m.rewriteText(s.Legend)
	out, err := json.Marshal(s)
	if err != nil {
		return "", false, err
	}
	var before, after any
	_ = json.Unmarshal([]byte(raw), &before)
	_ = json.Unmarshal(out, &after)
	if reflect.DeepEqual(before, after) {
		return raw, false, nil
	}
	return string(out), true, nil
}

func renameKeys[V any](in map[string]V, rename func(string) string) map[string]V {
	if in == nil {
		return nil
	}
	out := make(map[string]V, len(in))
	for k, v := range in {
		out[rename(k)] = v
	}
	return out
}

func (m *migrator) finish() error {
	return m.exec(`INSERT INTO store_migrations (name, applied_at) VALUES (?, ?)`, MigrationName, m.opt.Now.Unix())
}

// count is how many rows a table has, -1 when it is not there.
func (m *migrator) count(q queryer, table string) (int, error) {
	var there, n int
	if err := eachRow(m.ctx, q, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, func(r *sql.Rows) error { return r.Scan(&there) }, table); err != nil {
		return 0, err
	}
	if there == 0 {
		return -1, nil
	}
	err := eachRow(m.ctx, q, `SELECT COUNT(*) FROM `+table, func(r *sql.Rows) error { return r.Scan(&n) })
	return n, err
}

func sortedRows(rows []string) []string { sort.Strings(rows); return rows }
