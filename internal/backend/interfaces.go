package backend

import (
	"context"

	"github.com/gliese129/runq-lab/internal/logfile"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/tags"
	"github.com/gliese129/runq-lab/internal/workspace"
)

// Backend is the uniform interface consumed by the dashboard HTTP server
// and CLI --json. Execution lanes implement it for HPC schedulers and runqd.
type Backend interface {
	// Capabilities is the backend's self-description (pure data, no I/O).
	// It is the single source of truth for what this backend can do; the
	// server and both UIs must consult it instead of inferring from mode.
	Capabilities() Capabilities
	// RefreshFlowRun forces a reconcile of a flow run's runs from their
	// target.
	RefreshFlowRun(ctx context.Context, flowRunID string) error

	// ListFlowRuns returns visible flow runs. An empty project lists
	// globally (those of archived projects cascade-hidden); a project scope
	// skips the cascade.
	ListFlowRuns(ctx context.Context, project string) ([]FlowRunSummary, error)
	// GetFlowRun is the flow run's graph: steps folded, member runs, edges.
	GetFlowRun(ctx context.Context, flowRunID string) (*FlowRunDetail, error)
	// CompareMetrics ranks a table's shown runs by one metric.
	CompareMetrics(ctx context.Context, experimentID, key string, desc bool) ([]CompareRow, error)
	GPUStatus(ctx context.Context) ([]GPUSlot, error)

	GetTask(ctx context.Context, taskID string) (*TaskView, error)
	// ListTasks is the flat cross-job task table (spec §5.5, D7 — `runq ps
	// <job_id>` and the WebUI task list). Pagination is SQL-level (D20);
	// total is the unpaginated match count.
	ListTasks(ctx context.Context, opts TaskListOptions) (items []TaskView, total int, err error)
	// TaskMetrics returns the bounded raw metric tail without changing SQL
	// projections. afterTS > 0 returns only points newer than it — the
	// ?after= incremental pull for charts.
	TaskMetrics(ctx context.Context, taskID string, afterTS int64) ([]MetricPoint, error)
	// MetricKeys lists the metric keys a table's runs reported.
	MetricKeys(ctx context.Context, experimentID string) ([]string, error)
	// TaskMetricBuckets is the chart's bucket mode (spec §6.4): one key,
	// [fromTS, toTS] (0,0 = full), ≤ maxBuckets aggregated buckets.
	// Wrapper-completed success/failure tasks read the on-target pyramid
	// (1–O(log n) ranged reads); other states fall back to tail-window
	// aggregation. source reports which path answered ("pyramid"|"tail").
	TaskMetricBuckets(ctx context.Context, taskID, key string, fromTS, toTS int64, maxBuckets int) (buckets []workspace.PyramidBucket, source string, err error)

	// ── RQ-44: log access through the OWNING target's filesystem ─────────
	//
	// Logs live where the task ran; these methods read them via that
	// target's rfs.FS (LocalFS and SSHFS share one lane implementation —
	// the lane doesn't know the difference). None of this needs
	// lifecycleMu: log reads produce no verdicts and touch no lifecycle
	// state. Establishing a follow counts as user activity (touchActivity).

	// TaskLogRead reads a page of lines. The ANCHOR is bytes (O(1) seek,
	// reconnect resume, heatmap jump — activity.tsv counts bytes); the
	// QUANTITY is lines (what the UI renders; alignment via
	// snap-to-line-start lives where the file is read).
	//
	// offset is a PURE byte position, io.Seek style — no sentinels:
	//   offset < 0     → error (tail view is TaskLogTail's job)
	//   0 ≤ offset     → every position is a valid question:
	//     offset < size  → a page of data
	//     offset ≥ size  → empty page + current Size, NO error. This is the
	//                      polling steady state ("caught up, nothing new")
	//                      and the rotation probe (caller sees Size < its
	//                      offset and restarts from 0).
	//
	// A log that doesn't exist yet (task pending) returns an empty page,
	// Size 0 and NO error. Implementations must bound worst-case bytes
	// internally (clamp line length and per-page byte budget — one
	// pathological 100MB line must not become one SFTP transfer), and must
	// guarantee PROGRESS: as long as bytes remain, NextOffset strictly
	// advances (bounded snap window — never rewind a continuation point
	// back across a >page-budget line). Arbitrary ranges are first-class:
	// vscode-style full reads just page through offsets.
	TaskLogRead(ctx context.Context, taskID string, offset int64, maxLines int) (*LogPage, error)

	// TaskLogTail returns the last maxLines lines — the entry point for
	// every first paint (CLI `runq logs`, dashboard log view, follow's
	// initial snapshot): the caller has no byte coordinates yet, and lines
	// can only be counted where the file lives. Resolution: count maxLines
	// '\n' backward from EOF (mind a trailing newline), then read forward —
	// i.e. resolve to a position, delegate to the positional read. The
	// returned page's Offset is the caller's anchor for paging UP; after
	// the first paint everything is positional TaskLogRead.
	// Pending task (no log yet) → empty page, Size 0, NO error.
	TaskLogTail(ctx context.Context, taskID string, maxLines int) (*LogPage, error)

	// TaskLogPage is the dashboard log contract v2 read: ONE byte-budget
	// request folding positional read, tail-open, rotation detection and
	// optional line counting — see logfile.PageRequest / Reader.ReadPage.
	// Pending task (no log yet) → empty page, Size 0, NO error.
	TaskLogPage(ctx context.Context, taskID string, req logfile.PageRequest) (*LogPage, error)

	// TaskLogFollow follows the log from offset as the file grows,
	// delivering it as a LogPage ITERATOR — not a raw byte stream. Raw
	// bytes would force every consumer (SSE handler, CLI logs -f) to
	// re-implement line splitting, ANSI stripping and offset accounting;
	// pages inherit all of that from the positional read path for free.
	// Consumers are a bare loop: for { page := f.Next(ctx); emit(page) }.
	//
	// Implementation contract: ONE kept-open FS handle + adaptive polling
	// (~300ms while bytes flow, doubling to ~2s when quiet; a burst drains
	// at full speed since Next returns without sleeping while data
	// remains) — smooth to watch, with the resource shape of a human
	// running tail -f. Never ExecStream("tail -f"): that would pin one of
	// the target's few SSH session slots for as long as a browser tab
	// stays open. On rotation (current size < offset) silently restart
	// from 0 — the caller notices the page's Offset jumping backward and
	// resets its view. The caller MUST Close; ctx cancellation of a
	// blocked Next must also release it promptly.
	TaskLogFollow(ctx context.Context, taskID string, offset int64) (LogFollower, error)

	// FlowRunLogSearch greps every log of a flow run's runs ON THE OWNING
	// SIDE (FS.Exec grep — results travel, files don't).
	FlowRunLogSearch(ctx context.Context, flowRunID, query string) ([]LogMatch, error)

	// JobActivity returns each task's activity.tsv rows (cumulative
	// bytes/lines, one per 60s tick), decimated ON THE OWNING SIDE to
	// ≤ ~2000 points per task — stride sampling of cumulative columns
	// is lossless coarsening, so no index is needed (RQ2-1 §1). Missing
	// or unreadable files yield empty points, never errors.
	FlowRunActivity(ctx context.Context, flowRunID string) (*JobActivity, error)

	// ExperimentResults assembles a table's runq.record data (its shown
	// runs) into the columnar wire: pure SQL over ingested records.
	ExperimentResults(ctx context.Context, experimentID string) (*JobResults, error)
	// KillTask acknowledges a durable cancellation request for one run;
	// KillFlowRun for every live run of a flow run that no other flow run
	// needs (SharedKiller stops those too).
	KillTask(ctx context.Context, taskID string) error
	KillFlowRun(ctx context.Context, flowRunID string) error

	// Archive = hide from default lists, keep everything; reversible.
	ListArchivedFlowRuns(ctx context.Context) ([]FlowRunSummary, error)
	ArchiveFlowRun(ctx context.Context, flowRunID string) error
	UnarchiveFlowRun(ctx context.Context, flowRunID string) error
	ArchiveProject(ctx context.Context, name string) error
	UnarchiveProject(ctx context.Context, name string) error
	// Clean removes tasks matching the given selectors and their on-disk
	// artifacts. opts.DryRun=true returns what would be cleaned without
	// deleting. Backends without local storage return ErrNotSupported.
	Clean(ctx context.Context, opts CleanOptions) (*CleanResult, error)

	GetProject(ctx context.Context, name string) (*project.Config, error)
	ListProjects(ctx context.Context) ([]ProjectSummary, error)
	MatchProjects(ctx context.Context, dir string) ([]ProjectSummary, error)
	CreateProject(ctx context.Context, cfg project.Config) error
	UpdateProject(ctx context.Context, cfg project.Config) error
	RenameProject(ctx context.Context, oldName, newName string) error
}

// Tagger sets the tags of experiments and saved views (a list replaces
// the old one; empty clears) and lists a project's tags with their counts.
// projectRef "" finds the one project with a view of that name.
type Tagger interface {
	SetExperimentTags(ctx context.Context, ref string, tags []string) (id string, stored []string, err error)
	SetViewTags(ctx context.Context, projectRef, view string, tags []string) (project string, stored []string, err error)
	ProjectTags(ctx context.Context, projectRef string) (project string, counts []tags.Count, err error)
}

// Sectioner manages a project's sections (rc6): organization only, no
// execution config. projectRef is a name, id or unique id prefix.
type Sectioner interface {
	ListSections(ctx context.Context, projectRef string) ([]store.Section, error)
	CreateSection(ctx context.Context, projectRef, name string) (*store.Section, error)
	RemoveSection(ctx context.Context, projectRef, name string) (int, error)
	AddSectionRule(ctx context.Context, projectRef, section, kind, pattern string) (*store.SectionRule, error)
	RemoveSectionRule(ctx context.Context, projectRef string, ruleID int64) error
	SortSections(ctx context.Context, projectRef string) (int, error)
	// MoveFlow files a flow (named by its section and name) under another
	// section of its project ("unsorted" clears it).
	MoveFlow(ctx context.Context, projectRef, fromSection, flow, toSection string) error
	// MoveView files a saved view under a section of its project (""/
	// "unsorted" makes it project-level). projectRef "" finds the one
	// project that has a view by that name; returns the project name.
	MoveView(ctx context.Context, projectRef, view, section string) (string, error)
}

// SectionOrderer sets the tab order of a project's sections (the dashboard
// drags them; unsorted always comes first).
type SectionOrderer interface {
	OrderSections(ctx context.Context, projectRef string, names []string) error
}

// Experimenter reads tables: the static ablation table of one, and which
// flow run it shows.
type Experimenter interface {
	ListExperiments(ctx context.Context, projectRef string) ([]ExperimentView, error)
	GetExperiment(ctx context.Context, ref string) (*ExperimentView, error)
	// SelectFlowRun sets the flow run a table shows ("" = latest).
	SelectFlowRun(ctx context.Context, ref, flowRunID string) error
	// RunInputs lists what a run read and waited on.
	RunInputs(ctx context.Context, runRef string) ([]InputView, error)
}
