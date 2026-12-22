package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/tags"
	"github.com/gliese129/runq-lab/internal/views"
)

type SavedView struct {
	Spec       views.Spec        `json:"spec"`
	Templates  map[string]string `json:"templates"`
	SourcePath string            `json:"source_path"`
	UpdatedAt  int64             `json:"updated_at"`
	// InSection is the project section the view is filed under ("" =
	// project-level). Not the spec's `section:`, which names the result
	// group the view reads.
	InSection string `json:"in_section,omitempty"`
}
type ViewSummary struct {
	Project    string   `json:"project"`
	Name       string   `json:"name"`
	Title      string   `json:"title"`
	Tags       []string `json:"tags,omitempty"`
	UpdatedAt  int64    `json:"updated_at"`
	SourcePath string   `json:"source_path"`
	InSection  string   `json:"in_section,omitempty"`
}

// viewSectionName is the SQL for a view row's section name ("" if none).
const viewSectionName = `COALESCE((SELECT name FROM sections WHERE sections.id = views.section_id), '')`

func (s *Store) SaveView(ctx context.Context, v SavedView) error {
	if err := v.Spec.Validate(); err != nil {
		return err
	}
	norm, err := tags.Normalize(v.Spec.Tags)
	if err != nil {
		return err
	}
	tpl, err := json.Marshal(v.Templates)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldRaw string
	_ = tx.QueryRowContext(ctx, `SELECT spec_json FROM views WHERE project_name=? AND name=?`, v.Spec.Project, v.Spec.Name).Scan(&oldRaw)
	var old views.Spec
	_ = json.Unmarshal([]byte(oldRaw), &old)
	// A file that says nothing about tags keeps the saved ones; tags: []
	// (a non-nil empty list) clears them.
	if v.Spec.Tags == nil {
		norm = old.Tags
	}
	v.Spec.Tags = norm
	raw, err := json.Marshal(v.Spec)
	if err != nil {
		return err
	}
	oldSources, _ := json.Marshal(old.Sources)
	newSources, _ := json.Marshal(v.Spec.Sources)
	if string(oldSources) != string(newSources) {
		if _, err = tx.ExecContext(ctx, `DELETE FROM view_source_cache WHERE project_name=? AND view_name=?`, v.Spec.Project, v.Spec.Name); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO views(project_name,name,spec_json,source_path,templates_json,updated_at) VALUES(?,?,?,?,?,?) ON CONFLICT(project_name,name) DO UPDATE SET spec_json=excluded.spec_json,source_path=CASE WHEN excluded.source_path='' THEN views.source_path ELSE excluded.source_path END,templates_json=excluded.templates_json,updated_at=excluded.updated_at`, v.Spec.Project, v.Spec.Name, string(raw), v.SourcePath, string(tpl), time.Now().Unix())
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) GetView(ctx context.Context, project, name string) (*SavedView, error) {
	var v SavedView
	var raw, tpl string
	err := s.db.QueryRowContext(ctx, `SELECT spec_json,templates_json,source_path,updated_at,`+viewSectionName+` FROM views WHERE project_name=? AND name=?`, project, name).Scan(&raw, &tpl, &v.SourcePath, &v.UpdatedAt, &v.InSection)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(raw), &v.Spec); err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(tpl), &v.Templates)
	return &v, err
}
func (s *Store) ListViews(ctx context.Context, project string) ([]ViewSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_name,name,spec_json,updated_at,source_path,`+viewSectionName+` FROM views WHERE (?='' OR project_name=?) ORDER BY project_name,name`, project, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ViewSummary{}
	for rows.Next() {
		var v ViewSummary
		var raw string
		if err := rows.Scan(&v.Project, &v.Name, &raw, &v.UpdatedAt, &v.SourcePath, &v.InSection); err != nil {
			return nil, err
		}
		var spec views.Spec
		if err = json.Unmarshal([]byte(raw), &spec); err != nil {
			return nil, err
		}
		v.Title, v.Tags = spec.Title, spec.Tags
		out = append(out, v)
	}
	return out, rows.Err()
}

// SetViewSection files a view under a section of its project; "" or
// "unsorted" makes it project-level again. An unknown section errors with
// the existing ones listed (ResolveSection).
func (s *Store) SetViewSection(ctx context.Context, project, name, section string) error {
	var one int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM views WHERE project_name=? AND name=?`, project, name).Scan(&one); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("view %q not found in project %q", name, project)
		}
		return err
	}
	sid := ""
	if section != "" {
		var err error
		if sid, err = s.ResolveSection(ctx, project, section); err != nil {
			return err
		}
	}
	_, err := s.db.ExecContext(ctx, `UPDATE views SET section_id=? WHERE project_name=? AND name=?`, nullIfEmpty(sid), project, name)
	return err
}

// FindViewProject returns the project of the one view named name, for a
// CLI call that gave no --project; several matches list them.
func (s *Store) FindViewProject(ctx context.Context, name string) (string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_name FROM views WHERE name=? ORDER BY project_name`, name)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return "", err
		}
		found = append(found, p)
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("view %q not found", name)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("view %q is in several projects (%s); pass --project", name, strings.Join(found, ", "))
}

// SetViewTags replaces a saved view's tags (normalized; an empty list
// clears them) and returns them.
func (s *Store) SetViewTags(ctx context.Context, project, name string, list []string) ([]string, error) {
	norm, err := tags.Normalize(list)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT spec_json FROM views WHERE project_name=? AND name=?`, project, name).Scan(&raw); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("view %q not found in project %q", name, project)
		}
		return nil, err
	}
	var spec views.Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return nil, err
	}
	spec.Tags = norm
	out, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE views SET spec_json=?, updated_at=? WHERE project_name=? AND name=?`, string(out), time.Now().Unix(), project, name); err != nil {
		return nil, err
	}
	return norm, tx.Commit()
}

// ProjectTags lists the tags a project's experiments (archived ones left
// out) and saved views use, with how many of each carry them: the
// vocabulary to reuse before making a new tag. Most used first.
func (s *Store) ProjectTags(ctx context.Context, project string) ([]tags.Count, error) {
	counts := map[string]*tags.Count{}
	at := func(t string) *tags.Count {
		c := counts[t]
		if c == nil {
			c = &tags.Count{Tag: t}
			counts[t] = c
		}
		return c
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tags FROM experiments WHERE project_name=? AND archived_at IS NULL`, project)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, err
		}
		var list []string
		_ = json.Unmarshal([]byte(raw), &list)
		for _, t := range list {
			at(t).Experiments++
		}
	}
	rows.Close()
	list, err := s.ListViews(ctx, project)
	if err != nil {
		return nil, err
	}
	for _, v := range list {
		for _, t := range v.Tags {
			at(t).Views++
		}
	}
	out := make([]tags.Count, 0, len(counts))
	for _, c := range counts {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Experiments+out[i].Views, out[j].Experiments+out[j].Views
		if a != b {
			return a > b
		}
		return out[i].Tag < out[j].Tag
	})
	return out, nil
}

func (s *Store) DeleteView(ctx context.Context, project, name string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM views WHERE project_name=? AND name=?`, project, name)
	return err
}
func (s *Store) ViewJobs(ctx context.Context, spec views.Spec, override []string) ([]Experiment, error) {
	ids := override
	explicit := len(override) > 0
	note := "*"
	last := 1
	if !explicit && spec.Jobs != nil {
		raw, _ := json.Marshal(spec.Jobs)
		if len(raw) > 0 && raw[0] == '[' {
			if err := json.Unmarshal(raw, &ids); err != nil {
				return nil, &views.Invalid{Errors: []string{"jobs must be IDs or {note,last}"}}
			}
			explicit = true
		} else {
			var q struct {
				Note string `json:"note"`
				Last int    `json:"last"`
			}
			if err := json.Unmarshal(raw, &q); err != nil || q.Last < 1 {
				return nil, &views.Invalid{Errors: []string{"jobs.last must be positive"}}
			}
			last = q.Last
			if q.Note != "" {
				note = q.Note
			}
		}
	}
	out := []Experiment{}
	seen := map[string]bool{}
	// A view filed under a section reads that section's experiments (all of
	// them, so new ones join), plus any `jobs:` listed as extras — unless
	// the caller picked the experiments itself.
	if len(override) == 0 {
		var sid sql.NullString
		_ = s.db.QueryRowContext(ctx, `SELECT section_id FROM views WHERE project_name=? AND name=?`, spec.Project, spec.Name).Scan(&sid)
		if sid.Valid && sid.String != "" {
			all, err := s.ListExperiments(ctx, spec.Project, "", true)
			if err != nil {
				return nil, err
			}
			sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.Before(all[j].CreatedAt) })
			for _, j := range all {
				if j.SectionID == sid.String && j.ArchivedAt == nil && !seen[j.ID] {
					out = append(out, j)
					seen[j.ID] = true
				}
			}
			if !explicit {
				return out, nil
			}
		}
	}
	if explicit {
		for _, id := range ids {
			j, err := s.GetExperiment(ctx, id)
			if err != nil {
				return nil, err
			}
			if j == nil || j.ProjectName != spec.Project {
				return nil, &views.Invalid{Errors: []string{fmt.Sprintf("table %q is absent or belongs to another project", id)}}
			}
			if !seen[j.ID] {
				out = append(out, *j)
				seen[j.ID] = true
			}
		}
		return out, nil
	}
	all, err := s.ListExperiments(ctx, spec.Project, "", true)
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].ID > all[j].ID
		}
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	for _, j := range all {
		ok, err := path.Match(note, j.Name)
		if err != nil {
			return nil, &views.Invalid{Errors: []string{"invalid jobs.note glob"}}
		}
		if j.ArchivedAt == nil && ok {
			out = append(out, j)
			if len(out) == last {
				break
			}
		}
	}
	return out, nil
}
func (s *Store) ViewInput(ctx context.Context, spec views.Spec, override []string) (views.Input, error) {
	sc, err := s.ViewScope(ctx, spec, override)
	if err != nil {
		return views.Input{Extras: map[string]map[string]any{}}, err
	}
	return s.ScopeInput(ctx, sc)
}

// ScopeInput reads the table's input for a view scope: the records of its
// selected versions, plus what extras and source health need.
func (s *Store) ScopeInput(ctx context.Context, sc *ViewScope) (views.Input, error) {
	in := views.Input{Extras: map[string]map[string]any{}}
	spec := sc.Spec
	jobs := append([]Experiment{}, sc.Jobs...)
	tableJobs := map[string]bool{}
	for _, j := range jobs {
		tableJobs[j.ID] = true
	}
	for _, e := range spec.Extra {
		found := false
		for _, j := range jobs {
			if j.ID == e.Job {
				found = true
			}
		}
		if found {
			continue
		}
		j, err := s.GetExperiment(ctx, e.Job)
		if err != nil {
			return in, err
		}
		if j == nil || j.ProjectName != spec.Project {
			return in, &views.Invalid{Errors: []string{"extra references absent or foreign job " + e.Job}}
		}
		jobs = append(jobs, *j)
	}
	for _, j := range jobs {
		versions, ok := sc.Versions[j.ID]
		if !ok { // an extra's job: read for its values, not the table
			var err error
			if versions, err = s.viewVersions(ctx, j.ID); err != nil {
				return in, err
			}
		}
		tasks := make([]Run, len(versions))
		byID := map[string]ViewVersion{}
		for i, v := range versions {
			tasks[i] = v.Run
			byID[v.ID] = v
		}
		status, err := ProjectFlowRunStatus(tasks, false) // a table is not cancelled, its flow runs are
		if err != nil {
			return in, err
		}
		source := views.Source{JobID: j.ID, Note: j.Name, Status: status, Tasks: len(tasks), Attention: []map[string]any{}, ObservationState: "never"}
		source.ObservedAt, source.ObservationState, err = s.JobObservation(ctx, tasks)
		if err != nil {
			return in, err
		}
		for _, t := range tasks {
			obs, err := s.SourceObservation(ctx, t.ID)
			if err != nil {
				return in, err
			}
			if obs.LastHeartbeatAt != nil && (source.LastHeartbeatAt == nil || *obs.LastHeartbeatAt > *source.LastHeartbeatAt) {
				source.LastHeartbeatAt = obs.LastHeartbeatAt
			}
			if t.Status == "running" {
				source.Running++
			}
			if t.Status == "failed" || t.Status == "killed" || t.Status == "unknown" || t.Status == "lost" {
				source.Attention = append(source.Attention, map[string]any{"task_id": t.ID, "status": t.Status, "reason": t.FailureDetail})
			}
		}
		records, err := s.ListResultRecords(ctx, j.ID)
		if err != nil {
			return in, err
		}
		for _, r := range records {
			if source.LastDataAt == nil || r.TS > *source.LastDataAt {
				ts := r.TS
				source.LastDataAt = &ts
			}
			if tableJobs[j.ID] {
				taskID, producer := SplitSourceID(r.RunID)
				version := byID[taskID]
				version.ExperimentID = r.ExperimentID
				v := version.record(r.RunID, producer, r.Section, r.TS, nil, nil)
				if err := json.Unmarshal([]byte(r.AxesJSON), &v.Axes); err != nil {
					return in, err
				}
				if err := json.Unmarshal([]byte(r.MetricsJSON), &v.Metrics); err != nil {
					return in, err
				}
				v.MetricOrder = ObjectKeys(r.MetricsJSON)
				if r.IndexJSON != "" {
					_ = json.Unmarshal([]byte(r.IndexJSON), &v.Index)
				}
				in.Records = append(in.Records, v)
			}
		}
		warnings, err := s.RecordWarnings(ctx, j.ID)
		if err != nil {
			return in, err
		}
		source.Warnings = warnings
		if len(records) > 50000 {
			source.Warnings = append(source.Warnings, "more than 50000 record identities; review axes cardinality")
		}
		if source.ObservationState != "ok" {
			source.Attention = append(source.Attention, map[string]any{"job_id": j.ID, "reason": "observation " + source.ObservationState})
		}
		in.Sources = append(in.Sources, source)
		vals := map[string]any{"status": status}
		rows, err := s.db.QueryContext(ctx, `SELECT m.key,m.last,m.last_ts,m.run_id FROM metric_summary m WHERE m.experiment_id=? AND m.run_id IN (SELECT run_id FROM shown_runs) ORDER BY 3,4`, j.ID) // shown versions only
		if err != nil {
			return in, err
		}
		per := map[string][]float64{}
		for rows.Next() {
			var k, id string
			var v float64
			var ts int64
			if err := rows.Scan(&k, &v, &ts, &id); err != nil {
				rows.Close()
				return in, err
			}
			vals["metric:"+k] = v
			per[k] = append(per[k], v)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return in, err
		}
		for k, vs := range per {
			sum := 0.
			lo, hi := vs[0], vs[0]
			for _, v := range vs {
				sum += v
				lo = min(lo, v)
				hi = max(hi, v)
			}
			for agg, v := range map[string]float64{"sum": sum, "mean": sum / float64(len(vs)), "min": lo, "max": hi} {
				vals["metric:"+k+":"+agg] = v
			}
		}
		for _, e := range spec.Extra {
			if e.Job != j.ID {
				continue
			}
			ex, err := views.Parse(e.Value)
			if err != nil {
				return in, err
			}
			for _, f := range ex.Fields() {
				if (f != "status" && !strings.HasPrefix(f, "metric:")) || (len(per) > 0 && vals[f] == nil) {
					return in, &views.Invalid{Errors: []string{"extra allows status or metric:<key>[:sum|max|min|mean]"}}
				}
			}
		}
		in.Extras[j.ID] = vals
	}
	return in, nil
}
