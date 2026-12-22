package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/tags"
)

// Flow is one flow file of a project, referred to by section + name.
type Flow struct {
	ID          string
	ProjectID   string
	SectionID   string // "" = unsorted
	Section     string
	Name        string
	SourcePath  string
	CreatedAt   time.Time
	ArchivedAt  *time.Time
	LastFlowRun string // newest flow run ("" = none)
}

// Experiment is a table (ex-…): what one step of a flow fills (into:).
type Experiment struct {
	ID           string
	FlowID       string
	Flow         string
	SectionID    string
	Section      string
	ProjectName  string
	Name         string
	Description  string
	Tags         []string
	BaselineCell string // "" = the first cell
	SelectedFR   string // "" = each cell's latest version
	CreatedAt    time.Time
	ArchivedAt   *time.Time
}

// Cell is one combination of a table's experiment-scope params.
type Cell struct {
	ID           string
	ExperimentID string
	Ordinal      int // shown as #n
	Params       map[string]any
	ParamsKey    string
	LastVersion  int
}

// FindFlow returns the flow named name in a project's section; (nil, nil)
// if there is none.
func (s *Store) FindFlow(ctx context.Context, projectID, sectionID, name string) (*Flow, error) {
	list, err := s.queryFlows(ctx, "f.project_id = ? AND f.section_id = ? AND f.name = ?", projectID, sectionID, name)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// ListFlows lists a project's flows, by section then name.
func (s *Store) ListFlows(ctx context.Context, project string) ([]Flow, error) {
	pid, err := s.projectID(ctx, project)
	if err != nil {
		return nil, err
	}
	return s.queryFlows(ctx, "f.project_id = ?", pid)
}

func (s *Store) queryFlows(ctx context.Context, where string, args ...any) ([]Flow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, f.project_id, f.section_id, COALESCE((SELECT name FROM sections WHERE id = f.section_id), ''),
		f.name, f.source_path, f.created_at, f.archived_at,
		COALESCE((SELECT id FROM flow_runs WHERE flow_id = f.id ORDER BY seq DESC LIMIT 1), '')
		FROM flows f WHERE `+where+` ORDER BY f.section_id, f.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Flow
	for rows.Next() {
		var f Flow
		var created int64
		var archived sql.NullInt64
		if err := rows.Scan(&f.ID, &f.ProjectID, &f.SectionID, &f.Section, &f.Name, &f.SourcePath, &created, &archived, &f.LastFlowRun); err != nil {
			return nil, err
		}
		f.CreatedAt, f.ArchivedAt = time.Unix(created, 0), unixToNullTime(archived)
		out = append(out, f)
	}
	return out, rows.Err()
}

const experimentColumns = `e.id, e.flow_id, f.name, f.section_id, COALESCE((SELECT name FROM sections WHERE id = f.section_id), ''),
	e.project_name, e.name, e.description, e.tags, COALESCE(e.baseline_cell, ''), COALESCE(e.selected_fr, ''), e.created_at, e.archived_at`

func (s *Store) queryExperiments(ctx context.Context, where string, args ...any) ([]Experiment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+experimentColumns+` FROM experiments e JOIN flows f ON f.id = e.flow_id WHERE `+where+
		` ORDER BY e.created_at, e.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Experiment
	for rows.Next() {
		var e Experiment
		var tagList string
		var created int64
		var archived sql.NullInt64
		if err := rows.Scan(&e.ID, &e.FlowID, &e.Flow, &e.SectionID, &e.Section, &e.ProjectName, &e.Name, &e.Description,
			&tagList, &e.BaselineCell, &e.SelectedFR, &created, &archived); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagList), &e.Tags)
		e.CreatedAt, e.ArchivedAt = time.Unix(created, 0), unixToNullTime(archived)
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetExperiment returns one table; (nil, nil) if not found.
func (s *Store) GetExperiment(ctx context.Context, id string) (*Experiment, error) {
	list, err := s.queryExperiments(ctx, "e.id = ?", id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// ListExperiments lists a project's tables (archived ones only with
// withArchived), or one flow's when flowID is set.
func (s *Store) ListExperiments(ctx context.Context, project, flowID string, withArchived bool) ([]Experiment, error) {
	where, args := "e.project_name = ?", []any{project}
	if flowID != "" {
		where, args = "e.flow_id = ?", []any{flowID}
	}
	if !withArchived {
		where += " AND e.archived_at IS NULL"
	}
	return s.queryExperiments(ctx, where, args...)
}

// CellPlace is where a cell sits: its table's name and its number (#n).
type CellPlace struct {
	Table   string
	Ordinal int
}

// CellPlaces looks up the tables and numbers of cells by id.
func (s *Store) CellPlaces(ctx context.Context, cellIDs []string) (map[string]CellPlace, error) {
	out := map[string]CellPlace{}
	const chunk = 500 // well under SQLite's bound-variable limit
	for start := 0; start < len(cellIDs); start += chunk {
		ids := cellIDs[start:min(start+chunk, len(cellIDs))]
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT c.id, e.name, c.ordinal FROM cells c JOIN experiments e ON e.id = c.experiment_id
			WHERE c.id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var p CellPlace
			if err := rows.Scan(&id, &p.Table, &p.Ordinal); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = p
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListCells returns a table's cells by ordinal.
func (s *Store) ListCells(ctx context.Context, experimentID string) ([]Cell, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, experiment_id, ordinal, params_json, params_key, last_version
		FROM cells WHERE experiment_id = ? ORDER BY ordinal`, experimentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cell
	for rows.Next() {
		var c Cell
		var params string
		if err := rows.Scan(&c.ID, &c.ExperimentID, &c.Ordinal, &params, &c.ParamsKey, &c.LastVersion); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(params), &c.Params)
		out = append(out, c)
	}
	return out, rows.Err()
}

// SelectFlowRun sets which flow run a table shows ("" = each cell's
// latest version). The flow run must hold runs of this table.
func (s *Store) SelectFlowRun(ctx context.Context, experimentID, flowRunID string) error {
	if flowRunID != "" {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flow_run_members m JOIN runs r ON r.id = m.run_id
			WHERE m.flow_run_id = ? AND r.experiment_id = ?`, flowRunID, experimentID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("flow run %s holds no runs of table %s", flowRunID, experimentID)
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE experiments SET selected_fr = ? WHERE id = ?`, nullIfEmpty(flowRunID), experimentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("table %q: %w", experimentID, ErrRefNotFound)
	}
	return nil
}

// SetExperimentTags replaces a table's tags (normalized).
func (s *Store) SetExperimentTags(ctx context.Context, experimentID string, list []string) ([]string, error) {
	norm, err := tags.Normalize(list)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(norm)
	if norm == nil {
		raw = []byte("[]")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE experiments SET tags = ? WHERE id = ?`, string(raw), experimentID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("table %q: %w", experimentID, ErrRefNotFound)
	}
	return norm, nil
}

// ArchiveExperiment hides (or, with archived false, shows again) a table.
func (s *Store) ArchiveExperiment(ctx context.Context, experimentID string, archived bool) error {
	var at any
	if archived {
		at = time.Now().Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE experiments SET archived_at = ? WHERE id = ?`, at, experimentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("table %q: %w", experimentID, ErrRefNotFound)
	}
	return nil
}

// ExperimentFlowRuns lists the flow runs holding runs of a table, newest
// first (the table's data source selector).
func (s *Store) ExperimentFlowRuns(ctx context.Context, experimentID string) ([]FlowRun, error) {
	return s.queryFlowRuns(ctx, `fr.id IN (SELECT m.flow_run_id FROM flow_run_members m JOIN runs r ON r.id = m.run_id WHERE r.experiment_id = ?)`, experimentID)
}
