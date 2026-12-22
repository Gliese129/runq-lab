package store

import (
	"strings"
	"testing"
)

// An existing database gets the shown_runs that keeps shards; a second
// start leaves it alone.
func TestMigrateRenewsShownRuns(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{`DROP VIEW shown_runs`, `CREATE VIEW shown_runs AS SELECT id AS run_id, cell_id, experiment_id FROM runs`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := s.Migrate(); err != nil {
			t.Fatal(err)
		}
		var sql string
		if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'shown_runs'`).Scan(&sql); err != nil || !strings.Contains(sql, "shard_count") {
			t.Fatalf("view = %q %v", sql, err)
		}
	}
}
