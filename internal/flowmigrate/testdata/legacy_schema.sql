CREATE TABLE projects (
    name         TEXT PRIMARY KEY,
    config_json  TEXT NOT NULL,       -- serialized project.Config as JSON
    created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
    archived_at  INTEGER              -- Unix timestamp, nullable. Archived = hidden from default lists; data untouched
, id TEXT);
CREATE TABLE jobs (
    id           TEXT PRIMARY KEY,    -- ULID or short UUID
    project_name TEXT NOT NULL REFERENCES projects(name),
    description  TEXT,
    note         TEXT,                -- user-supplied experiment note (--note flag or job.yaml note: field)
    config_json  TEXT NOT NULL,       -- serialized job.JobConfig as JSON
    status       TEXT NOT NULL DEFAULT 'pending',  -- pending/running/paused/done
    total_tasks  INTEGER NOT NULL DEFAULT 0,
    target       TEXT NOT NULL DEFAULT 'local',    -- compute target name (Phase 1: MultiBackend routing)
    created_at   INTEGER,             -- Unix timestamp
    finished_at  INTEGER,             -- Unix timestamp, nullable
    refreshed_at INTEGER,             -- Unix timestamp, nullable. Last reconcile from external sources (HPC mode only; hpc.Refresh is the sole writer)
    archived_at  INTEGER              -- Unix timestamp, nullable. Archived = hidden from default lists; data untouched
, section_id TEXT, draft_id TEXT, job_json_hash TEXT NOT NULL DEFAULT '', tags TEXT);
CREATE TABLE tasks (
    id           TEXT PRIMARY KEY,    -- ULID or short UUID
    job_id       TEXT NOT NULL REFERENCES jobs(id),
    project_name TEXT NOT NULL,
    command      TEXT NOT NULL,
    params_json  TEXT NOT NULL,       -- serialized TaskParams as JSON
    gpus_needed  INTEGER NOT NULL DEFAULT 1,
    gpus         TEXT,                -- comma-separated GPU indices, e.g. "0,1,3"
    target       TEXT NOT NULL DEFAULT 'local',    -- compute target name (Phase 1: MultiBackend routing)
    status       TEXT NOT NULL DEFAULT 'pending',
    retry_count  INTEGER NOT NULL DEFAULT 0,
    max_retry    INTEGER NOT NULL DEFAULT 0,  -- 0 = unlimited
    pid          INTEGER,
    start_time   INTEGER,            -- /proc starttime for reclaim validation
    log_path     TEXT,
    working_dir  TEXT,               -- working directory for the task
    env_json     TEXT,               -- environment variables as JSON, e.g. {"WANDB_PROJECT":"myproj"}
    resumable    INTEGER NOT NULL DEFAULT 0,  -- 0=false, 1=true
    extra_args   TEXT DEFAULT '',     -- extra args appended to command on resume
    uid          INTEGER,            -- submitting user's UID (os.Getuid)
    timeout      INTEGER,            -- task timeout in seconds, nullable (0 = no timeout)
    enqueued_at  INTEGER,            -- Unix timestamp
    started_at   INTEGER,            -- Unix timestamp, nullable
    finished_at  INTEGER,            -- Unix timestamp, nullable
    task_dir     TEXT,                -- L2-C: <root>/<job_id>/<task_id>, holds params.json / metrics.jsonl / checkpoints/
    external_id  TEXT,                -- L2-E: HPC scheduler job id (sbatch/qsub). Empty for daemon-managed tasks.
    status_source TEXT                -- L2-E: provenance of status: "" | wrapper | scheduler | inferred | runq | submit
, orphaned_at INTEGER, native_state TEXT, queue TEXT, target_generation TEXT NOT NULL DEFAULT '', kill_requested INTEGER NOT NULL DEFAULT 0, failure_detail TEXT, timing_json TEXT, run_name TEXT, batch_seq INTEGER NOT NULL DEFAULT 1, superseded_by TEXT, version INTEGER NOT NULL DEFAULT 0, location TEXT NOT NULL DEFAULT '', max_inflight_exempt INTEGER NOT NULL DEFAULT 0);
CREATE INDEX idx_tasks_job_id      ON tasks(job_id);
CREATE INDEX idx_tasks_status      ON tasks(status);
CREATE INDEX idx_tasks_finished_at ON tasks(finished_at);
CREATE INDEX idx_jobs_status       ON jobs(status);
CREATE INDEX idx_jobs_finished_at  ON jobs(finished_at);
CREATE TABLE checkpoints (
    task_id     TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    job_id      TEXT NOT NULL,
    path        TEXT NOT NULL,
    size_bytes  INTEGER,
    step        INTEGER,
    is_best     INTEGER NOT NULL DEFAULT 0,  -- SQLite has no native boolean
    ts          INTEGER NOT NULL,
    PRIMARY KEY (task_id, step)
);
CREATE INDEX idx_checkpoints_job ON checkpoints(job_id);
CREATE TABLE metric_summary (
    task_id  TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    job_id   TEXT NOT NULL,
    key      TEXT NOT NULL,
    min      REAL NOT NULL,
    max      REAL NOT NULL,
    last     REAL NOT NULL,
    last_ts  INTEGER NOT NULL,
    count    INTEGER NOT NULL,
    PRIMARY KEY (task_id, key)
);
CREATE INDEX idx_metric_summary_job ON metric_summary(job_id, key);
CREATE TABLE metrics_ingest (
    task_id       TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    file_size     INTEGER NOT NULL DEFAULT 0,  -- stat size at last pass
    parsed_offset INTEGER NOT NULL DEFAULT 0,  -- consumed up to here (complete lines only)
    final         INTEGER NOT NULL DEFAULT 0   -- 1 = terminal ingest done
);
CREATE TABLE sync_state (
    target       TEXT NOT NULL,
    resource     TEXT NOT NULL,
    last_success INTEGER NOT NULL DEFAULT 0,  -- unix; 0 = never succeeded
    last_attempt INTEGER NOT NULL DEFAULT 0,  -- unix; 0 = never attempted
    last_error   TEXT NOT NULL DEFAULT '',    -- '' = last attempt succeeded
    PRIMARY KEY (target, resource)
);
CREATE TABLE result_records (
    task_id      TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    job_id       TEXT NOT NULL,       -- denormalized for job-level queries
    ts           INTEGER NOT NULL,    -- Unix timestamp from SDK at record time
    axes_json    TEXT NOT NULL,       -- JSON object: identity/coordinate keys
    metrics_json TEXT NOT NULL        -- JSON object: metric name → number
);
CREATE INDEX idx_result_records_job  ON result_records(job_id);
CREATE INDEX idx_result_records_task ON result_records(task_id);
CREATE TABLE file_ingest (
    task_id       TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    file          TEXT NOT NULL,               -- 'results' | 'events'
    file_size     INTEGER NOT NULL DEFAULT 0,  -- stat size at last pass
    parsed_offset INTEGER NOT NULL DEFAULT 0,  -- consumed up to here (complete lines only)
    final         INTEGER NOT NULL DEFAULT 0,  -- 1 = terminal ingest done
    dropped_count INTEGER NOT NULL DEFAULT 0,  -- results only: rows dropped over the cap
    PRIMARY KEY (task_id, file)
);
CREATE TABLE target_generations (
    target      TEXT NOT NULL,
    generation  TEXT NOT NULL,               -- semantic hash of the target config
    config_json TEXT NOT NULL,               -- TargetConfig snapshot (rebuild source)
    reason      TEXT NOT NULL DEFAULT '',    -- 'changed' | 'removed'
    retired_at  INTEGER NOT NULL,            -- unix: when superseded/removed
    done_at     INTEGER,                     -- unix: unfinished count hit zero; NULL = still retiring
    PRIMARY KEY (target, generation)
);
CREATE INDEX idx_target_generations_open ON target_generations(done_at);
CREATE TABLE task_links (
    task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    name    TEXT NOT NULL,
    url     TEXT NOT NULL,
    PRIMARY KEY (task_id, name)
);
CREATE TABLE record_latest (
 task_id TEXT NOT NULL, job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 section TEXT NOT NULL, key_json TEXT NOT NULL, step REAL, ts INTEGER NOT NULL,
 axes_json TEXT NOT NULL, metrics_json TEXT NOT NULL, index_json TEXT NOT NULL DEFAULT '[]',
 PRIMARY KEY(task_id, section, key_json)
);
CREATE INDEX record_latest_job ON record_latest(job_id);
CREATE TABLE record_schema (
 source_id TEXT NOT NULL, job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 section TEXT NOT NULL, axes_json TEXT NOT NULL, metrics_json TEXT NOT NULL,
 warning TEXT NOT NULL DEFAULT '', kinds_json TEXT NOT NULL DEFAULT '{}', PRIMARY KEY(source_id, section)
);
CREATE TABLE views (
 project_name TEXT NOT NULL, name TEXT NOT NULL, spec_json TEXT NOT NULL,
 source_path TEXT NOT NULL DEFAULT '', templates_json TEXT NOT NULL DEFAULT '{}',
 updated_at INTEGER NOT NULL, section_id TEXT, PRIMARY KEY(project_name,name)
);
CREATE TABLE view_source_cache (
 project_name TEXT NOT NULL, view_name TEXT NOT NULL, source TEXT NOT NULL,
 ran_at INTEGER NOT NULL, updated_at INTEGER, ok INTEGER NOT NULL, json TEXT, stderr_tail TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(project_name,view_name,source),
 FOREIGN KEY(project_name,view_name) REFERENCES views(project_name,name) ON DELETE CASCADE
);
CREATE TABLE consumers (
 id TEXT PRIMARY KEY, job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 name TEXT NOT NULL, target TEXT NOT NULL, generation TEXT NOT NULL,
 status TEXT NOT NULL, data_json TEXT NOT NULL, final_ingest INTEGER NOT NULL DEFAULT 0,
 UNIQUE(job_id,name)
);
CREATE TABLE source_file_ingest (
 source_id TEXT NOT NULL REFERENCES consumers(id) ON DELETE CASCADE, file TEXT NOT NULL,
 file_size INTEGER NOT NULL, parsed_offset INTEGER NOT NULL, final INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(source_id,file)
);
CREATE TABLE consumer_metrics (
 source_id TEXT NOT NULL REFERENCES consumers(id) ON DELETE CASCADE, job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 key TEXT NOT NULL, last REAL NOT NULL, last_ts INTEGER NOT NULL, step REAL,
 PRIMARY KEY(source_id,key)
);
CREATE TABLE source_observations (
 source_id TEXT PRIMARY KEY, observed_at INTEGER NOT NULL, step REAL,
 last_output_at INTEGER, last_heartbeat_at INTEGER
);
CREATE UNIQUE INDEX idx_projects_id ON projects(id);
CREATE TABLE sections (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL, name TEXT NOT NULL,
 builtin TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
 UNIQUE(project_id, name)
);
CREATE TABLE section_rules (
 id INTEGER PRIMARY KEY AUTOINCREMENT, project_id TEXT NOT NULL,
 section_id TEXT NOT NULL REFERENCES sections(id) ON DELETE CASCADE,
 kind TEXT NOT NULL, pattern TEXT NOT NULL, position INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE drafts (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL, rev INTEGER NOT NULL,
 status TEXT NOT NULL, job_id TEXT, target TEXT NOT NULL DEFAULT '',
 config_json TEXT NOT NULL, source_path TEXT NOT NULL DEFAULT '', source_sha TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
, expires_at INTEGER);
CREATE TABLE job_batches (
 job_id TEXT NOT NULL, seq INTEGER NOT NULL, submitted_at INTEGER NOT NULL,
 name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
 command TEXT NOT NULL DEFAULT '', target TEXT NOT NULL DEFAULT '',
 task_count INTEGER NOT NULL DEFAULT 0, config_json TEXT NOT NULL DEFAULT '', draft_id TEXT,
 PRIMARY KEY (job_id, seq)
);
CREATE TABLE job_usage (
 job_id TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
 bytes INTEGER NOT NULL, files INTEGER NOT NULL, task_count INTEGER NOT NULL,
 measured_at INTEGER NOT NULL
);
CREATE TABLE cell_picks (
 job_id TEXT NOT NULL, cell TEXT NOT NULL, task_id TEXT NOT NULL,
 PRIMARY KEY (job_id, cell)
);
CREATE TABLE curve_pins (
 project_name TEXT NOT NULL, key TEXT NOT NULL, position INTEGER NOT NULL,
 PRIMARY KEY(project_name, key)
);
CREATE TABLE cell_versions (
 job_id TEXT NOT NULL, cell TEXT NOT NULL, last INTEGER NOT NULL,
 PRIMARY KEY (job_id, cell)
);
CREATE TABLE job_snapshots (
 job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 target TEXT NOT NULL, generation TEXT NOT NULL, hash TEXT NOT NULL,
 PRIMARY KEY (job_id, target, generation)
);
CREATE TABLE store_migrations (
    name       TEXT PRIMARY KEY,
    applied_at INTEGER NOT NULL
);
