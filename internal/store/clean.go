package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type cleanQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// CleanUsers lists the runs and flow runs still using each selected run.
// Pass the ledger for preview and the deleting transaction for full clean.
// Readers can be outside the selected flow, project, age or target filter.
// An inferred failure can still revive, so only settled readers let go.
func CleanUsers(ctx context.Context, q cleanQuerier, ids []string) (map[string][]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	raw, err := json.Marshal(selected)
	if err != nil {
		return nil, err
	}
	settled, cutoff := SettledSQL(time.Now())
	// read and wait both need the upstream workspace. Detected paths
	// have no upstream_run_id. A reused member also belongs to the other
	// flow run until that flow is cancelled or all its members settle.
	// Materialize the matching memberships to check each such flow once,
	// even when a large sweep reuses many runs from the same flow.
	rows, err := q.QueryContext(ctx, `
		WITH selected(id) AS (SELECT key FROM json_each(?)),
		reused AS MATERIALIZED (
			SELECT m.run_id, m.flow_run_id
			FROM flow_run_members m JOIN flow_runs f ON f.id = m.flow_run_id
			WHERE m.run_id IN (SELECT id FROM selected) AND m.role = 'reused' AND f.cancelled_at IS NULL
		)
		SELECT i.upstream_run_id, i.run_id, i.path
		FROM run_inputs i JOIN runs r ON r.id = i.run_id
		WHERE (i.upstream_run_id IN (SELECT id FROM selected) OR (i.kind = 'path' AND i.upstream_run_id = ''))
			AND NOT `+settled+`
		UNION ALL
		SELECT run_id, flow_run_id, '' FROM reused
		WHERE flow_run_id IN (
			SELECT n.flow_run_id FROM flow_run_members n JOIN runs r ON r.id = n.run_id
			WHERE n.flow_run_id IN (SELECT flow_run_id FROM reused) AND NOT `+settled+`
		)`, string(raw), cutoff, cutoff)
	if err != nil {
		return nil, fmt.Errorf("check runs in use: %w", err)
	}
	defer rows.Close()
	users := map[string][]string{}
	for rows.Next() {
		var id, user, path string
		if err := rows.Scan(&id, &user, &path); err != nil {
			return nil, err
		}
		if id == "" {
			id = detectedInputID(path)
			if !selected[id] {
				continue
			}
		}
		users[id] = append(users[id], user)
	}
	for id, list := range users {
		slices.Sort(list)
		users[id] = slices.Compact(list)
	}
	return users, rows.Err()
}

// Detected input snapshots can name a pre-migration tk01234567 directory.
// They protect a matching run but never require that a path exist.
func detectedInputID(path string) string {
	for part := range strings.SplitSeq(path, "/") {
		if m := bareRunID.FindStringSubmatch(part); m != nil && len(m[1]) == 8 {
			return "tk-" + m[1]
		}
	}
	return ""
}

// WithCheckpointClean reserves the selected IDs before the last reader
// check. InsertFlowRun checks the reservation on the same single-connection
// store, inside its transaction. A submission that gets there first is
// visible to the check. A later one cannot publish new readers during rm.
// Neither the database nor unrelated submissions wait on the filesystem.
func (s *Store) WithCheckpointClean(ctx context.Context, ids []string, fn func(map[string][]string)) error {
	return s.WithTaskLocks(ids, func() error {
		for _, id := range ids {
			s.checkpointClean.Store(id, true)
		}
		defer func() {
			for _, id := range ids {
				s.checkpointClean.Delete(id)
			}
		}()
		users, err := CleanUsers(ctx, s.db, ids)
		if err != nil {
			return err
		}
		// A protected run will not be touched, even in a mixed batch.
		for id := range users {
			s.checkpointClean.Delete(id)
		}
		fn(users)
		return nil
	})
}
