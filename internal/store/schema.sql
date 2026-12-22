-- runq SQLite schema

CREATE TABLE IF NOT EXISTS projects (
    name         TEXT PRIMARY KEY,    -- renamable label; flows/runs/views carry it denormalized
    id           TEXT NOT NULL UNIQUE, -- immutable "pj-…" id
    config_json  TEXT NOT NULL,       -- serialized project.Config as JSON
    created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
    archived_at  INTEGER              -- Unix timestamp, nullable. Archived = hidden from default lists; data untouched
);

-- ── Data layer ─────────────────────────────────────────────────────────────
-- section → flow (one flow file, named by section + name) → experiment (a
-- table, declared in the flow with into:) → cell (a combination of
-- experiment-scope params; no name, shown as #ordinal).

-- A flow: one flow file. Referred to by section + name; the id is internal.
CREATE TABLE IF NOT EXISTS flows (
 id          TEXT PRIMARY KEY,
 project_id  TEXT NOT NULL,
 section_id  TEXT NOT NULL DEFAULT '',      -- '' = unsorted
 name        TEXT NOT NULL,
 source_path TEXT NOT NULL DEFAULT '',
 created_at  INTEGER NOT NULL,
 archived_at INTEGER,
 UNIQUE(project_id, section_id, name)
);

-- A table (ex-…): what a flow step with into: fills. Its data is the flow
-- run it selects (selected_fr; NULL = each cell's latest version).
CREATE TABLE IF NOT EXISTS experiments (
 id            TEXT PRIMARY KEY,
 flow_id       TEXT NOT NULL REFERENCES flows(id),
 project_name  TEXT NOT NULL,              -- denormalized for project-scoped lists
 name          TEXT NOT NULL,
 description   TEXT NOT NULL DEFAULT '',
 tags          TEXT NOT NULL DEFAULT '[]', -- JSON list (tags.Normalize)
 baseline_cell TEXT,                       -- cells.id; NULL = the first cell
 selected_fr   TEXT,                       -- flow_runs.id; NULL = latest
 created_at    INTEGER NOT NULL,
 archived_at   INTEGER,
 UNIQUE(flow_id, name)
);

-- A cell: one combination of the table's experiment-scope params.
-- last_version only grows: vN keeps meaning one execution.
CREATE TABLE IF NOT EXISTS cells (
 id            TEXT PRIMARY KEY,
 experiment_id TEXT NOT NULL REFERENCES experiments(id),
 ordinal       INTEGER NOT NULL,
 params_json   TEXT NOT NULL,
 params_key    TEXT NOT NULL,
 last_version  INTEGER NOT NULL DEFAULT 0,
 UNIQUE(experiment_id, params_key),
 UNIQUE(experiment_id, ordinal)
);

-- ── Run layer ──────────────────────────────────────────────────────────────
-- A flow run (fr-…): one submission of a flow, expanded into runs and the
-- edges between them. spec_json is the snapshot: the flow file as submitted
-- and its expansion (steps, runs, edges, grouping).
CREATE TABLE IF NOT EXISTS flow_runs (
 id           TEXT PRIMARY KEY,
 flow_id      TEXT NOT NULL REFERENCES flows(id),
 project_name TEXT NOT NULL,
 seq          INTEGER NOT NULL,             -- #n within the flow
 status       TEXT NOT NULL DEFAULT 'pending', -- aggregated from its runs
 total_runs   INTEGER NOT NULL DEFAULT 0,  -- members, new and reused
 target       TEXT NOT NULL DEFAULT '',
 note         TEXT NOT NULL DEFAULT '',
 spec_json    TEXT NOT NULL,
 parent_fr    TEXT,                         -- the flow run a rerun came from
 created_at   INTEGER NOT NULL,
 finished_at  INTEGER,
 refreshed_at INTEGER,                      -- last reconcile from the target (remote lanes only)
 archived_at  INTEGER,
 cancelled_at INTEGER,                      -- someone stopped the whole flow run; NULL for migrated ones (their killed runs were single cells)
 UNIQUE(flow_id, seq)
);

-- The steps of a flow run, for the folded graph. kind: run | join.
CREATE TABLE IF NOT EXISTS steps (
 flow_run_id   TEXT NOT NULL REFERENCES flow_runs(id) ON DELETE CASCADE,
 name          TEXT NOT NULL,
 kind          TEXT NOT NULL,
 experiment_id TEXT,
 position      INTEGER NOT NULL,
 PRIMARY KEY(flow_run_id, name)
);

-- A run (tk-…): one execution. flow_run_id is the flow run it was born in;
-- later flow runs that reuse it list it in flow_run_members.
CREATE TABLE IF NOT EXISTS runs (
    id           TEXT PRIMARY KEY,
    flow_run_id  TEXT NOT NULL,
    project_name TEXT NOT NULL,
    step         TEXT NOT NULL DEFAULT '',
    cell_id      TEXT,                 -- NULL = in no table
    experiment_id TEXT NOT NULL DEFAULT '', -- the cell's table ('' = none), denormalized
    version      INTEGER NOT NULL DEFAULT 0, -- the cell's vN (shards share it)
    shard_index  INTEGER NOT NULL DEFAULT 0,
    shard_count  INTEGER NOT NULL DEFAULT 1,
    sched_job_id INTEGER,              -- packed runs share one scheduler job
    cell_key     TEXT NOT NULL DEFAULT '', -- hash of its experiment params (identity, table or not)
    template     TEXT NOT NULL DEFAULT '', -- the step's command template (reuse compares it)
    command      TEXT NOT NULL,        -- rendered: refs are upstream directories
    params_json  TEXT NOT NULL,        -- every scope
    gpus_needed  INTEGER NOT NULL DEFAULT 1,
    gpus         TEXT,
    target       TEXT NOT NULL DEFAULT 'local',
    status       TEXT NOT NULL DEFAULT 'pending',
    retry_count  INTEGER NOT NULL DEFAULT 0,
    max_retry    INTEGER NOT NULL DEFAULT 0,
    pid          INTEGER,
    start_time   INTEGER,
    log_path     TEXT,
    working_dir  TEXT,
    env_json     TEXT,
    resumable    INTEGER NOT NULL DEFAULT 0,
    extra_args   TEXT DEFAULT '',
    uid          INTEGER,
    timeout      INTEGER,
    enqueued_at  INTEGER,
    started_at   INTEGER,
    finished_at  INTEGER,
    task_dir     TEXT,                 -- <data_path>/<pj-…>/<fr-…>/<tk-…>
    external_id  TEXT,                 -- runqd attempt id or HPC scheduler job id
    status_source TEXT,
    kill_requested INTEGER NOT NULL DEFAULT 0,
    native_state TEXT,
    queue        TEXT,
    failure_detail TEXT,
    target_generation TEXT NOT NULL DEFAULT '',
    timing_json  TEXT,
    location     TEXT NOT NULL DEFAULT '',
    max_inflight_exempt INTEGER NOT NULL DEFAULT 0,
    sched_name   TEXT NOT NULL DEFAULT '', -- its scheduler job name ({{name}}; what qstat prints)
    orphaned_at  INTEGER
);
CREATE INDEX IF NOT EXISTS idx_runs_flow_run    ON runs(flow_run_id);
CREATE INDEX IF NOT EXISTS idx_runs_cell        ON runs(cell_id, version);
CREATE INDEX IF NOT EXISTS idx_runs_experiment  ON runs(experiment_id);
CREATE INDEX IF NOT EXISTS idx_runs_status      ON runs(status);
CREATE INDEX IF NOT EXISTS idx_runs_finished_at ON runs(finished_at);
CREATE INDEX IF NOT EXISTS idx_flow_runs_status ON flow_runs(status);

-- Which runs a flow run is made of: the ones it started (new) and the
-- earlier ones it reused (reused).
CREATE TABLE IF NOT EXISTS flow_run_members (
 flow_run_id TEXT NOT NULL REFERENCES flow_runs(id) ON DELETE CASCADE,
 run_id      TEXT NOT NULL,
 step        TEXT NOT NULL,
 role        TEXT NOT NULL,                 -- new | reused
 kept        INTEGER NOT NULL DEFAULT 0,    -- goes on although this flow run was cancelled: another one needs it
 PRIMARY KEY(flow_run_id, run_id)
);
CREATE INDEX IF NOT EXISTS idx_members_run ON flow_run_members(run_id);

-- What each run read and waited on, fixed at submit and never changed:
-- kind read (a ref) / wait (after:, a join) name an upstream run; kind path
-- is a .runq/…/tk-… path found in the command (source detected). No file is
-- stat'ed: no sizes, no mtimes.
CREATE TABLE IF NOT EXISTS run_inputs (
 run_id          TEXT NOT NULL,
 kind            TEXT NOT NULL,
 upstream_run_id TEXT NOT NULL DEFAULT '',
 path            TEXT NOT NULL DEFAULT '',
 source          TEXT NOT NULL,
 PRIMARY KEY(run_id, kind, upstream_run_id, path)
);
CREATE INDEX IF NOT EXISTS idx_run_inputs_upstream ON run_inputs(upstream_run_id);

CREATE INDEX IF NOT EXISTS idx_runs_sched_job ON runs(sched_job_id);

-- A scheduler job holding several packed runs, made with them at submit.
-- external_id repeats its runs' (kept in step by UpdateRunStatuses); status:
-- pending (not handed to the scheduler) | submitted. How each run ended is
-- on the run.
CREATE TABLE IF NOT EXISTS sched_jobs (
 id          INTEGER PRIMARY KEY AUTOINCREMENT,
 target      TEXT NOT NULL,
 external_id TEXT NOT NULL DEFAULT '',
 status      TEXT NOT NULL DEFAULT 'pending'
);

-- What a table shows: per cell, the runs of the selected flow run, or the
-- latest version when the table selects none. A version that ran only the
-- failed shards again shows the ones it kept too: they are reused members of
-- the flow run that started it.
CREATE VIEW IF NOT EXISTS shown_runs AS
 SELECT r.id AS run_id, r.cell_id, r.experiment_id FROM runs r
 JOIN experiments e ON e.id = r.experiment_id
 WHERE r.cell_id IS NOT NULL AND (
  (e.selected_fr IS NULL AND r.version = (SELECT MAX(r2.version) FROM runs r2 WHERE r2.cell_id = r.cell_id))
  OR (e.selected_fr IS NULL AND r.shard_count > 1 AND EXISTS (
   SELECT 1 FROM runs l JOIN flow_run_members m ON m.flow_run_id = l.flow_run_id AND m.run_id = r.id
   WHERE l.cell_id = r.cell_id AND l.shard_count = r.shard_count
    AND l.version = (SELECT MAX(r2.version) FROM runs r2 WHERE r2.cell_id = r.cell_id)))
  OR (e.selected_fr IS NOT NULL AND r.id IN (SELECT m.run_id FROM flow_run_members m WHERE m.flow_run_id = e.selected_fr))
 );

-- ── Metrics and results ───────────────────────────────────────────────────
-- Populated by remote-result ingestion from each run's SDK output files.
-- Keyed by run; experiment_id is the run's table ('' = none), denormalized
-- so table-level reads need no join.

-- Streaming metric summaries: ONE row per (run, key), maintained by the
-- incremental ingest's on-the-fly reduction — raw points are NOT stored.
CREATE TABLE IF NOT EXISTS metric_summary (
    run_id        TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    experiment_id TEXT NOT NULL DEFAULT '',
    key      TEXT NOT NULL,
    min      REAL NOT NULL,
    max      REAL NOT NULL,
    last     REAL NOT NULL,
    last_ts  INTEGER NOT NULL,
    count    INTEGER NOT NULL,
    PRIMARY KEY (run_id, key)
);
CREATE INDEX IF NOT EXISTS idx_metric_summary_exp ON metric_summary(experiment_id, key);

-- Incremental ingest marks: (size, parsed_offset); final=1 freezes the
-- mark after the terminal pass.
CREATE TABLE IF NOT EXISTS metrics_ingest (
    run_id        TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
    file_size     INTEGER NOT NULL DEFAULT 0,
    parsed_offset INTEGER NOT NULL DEFAULT 0,
    final         INTEGER NOT NULL DEFAULT 0
);

-- Result records (runq.record): bounded facts, full rows.
CREATE TABLE IF NOT EXISTS result_records (
    run_id        TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    experiment_id TEXT NOT NULL DEFAULT '',
    ts           INTEGER NOT NULL,
    axes_json    TEXT NOT NULL,
    metrics_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_result_records_exp ON result_records(experiment_id);
CREATE INDEX IF NOT EXISTS idx_result_records_run ON result_records(run_id);

-- External links a run reported via runq.link(name, url).
CREATE TABLE IF NOT EXISTS run_links (
    run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    name   TEXT NOT NULL,
    url    TEXT NOT NULL,
    PRIMARY KEY (run_id, name)
);

-- Incremental ingest marks for results.jsonl, one row per (run, file).
CREATE TABLE IF NOT EXISTS file_ingest (
    run_id        TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    file          TEXT NOT NULL,
    file_size     INTEGER NOT NULL DEFAULT 0,
    parsed_offset INTEGER NOT NULL DEFAULT 0,
    final         INTEGER NOT NULL DEFAULT 0,
    dropped_count INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (run_id, file)
);

-- Retired target generations still owning in-flight runs.
CREATE TABLE IF NOT EXISTS target_generations (
    target      TEXT NOT NULL,
    generation  TEXT NOT NULL,
    config_json TEXT NOT NULL,
    reason      TEXT NOT NULL DEFAULT '',
    retired_at  INTEGER NOT NULL,
    done_at     INTEGER,
    PRIMARY KEY (target, generation)
);
CREATE INDEX IF NOT EXISTS idx_target_generations_open ON target_generations(done_at);

CREATE TABLE IF NOT EXISTS sync_state (
    target       TEXT NOT NULL,
    resource     TEXT NOT NULL,
    last_success INTEGER NOT NULL DEFAULT 0,
    last_attempt INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (target, resource)
);

-- Latest result row per (source, section, key). Source ids are run ids or
-- "<run_id>@<producer>" (results.<producer>.jsonl).
CREATE TABLE IF NOT EXISTS record_latest (
 run_id TEXT NOT NULL, experiment_id TEXT NOT NULL DEFAULT '',
 section TEXT NOT NULL, key_json TEXT NOT NULL, step REAL, ts INTEGER NOT NULL,
 axes_json TEXT NOT NULL, metrics_json TEXT NOT NULL,
 index_json TEXT NOT NULL DEFAULT '[]',
 PRIMARY KEY(run_id, section, key_json)
);
CREATE INDEX IF NOT EXISTS record_latest_exp ON record_latest(experiment_id);
CREATE TABLE IF NOT EXISTS record_schema (
 source_id TEXT NOT NULL, experiment_id TEXT NOT NULL DEFAULT '',
 section TEXT NOT NULL, axes_json TEXT NOT NULL, metrics_json TEXT NOT NULL,
 warning TEXT NOT NULL DEFAULT '', kinds_json TEXT NOT NULL DEFAULT '{}', PRIMARY KEY(source_id, section)
);
CREATE TABLE IF NOT EXISTS source_observations (
 source_id TEXT PRIMARY KEY, observed_at INTEGER NOT NULL, step REAL,
 last_output_at INTEGER, last_heartbeat_at INTEGER
);
-- Curves pinned on top of every experiment's curves page of a project.
CREATE TABLE IF NOT EXISTS curve_pins (
 project_name TEXT NOT NULL, key TEXT NOT NULL, position INTEGER NOT NULL,
 PRIMARY KEY(project_name, key)
);
CREATE TABLE IF NOT EXISTS views (
 project_name TEXT NOT NULL, name TEXT NOT NULL, spec_json TEXT NOT NULL,
 source_path TEXT NOT NULL DEFAULT '', templates_json TEXT NOT NULL DEFAULT '{}',
 updated_at INTEGER NOT NULL, section_id TEXT, PRIMARY KEY(project_name,name)
);
CREATE TABLE IF NOT EXISTS view_source_cache (
 project_name TEXT NOT NULL, view_name TEXT NOT NULL, source TEXT NOT NULL,
 ran_at INTEGER NOT NULL, updated_at INTEGER, ok INTEGER NOT NULL, json TEXT, stderr_tail TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(project_name,view_name,source),
 FOREIGN KEY(project_name,view_name) REFERENCES views(project_name,name) ON DELETE CASCADE
);

-- Sections: how a project's flows and views are organized (no execution
-- config). Keyed by the immutable project id.
CREATE TABLE IF NOT EXISTS sections (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL, name TEXT NOT NULL,
 position INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
 UNIQUE(project_id, name)
);
CREATE TABLE IF NOT EXISTS section_rules (
 id INTEGER PRIMARY KEY AUTOINCREMENT, project_id TEXT NOT NULL,
 section_id TEXT NOT NULL REFERENCES sections(id) ON DELETE CASCADE,
 kind TEXT NOT NULL, pattern TEXT NOT NULL, position INTEGER NOT NULL DEFAULT 0
);

-- What a finished flow run left on disk (du of its directory). The draft
-- preview's space estimate is (largest bytes or files per run) × planned runs.
CREATE TABLE IF NOT EXISTS flow_run_usage (
 flow_run_id TEXT PRIMARY KEY REFERENCES flow_runs(id) ON DELETE CASCADE,
 bytes INTEGER NOT NULL, files INTEGER NOT NULL, run_count INTEGER NOT NULL,
 measured_at INTEGER NOT NULL
);

-- One-time data migrations that have run on this database (Migrate).
CREATE TABLE IF NOT EXISTS store_migrations (
    name       TEXT PRIMARY KEY,
    applied_at INTEGER NOT NULL
);
