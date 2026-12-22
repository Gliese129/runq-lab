package store

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RunHit is a run found by what a person has at hand: its id, the number
// or name the scheduler prints (qstat / squeue).
type RunHit struct {
	ID, FlowRunID, Flow, Section, Project string
	Step, ExperimentID, Table             string
	Cell                                  int // #n (0 = in no table)
	Status, Target, ExternalID, SchedName string
	CreatedAt                             time.Time
}

// FlowRunHit is the latest flow run of a flow found by name, or one found
// by id.
type FlowRunHit struct {
	ID, Flow, Section, Project, Status string
	Seq                                int
	Archived                           bool
	CreatedAt                          time.Time
}

// TableHit is a table found by name, tag or id, or by a param of its cells.
type TableHit struct {
	ID, Name, Flow, Section, Project string
	Archived                         bool
	// Cells are the numbers of the cells whose params matched, and Match the
	// first one's params that did ("kl=0.05"). Empty: the table itself did.
	Cells []int
	Match string
}

// SearchHits groups what a query found.
type SearchHits struct {
	Runs     []RunHit
	FlowRuns []FlowRunHit
	Tables   []TableHit
}

// bareRunID is a run id without its hyphen, alone or as the default
// scheduler job name (rq-tk…): migrated runs have no sched_name on record.
var bareRunID = regexp.MustCompile(`^(?:rq-)?tk-?([0-9a-f]{2,})$`)

// Search finds runs by run id, scheduler job id or scheduler job name;
// flow runs by flow name or id; tables by name or id. Every word of q must
// match. Tables are found by their cells' params too: a value ("qwen3-8b"),
// or a param and its value ("kl=0.05"). Archived ones are found as well (a
// job number is looked up whatever became of it), after the live ones.
// project "" searches every project.
func (s *Store) Search(ctx context.Context, project, q string, limit int) (*SearchHits, error) {
	out := &SearchHits{}
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return out, nil
	}
	if limit <= 0 {
		limit = 20
	}
	var err error
	if out.Runs, err = s.searchRuns(ctx, project, q, limit); err != nil {
		return nil, err
	}
	const section = `COALESCE((SELECT name FROM sections WHERE sections.id = f.section_id), '')`
	where, args := allWords(q, "LOWER(f.name || ' ' || fr.id || ' ' || fr.project_name || ' ' || "+section+" || ' ' || fr.note)")
	// By name a flow shows its latest flow run; by id, that flow run.
	rows, err := s.db.QueryContext(ctx, `SELECT fr.id, f.name, `+section+`, fr.project_name, fr.status, fr.seq, fr.archived_at IS NOT NULL, fr.created_at
		FROM flow_runs fr JOIN flows f ON f.id = fr.flow_id
		WHERE `+where+` AND (? = '' OR fr.project_name = ?) AND (fr.id LIKE ? ESCAPE '\' OR fr.seq = (SELECT MAX(seq) FROM flow_runs l WHERE l.flow_id = fr.flow_id))
		ORDER BY fr.archived_at IS NOT NULL, fr.created_at DESC LIMIT ?`, append(args, project, project, likePrefix(q), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h FlowRunHit
		var created int64
		if err := rows.Scan(&h.ID, &h.Flow, &h.Section, &h.Project, &h.Status, &h.Seq, &h.Archived, &created); err != nil {
			return nil, err
		}
		h.CreatedAt = time.Unix(created, 0)
		out.FlowRuns = append(out.FlowRuns, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	where, args = allWords(q, "LOWER(e.name || ' ' || e.id || ' ' || f.name || ' ' || e.project_name || ' ' || "+section+" || ' ' || e.tags)")
	trows, err := s.db.QueryContext(ctx, `SELECT e.id, e.name, f.name, `+section+`, e.project_name, e.archived_at IS NOT NULL
		FROM experiments e JOIN flows f ON f.id = e.flow_id WHERE `+where+` AND (? = '' OR e.project_name = ?)
		ORDER BY e.archived_at IS NOT NULL, e.created_at DESC LIMIT ?`, append(args, project, project, limit)...)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var h TableHit
		if err := trows.Scan(&h.ID, &h.Name, &h.Flow, &h.Section, &h.Project, &h.Archived); err != nil {
			return nil, err
		}
		out.Tables = append(out.Tables, h)
	}
	if err := trows.Err(); err != nil {
		return nil, err
	}
	byParam, err := s.searchCells(ctx, project, strings.Fields(q), out.Tables)
	if err != nil {
		return nil, err
	}
	out.Tables = append(out.Tables, byParam...)
	if len(out.Tables) > limit {
		out.Tables = out.Tables[:limit]
	}
	return out, nil
}

// searchCells finds the tables with cells whose params hold words of the
// query, leaving out those already found. The words no param holds must be
// in the names around the table, so "polymath kl=0.05" works.
func (s *Store) searchCells(ctx context.Context, project string, words []string, found []TableHit) ([]TableHit, error) {
	have := map[string]bool{}
	for _, h := range found {
		have[h.ID] = true
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, e.name, f.name, COALESCE((SELECT name FROM sections WHERE sections.id = f.section_id), ''),
			e.project_name, e.archived_at IS NOT NULL, LOWER(e.tags), c.ordinal, c.params_json
		FROM cells c JOIN experiments e ON e.id = c.experiment_id JOIN flows f ON f.id = e.flow_id
		WHERE ? = '' OR e.project_name = ?
		ORDER BY e.archived_at IS NOT NULL, e.created_at DESC, e.id, c.ordinal`, project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TableHit
	for rows.Next() {
		var h TableHit
		var tags, raw string
		var n int
		if err := rows.Scan(&h.ID, &h.Name, &h.Flow, &h.Section, &h.Project, &h.Archived, &tags, &n, &raw); err != nil {
			return nil, err
		}
		if have[h.ID] {
			continue
		}
		var params map[string]any
		if json.Unmarshal([]byte(raw), &params) != nil {
			continue
		}
		names := strings.ToLower(strings.Join([]string{h.Name, h.ID, h.Flow, h.Project, h.Section, tags}, " "))
		match, ok := matchParams(params, names, words)
		if !ok {
			continue
		}
		if k := len(out) - 1; k >= 0 && out[k].ID == h.ID {
			out[k].Cells = append(out[k].Cells, n)
			continue
		}
		h.Cells, h.Match = []int{n}, match
		out = append(out, h)
	}
	return out, rows.Err()
}

// matchParams reports whether every word is held by a param or by names, at
// least one by a param, and which params those were.
func matchParams(params map[string]any, names string, words []string) (string, bool) {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var hit []string
	for _, w := range words {
		if strings.Contains(names, w) {
			continue // the names around the table already say it
		}
		held := ""
		for _, k := range keys {
			if paramHolds(k, params[k], w) {
				held = k + "=" + around(paramText(params[k]), w)
				break
			}
		}
		if held == "" {
			return "", false
		}
		if !slices.Contains(hit, held) {
			hit = append(hit, held)
		}
	}
	return strings.Join(hit, " "), len(hit) > 0
}

// paramHolds: "kl=0.05" is a param whose name has "kl" and whose value is
// 0.05 (a text value has it); a bare word is in a text value, or is the
// number. Numbers compare as numbers: 1e-4 is 0.0001, and 0.05 is not 0.055.
func paramHolds(key string, value any, word string) bool {
	if k, v, ok := strings.Cut(word, "="); ok {
		if k == "" || v == "" || !strings.Contains(strings.ToLower(key), k) {
			return false
		}
		word = v
	}
	switch x := value.(type) {
	case float64:
		n, err := strconv.ParseFloat(word, 64)
		return err == nil && n == x
	case nil:
		return word == "null"
	case string:
		return strings.Contains(strings.ToLower(x), word)
	case bool:
		return strconv.FormatBool(x) == word
	}
	return strings.Contains(strings.ToLower(paramText(value)), word)
}

// around is a long value cut to the part that matched: a model's path says
// "…models--Qwen--Qwen3-8B/snapshots…".
func around(text, word string) string {
	const side, short = 12, 40
	if _, v, ok := strings.Cut(word, "="); ok {
		word = v
	}
	r := []rune(text)
	i := strings.Index(strings.ToLower(text), word)
	if len(r) <= short || i < 0 {
		return text
	}
	at := len([]rune(text[:min(i, len(text))]))
	from, to := max(0, at-side), min(len(r), at+len([]rune(word))+side)
	out := string(r[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(r) {
		out += "…"
	}
	return out
}

func paramText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// searchRuns: an id prefix, a scheduler job id prefix (9762133, also the
// 9762133.1 / 9762133.server forms) or a part of the scheduler job name —
// qstat cuts names to ten characters. Exact ids first, then newest.
func (s *Store) searchRuns(ctx context.Context, project, q string, limit int) ([]RunHit, error) {
	if len(q) < 3 || strings.ContainsAny(q, " \t") {
		return nil, nil
	}
	id := q
	if m := bareRunID.FindStringSubmatch(q); m != nil {
		id = "tk-" + m[1]
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.flow_run_id, f.name, COALESCE((SELECT name FROM sections WHERE sections.id = f.section_id), ''),
			r.project_name, r.step, r.experiment_id, COALESCE(e.name, ''), COALESCE(c.ordinal, 0), r.status, r.target,
			COALESCE(r.external_id, ''), r.sched_name, r.enqueued_at
		FROM runs r JOIN flow_runs fr ON fr.id = r.flow_run_id JOIN flows f ON f.id = fr.flow_id
		LEFT JOIN experiments e ON e.id = r.experiment_id LEFT JOIN cells c ON c.id = r.cell_id
		WHERE (r.id LIKE ? ESCAPE '\' OR LOWER(r.external_id) LIKE ? ESCAPE '\' OR (r.sched_name != '' AND INSTR(LOWER(r.sched_name), ?) > 0))
			AND (? = '' OR r.project_name = ?)
		ORDER BY (r.id = ? OR LOWER(r.external_id) = ?) DESC, (r.id LIKE ? ESCAPE '\') DESC, fr.archived_at IS NOT NULL, r.enqueued_at DESC, r.rowid
		LIMIT ?`, likePrefix(id), likePrefix(q), q, project, project, id, q, likePrefix(id), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunHit
	for rows.Next() {
		var h RunHit
		var created int64
		if err := rows.Scan(&h.ID, &h.FlowRunID, &h.Flow, &h.Section, &h.Project, &h.Step, &h.ExperimentID, &h.Table, &h.Cell,
			&h.Status, &h.Target, &h.ExternalID, &h.SchedName, &created); err != nil {
			return nil, err
		}
		h.CreatedAt = time.Unix(created, 0)
		out = append(out, h)
	}
	return out, rows.Err()
}

// allWords is "every word of q is somewhere in hay" as SQL.
func allWords(q, hay string) (string, []any) {
	words := strings.Fields(q)
	parts := make([]string, len(words))
	args := make([]any, len(words))
	for i, w := range words {
		parts[i] = "INSTR(" + hay + ", ?) > 0"
		args[i] = w
	}
	return strings.Join(parts, " AND "), args
}

// CellOrdinals maps the cell ids of the given tables to their #n.
func (s *Store) CellOrdinals(ctx context.Context, experimentIDs []string) (map[string]int, error) {
	out := map[string]int{}
	if len(experimentIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(experimentIDs))
	for i, id := range experimentIDs {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ordinal FROM cells WHERE experiment_id IN (?`+strings.Repeat(", ?", len(args)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// CellCounts is how many cells each table of a project has.
func (s *Store) CellCounts(ctx context.Context, project string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.experiment_id, COUNT(*) FROM cells c JOIN experiments e ON e.id = c.experiment_id
		WHERE e.project_name = ? GROUP BY c.experiment_id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// FlowRunSteps lists a flow run's steps as submitted.
func (s *Store) FlowRunSteps(ctx context.Context, flowRunID string) ([]StepRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT st.name, st.kind, COALESCE(e.name, '') FROM steps st
		LEFT JOIN experiments e ON e.id = st.experiment_id WHERE st.flow_run_id = ? ORDER BY st.position`, flowRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StepRow
	for rows.Next() {
		var st StepRow
		if err := rows.Scan(&st.Name, &st.Kind, &st.Table); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}
