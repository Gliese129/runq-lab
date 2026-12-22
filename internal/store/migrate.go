package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed schema.sql
var schemaSQL string

// ErrLegacyDatabase: the database still has the job/task tables of the
// model before flows. runq does not read them; migrate it first.
var ErrLegacyDatabase = fmt.Errorf("this runq database predates flows (it has jobs/tasks tables). Move it over with runq-migrate, from the release page: stop runq, then `runq-migrate -from <a copy of the old runq.db> -to <new file>` and put the new file in its place; the old one is never changed")

// Migrate creates the schema. A database of the earlier job/task model is
// refused, never half-read: the agent-run migration moves it over.
func (s *Store) Migrate() error {
	ctx := context.Background()
	legacy, err := tableExists(ctx, s.db, "tasks")
	if err != nil {
		return err
	}
	if legacy {
		return ErrLegacyDatabase
	}
	if err := s.dropOldShownRuns(ctx); err != nil {
		return err
	}
	if _, err = s.db.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}
	// Columns added since a database was created (CREATE IF NOT EXISTS leaves
	// an existing table as it is).
	if err := s.dropBuiltinSections(ctx); err != nil {
		return err
	}
	if err := addColumn(ctx, s.db, "flow_runs", "cancelled_at", "INTEGER"); err != nil {
		return err
	}
	return addColumn(ctx, s.db, "flow_run_members", "kept", "INTEGER NOT NULL DEFAULT 0")
}

// dropOldShownRuns drops the view as it was before a version could keep
// shards of an earlier one; the schema makes it again.
func (s *Store) dropOldShownRuns(ctx context.Context) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'view' AND name = 'shown_runs' AND sql NOT LIKE '%shard_count%'`).Scan(&n); err != nil || n == 0 {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DROP VIEW IF EXISTS shown_runs`)
	return err
}

// dropBuiltinSections ends the smoke section every project used to get: an
// empty one goes, one with flows or views stays as any other section.
func (s *Store) dropBuiltinSections(ctx context.Context) error {
	if has, err := hasColumn(ctx, s.db, "sections", "builtin"); err != nil || !has {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const empty = `SELECT id FROM sections WHERE builtin != ''
		AND id NOT IN (SELECT section_id FROM flows) AND id NOT IN (SELECT section_id FROM views WHERE section_id IS NOT NULL)`
	for _, q := range []string{
		`DELETE FROM section_rules WHERE section_id IN (` + empty + `)`,
		`DELETE FROM sections WHERE id IN (` + empty + `)`,
		`ALTER TABLE sections DROP COLUMN builtin`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("drop built-in sections: %w", err)
		}
	}
	return tx.Commit()
}

func hasColumn(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	return n > 0, err
}

func addColumn(ctx context.Context, db *sql.DB, table, column, decl string) error {
	if has, err := hasColumn(ctx, db, table, column); err != nil || has {
		return err
	}
	_, err := db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+decl)
	return err
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var exists int
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM sqlite_master
			WHERE type = 'table' AND name = ?
		)`, name).Scan(&exists)
	return exists == 1, err
}
