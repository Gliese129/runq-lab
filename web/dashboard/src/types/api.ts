// Mirrors Go view types in internal/backend/types.go (spec-first /api/v1).

/** Standard list wrapper for all v1 collection endpoints. */
export interface ListEnvelope<T> {
  items: T[]
  total?: number
  /** poll-model freshness metadata — surface staleness in the UI */
  refreshed_at?: number
  stale?: boolean
}

export interface TaskCountGroup {
  total: number
  pending: number
  running: number
  /** success tasks (the backend counts "success" as completed) */
  completed: number
  /** failed + killed tasks (the backend folds killed in here) */
  failed: number
  /** the killed part of `failed` (absent when 0) */
  killed?: number
  /** RQ-74: outcome-unknown submissions awaiting reconcile (absent when 0) */
  unknown?: number
}

/** One step of a flow run, folded: its runs' counts, or a join (no runs). */
export interface StepView {
  name: string
  kind: 'run' | 'join'
  experiment_id?: string
  /** the table it fills (into:) */
  table?: string
  /** step names */
  upstream?: string[]
  /** member run ids */
  runs?: string[]
  counts: TaskCountGroup
  /** runs an earlier flow run started */
  reused?: number
  /** pending runs that wait for an upstream run (part of counts.pending) */
  waiting?: number
  /** cell numbers (#n) its runs fill, ascending */
  cells?: number[]
  /** runs that share each cell (absent: one run per cell) */
  shards?: number
  /** scheduler jobs its runs ride in, when several share one */
  jobs?: number
  running_since?: number
}

/** A flow run (fr-…): one submission of a flow. */
export interface FlowRunSummary {
  /** runq cannot vouch for the live state: the target is unreachable, its
   *  last sync attempt failed, or nothing was read for two sync periods.
   *  Reads minutes old are normal and not stale. */
  stale?: boolean
  id: string
  project: string
  /** the flow's name; seq is this run's number within it */
  flow: string
  seq: number
  /** the flow's section; "unsorted" when none */
  section: string
  /** pending | running | paused while live; done | failed | partial |
   *  killed once terminal */
  status: string
  target: string
  note?: string
  parent_flow_run?: string
  archived: boolean
  created_at: number
  runs: TaskCountGroup
  /** runs it started / earlier runs it reused */
  new: number
  reused: number
  /** the folded graph, when the list was asked for it */
  steps?: StepView[]
  refreshed_at?: number
  finished_at?: number
}

export interface EdgeView {
  run: string
  upstream: string
  /** read: reads its directory; wait: only waits for it */
  kind: 'read' | 'wait'
}

/** A flow run as its graph page shows it. */
export interface FlowRunDetail {
  capabilities?: Capabilities
  flow_run: FlowRunSummary
  steps: StepView[]
  runs: RunView[]
  edges: EdgeView[]
  /** runs read from outside this flow run */
  upstreams?: RunView[]
  wandb?: WandbInfo
  data_dir?: string
}

/** What a run read or waited on, fixed at submit. */
export interface InputView {
  kind: 'read' | 'wait' | 'path'
  upstream?: string
  task_dir?: string
  path?: string
  source: 'ref' | 'detected'
}

export interface TimeEvidence {
  at: number
  source: string
  observed_at: number
  attempt: number
  estimated?: boolean
}

export interface FlowRunRef { id: string; flow: string; seq: number }

/** A run (tk-…): one execution. */
export interface RunView {
  kill_requested?: boolean
  target?: string
  capabilities?: Capabilities
  refreshed_at?: number
  stale?: boolean

  id: string
  project?: string
  /** the flow run it was born in */
  flow_run_id?: string
  step?: string
  experiment_id?: string
  cell_id?: string
  /** the cell's number (#n); absent out of every table */
  cell?: number
  /** the cell's vN */
  version?: number
  shard_index?: number
  shard_count?: number
  /** the runs packed into one scheduler job share it (absent: its own) */
  sched_job?: number
  /** in the flow run being shown: new, or reused from an earlier one */
  role?: 'new' | 'reused'
  /** still going, and these other flow runs need it too */
  shared_with?: FlowRunRef[]
  /** pending, and an upstream run has not succeeded yet */
  waiting?: boolean
  /** where each param went in its submission (task detail): script |
   *  scheduler | both */
  param_use?: Record<string, string>
  status: string
  params: Record<string, any>
  metrics?: Record<string, number>
  current_step?: number
  started_at?: number
  finished_at?: number
  elapsed_seconds?: number
  queue_seconds?: number
  scheduler_seconds?: number
  total_seconds?: number
  time_estimated?: boolean
  queue_estimated?: boolean
  times?: Record<string, TimeEvidence>
  exit_code?: number
  gpus?: string
  wandb_run_id?: string
  /** Links the task reported via SDK runq.link(name, url); "wandb" → its run page. */
  links?: Record<string, string>
  /** Unix seconds the task log last grew (backend may supply; else derived from activity). */
  last_output_at?: number
  /** HPC-specific; empty in daemon mode. Check caps.state_model == 'poll'. */
  external_id?: string
  /** scheduler job name: what qstat / squeue print */
  sched_name?: string
  status_source?: string
  provisional?: boolean
  /** RQ-74: verbatim pre-run failure evidence (submit rejection stderr + exit code + rendered command). */
  failure_detail?: string
  /** Raw scheduler state token before signal mapping (e.g. "COMPLETING", "R"). */
  native_state?: string
  /** Scheduler queue/partition name (e.g. "gpu-a100", "cpu-batch"). */
  queue?: string
  /** filesystem path to the task's log file — populated by GetTask only */
  log_path?: string
  /** Execution facts for the task page's Execution KV — detail-only
   *  (populated by GetTask, absent in list responses). */
  command?: string
  working_dir?: string
  task_dir?: string
  output_dir?: string
  checkpoint_dir?: string
  wandb_dir?: string
}

/** One curve of a run, whole (GET /runs/{id}/curves). */
export interface RunCurve {
  key: string
  step: number[]
  /** null: the SDK recorded a NaN/Inf, drawn as a gap */
  value: (number | null)[]
}

/**
 * Mirrors logfile.Page — byte-offset based log page.
 * Field names follow the backend json tags EXACTLY: the previous
 * end_offset/total_bytes spellings didn't exist on the wire, so paging
 * guards compared undefined >= undefined and load-more silently degraded.
 */
export interface LogPage {
  lines: string[]
  /** byte offset this page starts at */
  offset: number
  /** byte offset to continue reading from */
  next_offset: number
  /** total size of the log file in bytes */
  size: number
  truncated?: boolean
  total_lines: number // -1 when unknown
  /** 0-based absolute line number of the page's first line; -1/absent = unknown */
  start_line?: number
  /** last entry is a fragment of a line longer than max_bytes (chain continues) */
  partial?: boolean
  /** first entry continues the previous page's unterminated last line */
  continues?: boolean
  /** requested offset was beyond the file size (rotation); page restarts at 0 */
  rotated?: boolean
}

export interface WandbInfo {
  entity?: string
  project?: string
  base_url: string
}

export interface GPUSlot {
  index: number
  name: string
  mem_total_mb: number
  mem_used_mb: number
  util_percent: number
  task_id?: string
  job_id?: string
  /** compute target these GPUs belong to (stamped during aggregation) */
  target?: string
}

/**
 * Backend self-description in three dimensions (mirrors Go Capabilities).
 * Feature bits: concept exists here at all → render or remove (never disable).
 * state_model: "poll" → surface staleness (refreshed_at) + manual refresh.
 * kill_async: runq records the request before forwarding it to the scheduler.
 *   A version keeps its confirmed status while kill_requested is set.
 */
export interface Capabilities {
  gpu_map: boolean
  live_log: boolean
  state_model: 'push' | 'poll'
  kill_async: boolean
  /** backend can render exactly what would be submitted (zero side effects) */
  submit_preview: boolean
  /** P6: log activity heatmap available */
  activity_heatmap: boolean
  /** P6: cross-task log search available */
  log_search: boolean
}

/** One target's bootstrap entry: identity + capability bits (spec §4). */
export interface TargetSummary {
  name: string
  /** backend TargetConfig.Type() emits "local" | "remote" (scheduler/ssh set);
   *  its own doc comment says "remote" — keep all three until settled */
  type: 'local' | 'remote'
  /** slurm | pbs | ... | runq | "" (empty = direct execution) */
  scheduler: string
  capabilities: Capabilities
}

/**
 * GET /config — v1 bootstrap summary. `mode` is gone from the wire;
 * capabilities are declared per target.
 */
export interface ConfigResponse {
  data_path: string
  config_path: string
  default_target: string
  /** Explicit onboarding state; empty targets never imply a local executor. */
  target_state?: 'configured' | 'unconfigured'
  targets: TargetSummary[]
  /** config.yaml semantic content hash (RQ-75) — send back as If-Match on writes */
  config_generation?: string
}

/** POST /targets|jobs/{id}/refresh — D22: caller always learns the outcome. */
export interface RefreshReceipt {
  /** unix; 0 = never synced. Persisted photo timestamp, not response time. */
  refreshed_at: number
  refreshed: boolean
  /** min_interval | timeout | <sync error> */
  reason?: string
  retry_after_seconds?: number
}

/** One element of GET /targets — the target as configured in config.yaml. */
export interface TargetConfig {
  name: string
  /** preset/scheduler family: tsubame | sge | slurm | pbs | abci | runq | "" */
  scheduler?: string
  ssh?: { host?: string; user?: string; port?: number; key?: string }
  gpus?: number[]
  max_inflight?: number
  remote_cli?: boolean
  env_setup?: string
  submit_template?: string
  submit_id_regex?: string
  status_template?: string
  status_list_template?: string
  kill_template?: string
}

/** One row of GET /health targets[] — passive reachability. */
export interface TargetHealth {
  name: string
  reachable: boolean
  last_error?: string
  /** unix; 0 = no contact yet */
  last_checked: number
}

/** One remote CLI forward's observable state (RQ-74, mirrors rfs.ForwardStatus). */
export interface ForwardStatus {
  state: 'up' | 'reconnecting' | 'closed'
  /** unix: when the current state was entered */
  since: number
  /** unix: last moment the forward was serving; absent = never online */
  last_online?: number
  /** consecutive failed sessions since last up */
  attempts?: number
  last_error?: string
  phase?: string
  reason?: string
  hint?: string
  next_retry_at?: number
  last_attempt_at?: number
  transport?: string
  debug_command?: string
  ssh_auth_sock?: string
}

export interface HealthResponse {
  version: string
  uptime_seconds: number
  target_state: 'configured' | 'unconfigured'
  targets: TargetHealth[]
  /** daemon identity — whose daemon answered (RQ-74) */
  hostname?: string
  /** per-target remote CLI forward state, keyed by target name (RQ-74) */
  forwards?: Record<string, ForwardStatus>
}

export interface MessageResponse {
  message: string
}

export interface FSEntry {
  name: string
  path: string
  is_dir: boolean
  size: number
}

export interface ProjectSummary {
  archived?: boolean
  name: string
  work_dir?: string
  job_count: number
}

export interface ActivityPoint {
  ts: number
  bytes: number
  lines: number
}

export interface TaskActivity {
  task_id: string
  status: string
  /** Minutes per point after owning-side decimation (1 = raw 60s rows). */
  bucket_minutes?: number
  points: ActivityPoint[]
}

export interface FlowRunActivity {
  tasks: TaskActivity[]
  job_start?: number
  job_end?: number
}

/** Columnar results wire (RQ2-1 §A): every record shares one dimension —
 *  its index in the sorted sequence. Ranges below slice into that
 *  dimension; the D-ticket adapter pivots slices into curves/rows. */
export interface ResultRange {
  /** Identity value — groups entries only. */
  key?: string
  /** Task id — tasks entries only. A task recording several models is
   *  split across identity groups: same id may appear in multiple runs. */
  id?: string
  offset: number
  count: number
}

export interface ResultAxis {
  type: 'num' | 'str' | 'bool'
  role: 'identity' | 'x' | 'label'
  /** str axes are dictionary-encoded: the column holds indices into this. */
  vocab?: string[]
  /** Values nulled by mixed-type conflict — the warning travels with the data. */
  nulled?: number
}

export interface JobResultsResponse {
  /** Contract constant ("runq.record(**axes)"), not a path. */
  source: string
  parsed: number
  /** Records dropped by the per-task ingest cap (known loss). */
  skipped: number
  truncated: boolean
  updated_at: number
  n: number
  schema: {
    groups: ResultRange[]
    tasks: ResultRange[]
    axes: Record<string, ResultAxis>
    /** x candidates in first-appearance order; first = primary (sort key). */
    x_axes: string[]
    metrics: string[]
    /** metric → the unit its estimates declare ("pct") */
    units?: Record<string, string>
  }
  cols: {
    ts: number[]
    /** Per axis type: number | vocab index | boolean, null = hole. */
    axes: Record<string, (number | boolean | null)[]>
    metrics: Record<string, (number | null)[]>
  }
}

// ── Sections, tables and drafts ──

export interface SectionRule {
  id: number
  section: string
  kind: 'name' | 'path'
  pattern: string
}

/** GET /projects/{name}/sections — "unsorted" first (id ""), then the rest. */
export interface Section {
  id?: string
  name: string
  builtin: boolean
  flows: number
  rules?: SectionRule[]
}

/** A table (ex-…). Lists carry no cells or flow runs. */
export interface ExperimentView {
  id: string
  project: string
  flow: string
  section: string
  name: string
  description?: string
  tags?: string[]
  archived: boolean
  /** "#n" */
  baseline_cell?: string
  /** the flow run it shows; absent = the latest */
  selected_flow_run?: string
  cell_count: number
  cells: CellView[]
  /** the flow runs that wrote into it, newest first */
  flow_runs: FlowRunSummary[]
}

/** A cell: a combination of params; no name, shown as #n. */
export interface CellView {
  id: string
  ordinal: number
  params: Record<string, unknown>
  /** run ids the table shows (one per shard) */
  shown?: string[]
  versions?: VersionView[]
}

export interface VersionView {
  version: number
  flow_run_id: string
  runs: string[]
  status: string
  template: string
  command_changed?: boolean
}

/** One step of a draft's plan. */
export interface PlanStep {
  name: string
  kind: 'run' | 'join'
  into?: string
  baseline?: string
  command?: string
  upstream?: string[]
  runs?: string[]
}

export interface PlanEdge {
  key?: string
  run_id?: string
  read: boolean
}

/** One planned run: one cell of a step. */
export interface PlannedRun {
  key: string
  step: string
  into?: string
  params: Record<string, unknown>
  cell_params: Record<string, unknown>
  inherited?: string[]
  command: string
  upstreams?: PlanEdge[]
  shards: number
  decision?: 'new' | 'reuse'
  reused?: string[]
  /** a new run split into shards: per shard the run that stands, "" = again */
  kept?: string[]
  /** why it runs anew, as flow.Decide words it */
  note?: string
}

export interface FlowPlan {
  flow: string
  description?: string
  steps: PlanStep[]
  runs: PlannedRun[]
}

export interface PlannedCell {
  ordinal: number
  version: number
  /** the cell's latest version's status; absent = a new cell */
  last_status?: string
}

export interface DraftView {
  id: string
  rev: number
  project: string
  flow: string
  section: string
  target: string
  source_path?: string
  parent_flow_run?: string
  new: number
  reused: number
  /** step → shards per run / runs per scheduler job (absent = 1) */
  shards?: Record<string, number>
  pack?: Record<string, number>
  created_at: number
  expires_at: number
}

export interface DraftResult {
  draft: DraftView
  plan: FlowPlan
  /** the flow file's text */
  source: string
  /** plan key → its table cell */
  cells?: Record<string, PlannedCell>
  /** the target side: data location, run.sh, submit command */
  preview?: string
  warnings?: string[]
  preflight?: PreflightCheck[]
}

export interface PreflightCheck {
  name: string
  status: 'passed' | 'warning' | 'skipped'
  detail: string
}

export interface DraftSubmitResult {
  flow_run_id: string
  new_runs: number
  reused: number
  draft_id: string
  already_submitted?: boolean
}

/** GET /search: what a person has at hand (an id, a scheduler job number, a
 *  qstat name, a flow or table name) → where it lives. */
export interface SearchResult {
  runs: RunHit[]
  flow_runs: FlowRunHit[]
  tables: TableHit[]
}
export interface RunHit {
  id: string
  flow_run_id: string
  project: string
  section: string
  flow: string
  step?: string
  experiment_id?: string
  table?: string
  cell?: number
  status: string
  target: string
  external_id?: string
  sched_name?: string
  created_at: number
}
export interface FlowRunHit {
  id: string
  project: string
  section: string
  flow: string
  seq: number
  status: string
  archived?: boolean
  created_at: number
}
export interface TableHit {
  id: string
  project: string
  section: string
  flow: string
  name: string
  archived?: boolean
  /** the cells (#n) whose params matched, and the first one's that did */
  cells?: number[]
  match?: string
}
