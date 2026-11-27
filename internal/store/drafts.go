package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gliese129/runq-lab/internal/utils"
)

// Drafts (rc6): an editable, server-side plan that `runq submit dr…` freezes
// into a job. Content is the job config in expanded `tasks:` form; rev
// counts edits. An open draft is discarded DraftTTL after its last edit
// unless kept longer (SetDraftExpiry); expired drafts are cleared lazily,
// whenever drafts are read or created.
const DraftTTL = 24 * time.Hour

var (
	ErrDraftChanged   = errors.New("draft changed")
	ErrDraftSubmitted = errors.New("draft already submitted")
	ErrDraftNotFound  = errors.New("draft not found")
)

type DraftRow struct {
	ID         string
	Project    string // current project name (joined via the immutable id)
	ProjectID  string
	Rev        int
	Status     string // open | submitted
	JobID      string
	Target     string // resolved at creation; fixed for the draft's life
	ConfigJSON string // job.JobConfig in expanded tasks: form
	SourcePath string
	SourceSHA  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	// ExpiresAt is when an open draft is discarded; zero = kept until
	// discarded or submitted.
	ExpiresAt time.Time
}

const draftColumns = `d.id, COALESCE(p.name, ''), d.project_id, d.rev, d.status, COALESCE(d.job_id, ''), d.target,
	d.config_json, d.source_path, d.source_sha, d.created_at, d.updated_at, COALESCE(d.expires_at, 0)`

func scanDraft(sc interface{ Scan(...any) error }) (*DraftRow, error) {
	var d DraftRow
	var created, updated, expires int64
	if err := sc.Scan(&d.ID, &d.Project, &d.ProjectID, &d.Rev, &d.Status, &d.JobID, &d.Target,
		&d.ConfigJSON, &d.SourcePath, &d.SourceSHA, &created, &updated, &expires); err != nil {
		return nil, err
	}
	d.CreatedAt, d.UpdatedAt = time.Unix(created, 0), time.Unix(0, updated) // updated_at is ns: it orders edits within a second
	if expires > 0 {
		d.ExpiresAt = time.Unix(expires, 0)
	}
	return &d, nil
}

// CreateDraft inserts an open draft at rev 1, expiring DraftTTL from now.
// Drafts already past their expiry are cleared first.
func (s *Store) CreateDraft(ctx context.Context, d *DraftRow) error {
	pid, err := s.projectID(ctx, d.Project)
	if err != nil {
		return err
	}
	if err := s.PurgeExpiredDrafts(ctx); err != nil {
		return err
	}
	d.ProjectID = pid
	d.ID = "dr" + utils.GenerateID()
	d.Rev, d.Status = 1, "open"
	now := time.Now()
	d.CreatedAt, d.UpdatedAt, d.ExpiresAt = now, now, now.Add(DraftTTL)
	_, err = s.db.ExecContext(ctx, `INSERT INTO drafts (id, project_id, rev, status, target, config_json, source_path, source_sha, created_at, updated_at, expires_at)
		VALUES (?, ?, 1, 'open', ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, pid, d.Target, d.ConfigJSON, d.SourcePath, d.SourceSHA, now.Unix(), now.UnixNano(), d.ExpiresAt.Unix())
	return err
}

// PurgeExpiredDrafts deletes open drafts whose expiry has passed.
func (s *Store) PurgeExpiredDrafts(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM drafts WHERE status = 'open' AND expires_at > 0 AND expires_at <= ?`, time.Now().Unix())
	return err
}

// SetDraftExpiry sets when an open draft is discarded; zero keeps it until
// it is discarded or submitted.
func (s *Store) SetDraftExpiry(ctx context.Context, id string, at time.Time) error {
	var v int64
	if !at.IsZero() {
		v = at.Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE drafts SET expires_at = ? WHERE id = ? AND status = 'open'`, v, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.draftConflict(ctx, id)
	}
	return nil
}

// GetDraft finds a draft by id or unique id prefix.
func (s *Store) GetDraft(ctx context.Context, ref string) (*DraftRow, error) {
	if err := s.PurgeExpiredDrafts(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+draftColumns+` FROM drafts d LEFT JOIN projects p ON p.id = d.project_id
		WHERE d.id = ? OR d.id LIKE ? ORDER BY d.id LIMIT 6`, ref, ref+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []*DraftRow
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		if d.ID == ref {
			return d, nil
		}
		found = append(found, d)
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("draft %q: %w (open drafts are discarded a day after their last edit unless kept longer with `runq draft expire`)", ref, ErrDraftNotFound)
	case 1:
		return found[0], nil
	}
	var ids []string
	for _, d := range found {
		ids = append(ids, d.ID)
	}
	return nil, fmt.Errorf("draft %q is ambiguous: %s", ref, strings.Join(ids, ", "))
}

// ListDrafts returns open drafts, newest first; project "" = all projects.
func (s *Store) ListDrafts(ctx context.Context, project string) ([]DraftRow, error) {
	if err := s.PurgeExpiredDrafts(ctx); err != nil {
		return nil, err
	}
	q := `SELECT ` + draftColumns + ` FROM drafts d LEFT JOIN projects p ON p.id = d.project_id WHERE d.status = 'open'`
	var args []any
	if project != "" {
		q += ` AND p.name = ?`
		args = append(args, project)
	}
	q += ` ORDER BY d.updated_at DESC, d.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DraftRow
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// CountOpenDrafts is the cheap count `runq ps` shows under the job table.
func (s *Store) CountOpenDrafts(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM drafts WHERE status = 'open' AND NOT (expires_at > 0 AND expires_at <= ?)`, time.Now().Unix()).Scan(&n)
	return n, err
}

// UpdateDraft replaces an open draft's content when rev matches, bumping
// rev. A mismatch is ErrDraftChanged; a submitted draft ErrDraftSubmitted.
func (s *Store) UpdateDraft(ctx context.Context, id string, rev int, configJSON string) (int, error) {
	// An edit pushes the expiry out to a day from now, never earlier than a
	// later expiry set by hand, and leaves a kept draft (0) kept.
	now := time.Now()
	res, err := s.db.ExecContext(ctx, `UPDATE drafts SET config_json = ?, rev = rev + 1, updated_at = ?,
		expires_at = CASE WHEN expires_at = 0 THEN 0 ELSE MAX(COALESCE(expires_at, 0), ?) END
		WHERE id = ? AND rev = ? AND status = 'open'`,
		configJSON, now.UnixNano(), now.Add(DraftTTL).Unix(), id, rev)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return rev + 1, nil
	}
	return 0, s.draftConflict(ctx, id)
}

func (s *Store) draftConflict(ctx context.Context, id string) error {
	var status string
	var cur int
	var job sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT status, rev, job_id FROM drafts WHERE id = ?`, id).Scan(&status, &cur, &job)
	switch {
	case err == sql.ErrNoRows:
		return fmt.Errorf("draft %s: %w", id, ErrDraftNotFound)
	case err != nil:
		return err
	case status == "submitted":
		return fmt.Errorf("%w as %s", ErrDraftSubmitted, job.String)
	}
	return fmt.Errorf("%w (now rev %d)", ErrDraftChanged, cur)
}

// MarkDraftSubmitted freezes an open draft and records its job. configJSON,
// when set, is the config as submitted (what submit's flags added, such as
// --into and --rerun): the frozen draft then reads as what ran.
func (s *Store) MarkDraftSubmitted(ctx context.Context, id, jobID, configJSON string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE drafts SET status = 'submitted', job_id = ?, updated_at = ?,
		config_json = CASE WHEN ? = '' THEN config_json ELSE ? END WHERE id = ? AND status = 'open'`,
		jobID, time.Now().UnixNano(), configJSON, configJSON, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.draftConflict(ctx, id)
	}
	return nil
}

// DiscardDraft deletes an open draft.
func (s *Store) DiscardDraft(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM drafts WHERE id = ? AND status = 'open'`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.draftConflict(ctx, id)
	}
	return nil
}
