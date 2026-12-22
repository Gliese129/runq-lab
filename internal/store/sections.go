package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/utils"
)

// Sections organize a project's flows. They carry no execution config.
// SectionUnsorted is the one every project has; it is virtual (no row).
const SectionUnsorted = "unsorted"

// Rule kinds: match the flow's name, or its file's path as passed to submit.
const (
	RuleName = "name"
	RulePath = "path"
)

type SectionRule struct {
	ID      int64  `json:"id"`
	Section string `json:"section"`
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
}

type Section struct {
	ID      string        `json:"id,omitempty"` // "" for unsorted
	Name    string        `json:"name"`
	Builtin bool          `json:"builtin"`
	Flows   int           `json:"flows"`
	Rules   []SectionRule `json:"rules,omitempty"`
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) projectID(ctx context.Context, project string) (string, error) {
	var id sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id FROM projects WHERE name = ?`, project).Scan(&id)
	if err == sql.ErrNoRows || (err == nil && id.String == "") {
		return "", fmt.Errorf("project %q not found", project)
	}
	return id.String, err
}

// ListSections returns unsorted first, then the project's sections in
// order, each with its job count and rules.
func (s *Store) ListSections(ctx context.Context, project string) ([]Section, error) {
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return nil, err
	}
	// counts are of live (unarchived) flows
	var unsorted int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flows WHERE project_id = ? AND section_id = '' AND archived_at IS NULL`, pid).Scan(&unsorted); err != nil {
		return nil, err
	}
	out := []Section{{Name: SectionUnsorted, Builtin: true, Flows: unsorted}}
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.name, (SELECT COUNT(*) FROM flows f WHERE f.section_id = s.id AND f.archived_at IS NULL)
		FROM sections s WHERE s.project_id = ? ORDER BY s.position, s.created_at, s.name`, pid)
	if err != nil {
		return nil, err
	}
	index := map[string]int{}
	for rows.Next() {
		var sec Section
		if err := rows.Scan(&sec.ID, &sec.Name, &sec.Flows); err != nil {
			rows.Close()
			return nil, err
		}
		index[sec.ID] = len(out)
		out = append(out, sec)
	}
	rows.Close()
	rules, err := s.listRules(ctx, pid)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if i, ok := index[r.sectionID]; ok {
			out[i].Rules = append(out[i].Rules, r.SectionRule)
		}
	}
	return out, nil
}

type ruleRow struct {
	SectionRule
	sectionID string
}

func (s *Store) listRules(ctx context.Context, pid string) ([]ruleRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, s.name, r.kind, r.pattern, r.section_id FROM section_rules r
		JOIN sections s ON s.id = r.section_id
		WHERE r.project_id = ? ORDER BY r.position, r.id`, pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ruleRow
	for rows.Next() {
		var r ruleRow
		if err := rows.Scan(&r.ID, &r.Section, &r.Kind, &r.Pattern, &r.sectionID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateSection adds a section at the end of the project's order.
func (s *Store) CreateSection(ctx context.Context, project, name string) (*Section, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, SectionUnsorted) {
		return nil, fmt.Errorf("section name %q is reserved or empty", name)
	}
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return nil, err
	}
	var pos int
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), 0) + 1 FROM sections WHERE project_id = ?`, pid).Scan(&pos)
	id := "sc" + utils.GenerateID()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sections (id, project_id, name, position, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, pid, name, pos, time.Now().Unix()); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("section %q already exists in project %q", name, project)
		}
		return nil, err
	}
	return &Section{ID: id, Name: name}, nil
}

// OrderSections sets the tab order of a project's sections: names lists
// every section but "unsorted" (which always comes first), once each.
func (s *Store) OrderSections(ctx context.Context, project string, names []string) error {
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM sections WHERE project_id = ?`, pid)
	if err != nil {
		return err
	}
	ids := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		ids[name] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, n := range names {
		if _, ok := ids[n]; !ok || seen[n] {
			return fmt.Errorf("section order: %q is not a section of %q, or is named twice", n, project)
		}
		seen[n] = true
	}
	if len(seen) != len(ids) {
		return fmt.Errorf("section order: name every section of %q once (%d of %d named)", project, len(seen), len(ids))
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, n := range names {
		if _, err := tx.ExecContext(ctx, `UPDATE sections SET position = ? WHERE id = ?`, i+1, ids[n]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RemoveSection deletes a section; its flows become unsorted
// and its rules go with it.
func (s *Store) RemoveSection(ctx context.Context, project, name string) (int, error) {
	id, err := s.ResolveSection(ctx, project, name)
	if err != nil {
		return 0, err
	}
	if id == "" {
		return 0, fmt.Errorf("section %q is built in and cannot be removed", name)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE flows SET section_id = '' WHERE section_id = ?`, id)
	if err != nil {
		return 0, err
	}
	moved, _ := res.RowsAffected()
	// Its views become project-level rather than pointing at nothing.
	if _, err := tx.ExecContext(ctx, `UPDATE views SET section_id = NULL WHERE section_id = ?`, id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM section_rules WHERE section_id = ?`, id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sections WHERE id = ?`, id); err != nil {
		return 0, err
	}
	return int(moved), tx.Commit()
}

// ResolveSection maps a section name to its id ("" = unsorted). A miss
// lists the existing sections and how to create one.
func (s *Store) ResolveSection(ctx context.Context, project, name string) (string, error) {
	name = strings.TrimSpace(name)
	if strings.EqualFold(name, SectionUnsorted) {
		return "", nil
	}
	secs, err := s.ListSections(ctx, project)
	if err != nil {
		return "", err
	}
	var names []string
	for _, sec := range secs {
		if sec.Name == name {
			return sec.ID, nil
		}
		names = append(names, sec.Name)
	}
	return "", fmt.Errorf("section %q does not exist in project %q (sections: %s); create it with: runq section create %s %s",
		name, project, strings.Join(names, ", "), utils.ShellQuote(project), utils.ShellQuote(name))
}

// AddRule appends a rule that sorts new jobs into section.
func (s *Store) AddRule(ctx context.Context, project, section, kind, pattern string) (*SectionRule, error) {
	if kind != RuleName && kind != RulePath {
		return nil, fmt.Errorf("rule kind must be %q or %q", RuleName, RulePath)
	}
	if strings.TrimSpace(pattern) == "" {
		return nil, fmt.Errorf("rule pattern must not be empty")
	}
	if _, err := globRegexp(pattern); err != nil {
		return nil, err
	}
	sid, err := s.ResolveSection(ctx, project, section)
	if err != nil {
		return nil, err
	}
	if sid == "" {
		return nil, fmt.Errorf("jobs that match no rule are already unsorted; point the rule at a section")
	}
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return nil, err
	}
	var pos int
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), 0) + 1 FROM section_rules WHERE project_id = ?`, pid).Scan(&pos)
	res, err := s.db.ExecContext(ctx, `INSERT INTO section_rules (project_id, section_id, kind, pattern, position) VALUES (?, ?, ?, ?, ?)`,
		pid, sid, kind, pattern, pos)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &SectionRule{ID: id, Section: section, Kind: kind, Pattern: pattern}, nil
}

// RemoveRule deletes one of the project's rules by id.
func (s *Store) RemoveRule(ctx context.Context, project string, ruleID int64) error {
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM section_rules WHERE id = ? AND project_id = ?`, ruleID, pid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("rule %d not found in project %q", ruleID, project)
	}
	return nil
}

// MatchSection applies the project's rules in order to a job; the first
// match wins. Returns the section id and the matching rule ("" / nil = no
// match, i.e. unsorted).
func (s *Store) MatchSection(ctx context.Context, project, jobName, sourcePath string) (string, *SectionRule, error) {
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return "", nil, err
	}
	rules, err := s.listRules(ctx, pid)
	if err != nil {
		return "", nil, err
	}
	for _, r := range rules {
		if RuleMatches(r.Kind, r.Pattern, jobName, sourcePath) {
			rule := r.SectionRule
			return r.sectionID, &rule, nil
		}
	}
	return "", nil, nil
}

// RuleMatches reports whether one rule matches a job. Path patterns
// without a '/' match the file's base name.
func RuleMatches(kind, pattern, jobName, sourcePath string) bool {
	re, err := globRegexp(pattern)
	if err != nil {
		return false
	}
	switch kind {
	case RuleName:
		return jobName != "" && re.MatchString(jobName)
	case RulePath:
		if sourcePath == "" {
			return false
		}
		p := path.Clean(strings.ReplaceAll(sourcePath, "\\", "/"))
		if !strings.Contains(pattern, "/") {
			p = path.Base(p)
		}
		return re.MatchString(p)
	}
	return false
}

// globRegexp compiles a glob: `**` crosses '/', `*` and `?` do not.
// Matching is case-insensitive (names are free text).
func globRegexp(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("(?i)^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("bad pattern %q: %w", pattern, err)
	}
	return re, nil
}

// MoveFlow moves a flow (named by its section and name) to another
// section ("unsorted" = none). Flows are referred to by section + name, so
// a flow of the same name may not already sit in the destination.
func (s *Store) MoveFlow(ctx context.Context, project, fromSection, name, toSection string) error {
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return err
	}
	from, err := s.ResolveSection(ctx, project, fromSection)
	if err != nil {
		return err
	}
	to, err := s.ResolveSection(ctx, project, toSection)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE flows SET section_id = ? WHERE project_id = ? AND section_id = ? AND name = ?`, to, pid, from, name)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("section %q already has a flow named %q", toSection, name)
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no flow %q in section %q of %s: %w", name, fromSection, project, ErrRefNotFound)
	}
	return nil
}

// SortUnsorted re-applies the project's rules to its unsorted flows (by
// name and file path). Returns how many moved.
func (s *Store) SortUnsorted(ctx context.Context, project string) (int, error) {
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, source_path FROM flows WHERE project_id = ? AND section_id = ''`, pid)
	if err != nil {
		return 0, err
	}
	type pending struct{ id, name, path string }
	var flows []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.name, &p.path); err != nil {
			rows.Close()
			return 0, err
		}
		flows = append(flows, p)
	}
	rows.Close()
	moved := 0
	for _, f := range flows {
		sid, _, err := s.MatchSection(ctx, project, f.name, f.path)
		if err != nil {
			return moved, err
		}
		if sid == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE flows SET section_id = ? WHERE id = ?`, sid, f.id); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				continue // a flow of that name already sits there: leave it unsorted
			}
			return moved, err
		}
		moved++
	}
	return moved, nil
}

// ErrRefNotFound: a ref names no job/task (wrapped with the ref).
var ErrRefNotFound = errors.New("not found")

// likePrefix is ref as a LIKE prefix pattern: % and _ in a typed ref are
// literal characters, not wildcards (use with ESCAPE '\').
// likePrefix and prefixOf match an id prefix as the dashboard does: LIKE
// finds candidates (it ignores ASCII case), substr keeps the exact-case ones.
const prefixOf = `substr(id, 1, length(?)) = ?`

func likePrefix(ref string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(ref) + "%"
}

// resolveID finds an id in table by exact id or unique id prefix.
func (s *Store) resolveID(ctx context.Context, table, kind, ref string) (string, error) {
	if ref == "" {
		return "", fmt.Errorf("%s %q: %w", kind, ref, ErrRefNotFound)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM `+table+` WHERE id = ? OR (id LIKE ? ESCAPE '\' AND `+prefixOf+`) ORDER BY id = ? DESC, id LIMIT 6`, ref, likePrefix(ref), ref, ref, ref)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		if id == ref {
			return id, nil
		}
		ids = append(ids, id)
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("%s %q: %w", kind, ref, ErrRefNotFound)
	case 1:
		return ids[0], nil
	}
	return "", &AmbiguousRefError{Kind: kind, Ref: ref, IDs: ids}
}

// ResolveFlowRunRef finds a flow run by id or unique id prefix.
func (s *Store) ResolveFlowRunRef(ctx context.Context, ref string) (*FlowRun, error) {
	id, err := s.resolveID(ctx, "flow_runs", "flow run", ref)
	if err != nil {
		return nil, err
	}
	return s.GetFlowRun(ctx, id)
}

// ResolveExperimentRef finds a table by id or unique id prefix.
func (s *Store) ResolveExperimentRef(ctx context.Context, ref string) (*Experiment, error) {
	id, err := s.resolveID(ctx, "experiments", "table", ref)
	if err != nil {
		return nil, err
	}
	return s.GetExperiment(ctx, id)
}

// ResolveRunRef resolves a run by exact id or unique id prefix, or a cell
// version written <ex-…>/#<n>[@vN] (without @vN: the version the table
// shows; with shards, the first shard).
func (s *Store) ResolveRunRef(ctx context.Context, ref string) (string, error) {
	if exp, cell, ok := strings.Cut(ref, "/"); ok {
		return s.resolveVersionRef(ctx, exp, cell)
	}
	return s.resolveID(ctx, "runs", "run", ref)
}

// AmbiguousRefError: an id prefix matches several ids (at most 6 listed).
type AmbiguousRefError struct {
	Kind, Ref string
	IDs       []string
}

func (e *AmbiguousRefError) Error() string {
	return fmt.Sprintf("%s %q is ambiguous: %s", e.Kind, e.Ref, strings.Join(e.IDs, ", "))
}

// resolveVersionRef resolves <ex-…>/#n[@vN].
func (s *Store) resolveVersionRef(ctx context.Context, expRef, cellRef string) (string, error) {
	e, err := s.ResolveExperimentRef(ctx, expRef)
	if err != nil {
		return "", err
	}
	name, n := strings.TrimPrefix(cellRef, "#"), 0
	if at := strings.LastIndex(name, "@v"); at >= 0 {
		if k, err := strconv.Atoi(name[at+2:]); err == nil && k > 0 {
			name, n = name[:at], k
		}
	}
	ord, err := strconv.Atoi(name)
	if err != nil || ord <= 0 {
		return "", fmt.Errorf("cell %q: write #<number> (cells have no names): %w", cellRef, ErrRefNotFound)
	}
	var cellID string
	var last int
	err = s.db.QueryRowContext(ctx, `SELECT id, last_version FROM cells WHERE experiment_id = ? AND ordinal = ?`, e.ID, ord).Scan(&cellID, &last)
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("%s has no cell #%d: %w", e.ID, ord, ErrRefNotFound)
	}
	if err != nil {
		return "", err
	}
	q := `SELECT id FROM runs WHERE cell_id = ? AND id IN (SELECT run_id FROM shown_runs) ORDER BY shard_index LIMIT 1`
	args := []any{cellID}
	if n > 0 {
		q, args = `SELECT id FROM runs WHERE cell_id = ? AND version = ? ORDER BY shard_index LIMIT 1`, []any{cellID, n}
	}
	var id string
	err = s.db.QueryRowContext(ctx, q, args...).Scan(&id)
	if err == sql.ErrNoRows {
		if n > 0 && n <= last {
			return "", fmt.Errorf("version %d of cell #%d of %s was deleted: %w", n, ord, e.ID, ErrRefNotFound)
		}
		return "", fmt.Errorf("cell #%d of %s has no version %d: %w", ord, e.ID, n, ErrRefNotFound)
	}
	return id, err
}
