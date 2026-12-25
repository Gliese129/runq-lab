package backend

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gliese129/runq-lab/internal/diskspace"
	"github.com/gliese129/runq-lab/internal/store"
	"time"

	"github.com/gliese129/runq-lab/internal/logfile"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/submitplan"
)

// View types shared by HTTP responses and CLI --json output.
// Keep this file free of business logic — only struct definitions.

// PreviewResult is what PreviewSubmit returns: the human-readable dry-run
// text plus the STRUCTURED preflight report (RQ-76 ②). The structure is
// what lets the WebUI act on findings — e.g. one-click insertion of an
// HF pre-download command into the project's setup command — instead of
// re-parsing the text blob.
type PreviewResult struct {
	Target       string           `json:"target"`
	TargetSource string           `json:"target_source"`
	SyncPending  bool             `json:"sync_pending,omitempty"`
	Plan         *submitplan.Plan `json:"plan,omitempty"`

	Preview   string           `json:"preview"`
	Preflight preflight.Report `json:"preflight"`
}

// FlowRunSummary is one flow run (fr-…) as lists show it.
type FlowRunSummary struct {
	// Stale: something is wrong with how runq reads this live flow run —
	// its target is unreachable, the last sync failed, or nothing was read
	// for two sync periods. Settled flow runs are never stale.
	Stale   bool   `json:"stale"`
	ID      string `json:"id"`
	Project string `json:"project"`
	// Flow is the flow's name; Seq its #n within the flow.
	Flow string `json:"flow"`
	Seq  int    `json:"seq"`
	// Section is the flow's section ("unsorted" when none).
	Section string `json:"section"`
	// Status: pending / running / paused while live; done / failed /
	// partial / killed once terminal.
	Status    string         `json:"status"`
	Target    string         `json:"target"`
	Note      string         `json:"note,omitempty"`
	ParentFR  string         `json:"parent_flow_run,omitempty"`
	Archived  bool           `json:"archived"`
	CreatedAt int64          `json:"created_at"`
	Tasks     TaskCountGroup `json:"runs"`
	// New and Reused split the members: started by this flow run, or an
	// earlier run it reused.
	New    int `json:"new"`
	Reused int `json:"reused"`
	// Steps is the folded graph; lists carry it only when asked (see
	// StepsFor), details carry it apart.
	Steps []StepView `json:"steps,omitempty"`
	// RefreshedAt: last reconcile from the target (poll-model lanes only).
	RefreshedAt *int64 `json:"refreshed_at,omitempty"`
	// FinishedAt: when it last reached a terminal status (absent while live).
	FinishedAt *int64 `json:"finished_at,omitempty"`
	// URL is its dashboard page, filled by the CLI.
	URL string `json:"url,omitempty"`
}

type TaskCountGroup struct {
	Total     int `json:"total"`
	Pending   int `json:"pending"`
	Running   int `json:"running"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"` // failed + killed
	// the killed part of Failed: a person stopped them, not a fault
	Killed int `json:"killed,omitempty"`
	// RQ-74: outcome-unknown submissions awaiting reconcile. Rendered as its
	// own segment so a job with unknown tasks never looks silently done.
	Unknown int `json:"unknown,omitempty"`
}

type WandbInfo struct {
	Entity  string `json:"entity,omitempty"`
	Project string `json:"project,omitempty"`
	BaseURL string `json:"base_url"`
}

// FlowRunDetail is one flow run as its graph page shows it: the steps
// folded (with counts), every member run, and the edges between runs.
type FlowRunDetail struct {
	Capabilities *Capabilities  `json:"capabilities,omitempty"`
	FlowRun      FlowRunSummary `json:"flow_run"`
	Steps        []StepView     `json:"steps"`
	Tasks        []TaskView     `json:"runs"`
	Edges        []EdgeView     `json:"edges"`
	// Upstreams are the runs its runs read that are not its members
	// ({{@tk-…}} refs to earlier runs).
	Upstreams  []TaskView      `json:"upstreams,omitempty"`
	MetricKeys []string        `json:"metric_keys,omitempty"`
	Wandb      *WandbInfo      `json:"wandb,omitempty"`
	Spec       json.RawMessage `json:"spec,omitempty"` // the flow file as submitted and its expansion
	// DataDir is the flow run's directory on its target (where its new
	// runs live). Omitted when no run recorded a directory.
	DataDir string `json:"data_dir,omitempty"`
}

// StepView is one step of a flow run, folded: a run step with its runs'
// counts, or a join (no runs) with the steps it waits on.
type StepView struct {
	Name         string         `json:"name"`
	Kind         string         `json:"kind"` // run | join
	ExperimentID string         `json:"experiment_id,omitempty"`
	Table        string         `json:"table,omitempty"`
	Upstream     []string       `json:"upstream,omitempty"` // step names
	Runs         []string       `json:"runs,omitempty"`     // member run ids
	Counts       TaskCountGroup `json:"counts"`
	// Reused counts the runs an earlier flow run started.
	Reused int `json:"reused,omitempty"`
	// Waiting counts its pending runs that wait for an upstream run to
	// succeed (the rest of Counts.Pending waits for the scheduler only).
	Waiting int `json:"waiting,omitempty"`
	// Cells are the numbers (#n) of the cells its runs fill, ascending.
	Cells []int `json:"cells,omitempty"`
	// Shards is how many runs share each cell (0 = one run per cell).
	Shards int `json:"shards,omitempty"`
	// Jobs is how many scheduler jobs its runs ride in, when several share
	// one (0 = each run has its own).
	Jobs int `json:"jobs,omitempty"`
	// RunningSince is when the longest-running of its live runs started.
	RunningSince *int64 `json:"running_since,omitempty"`
}

// EdgeView is one run → upstream edge (kind read: it reads the upstream's
// directory; wait: it only waits).
type EdgeView struct {
	Run      string `json:"run"`
	Upstream string `json:"upstream"`
	Kind     string `json:"kind"`
}

// FlowRunRef names a flow run: its id, its flow and its number in the flow.
type FlowRunRef struct {
	ID   string `json:"id"`
	Flow string `json:"flow"`
	Seq  int    `json:"seq"`
}

type TaskView struct {
	Target       string        `json:"target"`
	Capabilities *Capabilities `json:"capabilities,omitempty"`
	RefreshedAt  *int64        `json:"refreshed_at,omitempty"`
	Stale        bool          `json:"stale"` // see FlowRunSummary

	ID string `json:"id"`
	// FlowRunID is the flow run it was born in; Step the step that made it.
	FlowRunID string `json:"flow_run_id,omitempty"`
	Step      string `json:"step,omitempty"`
	// ExperimentID (named Table) and Cell (shown as #n) place it in a
	// table; Version is the cell's vN (shards share it). Empty out of every
	// table.
	ExperimentID string `json:"experiment_id,omitempty"`
	Table        string `json:"table,omitempty"`
	Cell         int    `json:"cell,omitempty"`
	CellID       string `json:"cell_id,omitempty"`
	Version      int    `json:"version,omitempty"`
	ShardIndex   int    `json:"shard_index,omitempty"`
	ShardCount   int    `json:"shard_count,omitempty"`
	// SchedJob groups the runs packed into one scheduler job (0 = its own).
	SchedJob int64 `json:"sched_job,omitempty"`
	// Role in the flow run being shown: new or reused (flow run detail only).
	Role string `json:"role,omitempty"`
	// SharedWith are the other flow runs that need this live run: cancelling
	// the flow run being shown leaves it going unless asked otherwise (flow
	// run detail only).
	SharedWith []FlowRunRef `json:"shared_with,omitempty"`
	// Waiting: pending, and an upstream run has not succeeded yet (flow run
	// detail only).
	Waiting bool `json:"waiting,omitempty"`
	// Inputs: what it read and waited on (run detail only).
	Inputs []InputView `json:"inputs,omitempty"`
	// ParamUse says where each param went in this version's submission
	// (task detail only): "script" (its command, {{args}} or ctx.params),
	// "infra" (its command, but declared to change only how it runs),
	// "scheduler" (only the submit template reads it), or "both".
	ParamUse map[string]string `json:"param_use,omitempty"`
	// LastOutputAt is when the task's log last grew (unix seconds), as
	// last observed; absent before the first observation.
	LastOutputAt   *int64                        `json:"last_output_at,omitempty"`
	Project        string                        `json:"project,omitempty"`
	Status         string                        `json:"status"`
	KillRequested  bool                          `json:"kill_requested,omitempty"`
	Params         map[string]any                `json:"params"`
	Metrics        map[string]float64            `json:"metrics,omitempty"`
	CurrentStep    *int                          `json:"current_step,omitempty"`
	StartedAt      *int64                        `json:"started_at,omitempty"`
	FinishedAt     *int64                        `json:"finished_at,omitempty"`
	QueueSec       *float64                      `json:"queue_seconds,omitempty"`
	SchedulerSec   *float64                      `json:"scheduler_seconds,omitempty"`
	TotalSec       *float64                      `json:"total_seconds,omitempty"`
	TimeEstimated  bool                          `json:"time_estimated,omitempty"`
	QueueEstimated bool                          `json:"queue_estimated,omitempty"`
	Times          map[string]store.TimeEvidence `json:"times,omitempty"`
	ElapsedSec     *float64                      `json:"elapsed_seconds,omitempty"`
	ExitCode       *int                          `json:"exit_code,omitempty"`
	GPUs           string                        `json:"gpus,omitempty"`
	WandbRunID     string                        `json:"wandb_run_id,omitempty"`
	// Links the task reported via SDK runq.link(name, url), e.g. "wandb" →
	// its W&B run page. Name → URL.
	Links map[string]string `json:"links,omitempty"`
	// HPC-specific; zero-valued in daemon mode. Consumers check
	// Capabilities.StateModel == "poll" before rendering.
	ExternalID   string `json:"external_id,omitempty"`
	StatusSource string `json:"status_source,omitempty"`
	// Provisional marks a terminal result that later evidence can correct.
	Provisional bool `json:"provisional"`
	// SchedName is its scheduler job name: what qstat / squeue print.
	SchedName string `json:"sched_name,omitempty"`
	// RQ-74: verbatim failure evidence for pre-run failures (submit
	// rejection stderr + exit code + rendered command; local spawn errors).
	// Present on both lanes; empty once a task reached the run phase.
	FailureDetail string `json:"failure_detail,omitempty"`
	// Phase 2D: scheduler-native state token (e.g. "CONFIGURING") and
	// queue/partition name. Only populated in poll-model backends.
	NativeState string `json:"native_state,omitempty"`
	Queue       string `json:"queue,omitempty"`
	// LogPath is the filesystem path to the task's log file. Omitted from
	// JSON list responses; populated by GetTask for log-streaming endpoints.
	LogPath string `json:"log_path,omitempty"`
	// URL is the task's dashboard page. Filled by the CLI (see FlowRunSummary.URL).
	URL string `json:"url,omitempty"`
	// RQ2-1 §G: execution facts for the task page's Execution KV —
	// detail-only (populated by GetTask, never in list responses; row-level
	// consumers don't need them and lists stay lean). Straight DTO
	// exposure of store columns; secrets travel via .env/prelude, never
	// the command text.
	Command       string `json:"command,omitempty"`
	WorkingDir    string `json:"working_dir,omitempty"`
	TaskDir       string `json:"task_dir,omitempty"`
	OutputDir     string `json:"output_dir,omitempty"`
	CheckpointDir string `json:"checkpoint_dir,omitempty"`
	WandbDir      string `json:"wandb_dir,omitempty"`
}

// InputView is one thing a run read or waited on, fixed at submit.
type InputView struct {
	Kind     string `json:"kind"` // read | wait | path
	Upstream string `json:"upstream,omitempty"`
	TaskDir  string `json:"task_dir,omitempty"` // the upstream's directory
	Path     string `json:"path,omitempty"`
	Source   string `json:"source"` // ref | detected
}

type MetricPoint struct {
	Key   string   `json:"key"`
	Value *float64 `json:"value"` // nil: the SDK wrote null for a NaN/Inf
	Step  *int     `json:"step,omitempty"`
	TS    int64    `json:"ts"`
}

type CompareRow struct {
	TaskID   string         `json:"task_id"`
	Status   string         `json:"status,omitempty"`
	Params   map[string]any `json:"params"`
	Best     float64        `json:"best"`
	HasValue bool           `json:"has_value"`
	Rank     int            `json:"rank"`
}

type GPUSlot struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	MemTotalMB  int    `json:"mem_total_mb"`
	MemUsedMB   int    `json:"mem_used_mb"`
	UtilPercent int    `json:"util_percent"`
	TaskID      string `json:"task_id,omitempty"`
	JobID       string `json:"job_id,omitempty"`
	// Target is the compute target these GPUs belong to — the aggregated
	// dashboard panel (local ∪ remote) groups by it. Stamped by
	// MultiBackend during aggregation.
	Target string `json:"target,omitempty"`
}

type ActionResponse struct {
	OK bool `json:"ok"`
}

// ConfigResponse is the v1 bootstrap summary (spec §4): the frontend pulls
// it once at startup — paths, default target, and each target's
// type/capabilities. NOT the management view (/targets has full
// TargetConfig fields). mode is gone from the wire (D5/D9).
type ConfigResponse struct {
	DataPath      string          `json:"data_path"`
	ConfigPath    string          `json:"config_path"`
	DefaultTarget string          `json:"default_target"`
	TargetState   string          `json:"target_state"`
	Targets       []TargetSummary `json:"targets"`
	// ConfigGeneration: config.yaml's semantic content hash (RQ-75) at the
	// time of this response — freshly computed, not the boot snapshot's.
	ConfigGeneration string `json:"config_generation,omitempty"`
}

const (
	TargetStateConfigured   = "configured"
	TargetStateUnconfigured = "unconfigured"
)

// TargetSummary is one target's bootstrap entry (spec §4): identity +
// capability bits, no scheduler template details. Type is inferred from
// config fields (no ssh/scheduler → local), matching state_model 1:1.
type TargetSummary struct {
	Name         string       `json:"name"`
	Type         string       `json:"type"`      // "local" | "remote"
	Scheduler    string       `json:"scheduler"` // slurm | pbs | ... | runq | ""
	Capabilities Capabilities `json:"capabilities"`
	// Cache TTLs (spec §3) land with the cache layer (L4).
}

// RefreshReceipt is the D22 refresh response: the caller ALWAYS learns
// whether the refresh actually happened and, if not, why and when to
// retry. refreshed_at is the persisted photo timestamp (sync_state), not
// response time.
type RefreshReceipt struct {
	RefreshedAt       int64  `json:"refreshed_at"` // unix; 0 = never synced
	Refreshed         bool   `json:"refreshed"`
	Reason            string `json:"reason,omitempty"` // min_interval | timeout | <sync error>
	RetryAfterSeconds int64  `json:"retry_after_seconds,omitempty"`
}

// TargetHealth is one row of GET /health's targets[] (spec §5.1, D6):
// PASSIVE reachability — filled from the most recent sync/interaction
// outcome, never an active probe.
type TargetHealth struct {
	Name        string `json:"name"`
	Reachable   bool   `json:"reachable"`
	LastError   string `json:"last_error,omitempty"`
	LastChecked int64  `json:"last_checked"` // unix; 0 = no contact yet
}

// Capabilities is each backend's self-description, in three dimensions
// (design philosophy #2: capabilities are declared facts, not inferences
// from mode). The server forwards it verbatim; the GUI consumes all of it
// (unsupported concepts are not rendered), the CLI mostly ignores it and
// only relays it under --json.
type Capabilities struct {
	// Feature bits — "does this concept exist here at all".
	GPUMap  bool `json:"gpu_map"`
	LiveLog bool `json:"live_log"`
	// State model — "push": a resident process owns the truth, data is
	// always current. "poll": best-effort projection, only advances on
	// refresh; consumers must surface staleness (refreshed_at).
	StateModel string `json:"state_model"`
	// Action semantics — kill is forwarded to an external scheduler (e.g.
	// qdel/scancel) rather than signalling a local process. The task is
	// marked "killed" once cancellation is confirmed. A successful reply to
	// a kill request acknowledges durable intent; kill_requested exposes it
	// while the task's status still reflects the last confirmed observation.
	KillAsync bool `json:"kill_async"`
	// SubmitPreview — the backend can render exactly what WOULD be
	// submitted (run.sh + submit command) with zero side effects.
	SubmitPreview bool `json:"submit_preview"`
	// P6 features: log activity heatmap and cross-task log search.
	ActivityHeatmap bool `json:"activity_heatmap"`
	LogSearch       bool `json:"log_search"`
}

// CleanOptions controls which tasks the clean command targets.
// At least one selector must be set; --older-than acts as an additional filter
// when combined with other selectors.
type CleanOptions struct {
	// Selectors — at least one must be true/non-empty.
	Orphan   bool   `json:"orphan"`   // tasks MARKED orphaned (rfs.FS detection, see remote.DetectOrphans)
	Archived bool   `json:"archived"` // tasks belonging to archived jobs
	JobID    string `json:"job_id"`   // specific job
	TaskID   string `json:"task_id"`  // specific task
	// TaskIDs selects an exact set of tasks — the execute phase of the
	// interactive clean flow (user multi-selected from the preview).
	TaskIDs []string `json:"task_ids,omitempty"`
	// Target scopes the clean to a single compute target. Empty = all targets.
	Target string `json:"target,omitempty"`
	// Time filter — optional when other selectors are present.
	OlderThan *time.Time `json:"older_than,omitempty"` // only tasks finished before this time
	// DryRun: preview what would be cleaned without deleting.
	DryRun bool `json:"dry_run"`
	// Checkpoints narrows the deletion to <task_dir>/checkpoints/* of the
	// selected tasks: logs, results, outputs and DB rows stay.
	Checkpoints bool `json:"checkpoints,omitempty"`
}

// CleanResult reports what Clean did (or would do in dry-run mode).
type CleanResult struct {
	Tasks      int                `json:"tasks"`
	Jobs       int                `json:"jobs"`
	FreedBytes int64              `json:"freed_bytes"`
	Preview    []CleanPreviewItem `json:"preview,omitempty"` // populated only in dry-run

	// Checkpoints mode: per-job checkpoint usage (measured on the target)
	// and the filesystems those jobs live on. Tasks/Jobs then count the
	// tasks/jobs whose checkpoints were deleted.
	CheckpointJobs []CheckpointJob   `json:"checkpoint_jobs,omitempty"`
	Filesystems    []CleanFilesystem `json:"filesystems,omitempty"`

	// Failures are deletions that did not happen (a refused path, an
	// unreachable target, a failed rm). The records are gone either way;
	// these files may still be on disk.
	Failures []string `json:"failures,omitempty"`

	// Skipped are selected tasks kept at preview or deletion because
	// they are still in use, unsettled, or have changed since selection.
	Skipped []CleanSkip `json:"skipped,omitempty"`
}

// CleanSkip is one selected task a clean did not touch, and why.
type CleanSkip struct {
	TaskID string `json:"task_id"`
	JobID  string `json:"job_id"`
	Status string `json:"status,omitempty"` // its status at act time ("" = gone)
	Reason string `json:"reason"`
}

// CheckpointJob is one job's checkpoint footprint in a checkpoints clean.
// Bytes/Files are -1 when the target could not be measured.
type CheckpointJob struct {
	JobID   string `json:"job_id"`
	Project string `json:"project"`
	Target  string `json:"target"`
	Tasks   int    `json:"tasks"` // selected tasks with a task directory
	Bytes   int64  `json:"bytes"`
	Files   int64  `json:"files"`
	Mount   string `json:"mount,omitempty"`
}

// CleanFilesystem is a target filesystem holding cleaned jobs.
type CleanFilesystem struct {
	Target string `json:"target"`
	diskspace.Filesystem
}

// TaskListOptions filters the flat task table (spec §5.5). Zero values
// mean "no filter"; Limit 0 means unpaginated.
type TaskListOptions struct {
	JobID  string
	Status string
	Target string
	Limit  int
	Offset int
}

// ActivityPoint is one activity.tsv row: cumulative bytes/lines at ts
// (the sidecar appends one row per 60s tick). Lines is nil for legacy
// 2-column files — the frontend curve and log seek both need real line
// counts, and bytes cannot honestly stand in for them (the ratio
// depends on log line width).
type ActivityPoint struct {
	TS    int64  `json:"ts"`
	Bytes int64  `json:"bytes"`
	Lines *int64 `json:"lines"`
}

// TaskActivity is one task's decimated activity series.
type TaskActivity struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	// BucketMin: minutes per point after owning-side decimation (1 =
	// raw 60s rows). Stride sampling of CUMULATIVE columns is lossless
	// coarsening — the delta between kept rows equals the sum of the
	// dropped intervals' deltas exactly, so a burst cannot hide in a
	// dropped row. (Arbitrary value series lack this property; that is
	// why task metrics need the pyramid and activity does not.)
	BucketMin int             `json:"bucket_minutes"`
	Points    []ActivityPoint `json:"points"`
}

// JobActivity is the /jobs/{id}/activity response: every task's series
// plus the job's wall-clock window. JobEnd is nil while the job is
// live — the frontend draws the axis to now.
type JobActivity struct {
	Tasks    []TaskActivity `json:"tasks"`
	JobStart int64          `json:"job_start"`
	JobEnd   *int64         `json:"job_end,omitempty"`
}

// ── /jobs/{id}/results wire (RQ2-1 §A: columnar, record-index dimension) ──
//
// Every record from runq.record shares ONE dimension: its index in the
// sorted sequence. All columns are equally long; axes co-occurrence is
// encoded by the shared index. The backend sorts by (identity, primary x)
// — x stays MONOTONIC across an identity group even when the series spans
// tasks, because every table slice (last / first / aligned-at-x*) is a
// group-range operation on x order. Within a group, records carrying the
// primary x form the monotonic PREFIX; records without it are OFF-AXIS
// and form the tail, ordered by ts. x-based slices operate on the prefix
// only (latest = the prefix's last record, NOT the group's) and degrade
// to ts order when a group has no x-bearing records at all (Codex r2
// ruling). Groups and per-task runs are handed to the consumer as slice
// indices — no client-side scanning.

// JobResults is the GET /jobs/{id}/results response.
type JobResults struct {
	// Source describes the record contract, a constant — NOT a file path
	// (zero path inference; see ResultSource).
	Source string `json:"source"`
	// Parsed = records returned; Skipped = records dropped by the ingest
	// cap (Σ file_ingest.dropped_count over the job's tasks — known loss);
	// Truncated = Skipped > 0. Malformed lines are warn-logged at ingest
	// and not counted here.
	Parsed    int   `json:"parsed"`
	Skipped   int64 `json:"skipped"`
	Truncated bool  `json:"truncated"`
	// UpdatedAt is the newest record's ts (0 when empty).
	UpdatedAt int64        `json:"updated_at"`
	N         int          `json:"n"`
	Schema    ResultSchema `json:"schema"`
	Cols      ResultCols   `json:"cols"`
}

// ResultSchema is the "smart parse" product: key classification, group and
// task ranges, vocab dictionaries. All ranges index into Cols.
type ResultSchema struct {
	// Groups are identity runs (model value, task_id fallback) — the
	// series dimension, contiguous by construction.
	Groups []ResultRange `json:"groups"`
	// Tasks are contiguous per-task runs. NOT necessarily one entry per
	// task: a task that recorded several models is split across identity
	// groups and contributes one entry per run.
	Tasks []ResultRange         `json:"tasks"`
	Axes  map[string]ResultAxis `json:"axes"`
	// XAxes are the x-candidate axis names in first-appearance order
	// (first = primary, the sort key). Kept as an array because the Axes
	// map carries no order.
	XAxes   []string `json:"x_axes"`
	Metrics []string `json:"metrics"`
	// Units is the unit a metric's estimates declare ("pct"); a metric
	// whose records disagree has none.
	Units map[string]string `json:"units,omitempty"`
}

// ResultRange is one contiguous [Offset, Offset+Count) slice of the record
// sequence. Key carries the identity value for groups; ID the task id for
// task runs (exactly one of the two is set per usage).
type ResultRange struct {
	Key    string `json:"key,omitempty"`
	ID     string `json:"id,omitempty"`
	Offset int    `json:"offset"`
	Count  int    `json:"count"`
}

// ResultAxis classifies one axis key.
type ResultAxis struct {
	Type string `json:"type"` // "num" | "str" | "bool"
	Role string `json:"role"` // "identity" | "x" | "label"
	// Vocab dictionary-encodes str axes: the column holds indices into it.
	Vocab []string `json:"vocab,omitempty"`
	// Nulled counts values nulled by type conflict (mixed-type axis:
	// majority type wins, minority values → null) or non-scalar values.
	// The warning travels WITH the data instead of hiding in a log.
	Nulled int `json:"nulled,omitempty"`
}

// ResultCols holds the equally-long columns. Axis columns carry float64 /
// bool / vocab index (int) / nil per the axis type; metric columns are
// numbers with nil holes for records that didn't report the metric.
type ResultCols struct {
	TS      []int64               `json:"ts"`
	Axes    map[string][]any      `json:"axes"`
	Metrics map[string][]*float64 `json:"metrics"`
}

// LogMatch is one grep hit from JobLogSearch: which task's log, where, and
// the matching line (owning-side grep — results travel, files don't).
type LogMatch struct {
	TaskID string `json:"task_id"`
	Line   int    `json:"line"`
	Text   string `json:"text"`
}

// LogPage is one page of a task log: byte-anchored, line-quantified. The
// log-paging vocabulary is owned by the logfile package (single domain,
// single spelling); this alias only re-exports it for Backend signatures.
type LogPage = logfile.Page

// LogFollower is a pull-based LogPage iterator over a growing log — the
// return type of TaskLogFollow. Content arrives as pages (stripped lines +
// byte anchors), never raw bytes, so consumers inherit the positional read
// path's clamping/stripping instead of re-implementing it.
// *logfile.Follower satisfies this natively — no adapter.
//
// Next blocks until new data is available, then returns one page and
// advances. It returns promptly with ctx.Err() on cancellation. After a
// rotation the next page's Offset is 0 (view reset signal). Next never
// returns an empty page: it waits instead.
//
// Close releases the underlying file handle and must be idempotent; a
// blocked Next must not deadlock Close.
type LogFollower interface {
	Next(ctx context.Context) (*LogPage, error)
	Close() error
}

// CleanAction DESCRIBES what deletion will touch — it is not a user
// choice. Deletion is all-or-nothing by design (task dir + DB record,
// irreversible); partial cleanup was a knob nobody used and everyone
// feared — users who want surgery cd into the dir themselves.
type CleanAction string

const (
	CleanActionAll    CleanAction = "all"     // delete DB record + all files
	CleanActionDBOnly CleanAction = "db_only" // delete DB record (no files on disk)
)

type CleanPreviewItem struct {
	TaskID     string      `json:"task_id"`
	JobID      string      `json:"job_id"`
	Project    string      `json:"project"`
	Status     string      `json:"status"`
	FinishedAt *int64      `json:"finished_at,omitempty"`
	TaskDir    string      `json:"task_dir,omitempty"`
	Reason     string      `json:"reason"` // why selected: orphan / archived / job / task / older-than
	Action     CleanAction `json:"action"` // what will be cleaned
	Orphan     bool        `json:"orphan"` // true if task dir is missing from disk

	// Size preview — from the LEDGER (metrics ingest mark), not the
	// filesystem: zero SSH round trips at selection time; the FS is only
	// touched after the user confirms.
	MetricsBytes int64 `json:"metrics_bytes"`
}

// preview info (command rendering and prospective workspace root).
// SampleCommand and WorkspaceRoot may be empty when the project has no
// command template or the config cannot be loaded.

// ErrorResponse is the v1 error envelope (spec §2): Error is for humans,
// Code is the stable machine enum — CLI/WebUI branch ONLY on Code.
type ErrorResponse struct {
	Error             string `json:"error"`
	Code              string `json:"code"`
	Details           string `json:"details,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	// CurrentGeneration accompanies CodeGenerationConflict (RQ-75): the
	// file's generation as it exists NOW, so the client can re-read, show a
	// diff against the user's pending edit, and retry with a fresh If-Match.
	CurrentGeneration string `json:"current_generation,omitempty"`
	// Candidates accompanies CodeAmbiguous: the ids the prefix matches.
	Candidates []string `json:"candidates,omitempty"`
}

// v1 error codes (spec §2) × HTTP status. Keep in sync with the protocol
// spec — additions must be reflected there first (spec-first).
const (
	CodeBadRequest        = "bad_request"        // 400
	CodeNotFound          = "not_found"          // 404
	CodeInvalidState      = "invalid_state"      // 409: action illegal in current state
	CodeAmbiguous         = "ambiguous"          // 409: an id prefix matches several; see candidates
	CodeNotSupported      = "not_supported"      // 409: target lacks the capability
	CodeNotImplemented    = "not_implemented"    // 501: spec-first stub, pending implementation
	CodeForbidden         = "forbidden"          // 403: refused by the remote-CLI forward guard (RQ-45)
	CodeTargetUnreachable = "target_unreachable" // 502
	CodeMinInterval       = "min_interval"       // 429: refresh blocked by the 5min floor
	CodeInternal          = "internal"           // 500
	// 409: If-Match generation mismatch — the config file changed since the
	// client read it (RQ-75). Response carries current_generation.
	CodeGenerationConflict = "generation_conflict"
	// 409: submit reached a RETIRED lane generation (best-effort gate —
	// routing already sends new work to the active lane; this catches a
	// straggler holding the old pointer). Retry immediately: it lands on
	// the active lane. A request that slips past the gate still runs
	// correctly under the retired lane's config snapshot.
	CodeLaneRetired = "lane_retired"
	// 409: rerun of a task whose target config CHANGED since submission
	// (RQ-75) — needs explicit confirmation (WebUI dialog / CLI y/N or -y).
	CodeGenerationChanged = "generation_changed"
)

// TargetGenerationView is one retired/retiring target generation for the
// CLI/WebUI archive display (RQ-75): same-name generations render as
// sub-rows of their active target; generations of REMOVED targets go to
// the collapsed archived section.
type TargetGenerationView struct {
	Target     string `json:"target"`
	Generation string `json:"generation"`
	Reason     string `json:"reason"` // changed | removed
	RetiredAt  int64  `json:"retired_at"`
	DoneAt     *int64 `json:"done_at,omitempty"` // nil = still retiring
	Unfinished int    `json:"unfinished"`        // tasks it still tracks
}

// ErrLaneRetired is the intake gate of a retired lane generation (round
// 7): routing already sends new work to the active lane, so hitting this
// means the caller held a stale pointer — an immediate retry succeeds.
var ErrLaneRetired = errors.New("lane generation retired")

// GenerationChangedError refuses an UNCONFIRMED rerun of a task whose
// target config changed since it was submitted (RQ-75): the rerun will use
// the NEW config, and the human should know before it does. Confirmed
// retries restamp the task to the active generation and proceed.
type GenerationChangedError struct {
	TaskGeneration   string
	ActiveGeneration string
}

func (e *GenerationChangedError) Error() string {
	return "target config changed since this task was submitted — rerun will use the NEW config (confirm to proceed)"
}

// Project summary for sidebar.

type ProjectSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	WorkDir  string `json:"work_dir,omitempty"`
	JobCount int    `json:"job_count"`
	Archived bool   `json:"archived"`
}

// Filesystem entries for the job data-directory view.

type FSEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

// ExperimentView is a table (ex-…): the static ablation table — one row per
// cell with its params — and the flow runs that wrote into it (the data
// source selector).
type ExperimentView struct {
	ID          string   `json:"id"`
	Project     string   `json:"project"`
	Flow        string   `json:"flow"`
	Section     string   `json:"section"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Archived    bool     `json:"archived"`
	// BaselineCell is the cell rows are described against ("#n").
	BaselineCell string `json:"baseline_cell,omitempty"`
	// SelectedFlowRun is the flow run the table shows ("" = each cell's
	// latest version).
	SelectedFlowRun string `json:"selected_flow_run,omitempty"`
	// CellCount is how many cells it has (lists carry no cells).
	CellCount int        `json:"cell_count"`
	Cells     []CellView `json:"cells"`
	// FlowRuns wrote into this table, newest first: number and date are
	// what the selector shows.
	FlowRuns []FlowRunSummary `json:"flow_runs"`
}

// CellView is one cell: its number, its params, and the version the table
// shows (the shown runs, one per shard) plus every version.
type CellView struct {
	ID       string         `json:"id"`
	Ordinal  int            `json:"ordinal"` // shown as #n
	Params   map[string]any `json:"params"`
	Shown    []string       `json:"shown,omitempty"` // run ids
	Versions []VersionView  `json:"versions,omitempty"`
}

// VersionView is one execution of a cell (vN): its runs, its status, and
// the command template it ran (versions whose template differs from the
// one before are marked).
type VersionView struct {
	Version        int      `json:"version"`
	FlowRunID      string   `json:"flow_run_id"`
	Runs           []string `json:"runs"`
	Status         string   `json:"status"`
	Template       string   `json:"template"`
	CommandChanged bool     `json:"command_changed,omitempty"`
}

// SearchResult is what GET /search found: runs by run id, scheduler job id
// or scheduler job name (what qstat prints); flow runs and tables by name
// or id; tables also by a param of their cells.
type SearchResult struct {
	Runs     []RunHit     `json:"runs"`
	FlowRuns []FlowRunHit `json:"flow_runs"`
	Tables   []TableHit   `json:"tables"`
}

// RunHit is one run found.
type RunHit struct {
	ID           string `json:"id"`
	FlowRunID    string `json:"flow_run_id"`
	Project      string `json:"project"`
	Section      string `json:"section"`
	Flow         string `json:"flow"`
	Step         string `json:"step,omitempty"`
	ExperimentID string `json:"experiment_id,omitempty"`
	Table        string `json:"table,omitempty"`
	Cell         int    `json:"cell,omitempty"`
	Status       string `json:"status"`
	Target       string `json:"target"`
	ExternalID   string `json:"external_id,omitempty"`
	SchedName    string `json:"sched_name,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

// FlowRunHit is one flow run found (a flow found by name gives its latest).
type FlowRunHit struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Section   string `json:"section"`
	Flow      string `json:"flow"`
	Seq       int    `json:"seq"`
	Status    string `json:"status"`
	Archived  bool   `json:"archived,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// TableHit is one table found.
type TableHit struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Section string `json:"section"`
	Flow    string `json:"flow"`
	Name    string `json:"name"`
	// Archived tables are found after the others.
	Archived bool `json:"archived,omitempty"`
	// Cells (#n) and Match ("kl=0.05") say which cells' params matched.
	Cells []int  `json:"cells,omitempty"`
	Match string `json:"match,omitempty"`
}
