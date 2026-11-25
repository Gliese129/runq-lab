package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

type Observation struct {
	ObservedAt      *int64   `json:"observed_at"`
	Step            *float64 `json:"step"`
	LastOutputAt    *int64   `json:"last_output_at"`
	LastHeartbeatAt *int64   `json:"last_heartbeat_at"`
}

func (s *Store) ObserveSource(ctx context.Context, id string, step *float64, output, heartbeat *int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO source_observations(source_id,observed_at,step,last_output_at,last_heartbeat_at) VALUES(?,?,?,?,?) ON CONFLICT(source_id) DO UPDATE SET observed_at=excluded.observed_at,step=COALESCE(excluded.step,source_observations.step),last_output_at=COALESCE(excluded.last_output_at,source_observations.last_output_at),last_heartbeat_at=COALESCE(excluded.last_heartbeat_at,source_observations.last_heartbeat_at)`, id, time.Now().Unix(), step, output, heartbeat)
	return err
}
func (s *Store) SourceObservation(ctx context.Context, id string) (Observation, error) {
	o := Observation{}
	err := s.db.QueryRowContext(ctx, `SELECT NULLIF(observed_at,0),step,last_output_at,last_heartbeat_at FROM source_observations WHERE source_id=?`, id).Scan(&o.ObservedAt, &o.Step, &o.LastOutputAt, &o.LastHeartbeatAt)
	if err == sql.ErrNoRows {
		err = nil
	}
	return o, err
}

// Observations maps task id → what ingest last observed of it (log growth,
// the latest reported step); tasks without an observation are absent.
func (s *Store) Observations(ctx context.Context, ids []string) (map[string]Observation, error) {
	out := make(map[string]Observation, len(ids))
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		marks := make([]string, len(chunk))
		for i, id := range chunk {
			args[i], marks[i] = id, "?"
		}
		rows, err := s.db.QueryContext(ctx, `SELECT source_id, NULLIF(observed_at,0), step, last_output_at, last_heartbeat_at FROM source_observations WHERE source_id IN (`+strings.Join(marks, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var o Observation
			if err := rows.Scan(&id, &o.ObservedAt, &o.Step, &o.LastOutputAt, &o.LastHeartbeatAt); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = o
		}
		rows.Close()
	}
	return out, nil
}

// JobObservation combines the owning generations' factual observation receipts.
func (s *Store) JobObservation(ctx context.Context, tasks []TaskRow) (*int64, string, error) {
	var at *int64
	unknown, okCount := 0, 0
	state := "ok"
	for _, t := range tasks {
		o, err := s.SourceObservation(ctx, t.ID)
		if err != nil {
			return nil, "", err
		}
		if IsTerminalTaskStatus(t.Status) {
			mark, err := s.GetFileIngestMark(ctx, t.ID, IngestFileResults)
			if err != nil {
				return nil, "", err
			}
			// A settled task whose final ingest ran needs no further
			// observation. Tasks settled before the observation ledger
			// existed have no receipt; their finish time is the last fact.
			observed := o.ObservedAt
			if observed == nil && t.FinishedAt != nil {
				v := t.FinishedAt.Unix()
				observed = &v
			}
			if mark.Final && observed != nil {
				okCount++
				if at == nil || *observed < *at {
					at = observed
				}
				continue
			}
		}
		resource := "tasks"
		if t.TargetGeneration != "" {
			resource += ":" + t.TargetGeneration
		}
		sync, err := s.GetSyncState(ctx, t.Target, resource)
		if err != nil {
			return nil, "", err
		}
		if sync == nil || sync.LastSuccess == 0 || o.ObservedAt == nil {
			unknown++
			continue
		}
		ts := min(sync.LastSuccess, *o.ObservedAt)
		okCount++
		if at == nil || ts < *at {
			v := ts
			at = &v
		}
		if sync.LastError != "" || time.Now().Unix()-ts > 300 {
			state = "unconfirmed"
		}
	}
	if unknown > 0 {
		at = nil
		if okCount == 0 {
			state = "never"
		} else {
			state = "unconfirmed"
		}
	}
	if len(tasks) == 0 {
		state = "never"
	}
	return at, state, nil
}

func IsTerminalTaskStatus(s string) bool { return s == "success" || s == "failed" || s == "killed" }
