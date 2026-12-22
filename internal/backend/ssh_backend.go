package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gliese129/runq-lab/internal/logfile"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/ingest"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/remote"
	"github.com/gliese129/runq-lab/internal/resource"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/scheduler"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/submitplan"
	"github.com/gliese129/runq-lab/internal/workspace"
)

// Sensor cadences for the remote lane. Both loops are gated on HasInFlight —
// zero in-flight tasks means zero SSH traffic (the silence contract).
//
//   - markerScanInterval: one SFTP readdir of the done dir. Cheap, so it can
//     run often; this is the PRIMARY completion path.
//   - probeAlignInterval: a full SchedulerProbe pass (batch qstat). Expensive
//     and visible to cluster admins — deliberately infrequent; it exists to
//     catch tasks whose wrapper never wrote a marker (node fail, hard kill).
//     User-triggered refreshes are separate and unaffected.
const (
	markerScanInterval = 2 * time.Minute
	probeAlignInterval = 15 * time.Minute
	killRetryInterval  = 30 * time.Second
	killAttemptBudget  = 15 * time.Second

	// metricsIngestInterval: background incremental metrics pass (spec
	// §8.1.4) — long interval spreads the IO into a steady trickle; the
	// (size,offset) mark makes each pass one stat per idle running task.
	metricsIngestInterval = 5 * time.Minute

	// L4 freshness thresholds. Soft: a read older than this nudges the
	// sensor for a background pass (SWR) — the read itself never waits.
	// Hard: older than this (with tasks in flight) is reported stale=true.
	// Failed observations preserve the last successful timestamp.
	syncSoftTTL = 5 * time.Minute
	syncHardTTL = 30 * time.Minute

	// Two-tier forced-refresh floors (D22/D23) — SSH and qstat cost
	// DIFFERENT amounts and get different brakes:
	//
	//   refreshMinInterval (10s): floor on the whole forced pass. What it
	//   throttles is SSH-level work (marker readdir + status.json reads) —
	//   cheap, a double-clicked button just shouldn't stampede.
	//
	//   schedProbeFloor (5min): floor on the SCHEDULER PROBE inside the
	//   pass. qstat/squeue on shared login nodes is the thing cluster
	//   admins actually watch; a forced pass whose last probe is younger
	//   than this reuses it (SchedulerProbe's floor gate) and still
	//   resyncs markers/status — the primary completion path.
	refreshMinInterval = 10 * time.Second
	catchUpFloor       = time.Minute
	schedProbeFloor    = 5 * time.Minute

	// taskSilenceAfter: a running task whose output streams (log,
	// activity.tsv, metrics.jsonl) haven't advanced in this long is
	// SUSPECTED dead-without-marker (node crash, OOM-killed wrapper) and
	// earns an early scheduler consultation. Generous on purpose: long
	// validation phases legitimately go quiet for minutes.
	taskSilenceAfter = 15 * time.Minute
)

// SSHBackend implements Backend for a remote HPC cluster accessed via SSH.
// Each SSHBackend holds its own rfs.SSHFS (persistent SSH connection) and
// per-target scheduler templates — no shared hpc: config section needed.
//
// Reconcile strategy (push from run.sh + poll):
//   - Background marker polling: daemon periodically ls .done/<task_id>
//     to detect completed tasks (lightweight, 30-60s interval).
//   - On-demand qstat: user clicks Refresh in the dashboard, triggering
//     a full scheduler probe for the job.
//   - status.json: written by run.sh on compute nodes, read by daemon via SSH.
type SSHBackend struct {
	storeQueries    // embeds store, reg, and shared project/clean/dryrun methods
	backend         *remote.Backend
	transportCloser io.Closer        // SSHFS, or an injected closeable transport
	targetName      string           // this lane's target name (tasks.target scope)
	scope           *store.LaneScope // RQ-75: generation-ownership predicate, SHARED with remote.Backend
	// router, once the lane is routed, decides which lane reads a version's
	// files (MultiBackend.filesLane); scans follow it.
	router atomic.Pointer[MultiBackend]

	// Per-target scheduler lane (RQ-46): queue + submission slots + scheduler
	// instance + remote launcher.
	queue    *scheduler.Queue
	pool     *resource.SlotAllocator
	sched    *scheduler.Scheduler
	launcher *remote.Launcher
	logger   *slog.Logger

	loopMu     sync.Mutex
	loopCancel context.CancelFunc
	// fileScanCancel stops a kept generation's file scan (StartFileScan).
	fileScanCancel context.CancelFunc
	loopWG         sync.WaitGroup

	// A returned log follower outlives the routing call that created it.
	// Close quiesces immediately but defers transport teardown until every
	// follower releases its lease, so config rotation never severs a stream.
	artifactMu        sync.Mutex
	artifactRefs      int
	closeRequested    bool
	transportClosed   bool
	transportCloseErr error

	// GPU view cache (gpu_template targets): dashboard panels poll at
	// human-refresh frequency; one SSH exec per gpuCacheTTL is plenty.
	gpuMu      sync.Mutex
	gpuCache   []GPUSlot
	gpuCacheAt time.Time

	// ── L4 sync-cycle state (process-scoped; the DATA's freshness lives
	// in the sync_state table) ──
	//
	// Issued/completed tickets fence a refresh against an older in-flight pass.
	// A pass captures the issued ticket before starting its remote observations.

	refreshJobs   map[string]bool // experiments a waiting RefreshJob asked for
	refreshAll    bool            // a waiting ForceRefresh asked for every job
	syncMu        sync.Mutex
	syncGen       uint64
	syncIssued    uint64
	syncCompleted uint64
	syncDone      chan struct{} // closed+replaced at each full-pass completion
	lastForced    time.Time     // min_interval throttle (memory: restart resets, fine)
	lastCatchUp   time.Time     // catchUpFloor throttle

	// nudgeCh wakes the sensor loop for one forced full pass. Capacity 1 +
	// non-blocking send = concurrent nudges coalesce by construction.
	nudgeCh chan struct{}
	// killWake starts processing durable kill intent without waiting for a
	// status or ingest pass. Multiple requests coalesce into one wakeup.
	killWake chan struct{}

	// admissionsInFlight counts SubmitJob and manual RetryTask calls between
	// entry and return. It is incremented BEFORE the retired-gate check, so
	// the retirement sweep cannot close a lane while new intent, reset, or
	// queue publication is still in flight on a previously resolved pointer.
	admissionsInFlight atomic.Int64
}

// HasInFlightAdmissions reports whether a submit is currently
// executing against this lane. The retirement sweep refuses to close while
// true, even before the operation has published a non-terminal task row.
func (b *SSHBackend) HasInFlightAdmissions() bool { return b.admissionsInFlight.Load() > 0 }

// SSHBackendConfig bundles everything needed to build an SSHBackend.
type SSHBackendConfig struct {
	Target    config.TargetConfig
	Store     *store.Store
	GlobalCfg *config.GlobalConfig
	Logger    *slog.Logger // nil → slog.Default()

	// FS overrides the filesystem/exec transport. When set, the ssh:
	// section is not required — this is how the client's synthesized
	// localhost-runqd lane runs the exact same remote machinery over
	// rfs.LocalFS (plumbing commands default to runqd.sock, so templates
	// are verbatim identical to a remote runq target).
	FS rfs.FS
	// ControllerID names this machine's disk in a local lane's location.
	ControllerID string
	// Generation overrides the lane generation (a synthesized local lane
	// passes its user config's, so a runq upgrade that changes the preset
	// does not orphan its versions); "" = Target's.
	Generation string
}

// NewSSHBackend creates a Backend for a remote HPC target. The SSH
// connection is lazy — no dial happens until the first operation.
//
// The caller must call Close() on shutdown to release the SSH connection.
func NewSSHBackend(cfg SSHBackendConfig) (*SSHBackend, error) {
	t := cfg.Target
	if t.SubmitTemplate == "" {
		return nil, fmt.Errorf("target %q: submit_template is required", t.Name)
	}

	var laneFS rfs.FS
	var transportCloser io.Closer
	if cfg.FS != nil {
		// Injected transport (localhost-runqd lane over LocalFS).
		laneFS = cfg.FS
		if closer, ok := cfg.FS.(io.Closer); ok {
			transportCloser = closer
		}
	} else {
		if t.SSH == nil {
			return nil, fmt.Errorf("target %q: ssh section is required for scheduler targets", t.Name)
		}
		sshCfg, err := rfs.ResolveTargetSSH(t.SSH.Host, t.SSH.Port, t.SSH.User, t.SSH.Key, t.SSH.ProxyJump)
		if err != nil {
			return nil, fmt.Errorf("target %q: %w", t.Name, err)
		}
		sshCfg.IdleTimeout = 10 * time.Minute
		sshFS := rfs.NewSSHFS(sshCfg)
		laneFS = sshFS
		transportCloser = sshFS
	}
	hpcBe := remote.NewWithFS(&cfg.Target, cfg.Store, cfg.GlobalCfg, laneFS)
	generation := cfg.Generation
	if generation == "" {
		generation = t.SemanticGeneration()
	}
	hpcBe.Generation = generation
	var hostAliases map[string][]string
	if cfg.GlobalCfg != nil {
		hostAliases = cfg.GlobalCfg.SSHFilesystemAliases
	}
	location, locationAliases := t.FilesystemIDs(cfg.ControllerID, rfs.EffectiveSSH, hostAliases)
	hpcBe.Location = location

	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger = logger.With("target", t.Name)

	// Assemble the lane: FIFO prioritizer, submission slots, and remote
	// launcher. Local execution and resource ownership live in runqd.
	q := scheduler.NewQueue()
	pool := resource.NewSlotAllocator(t.MaxInflight)
	launcher := remote.NewLauncher(hpcBe)
	sched := scheduler.New(scheduler.DefaultConfig(), q, pool, launcher, cfg.Store, logger)

	// Terminal transitions found by reconcile/markers flow through the
	// scheduler's FinishTask funnel (slot release).
	hpcBe.Finisher = sched
	// A run waits for the upstream runs its flow run recorded.
	hpcBe.Upstreams = remote.StoreUpstreams{Store: cfg.Store}

	be := &SSHBackend{
		storeQueries: storeQueries{
			store: cfg.Store,
			reg:   project.NewRegistry(cfg.Store.DB()),
		},
		backend:         hpcBe,
		transportCloser: transportCloser,
		queue:           q,
		pool:            pool,
		sched:           sched,
		launcher:        launcher,
		logger:          logger,
		targetName:      t.Name,
		scope:           store.NewLaneScope(t.Name, generation),
		syncDone:        make(chan struct{}),
		nudgeCh:         make(chan struct{}, 1),
		killWake:        make(chan struct{}, 1),
	}
	// One scope, every query surface (RQ-75): the remote backend's probe/
	// marker/heartbeat/orphan reads filter by the same ownership predicate.
	hpcBe.Scope = be.scope
	be.scope.Location = location
	be.scope.LocationAliases = locationAliases

	return be, nil
}

// Start restores this target's tasks into the lane, starts the scheduler
// loop, and launches the sensor loop. Recovery is a readiness barrier: a
// durable task must never be omitted while the lane reports itself started.
func (b *SSHBackend) Start(ctx context.Context) error {
	if err := b.restoreLane(ctx); err != nil {
		return fmt.Errorf("restore target %s: %w", b.targetName, err)
	}
	b.loopMu.Lock()
	defer b.loopMu.Unlock()
	if b.loopCancel != nil {
		return fmt.Errorf("target %s already started", b.targetName)
	}
	b.sched.Start()
	loopCtx, cancel := context.WithCancel(ctx)
	b.loopCancel = cancel
	b.loopWG.Add(2)
	go b.sensorLoop(loopCtx)
	go b.killLoop(loopCtx)
	return nil
}

// restoreLane rebuilds the in-memory queue/slots from the DB on startup:
// tasks with an external id are in flight on the cluster (occupy a slot,
// restored as running); tasks without one are waiting to be (re)launched.
func (b *SSHBackend) restoreLane(ctx context.Context) error {
	rows, err := b.store.ListRuns(ctx, store.RunFilter{Target: b.backend.Cfg.Name, Scope: b.scope})
	if err != nil {
		return fmt.Errorf("list owned tasks: %w", err)
	}
	jobs, err := b.store.ListFlowRuns(ctx, store.FlowRunListOptions{Target: b.targetName, Archived: "all"})
	if err != nil {
		return fmt.Errorf("list target jobs: %w", err)
	}

	// Recovery is two-phase. First make every required durable repair; only
	// after the whole set succeeds may any queue entry or slot be published.
	// A partial in-memory restore would make the lane appear ready while some
	// durable work had no owner until another restart.
	var repairErrs []error
	repairedJobs := make(map[string]struct{})
	// Ownership filtering happens in SQL via the lane scope (RQ-75); what
	// arrives here is OURS. The active lane additionally ADOPTS what it
	// received from foreign orphan generations ('' legacy rows, hash
	// shifts, crash windows) by RESTAMPING them — ownership is written,
	// never re-inferred, so unfinished counts always add up.
	for i := range rows {
		row := &rows[i]
		switch row.Status {
		case "success", "failed", "killed":
			continue
		}
		if !b.scope.IsRetiring() && row.TargetGeneration != b.scope.Generation {
			previousGeneration := row.TargetGeneration
			if rerr := b.store.RestampTask(ctx, row.ID, b.scope.Generation); rerr != nil {
				repairErrs = append(repairErrs, fmt.Errorf("adopt task %s: %w", row.ID, rerr))
				continue
			}
			row.TargetGeneration = b.scope.Generation
			b.logger.Info("adopted task from an unrecorded generation",
				"task", row.ID, "was", previousGeneration)
		}
		if row.Status == "submitting" {
			// The daemon stopped after persisting submit intent but before a
			// durable external-id verdict. The command may have run, so a
			// restart must conservatively retain ownership and must not launch
			// the attempt again.
			if uerr := b.store.UpdateRunStatus(ctx, row.ID, "unknown", map[string]any{
				"status_source":  "submit",
				"failure_detail": "runq-lab restarted while submission was in flight; remote outcome is unknown",
			}); uerr != nil {
				repairErrs = append(repairErrs, fmt.Errorf("settle interrupted submission %s: %w", row.ID, uerr))
				continue
			}
			row.Status = "unknown"
			row.StatusSource = "submit"
			row.FailureDetail = "runq-lab restarted while submission was in flight; remote outcome is unknown"
		}
		if row.KillRequested && row.Status == "pending" && row.ExternalID == "" {
			if uerr := b.store.UpdateRunStatus(ctx, row.ID, "killed", map[string]any{
				"status_source":  "runq",
				"finished_at":    time.Now().Unix(),
				"kill_requested": 0,
			}); uerr != nil {
				repairErrs = append(repairErrs, fmt.Errorf("settle recovered pending kill %s: %w", row.ID, uerr))
				continue
			}
			row.Status = "killed"
			row.StatusSource = "runq"
			row.KillRequested = false
			repairedJobs[row.FlowRunID] = struct{}{}
		}
	}
	for jobID := range repairedJobs {
		if _, _, rerr := b.store.RefreshFlowRun(ctx, jobID, false); rerr != nil {
			repairErrs = append(repairErrs, fmt.Errorf("refresh recovered job %s: %w", jobID, rerr))
		}
	}
	if err := errors.Join(repairErrs...); err != nil {
		return err
	}
	for _, job := range jobs {
		_, killSettled := repairedJobs[job.ID]
		if job.Status == "paused" && !killSettled {
			b.sched.PauseJob(job.ID)
		}
	}

	restored, queued := 0, 0
	for i := range rows {
		row := &rows[i]
		switch row.Status {
		case "success", "failed", "killed":
			continue
		}
		t := TaskRowToSchedulerTask(row)
		if !t.MaxInflightExempt && (row.Status == "unknown" || row.ExternalID != "") {
			b.pool.Reserve(t.SlotKey())
		}
		switch {
		case row.Status == "unknown":
			t.Status = scheduler.StatusUnknown
			b.queue.Restore(t)
			restored++
		case row.ExternalID != "":
			t.Status = scheduler.StatusRunning
			b.queue.Restore(t)
			restored++
		default:
			b.queue.Push(t)
			queued++
		}
		if row.KillRequested {
			b.sched.RestoreKillRequest(row.ID)
		}
	}
	if restored+queued > 0 {
		b.logger.Info("remote lane restored", "in_flight", restored, "queued", queued)
	}
	return nil
}

// sensorLoop is the SINGLE background sensor goroutine for this target —
// one ticker, sequential work, no sensor-vs-sensor concurrency by shape:
//
//   - every tick (markerScanInterval): done-marker scan (one readdir, cheap;
//     the primary completion path), then a look for queued runs whose log
//     appeared (one readdir per flow run with queued runs)
//   - every probeAlignInterval: batch scheduler probe (catches tasks whose
//     wrapper never wrote a marker — node fail, hard kill — so their slots
//     don't leak) + background orphan detection (two-strike hysteresis)
//
// Both gated on HasInFlight: zero in-flight tasks = zero SSH traffic.
// The separate cancellation loop shares the target's lifecycleMu.
func (b *SSHBackend) sensorLoop(ctx context.Context) {
	defer b.loopWG.Done()
	ticker := time.NewTicker(markerScanInterval)
	defer ticker.Stop()
	lastAlign := time.Now()  // warm start: no immediate qstat on daemon boot
	lastIngest := time.Now() // metrics ingest rides the same loop, own cadence
	producers := time.NewTicker(producerScanEvery)
	defer producers.Stop()
	wasBusy := false // since the last producer scan
	for {
		select {
		case <-ctx.Done():
			return
		case <-producers.C:
			withPassBudget(ctx, func(pass context.Context) {
				busy, err := b.backend.HasInFlight(pass)
				if err != nil || !busy && !wasBusy {
					return
				}
				if err = b.scanRecentProducers(pass); err != nil {
					b.logger.Debug("producer results pass failed", "error", err)
				}
				wasBusy = busy || err != nil // a failed pass is tried again
			})
		case <-b.nudgeCh:
			// Forced full pass (SWR nudge or explicit refresh): runs even
			// with zero in-flight — the user asked, and a no-op pass is a
			// cheap honest answer. Completes a sync generation so
			// ForceRefresh waiters wake.
			b.forcedSync(ctx)
		case <-ticker.C:
			b.sensorTick(ctx, &lastIngest, &lastAlign)
		}
	}
}

// sensorPassBudget bounds one stage of sensor work. Each stage has its own, so
// a slow scheduler walk cannot leave the next stage holding a context that has
// already expired.
var sensorPassBudget = 30 * time.Second

func withPassBudget(parent context.Context, stage func(context.Context)) {
	ctx, cancel := context.WithTimeout(parent, sensorPassBudget)
	defer cancel()
	stage(ctx)
}

// sensorTick is one markerScanInterval's work.
func (b *SSHBackend) sensorTick(parent context.Context, lastIngest, lastAlign *time.Time) {
	ctx, cancel := context.WithTimeout(parent, sensorPassBudget)
	inflight, err := b.backend.HasInFlight(ctx)
	cancel()
	if err != nil || !inflight {
		return
	}

	withPassBudget(parent, func(ctx context.Context) {
		if err := b.backend.ScanDoneMarkers(ctx); errors.Is(err, remote.ErrMarkerDetectionDisabled) {
			// No marker source is configured. This is not an observation and
			// must not overwrite scheduler-derived freshness every tick.
		} else if err != nil {
			b.logger.Warn("marker scan failed", "error", err)
			b.recordTasksSync(err)
		} else {
			// A successful marker scan IS an observation of the remote
			// world (the primary completion path) — it advances the
			// photo's timestamp.
			b.recordTasksSync(nil)
		}
	})
	withPassBudget(parent, func(ctx context.Context) {
		if err := b.backend.ScanStarted(ctx); err != nil {
			b.logger.Warn("started-run scan failed", "error", err)
		}
	})

	// Metrics ingest: long-interval background pass so running tasks' metrics
	// land in SQLite as a steady trickle — Collection continues without a browser.
	if time.Since(*lastIngest) >= metricsIngestInterval {
		*lastIngest = time.Now()
		withPassBudget(parent, b.ingestRunningMetrics)

		// Heartbeat (file-stream liveness) rides the same cadence:
		// ≤3 stats per running task. Silence is only a SUSPICION —
		// the escalation asks the scheduler, and the etiquette
		// floor still applies even to suspicions.
		var silent []string
		withPassBudget(parent, func(ctx context.Context) {
			if found, err := b.backend.HeartbeatProbe(ctx, taskSilenceAfter); err == nil {
				silent = found
			}
		})
		if len(silent) > 0 {
			b.logger.Info("heartbeat: silent tasks, consulting scheduler", "tasks", silent)
			withPassBudget(parent, func(ctx context.Context) {
				if err := b.backend.SchedulerProbe(ctx, schedProbeFloor); err != nil {
					b.logger.Warn("heartbeat escalation probe failed", "error", err)
					b.recordTasksSync(err)
				} else {
					b.recordTasksSync(nil)
				}
			})
		}
	}

	// Scheduler alignment returns whenever this lane owns unfinished work.
	if time.Since(*lastAlign) < probeAlignInterval {
		return
	}
	*lastAlign = time.Now()
	withPassBudget(parent, func(ctx context.Context) {
		if err := b.backend.SchedulerProbe(ctx, DefaultReadTTL); err != nil {
			b.logger.Warn("probe align failed", "error", err)
			b.recordTasksSync(err)
		} else {
			b.recordTasksSync(nil)
		}
	})
	withPassBudget(parent, func(ctx context.Context) {
		if err := b.backend.DetectOrphans(ctx, false); err != nil {
			b.logger.Warn("orphan detection failed", "error", err)
		}
	})
}

func (b *SSHBackend) killLoop(ctx context.Context) {
	defer b.loopWG.Done()
	for {
		b.replayKillIntents(ctx)
		// Start the retry delay after a pass; a slow pass cannot accumulate
		// ticks and immediately retry every failed cancellation.
		timer := time.NewTimer(killRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-b.killWake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// Each version gets its own deadline. One slow scheduler command should
// neither consume the rest of the batch's budget nor delay the next version.
func (b *SSHBackend) replayKillIntents(ctx context.Context) {
	rows, err := b.store.ListRuns(ctx, store.RunFilter{Scope: b.scope, KillRequested: true})
	if err != nil {
		if ctx.Err() == nil {
			b.logger.Warn("list durable kill intents failed", "error", err)
		}
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		attempt, cancel := context.WithTimeout(ctx, killAttemptBudget)
		err := b.applyKillIntent(attempt, row)
		cancel()
		if err != nil && ctx.Err() == nil {
			b.logger.Warn("replay durable kill intent failed", "task", row.ID, "error", err)
		}
	}
}

// ingestRunningMetrics runs one incremental metrics pass over this lane's
// running tasks. Each task costs one stat when idle, delta-only reads when
// growing — the spread-out替代 of a read-time parse storm.
func (b *SSHBackend) ingestRunningMetrics(ctx context.Context) {
	rows, err := b.store.ListRuns(ctx, store.RunFilter{Status: "running", Target: b.targetName, Scope: b.scope})
	if err != nil {
		return
	}
	for i := range rows {
		loaded := rows[i]
		if loaded.TaskDir == "" {
			continue
		}
		err := b.store.WithTaskLock(loaded.ID, func() error {
			current, err := b.store.GetRun(ctx, loaded.ID)
			if err != nil {
				return err
			}
			if current == nil || current.Status != "running" ||
				current.TargetGeneration != loaded.TargetGeneration ||
				current.ExternalID != loaded.ExternalID {
				return nil
			}
			_, err = ingest.ReapIncremental(ctx, b.store, ingest.Target{
				TaskID: current.ID, ExperimentID: current.ExperimentID, Dir: current.TaskDir, FS: rfs.WithContext(b.backend.FS, ctx),
			}, false)
			return err
		})
		if err != nil {
			b.logger.Debug("metrics ingest failed", "task", loaded.ID, "error", err)
		}
	}
}

// DetectOrphansNow runs an immediate (no-hysteresis) orphan scan. Called by
// the interactive clean path, where the user visually confirms every entry.
func (b *SSHBackend) DetectOrphansNow(ctx context.Context) error {
	return b.backend.DetectOrphans(ctx, true)
}

// Generation is the semantic hash of the target config this lane was
// built from (RQ-75) — the ownership stamp on its tasks.
func (b *SSHBackend) Generation() string { return b.scope.Generation }

// MarkRetiring flips this lane into retiring mode (RQ-75): the launch
// path is permanently quiesced, and restoreLane confines itself to the
// lane's own generation (never queueing pending work — that belongs to
// the active generation). Must be called BEFORE Start when rebuilding a
// retiring lane after a restart.
// MarkRetiring narrows this lane's ownership scope to its own generation
// (RQ-75 round 5, user design: snapshot isolation — NO forwarding, NO
// kill). A retiring lane keeps its FULL scheduling loop: pending tasks
// submitted under this config run under this config; runq does not
// second-guess the user. The lane closes once its non-terminal count
// stays at zero. Only rerun resolves to the newest generation
// (explicit, confirmed cross-generation retry).
func (b *SSHBackend) MarkRetiring() { b.scope.MarkRetiring() }

// PromoteActive reverses MarkRetiring (round 6 #4): the config changed
// BACK to this lane's generation (A→B→A, or a removed target re-added
// unchanged), so instead of building a twin lane with the SAME content
// hash — two lanes would co-own every row — the retiring lane is
// promoted back to active. Same object, same queue, scope widened.
func (b *SSHBackend) PromoteActive() { b.scope.ResumeActive() }

// QuiesceForHistory stops control/reconcile loops while deliberately keeping
// the filesystem usable for terminal logs and metric artifacts. Retirement
// calls it only after the generation has no unfinished tasks.
func (b *SSHBackend) QuiesceForHistory() {
	b.loopMu.Lock()
	defer b.loopMu.Unlock()
	if b.loopCancel != nil {
		b.loopCancel()
		b.loopWG.Wait()
		b.sched.Shutdown()
		b.loopCancel = nil
	}
}

// acquireArtifactLease pins the transport for a long-lived artifact reader.
// The routing barrier protects lease acquisition against a concurrent Close;
// after acquisition, Close may return without severing the reader.
func (b *SSHBackend) acquireArtifactLease() (func(), error) {
	b.artifactMu.Lock()
	defer b.artifactMu.Unlock()
	if b.closeRequested {
		return nil, fmt.Errorf("target %s lane is closing", b.targetName)
	}
	b.artifactRefs++
	var once sync.Once
	return func() {
		once.Do(func() {
			b.artifactMu.Lock()
			b.artifactRefs--
			shouldClose := b.closeRequested && b.artifactRefs == 0 && !b.transportClosed
			b.artifactMu.Unlock()
			if shouldClose {
				if err := b.closeTransportIfIdle(); err != nil {
					b.logger.Warn("deferred lane transport close failed", "error", err)
				}
			}
		})
	}, nil
}

func (b *SSHBackend) closeTransportIfIdle() error {
	b.artifactMu.Lock()
	if !b.closeRequested || b.artifactRefs != 0 || b.transportClosed {
		err := b.transportCloseErr
		b.artifactMu.Unlock()
		return err
	}
	b.transportClosed = true
	closer := b.transportCloser
	b.artifactMu.Unlock()

	var err error
	if closer != nil {
		err = closer.Close()
	}
	b.artifactMu.Lock()
	b.transportCloseErr = err
	b.artifactMu.Unlock()
	return err
}

func (b *SSHBackend) Close() error {
	b.loopMu.Lock()
	if b.fileScanCancel != nil {
		b.fileScanCancel()
		b.fileScanCancel = nil
	}
	b.loopMu.Unlock()
	b.QuiesceForHistory()
	b.artifactMu.Lock()
	b.closeRequested = true
	b.artifactMu.Unlock()
	return b.closeTransportIfIdle()
}

// ── Capabilities ──────────────────────────────────────────────────────────

func (b *SSHBackend) Capabilities() Capabilities {
	return Capabilities{
		GPUMap:        b.backend.Cfg.GPUTemplate != "", // gpu_template-driven (runq preset)
		LiveLog:       true,                            // logs readable via SSH
		StateModel:    "poll",                          // best-effort projection; staleness surfaced
		KillAsync:     true,                            // qdel/scancel forwarded
		SubmitPreview: true,                            // zero-disk dry-run via submit code path
	}
}

// ── Reconcile ─────────────────────────────────────────────────────────────

func (b *SSHBackend) RefreshFlowRun(ctx context.Context, flowRunID string) error {
	b.syncMu.Lock()
	if b.refreshJobs == nil {
		b.refreshJobs = map[string]bool{}
	}
	b.refreshJobs[flowRunID] = true
	b.syncMu.Unlock()
	receipt, err := b.forceRefresh(ctx)
	if err != nil {
		return err
	}
	if receipt != nil && !receipt.Refreshed {
		return fmt.Errorf("refresh incomplete: %s", receipt.Reason)
	}
	return nil
}

// ReconcileAll runs a full reconcile pass over all active jobs. Called by
// the dashboard's background ticker — never by the list endpoint itself.
func (b *SSHBackend) ReconcileAll(ctx context.Context) error {
	err := b.backend.SchedulerProbe(ctx, DefaultReadTTL)
	b.recordTasksSync(err)
	return err
}

// ── Job operations ────────────────────────────────────────────────────────

func (b *SSHBackend) ListFlowRuns(ctx context.Context, projectScope string) ([]FlowRunSummary, error) {
	opts := store.FlowRunListOptions{Project: projectScope, Target: b.backend.Cfg.Name}
	frs, err := b.store.ListFlowRuns(ctx, opts)
	if err != nil {
		return nil, err
	}
	var observationErrs []error
	for _, fr := range frs {
		if !store.IsTerminalFlowRunStatus(fr.Status) {
			if err := b.backend.EnsureFresh(ctx, fr.ID, DefaultReadTTL); err != nil {
				observationErrs = append(observationErrs, fmt.Errorf("refresh flow run %s: %w", fr.ID, err))
			}
		}
	}
	if err := errors.Join(observationErrs...); err != nil {
		b.recordTasksSync(err)
	}
	if frs, err = b.store.ListFlowRuns(ctx, opts); err != nil {
		return nil, err
	}
	return flowRunSummaries(ctx, b.store, frs)
}

func (b *SSHBackend) flowRunSettled(ctx context.Context, flowRunID string) bool {
	fr, err := b.store.GetFlowRun(ctx, flowRunID)
	return err == nil && fr != nil && store.IsTerminalFlowRunStatus(fr.Status)
}

func (b *SSHBackend) GetFlowRun(ctx context.Context, flowRunID string) (*FlowRunDetail, error) {
	if !b.flowRunSettled(ctx, flowRunID) {
		if err := b.backend.EnsureFresh(ctx, flowRunID, DefaultReadTTL); err != nil {
			return nil, err
		}
	}
	detail, err := flowRunDetail(ctx, b.store, flowRunID)
	if err != nil {
		return nil, err
	}
	if cfg, err := b.reg.Get(ctx, detail.FlowRun.Project); err == nil && cfg.Wandb != nil {
		detail.Wandb = &WandbInfo{
			Entity:  cfg.Wandb.Entity,
			Project: cfg.Wandb.Project,
			BaseURL: WandbBaseURL(cfg.Wandb.Entity, cfg.Wandb.Project),
		}
	}
	return detail, nil
}

func (b *SSHBackend) CompareMetrics(ctx context.Context, experimentID, key string, desc bool) ([]CompareRow, error) {
	return compareRowsFromDB(ctx, b.store, experimentID, key, desc)
}

// MetricKeys is the discovery half of the metrics dual-mode (spec §5.4):
// SELECT DISTINCT over ingested rows.
func (b *SSHBackend) MetricKeys(ctx context.Context, jobID string) ([]string, error) {
	return b.store.MetricKeys(ctx, jobID)
}

// gpuCacheTTL bounds how often dashboard GPU-panel polling can turn into an
// actual SSH exec on this target.
const gpuCacheTTL = 10 * time.Second

// GPUStatus reports this target's GPUs through its optional gpu_template
// (runq preset: `runq gpu --json`). No template = no visibility = empty.
// Observation failures are empty-not-error: the aggregated panel must not
// go dark because one cluster hiccuped.
func (b *SSHBackend) GPUStatus(ctx context.Context) ([]GPUSlot, error) {
	tmpl := b.backend.Cfg.GPUTemplate
	if tmpl == "" {
		return []GPUSlot{}, nil
	}

	b.gpuMu.Lock()
	defer b.gpuMu.Unlock()
	if b.gpuCache != nil && time.Since(b.gpuCacheAt) < gpuCacheTTL {
		return b.gpuCache, nil
	}

	// stdout only — stderr noise (motd, activation chatter) must not reach
	// the JSON parser.
	stdout, _, code, err := b.backend.FS.Exec(ctx, "sh", "-c", tmpl)
	if err != nil || code != 0 {
		return []GPUSlot{}, nil
	}
	var slots []GPUSlot
	if uerr := json.Unmarshal(bytes.TrimSpace(stdout), &slots); uerr != nil {
		return []GPUSlot{}, nil
	}
	for i := range slots {
		slots[i].Target = b.backend.Cfg.Name
	}
	b.gpuCache = slots
	b.gpuCacheAt = time.Now()
	return slots, nil
}

// ── Task operations ───────────────────────────────────────────────────────

// Location is the filesystem this lane uses for new tasks.
func (b *SSHBackend) Location() string { return b.scope.Location }

// loadReadableTask loads a task whose files this lane reads (logs,
// metrics): any generation's version on this lane's filesystem.
func (b *SSHBackend) loadReadableTask(ctx context.Context, taskID, operation string) (*store.Run, error) {
	task, err := b.store.GetRun(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	if task == nil {
		return nil, fmt.Errorf("task %q: %w", taskID, ErrNotFound)
	}
	if err := b.readsFilesOf(*task); err != nil {
		return nil, err
	}
	return task, nil
}

// scansFiles reports whether this lane is the one that reads task's files:
// its scope reads them and, once routed, file access for task routes here —
// so two lanes on one filesystem never both scan a version, and every
// version is scanned by the lane its reads go to.
func (b *SSHBackend) scansFiles(task store.Run) bool {
	if !b.scope.ReadsFiles(task) {
		return false
	}
	m := b.router.Load()
	if m == nil {
		return true
	}
	be, err := m.filesLane(&task)
	return err == nil && be == Backend(b)
}

// readsFilesOf says why this lane may not touch task's files (nil: it may) —
// the one check every file access goes through, read or delete.
func (b *SSHBackend) readsFilesOf(task store.Run) error {
	if b.scope.ReadsFiles(task) {
		return nil
	}
	if task.Location == "" { // unlocated: generation ownership decided
		return fmt.Errorf("task %q moved to target generation %q; lane %q no longer owns it: %w",
			task.ID, task.TargetGeneration, b.scope.Generation, ErrFilesElsewhere)
	}
	return fmt.Errorf("task %q is on another filesystem (%s); lane %q (%s) no longer owns it: %w", task.ID, task.Location, b.scope.Generation, b.scope.Location, ErrFilesElsewhere)
}

func (b *SSHBackend) loadOwnedTask(ctx context.Context, taskID, operation string) (*store.Run, error) {
	task, err := b.store.GetRun(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	if task == nil {
		return nil, fmt.Errorf("task %q: %w", taskID, ErrNotFound)
	}
	if !b.scope.OwnsTask(*task) {
		if b.scope.Owns(task.Target, task.TargetGeneration) {
			return nil, fmt.Errorf("task %q is on filesystem %q; lane %q uses %q",
				taskID, task.Location, b.targetName, b.scope.Location)
		}
		return nil, fmt.Errorf("task %q moved to target generation %q; lane %q no longer owns it",
			taskID, task.TargetGeneration, b.scope.Generation)
	}
	return task, nil
}

func (b *SSHBackend) GetTask(ctx context.Context, taskID string) (*TaskView, error) {
	task, err := b.store.GetRun(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, fmt.Errorf("task %q: %w", taskID, ErrNotFound)
	}
	if !b.flowRunSettled(ctx, task.FlowRunID) {
		b.reconcileTask(ctx, taskID, task)
	}
	var view TaskView
	err = b.store.WithTaskLock(taskID, func() error {
		owned, err := b.loadOwnedTask(ctx, taskID, "get task")
		if err != nil {
			return err
		}
		view = BuildTaskView(*owned)
		applyTaskDetail(&view, *owned)
		return nil
	})
	if err != nil {
		return nil, err
	}
	views := []TaskView{view}
	attachTaskLinks(ctx, b.store, views)
	return &views[0], nil
}

// FS exposes this lane's filesystem (LocalFS or SSHFS — the lane doesn't
// know the difference, and neither should callers).
func (b *SSHBackend) FS() rfs.FS { return b.backend.FS }

// RecordContactOK forwards a daemon-observed reachability proof to the
// lane's passive contact record (RQ-74) — e.g. the remote CLI forward
// session coming up after `runq connect`.
//
// Contact is back after passes that failed or never ran (the laptop slept):
// catch up now, not at the next scheduled pass.
func (b *SSHBackend) RecordContactOK() {
	b.backend.RecordContactOK()
	ctx := context.Background()
	row, err := b.store.GetSyncState(ctx, b.targetName, b.tasksSyncResource())
	if err != nil || row == nil {
		return
	}
	if row.LastError == "" && time.Since(time.Unix(row.LastSuccess, 0)) <= 2*markerScanInterval {
		return
	}
	if inflight, err := b.backend.HasInFlight(ctx); err == nil && inflight {
		b.catchUp()
	}
}

// TargetHealth is this lane's passive reachability row for /health (D6):
// a snapshot of the most recent transport outcome — never a probe.
func (b *SSHBackend) TargetHealth() TargetHealth {
	at, ok, lastErr := b.backend.LastContact()
	h := TargetHealth{Name: b.targetName, Reachable: ok, LastError: lastErr}
	if !at.IsZero() {
		h.LastChecked = at.Unix()
	} else {
		h.Reachable = false // no contact since boot: unknown ≠ reachable
	}
	return h
}

// ── L4: freshness, SWR, forced refresh ────────────────────────────────────

// recordTasksSync persists one 'tasks' sync outcome. Background context:
// the recording must not die with the (possibly canceled) pass it records.
func (b *SSHBackend) recordTasksSync(outcome error) {
	if err := b.store.RecordSyncOutcome(context.Background(), b.targetName, b.tasksSyncResource(), outcome); err != nil {
		b.logger.Debug("sync_state write failed", "error", err)
	}
}

func (b *SSHBackend) tasksSyncResource() string {
	if generation := b.Generation(); generation != "" {
		return "tasks:" + generation
	}
	return "tasks"
}

// completeSyncCycle bumps the generation and wakes every waiter.
func (b *SSHBackend) completeSyncCycle(ticket uint64) {
	b.syncMu.Lock()
	b.syncGen++
	b.syncCompleted = max(b.syncCompleted, ticket)
	close(b.syncDone)
	b.syncDone = make(chan struct{})
	b.syncMu.Unlock()
}

// forcedSync runs one full pass NOW (marker scan always; SchedulerProbe
// respects schedProbeFloor — a forced refresh bypasses the 15min ALIGNMENT
// cadence, never the qstat etiquette floor), then the job-files scan, records
// the outcome, and completes a generation — so a waiter that wakes reads the
// results the pass found, and learns if some could not be collected. Only the
// experiments RefreshJob asked for are scanned before waking when no waiter
// asked for every job; scannedAll says
// whether the full scan already ran. Runs on the sensor goroutine —
// serialized with regular ticks by construction.
func (b *SSHBackend) forcedSync(ctx context.Context) (scannedAll bool) {
	b.syncMu.Lock()
	ticket := b.syncIssued
	jobs, all := b.refreshJobs, b.refreshAll
	b.refreshJobs, b.refreshAll = nil, false
	b.syncMu.Unlock()
	var refreshErrs []error
	for id := range jobs {
		withPassBudget(ctx, func(stage context.Context) {
			if err := b.backend.EnsureFresh(stage, id, schedProbeFloor); err != nil {
				refreshErrs = append(refreshErrs, err)
			}
		})
	}
	var markerErr, probeErr error
	withPassBudget(ctx, func(stage context.Context) { markerErr = b.backend.ScanDoneMarkers(stage) })
	withPassBudget(ctx, func(stage context.Context) { probeErr = b.backend.SchedulerProbe(stage, schedProbeFloor) })
	err := markerErr
	if markerErr == nil || errors.Is(markerErr, remote.ErrMarkerDetectionDisabled) {
		err = probeErr
	}
	scannedAll = all || len(jobs) == 0
	withPassBudget(ctx, func(stage context.Context) {
		switch {
		case all:
			refreshErrs = append(refreshErrs, b.scanProducers(stage, store.RunFilter{Target: b.targetName}, time.Time{}))
		case len(jobs) > 0:
			for id := range jobs {
				refreshErrs = append(refreshErrs, b.scanProducers(stage, store.RunFilter{FlowRunID: id}, time.Time{}))
			}
		default: // a nudge, nobody asked for results
			if err := b.scanRecentProducers(stage); err != nil {
				b.logger.Debug("producer results pass failed", "error", err)
			}
		}
	})
	b.recordTasksSync(errors.Join(append(refreshErrs, err)...))
	b.completeSyncCycle(ticket)
	return scannedAll
}

// SyncInfo reports this lane's data freshness (envelope refreshed_at/stale)
// and doubles as the SWR trigger: a read that finds soft-stale data nudges
// the sensor and returns immediately — the CALLER never waits on SSH.
//
// stale semantics: with zero in-flight tasks the store is authoritative
// (nothing remote can change it), so data is never stale no matter how old
// the last sync — age only starts to matter when there is something to
// observe.
func (b *SSHBackend) SyncInfo(ctx context.Context) (refreshedAt int64, stale bool) {
	row, err := b.store.GetSyncState(ctx, b.targetName, b.tasksSyncResource())
	if err != nil || row == nil {
		return 0, false
	}
	refreshedAt = row.LastSuccess
	inflight, ierr := b.backend.HasInFlight(ctx)
	if ierr != nil || !inflight {
		return refreshedAt, false
	}
	age := time.Since(time.Unix(row.LastSuccess, 0))
	// Nudge only a lane that has not tried lately. One that keeps trying
	// and failing (VPN down) is already on its own retry cadence; a nudge
	// per read would turn every waiter's poll into a forced SSH pass.
	if age > syncSoftTTL && time.Since(time.Unix(row.LastAttempt, 0)) > syncSoftTTL {
		b.nudge()
	}
	return refreshedAt, age > syncHardTTL || row.LastError != ""
}

// nudge asks the sensor for one full pass; one already asked for is enough.
func (b *SSHBackend) nudge() {
	select {
	case b.nudgeCh <- struct{}{}:
	default:
	}
}

// catchUp asks for a pass because something shows the store is behind, at
// most once per catchUpFloor.
func (b *SSHBackend) catchUp() {
	b.syncMu.Lock()
	recent := time.Since(b.lastCatchUp) < catchUpFloor
	if !recent {
		b.lastCatchUp = time.Now()
	}
	b.syncMu.Unlock()
	if !recent {
		b.nudge()
	}
}

// sawLog is told what a log read found: a queued run with output has begun.
func (b *SSHBackend) sawLog(run *store.Run, page *LogPage) {
	if run != nil && run.Status == "pending" && page != nil && page.Size > 0 {
		b.catchUp()
	}
}

// ForceRefresh kicks one full pass and blocks until the pass that STARTED
// after the kick completes (generation fence), the min_interval floor
// rejects it, or ctx times out. Every exit returns an honest receipt.
func (b *SSHBackend) ForceRefresh(ctx context.Context) (*RefreshReceipt, error) {
	b.syncMu.Lock()
	b.refreshAll = true
	b.syncMu.Unlock()
	return b.forceRefresh(ctx)
}

// forceRefresh is ForceRefresh without asking for every job's files
// (RefreshJob names its experiment in refreshJobs first).
func (b *SSHBackend) forceRefresh(ctx context.Context) (*RefreshReceipt, error) {

	b.syncMu.Lock()
	if since := time.Since(b.lastForced); since < refreshMinInterval {
		b.syncMu.Unlock()
		receipt := b.currentReceipt(ctx, false, "min_interval")
		receipt.RetryAfterSeconds = int64((refreshMinInterval - since).Seconds()) + 1
		return receipt, nil
	}
	b.lastForced = time.Now()
	b.syncIssued++
	wanted := b.syncIssued
	done := b.syncDone
	b.syncMu.Unlock()

	select {
	case b.nudgeCh <- struct{}{}:
	default:
	}

	for {
		select {
		case <-ctx.Done():
			return b.currentReceipt(context.Background(), false, "timeout"), nil
		case <-done:
		}
		b.syncMu.Lock()
		if b.syncCompleted >= wanted {
			b.syncMu.Unlock()
			break
		}
		done = b.syncDone
		b.syncMu.Unlock()
	}

	row, _ := b.store.GetSyncState(ctx, b.targetName, b.tasksSyncResource())
	if row != nil && row.LastError != "" {
		r := b.currentReceipt(ctx, false, row.LastError)
		return r, nil
	}
	return b.currentReceipt(ctx, true, ""), nil
}

// currentReceipt assembles a receipt from the persisted freshness row.
func (b *SSHBackend) currentReceipt(ctx context.Context, refreshed bool, reason string) *RefreshReceipt {
	receipt := &RefreshReceipt{Refreshed: refreshed, Reason: reason}
	if row, err := b.store.GetSyncState(ctx, b.targetName, b.tasksSyncResource()); err == nil && row != nil {
		receipt.RefreshedAt = row.LastSuccess
	}
	return receipt
}

// ListTasks — the lane defaults the target scope to itself (its slice of
// the shared store); an explicit opts.Target overrides.
func (b *SSHBackend) ListTasks(ctx context.Context, opts TaskListOptions) ([]TaskView, int, error) {
	if opts.Target == "" {
		opts.Target = b.targetName
	}
	return listTasksFromStore(ctx, b.store, opts)
}

// TaskMetrics serves the chart from the task-lifetime RAW TAIL WINDOW of
// metrics.jsonl (one ranged read — recent data is small by construction).
// It is deliberately side-effect free: background/reconcile paths own SQL
// ingestion, while this read shares the task lock with ingestion. afterTS > 0
// is the dashboard's incremental pull cursor.
func (b *SSHBackend) TaskMetrics(ctx context.Context, taskID string, afterTS int64) ([]MetricPoint, error) {
	var points []MetricPoint
	err := b.store.WithTaskLock(taskID, func() error {
		task, err := b.loadReadableTask(ctx, taskID, "task metrics")
		if err != nil {
			return err
		}
		points = readTailMetricPoints(b.backend.FS, task.TaskDir, "", 2000, afterTS)
		return nil
	})
	return points, err
}

// TaskMetricBuckets — bucket-mode chart (spec §6.4): terminal tasks read
// the on-target pyramid (1–O(log n) rfs ranged reads) only when the normal
// wrapper completed and rebuilt it. TERM cancellation skips the builder,
// so every other state uses tail-window aggregation.
// The fallback uses the SAME merge operator.
func (b *SSHBackend) TaskMetricBuckets(ctx context.Context, taskID, key string, fromTS, toTS int64, maxBuckets int) ([]workspace.PyramidBucket, string, error) {
	var (
		buckets []workspace.PyramidBucket
		source  string
	)
	err := b.store.WithTaskLock(taskID, func() error {
		task, err := b.loadReadableTask(ctx, taskID, "task metric buckets")
		if err != nil {
			return err
		}
		if task.StatusSource != remote.SourceWrapper || (task.Status != "success" && task.Status != "failed") {
			buckets = tailMetricBuckets(b.backend.FS, task.TaskDir, key, fromTS, toTS, maxBuckets)
			source = "tail"
			return nil
		}
		buckets, err = workspace.QueryPyramid(ctx, b.backend.FS, task.TaskDir, key, fromTS, toTS, maxBuckets)
		switch {
		case err == nil:
			source = "pyramid"
			return nil
		case errors.Is(err, workspace.ErrPyramidNotBuilt):
			buckets = tailMetricBuckets(b.backend.FS, task.TaskDir, key, fromTS, toTS, maxBuckets)
			source = "tail"
			return nil
		default:
			return err // e.g. key not indexed — a real answer, not a fallback case
		}
	})
	return buckets, source, err
}

func (b *SSHBackend) reconcileTask(ctx context.Context, taskID string, fallback *store.Run) *store.Run {
	err := b.backend.EnsureFresh(ctx, fallback.FlowRunID, DefaultReadTTL)
	if err != nil {
		err = fmt.Errorf("refresh task %s: %w", taskID, err)
		b.recordTasksSync(err)
		return fallback
	}
	b.recordTasksSync(nil)
	if fresh, err := b.store.GetRun(ctx, taskID); err == nil && fresh != nil {
		return fresh
	}
	return fallback
}

func (b *SSHBackend) KillTask(ctx context.Context, taskID string) error {
	task, err := b.loadOwnedTask(ctx, taskID, "kill task")
	if err != nil {
		return err
	}
	defer b.wakeKillLoop()
	return b.requestTaskKill(*task)
}

func (b *SSHBackend) wakeKillLoop() {
	select {
	case b.killWake <- struct{}{}:
	default:
	}
}

func (b *SSHBackend) requestTaskKill(task store.Run) error {
	if task.Settled(time.Now()) || (store.IsTerminalTaskStatus(task.Status) && task.ExternalID == "") {
		return nil
	}
	if task.Status == "pending" && task.ExternalID == "" {
		if settled, err := b.sched.TryKillPending(task.ID, "runq"); err != nil || settled {
			return err
		}
	}
	return b.sched.RequestKill(task.ID)
}

func (b *SSHBackend) applyKillIntent(ctx context.Context, listed store.Run) error {
	if listed.ExternalID != "" {
		return b.backend.ReplayKill(ctx, listed.ID)
	}
	if listed.Status == "pending" {
		_, err := b.sched.TryKillRequestedPending(listed.ID, "runq")
		return err
	}
	if listed.StatusSource == "retry" && listed.Status == "submitting" {
		_, err := b.cancelRetryIntent(ctx, listed.ID)
		return err
	}
	if listed.Status != "unknown" {
		return nil // The in-flight submission will handle the intent on handoff.
	}
	ready, err := b.backend.ReconcileKillTask(ctx, listed.ID)
	if err != nil {
		return fmt.Errorf("recover scheduler id before kill: %w", err)
	}
	if !ready {
		return nil
	}
	var hasExternalID bool
	err = b.backend.WithLifecycleLock(func() error {
		task, err := b.store.GetRun(ctx, listed.ID)
		if err != nil || task == nil {
			return err
		}
		if !task.KillRequested || !b.scope.OwnsTask(*task) || task.Settled(time.Now()) {
			return nil
		}
		hasExternalID = task.ExternalID != ""
		if hasExternalID || task.Status != "unknown" {
			return nil
		}
		// Preserve the explicit escape hatch for an unknown submission
		// after checking its receipt and wrapper for stronger evidence.
		if qt := b.queue.Get(task.ID); qt != nil && qt.Status == scheduler.StatusUnknown {
			fields := map[string]any{"status_source": "runq"}
			store.FenceRunStatusUpdate(fields, *task)
			return b.sched.FinishTaskChecked(qt, scheduler.StatusKilled, fields)
		}
		return nil
	})
	if err != nil || !hasExternalID {
		return err
	}
	return b.backend.ReplayKill(ctx, listed.ID)
}

// cancelRetryIntent handles the durable pre-effect phase of a manual retry.
// No external submission can exist yet, so a user kill may settle it directly.
func (b *SSHBackend) cancelRetryIntent(ctx context.Context, taskID string) (bool, error) {
	settled := false
	err := b.backend.WithLifecycleLock(func() error {
		return b.store.WithTaskLock(taskID, func() error {
			row, err := b.store.GetRun(ctx, taskID)
			if err != nil {
				return err
			}
			if row == nil || !row.KillRequested || row.Status != "submitting" || row.StatusSource != "retry" || row.ExternalID != "" {
				return nil
			}
			if !b.scope.OwnsTask(*row) {
				return nil
			}
			fields := map[string]any{
				"status_source":  "runq",
				"finished_at":    time.Now().Unix(),
				"kill_requested": 0,
			}
			store.FenceRunStatusUpdate(fields, *row)
			if err := b.store.UpdateRunStatus(ctx, taskID, "killed", fields); err != nil {
				return fmt.Errorf("persist retry-intent kill: %w", err)
			}
			var publishErr error
			if qt := b.queue.Get(taskID); qt != nil {
				publishErr = b.queue.Complete(taskID, scheduler.StatusKilled)
			}
			b.sched.ClearKillRequest(taskID)
			b.sched.RefreshJobStatus(row.FlowRunID)
			settled = true
			return publishErr
		})
	})
	return settled, err
}

// ── RQ-44: log access（核心实现 — Human 主笔，CC review）────────────────────
//
// TaskLogRead — 契约修订版（与 Human 对齐）：字节锚点 + 行数量 → *LogPage。
// 字节做锚（O(1) seek / 断线续传 / 热力图跳转），行做量（UI 渲染单位，
// 断行对齐在 logfile 层）。logfile.Reader 正好是这个模型：
// Open(path, fs) → ReadLines(offset, maxLines)。单行长度与单页字节预算
// 在 logfile 内 clamp（病态长行防御——review 重点）。
func (b *SSHBackend) TaskLogRead(ctx context.Context, taskID string, offset int64, maxLines int) (*LogPage, error) {
	var page *LogPage
	err := b.store.WithTaskLock(taskID, func() error {
		task, err := b.loadReadableTask(ctx, taskID, "task log read")
		if err != nil {
			return err
		}
		r, err := logfile.Open(task.LogPath, b.backend.FS)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				page = &LogPage{Lines: []string{}} // pending: empty page, Size 0
				return nil
			}
			return err
		}
		defer r.Close()
		page, err = r.ReadLines(offset, maxLines)
		return err
	})
	return page, err
}

// TaskLogTail — 尾部视图（每次首屏的入口）：解析 + 委托 TailLines。
// 返回页的 Offset 即向上翻页锚点。
func (b *SSHBackend) TaskLogTail(ctx context.Context, taskID string, maxLines int) (*LogPage, error) {
	var page *LogPage
	err := b.store.WithTaskLock(taskID, func() error {
		task, err := b.loadReadableTask(ctx, taskID, "task log tail")
		if err != nil {
			return err
		}
		r, err := logfile.Open(task.LogPath, b.backend.FS)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				page = &LogPage{Lines: []string{}} // pending: empty page, Size 0
				return nil
			}
			return err
		}
		defer r.Close()
		page, err = r.TailLines(maxLines)
		b.sawLog(task, page)
		return err
	})
	return page, err
}

// TaskLogPage — dashboard log contract v2: byte-budget page (positional /
// tail / rotation / optional line count) through the owning target's FS.
func (b *SSHBackend) TaskLogPage(ctx context.Context, taskID string, req logfile.PageRequest) (*LogPage, error) {
	var page *LogPage
	err := b.store.WithTaskLock(taskID, func() error {
		task, err := b.loadReadableTask(ctx, taskID, "task log page")
		if err != nil {
			return err
		}
		r, err := logfile.Open(task.LogPath, b.backend.FS)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				page = &LogPage{Lines: []string{}, TotalLines: -1, StartLine: -1} // pending
				return nil
			}
			return err
		}
		defer r.Close()
		page, err = r.ReadPage(req)
		b.sawLog(task, page)
		return err
	})
	return page, err
}

// TaskLogFollow — pure assembly: resolve the task, hand path+FS+offset to
// logfile.Follow. *logfile.Follower satisfies LogFollower natively (LogPage
// = logfile.Page), so there is no adapter and deliberately NO goroutine:
// LogFollower is a PULL iterator, driven by the consumer's loop (SSE
// handler, CLI logs -f). offset passes through unclamped: size < offset IS
// the rotation signal. Pending log (no file yet) is handled inside
// Follower (lazy open). No lifecycleMu (read-only, produces no verdicts).
type leasedLogFollower struct {
	inner   LogFollower
	release func()
	once    sync.Once
}

func (f *leasedLogFollower) Next(ctx context.Context) (*LogPage, error) {
	return f.inner.Next(ctx)
}

func (f *leasedLogFollower) Close() error {
	err := f.inner.Close()
	f.once.Do(f.release)
	return err
}

func (b *SSHBackend) TaskLogFollow(ctx context.Context, taskID string, offset int64) (LogFollower, error) {
	release, err := b.acquireArtifactLease()
	if err != nil {
		return nil, err
	}
	var follower LogFollower
	err = b.store.WithTaskLock(taskID, func() error {
		task, err := b.loadReadableTask(ctx, taskID, "task log follow")
		if err != nil {
			return err
		}
		follower, err = logfile.Follow(task.LogPath, b.backend.FS, offset)
		return err
	})
	if err != nil {
		release()
		return nil, fmt.Errorf("task log follow: %w", err)
	}
	return &leasedLogFollower{inner: follower, release: release}, nil
}

func (b *SSHBackend) FlowRunLogSearch(ctx context.Context, flowRunID, query string) ([]LogMatch, error) {
	return jobLogSearchViaExec(ctx, b.store, b.backend.FS, flowRunID, query)
}

func (b *SSHBackend) FlowRunActivity(ctx context.Context, flowRunID string) (*JobActivity, error) {
	return jobActivityViaExec(ctx, b.store, b.backend.FS, flowRunID)
}

func (b *SSHBackend) ExperimentResults(ctx context.Context, experimentID string) (*JobResults, error) {
	return jobResultsFromDB(ctx, b.store, experimentID)
}

// KillFlowRun asks every live run of the flow run that this lane owns to
// stop, except the ones the cancel leaves to other flow runs (KeepShared).
func (b *SSHBackend) KillFlowRun(ctx context.Context, flowRunID string) error {
	rows, err := b.store.ListRuns(ctx, store.RunFilter{FlowRunID: flowRunID, Scope: b.scope})
	if err != nil {
		return err
	}
	kept, err := b.store.KeptRuns(ctx, flowRunID)
	if err != nil {
		return err
	}
	defer b.wakeKillLoop()
	defer b.sched.RefreshJobStatus(flowRunID)
	var killErrs []error
	for _, task := range rows {
		if store.IsTerminalTaskStatus(task.Status) || kept[task.ID] {
			continue
		}
		if err := b.requestTaskKill(task); err != nil {
			killErrs = append(killErrs, fmt.Errorf("request run %s kill: %w", task.ID, err))
		}
	}
	if err := errors.Join(killErrs...); err != nil {
		return err
	}
	b.sched.ClearPause(flowRunID)
	return nil
}

// ── Submit ────────────────────────────────────────────────────────────────

// FlowRunRoot is where a flow run's run directories go on this target.
func (b *SSHBackend) FlowRunRoot(ctx context.Context, proj *project.Config, flowRunID string) (string, error) {
	return b.backend.FlowRunRoot(ctx, proj, flowRunID, false)
}

// SubmitFlowRun prepares a flow run's new runs (directories, run.sh,
// submit.cmd, one store transaction) and hands them to this target's
// scheduler lane; the scheduler submission happens per run in
// remote.Launcher. Returns the runs queued.
func (b *SSHBackend) SubmitFlowRun(ctx context.Context, proj *project.Config, req remote.FlowRunRequest) (int, error) {
	b.admissionsInFlight.Add(1)
	defer b.admissionsInFlight.Add(-1)
	if b.scope.IsRetiring() {
		return 0, fmt.Errorf("target %s: %w — retry to reach the active configuration", b.targetName, ErrLaneRetired)
	}
	rows, err := b.backend.PrepareFlowRun(ctx, req, proj, remote.SubmitOpts{})
	if err != nil {
		return 0, err
	}
	tasks := make([]*scheduler.Task, len(rows))
	for i := range rows {
		t := TaskRowToSchedulerTask(&rows[i])
		t.GPUsNeeded = 1 // one submission slot; cluster GPUs live in the template
		tasks[i] = t
	}
	b.queue.PushBatch(tasks)
	return len(rows), nil
}

// SchedulerParamRefs are the params this target's submit_template reads.
func (b *SSHBackend) SchedulerParamRefs() []string {
	return config.HPCTemplateParamRefs(b.backend.Cfg.SubmitTemplate)
}

func (b *SSHBackend) PreviewFlowRun(ctx context.Context, proj *project.Config, req submitplan.Request) (PreviewResult, error) {
	text, plan, err := b.backend.PreviewFlowRun(ctx, req, proj)
	if err != nil {
		return PreviewResult{}, err
	}
	return PreviewResult{Target: b.targetName, Preview: text, Preflight: plan.Preflight, Plan: &plan}, nil
}

// ── Archive ───────────────────────────────────────────────────────────────

func (b *SSHBackend) ListArchivedFlowRuns(ctx context.Context) ([]FlowRunSummary, error) {
	frs, err := b.store.ListFlowRuns(ctx, store.FlowRunListOptions{Target: b.backend.Cfg.Name, Archived: "only"})
	if err != nil {
		return nil, err
	}
	return flowRunSummaries(ctx, b.store, frs)
}

func (b *SSHBackend) ArchiveFlowRun(ctx context.Context, flowRunID string) error {
	if err := b.backend.EnsureFresh(ctx, flowRunID, 0); err != nil {
		return fmt.Errorf("reconcile before archive: %w", err)
	}
	return b.store.ArchiveFlowRun(ctx, flowRunID)
}

func (b *SSHBackend) UnarchiveFlowRun(ctx context.Context, flowRunID string) error {
	return b.store.UnarchiveFlowRun(ctx, flowRunID)
}

// ── Project operations ────────────────────────────────────────────────────

func (b *SSHBackend) ListProjects(ctx context.Context) ([]ProjectSummary, error) {
	configs, err := b.reg.List(ctx)
	if err != nil {
		return nil, err
	}
	return b.configsToSummaries(ctx, configs)
}

// compile-time interface check
var _ Backend = (*SSHBackend)(nil)
