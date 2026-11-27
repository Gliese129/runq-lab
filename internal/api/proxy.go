package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/job"
	"github.com/gliese129/runq-lab/internal/logfile"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/tags"
	"github.com/gliese129/runq-lab/internal/workspace"
)

// proxySubmitTimeout is the client-side timeout for the submit RPC,
// which can be slow due to preflight checks.
const proxySubmitTimeout = 50 * time.Second

// proxyCheckpointCleanTimeout covers `clean --checkpoints`, which runs du
// over the selected jobs on their targets.
const proxyCheckpointCleanTimeout = 10 * time.Minute

// Proxy implements backend.Backend by forwarding every call to the client
// daemon's /api/v1/* surface over a unix-socket HTTP client (protocol spec
// §5). It is used by the CLI and any other out-of-process consumer.
type Proxy struct {
	client *Client
	// TargetFilter, when non-empty, scopes operations to a single target.
	// It is the CLI's resolved --target / $RUNQ_TARGET / .active-target —
	// the API layer itself is always explicit (D11), so the Proxy is where
	// the convenience layer turns into explicit paths/body fields.
	TargetFilter string
}

// NewProxy creates a Backend proxy connected to the daemon at
// socketPath. Equivalent to NewProxyFromClient(NewClient(socketPath)).
func NewProxy(socketPath string) *Proxy {
	return &Proxy{client: NewClient(socketPath)}
}

// NewProxyFromClient creates a Proxy from an existing Client.
func NewProxyFromClient(c *Client) *Proxy {
	return &Proxy{client: c}
}

// ── v1 wire types ───────────────────────────────────────────────────────

// APIError is a decoded v1 error envelope (spec §2). CLI code branches on
// Code only; Error is display text. Unwrap maps stable codes onto the
// backend sentinel errors so existing errors.Is call sites keep working.
type APIError struct {
	Status            int
	Code              string
	Message           string
	Details           string
	RetryAfterSeconds int
}

func (e *APIError) Error() string { return e.Message }

func (e *APIError) Unwrap() error {
	switch e.Code {
	case backend.CodeNotFound:
		return backend.ErrNotFound
	case backend.CodeNotSupported, backend.CodeNotImplemented:
		return backend.ErrNotSupported
	}
	return nil
}

// wireEnvelope mirrors the v1 list envelope (spec §2, D20).
type wireEnvelope[T any] struct {
	Items       []T    `json:"items"`
	Total       *int   `json:"total"`
	RefreshedAt *int64 `json:"refreshed_at"`
	Stale       *bool  `json:"stale"`
}

// getList fetches a v1 list endpoint and unwraps the envelope.
// (Free function: Go methods cannot have type parameters.)
func getList[T any](p *Proxy, ctx context.Context, path string) ([]T, error) {
	var env wireEnvelope[T]
	if err := p.do(ctx, "GET", path, nil, &env); err != nil {
		return nil, err
	}
	return env.Items, nil
}

// RefreshReceipt is the D22 refresh response — the wire type IS the
// backend type (one vocabulary, no translation layer; same move as
// LogPage = logfile.Page).
type RefreshReceipt = backend.RefreshReceipt

// ── System ──────────────────────────────────────────────────────────────

// Capabilities asks the daemon (config endpoint) instead of hardcoding:
// with mixed targets the truth is per-target. TargetFilter selects that
// target's caps; otherwise the default target's. Errors fall back to the
// legacy push-model defaults so display gating degrades instead of breaking.
func (p *Proxy) Capabilities() backend.Capabilities {
	var resp backend.ConfigResponse
	if err := p.do(context.Background(), "GET", "/api/v1/config", nil, &resp); err == nil {
		want := p.TargetFilter
		if want == "" {
			want = resp.DefaultTarget
		}
		for _, t := range resp.Targets {
			if t.Name == want {
				return t.Capabilities
			}
		}
		// A successful empty bootstrap is the unconfigured state, not a reason
		// to resurrect the legacy local-backend capability defaults.
		return backend.Capabilities{}
	}
	return backend.Capabilities{
		GPUMap:     true,
		LiveLog:    true,
		StateModel: "push",
		KillAsync:  false,
	}
}

// Health fetches the daemon's passive health summary (spec §5.1, D6).
func (p *Proxy) Health(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if err := p.do(ctx, "GET", "/api/v1/health", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ── Jobs ────────────────────────────────────────────────────────────────

// RefreshJob forces a TTL-bypassing refresh (guarded by the 5min floor
// server-side). The receipt is dropped here for Backend interface
// compliance; --fresh flows use RefreshJobReceipt.
func (p *Proxy) RefreshJob(ctx context.Context, jobID string) error {
	_, err := p.RefreshJobReceipt(ctx, jobID)
	return err
}

// RefreshJobReceipt is RefreshJob keeping the D22 receipt: the CLI's
// --fresh prints「x 秒前已刷新」when Refreshed is false.
func (p *Proxy) RefreshJobReceipt(ctx context.Context, jobID string) (*RefreshReceipt, error) {
	var receipt RefreshReceipt
	if err := p.do(ctx, "POST", "/api/v1/jobs/"+url.PathEscape(jobID)+"/refresh", nil, &receipt); err != nil {
		return nil, err
	}
	return &receipt, nil
}

// RefreshTarget force-refreshes every cache of one target (spec §5.2).
func (p *Proxy) RefreshTarget(ctx context.Context, name string) (*RefreshReceipt, error) {
	var receipt RefreshReceipt
	if err := p.do(ctx, "POST", "/api/v1/targets/"+url.PathEscape(name)+"/refresh", nil, &receipt); err != nil {
		return nil, err
	}
	return &receipt, nil
}

func (p *Proxy) ListJobs(ctx context.Context, projectScope string) ([]backend.JobSummary, error) {
	q := url.Values{}
	if projectScope != "" {
		q.Set("project", projectScope)
	}
	if p.TargetFilter != "" {
		q.Set("target", p.TargetFilter)
	}
	path := "/api/v1/jobs"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return getList[backend.JobSummary](p, ctx, path)
}

// ListArchivedJobs — v1 merged archived into GET /jobs?archived=true (D3).
func (p *Proxy) ListArchivedJobs(ctx context.Context) ([]backend.JobSummary, error) {
	q := url.Values{"archived": {"true"}}
	if p.TargetFilter != "" {
		q.Set("target", p.TargetFilter)
	}
	return getList[backend.JobSummary](p, ctx, "/api/v1/jobs?"+q.Encode())
}

// ListTasks — GET /tasks flat table (spec §5.5, D7): `runq ps <job_id>`.
func (p *Proxy) ListTasks(ctx context.Context, opts backend.TaskListOptions) ([]backend.TaskView, int, error) {
	q := url.Values{}
	if opts.JobID != "" {
		q.Set("job", opts.JobID)
	}
	if opts.Status != "" {
		q.Set("status", opts.Status)
	}
	target := opts.Target
	if target == "" {
		target = p.TargetFilter
	}
	if target != "" {
		q.Set("target", target)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
		q.Set("offset", strconv.Itoa(opts.Offset))
	}
	path := "/api/v1/tasks"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var env wireEnvelope[backend.TaskView]
	if err := p.do(ctx, "GET", path, nil, &env); err != nil {
		return nil, 0, err
	}
	total := len(env.Items)
	if env.Total != nil {
		total = *env.Total
	}
	return env.Items, total, nil
}

func (p *Proxy) PinVersion(ctx context.Context, jobRef, cell, taskID string) (string, error) {
	var out struct {
		Status string `json:"status"`
	}
	err := p.do(ctx, "PUT", "/api/v1/jobs/"+url.PathEscape(jobRef)+"/cells/"+url.PathEscape(cell)+"/pin", map[string]string{"task_id": taskID}, &out)
	return out.Status, err
}

func (p *Proxy) RenameJob(ctx context.Context, ref, newName string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := p.do(ctx, "POST", "/api/v1/jobs/"+url.PathEscape(ref)+"/rename", map[string]string{"new_name": newName}, &out)
	return out.ID, err
}

func (p *Proxy) ArchiveJob(ctx context.Context, jobID string) error {
	return p.do(ctx, "POST", "/api/v1/jobs/"+url.PathEscape(jobID)+"/archive", nil, nil)
}

func (p *Proxy) UnarchiveJob(ctx context.Context, jobID string) error {
	return p.do(ctx, "POST", "/api/v1/jobs/"+url.PathEscape(jobID)+"/unarchive", nil, nil)
}

func (p *Proxy) GetJob(ctx context.Context, jobID string) (*backend.JobDetail, error) {
	var detail backend.JobDetail
	if err := p.do(ctx, "GET", "/api/v1/jobs/"+url.PathEscape(jobID), nil, &detail); err != nil {
		return nil, err
	}
	if detail.Job.ID == "" {
		return nil, fmt.Errorf("job %q: %w", jobID, backend.ErrNotFound)
	}
	return &detail, nil
}

// CompareMetrics — GET /jobs/{id}/metrics?key= (D13 dual-mode, rows shape).
// Server-side on purpose: the daemon routes to the owning target and reads
// metrics through that target's FS.
func (p *Proxy) CompareMetrics(ctx context.Context, jobID, key string, desc bool) ([]backend.CompareRow, error) {
	q := url.Values{"key": {key}}
	if desc {
		q.Set("order", "desc")
	}
	var resp struct {
		Rows []backend.CompareRow `json:"rows"`
	}
	if err := p.do(ctx, "GET", "/api/v1/jobs/"+url.PathEscape(jobID)+"/metrics?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Rows, nil
}

// MetricKeys — GET /jobs/{id}/metrics without ?key= (discovery mode).
func (p *Proxy) MetricKeys(ctx context.Context, jobID string) ([]string, error) {
	var resp struct {
		Keys []string `json:"keys"`
	}
	if err := p.do(ctx, "GET", "/api/v1/jobs/"+url.PathEscape(jobID)+"/metrics", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Keys, nil
}

// ── GPU ─────────────────────────────────────────────────────────────────

// GPUStatus — GET /targets/{name}/gpus (spec §5.2/§7.2). v1 has no
// aggregated GPU endpoint: the target is explicit. TargetFilter wins;
// otherwise the daemon's default target is resolved via /config.
func (p *Proxy) GPUStatus(ctx context.Context) ([]backend.GPUSlot, error) {
	name := p.TargetFilter
	if name == "" {
		var cfg backend.ConfigResponse
		if err := p.do(ctx, "GET", "/api/v1/config", nil, &cfg); err != nil {
			return nil, err
		}
		name = cfg.DefaultTarget
	}
	if name == "" {
		return nil, fmt.Errorf("%w; add one before requesting GPU status", backend.ErrNoTargetConfigured)
	}
	return getList[backend.GPUSlot](p, ctx, "/api/v1/targets/"+url.PathEscape(name)+"/gpus")
}

// GPUStatusByTarget is the CLI's aggregate view: fan out
// /targets/{name}/gpus across all configured targets → {target: GPUSlot[]}.
// The API itself stays per-target (D11) — aggregation is a CLIENT
// presentation concern. TargetFilter narrows to that single target. An
// unreachable target contributes an empty entry instead of failing the
// whole view.
func (p *Proxy) GPUStatusByTarget(ctx context.Context) (map[string][]backend.GPUSlot, error) {
	var names []string
	if p.TargetFilter != "" {
		names = []string{p.TargetFilter}
	} else {
		var cfg backend.ConfigResponse
		if err := p.do(ctx, "GET", "/api/v1/config", nil, &cfg); err != nil {
			return nil, err
		}
		for _, t := range cfg.Targets {
			names = append(names, t.Name)
		}
	}
	out := make(map[string][]backend.GPUSlot, len(names))
	for _, name := range names {
		gpus, err := getList[backend.GPUSlot](p, ctx, "/api/v1/targets/"+url.PathEscape(name)+"/gpus")
		if err != nil {
			out[name] = []backend.GPUSlot{} // 单 target 不可达不拖垮整视图
			continue
		}
		out[name] = gpus
	}
	return out, nil
}

// MachineGPUStatus is the PLUMBING view: THIS machine's GPUs from runqd's
// executor lane (spec §9). Used by `runq gpu --json` (the runq preset's
// gpu_template) over the versioned machine protocol.
func (p *Proxy) MachineGPUStatus(ctx context.Context) ([]backend.GPUSlot, error) {
	type enrichedGPU struct {
		Index    int    `json:"index"`
		Name     string `json:"name"`
		MemTotal int    `json:"mem_total"`
		MemFree  int    `json:"mem_free"`
		UtilPct  int    `json:"util_pct"`
		TaskID   string `json:"task_id"`
		JobID    string `json:"job_id"`
	}
	var gpus []enrichedGPU
	if err := p.do(ctx, "GET", "/api/v1/resources/gpus", nil, &gpus); err != nil {
		return nil, err
	}
	out := make([]backend.GPUSlot, 0, len(gpus))
	for _, gpu := range gpus {
		out = append(out, backend.GPUSlot{
			Index:       gpu.Index,
			Name:        gpu.Name,
			MemTotalMB:  gpu.MemTotal,
			MemUsedMB:   gpu.MemTotal - gpu.MemFree,
			UtilPercent: gpu.UtilPct,
			TaskID:      gpu.TaskID,
			JobID:       gpu.JobID,
		})
	}
	return out, nil
}

// ── Tasks ───────────────────────────────────────────────────────────────

func (p *Proxy) GetTask(ctx context.Context, taskID string) (*backend.TaskView, error) {
	var view backend.TaskView
	if err := p.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID), nil, &view); err != nil {
		return nil, err
	}
	return &view, nil
}

// TaskMetrics is server-side: the daemon reads ingested metrics via the
// owning lane (SQL). afterTS > 0 → ?after= incremental pull (spec §8.1.4).
func (p *Proxy) TaskMetrics(ctx context.Context, taskID string, afterTS int64) ([]backend.MetricPoint, error) {
	path := "/api/v1/tasks/" + url.PathEscape(taskID) + "/metrics"
	if afterTS > 0 {
		path += "?after=" + strconv.FormatInt(afterTS, 10)
	}
	var resp struct {
		Points []backend.MetricPoint `json:"points"`
	}
	if err := p.do(ctx, "GET", path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Points, nil
}

// TaskMetricBuckets — GET /tasks/{id}/metrics?key=&buckets=&from=&to= →
// {buckets, source} (spec §6.4 bucket-mode chart).
func (p *Proxy) TaskMetricBuckets(ctx context.Context, taskID, key string, fromTS, toTS int64, maxBuckets int) ([]workspace.PyramidBucket, string, error) {
	q := url.Values{"key": {key}}
	if maxBuckets > 0 {
		q.Set("buckets", strconv.Itoa(maxBuckets))
	}
	if fromTS != 0 {
		q.Set("from", strconv.FormatInt(fromTS, 10))
	}
	if toTS != 0 {
		q.Set("to", strconv.FormatInt(toTS, 10))
	}
	var resp struct {
		Buckets []workspace.PyramidBucket `json:"buckets"`
		Source  string                    `json:"source"`
	}
	if err := p.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID)+"/metrics?"+q.Encode(), nil, &resp); err != nil {
		return nil, "", err
	}
	return resp.Buckets, resp.Source, nil
}

// ── Task logs (RQ-44) ───────────────────────────────────────────────────

// TaskLogRead — GET /tasks/{id}/log?offset=&lines= → LogPage.
func (p *Proxy) TaskLogRead(ctx context.Context, taskID string, offset int64, maxLines int) (*backend.LogPage, error) {
	q := url.Values{
		"offset": {strconv.FormatInt(offset, 10)},
		"lines":  {strconv.Itoa(maxLines)},
	}
	var page backend.LogPage
	if err := p.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID)+"/log?"+q.Encode(), nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// TaskLogTail — same endpoint WITHOUT offset (handler: absent = tail).
func (p *Proxy) TaskLogTail(ctx context.Context, taskID string, maxLines int) (*backend.LogPage, error) {
	q := url.Values{"lines": {strconv.Itoa(maxLines)}}
	var page backend.LogPage
	if err := p.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID)+"/log?"+q.Encode(), nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// TaskLogPage — GET /tasks/{id}/log with the v2 byte-budget params
// (max_bytes priority over lines; tail=1; count_lines=1).
func (p *Proxy) TaskLogPage(ctx context.Context, taskID string, req logfile.PageRequest) (*backend.LogPage, error) {
	q := url.Values{"max_bytes": {strconv.FormatInt(req.MaxBytes, 10)}}
	if req.Tail {
		q.Set("tail", "1")
	} else {
		q.Set("offset", strconv.FormatInt(req.Offset, 10))
	}
	if req.CountLines {
		q.Set("count_lines", "1")
	}
	var page backend.LogPage
	if err := p.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID)+"/log?"+q.Encode(), nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// TaskLogFollow: the CLI streams via SSE directly (logs -f consumes
// /tasks/{id}/log/stream — see cli logs command); a blocking pull
// iterator over a unix-socket HTTP hop would just be a worse SSE.
// Interface compliance only.
func (p *Proxy) TaskLogFollow(ctx context.Context, taskID string, offset int64) (backend.LogFollower, error) {
	return nil, fmt.Errorf("task log follow: use the SSE stream endpoint: %w", backend.ErrNotSupported)
}

// TaskLogGrep — GET /tasks/{id}/log/grep?pattern=&tail= (last matches of one
// task log, grepped on the owning target).
func (p *Proxy) TaskLogGrep(ctx context.Context, taskID, pattern string, tail int) ([]backend.LogMatch, error) {
	q := url.Values{"pattern": {pattern}, "tail": {strconv.Itoa(tail)}}
	var resp struct {
		Matches []backend.LogMatch `json:"matches"`
	}
	if err := p.do(ctx, "GET", "/api/v1/tasks/"+url.PathEscape(taskID)+"/log/grep?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Matches, nil
}

// JobLogSearch — GET /jobs/{id}/log/search?q= (capability: log_search).
func (p *Proxy) JobLogSearch(ctx context.Context, jobID, query string) ([]backend.LogMatch, error) {
	q := url.Values{"q": {query}}
	var resp struct {
		Matches []struct {
			TaskID string `json:"task_id"`
			LineNo int    `json:"line_no"`
			Text   string `json:"text"`
		} `json:"matches"`
	}
	if err := p.do(ctx, "GET", "/api/v1/jobs/"+url.PathEscape(jobID)+"/log/search?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	out := make([]backend.LogMatch, 0, len(resp.Matches))
	for _, m := range resp.Matches {
		out = append(out, backend.LogMatch{TaskID: m.TaskID, Line: m.LineNo, Text: m.Text})
	}
	return out, nil
}

// JobActivity — GET /jobs/{id}/activity (RQ2-1 §1): the daemon
// decimates on the owning side; the proxy just relays the JSON.
func (p *Proxy) JobActivity(ctx context.Context, jobID string) (*backend.JobActivity, error) {
	var out backend.JobActivity
	if err := p.do(ctx, "GET", "/api/v1/jobs/"+url.PathEscape(jobID)+"/activity", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// JobResults — GET /jobs/{id}/results (RQ2-1 §A): the daemon assembles
// the columnar wire from its store; the proxy just relays the JSON.
func (p *Proxy) JobResults(ctx context.Context, jobID string) (*backend.JobResults, error) {
	var out backend.JobResults
	if err := p.do(ctx, "GET", "/api/v1/jobs/"+url.PathEscape(jobID)+"/results", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Actions ─────────────────────────────────────────────────────────────

func (p *Proxy) KillTask(ctx context.Context, taskID string) error {
	return p.do(ctx, "POST", "/api/v1/tasks/"+url.PathEscape(taskID)+"/kill", nil, nil)
}

func (p *Proxy) KillJob(ctx context.Context, jobID string) error {
	return p.do(ctx, "POST", "/api/v1/jobs/"+url.PathEscape(jobID)+"/kill", nil, nil)
}

// KillJobOnTarget kills only the experiment's versions on target; the
// service refuses (409) when it has none there. TargetFilter is a query
// scope and never narrows a kill by itself — callers pass the target.
func (p *Proxy) KillJobOnTarget(ctx context.Context, jobID, target string) error {
	path := "/api/v1/jobs/" + url.PathEscape(jobID) + "/kill"
	if target != "" {
		path += "?" + url.Values{"target": {target}}.Encode()
	}
	return p.do(ctx, "POST", path, nil, nil)
}

// ── Submit: only through a draft (POST /drafts, /drafts/{id}/submit) ──

// errDraftOnly: the service takes jobs from drafts only; the CLI never
// calls these (they keep Proxy a backend.Backend).
var errDraftOnly = errors.New("submit through a draft: runq draft job.yaml, then runq submit dr…")

func (p *Proxy) SubmitJob(context.Context, job.JobConfig, backend.SubmitOptions) (string, int, error) {
	return "", 0, errDraftOnly
}

func (p *Proxy) PreviewSubmit(context.Context, job.JobConfig) (backend.PreviewResult, error) {
	return backend.PreviewResult{}, errDraftOnly
}

// ── Projects ────────────────────────────────────────────────────────────

func (p *Proxy) CreateProject(ctx context.Context, cfg project.Config) error {
	return p.do(ctx, "POST", "/api/v1/projects", cfg, nil)
}

func (p *Proxy) UpdateProject(ctx context.Context, cfg project.Config) error {
	return p.do(ctx, "PUT", "/api/v1/projects/"+url.PathEscape(cfg.ProjectName), cfg, nil)
}

func (p *Proxy) RenameProject(ctx context.Context, oldName, newName string) error {
	return p.do(ctx, "POST", "/api/v1/projects/"+url.PathEscape(oldName)+"/rename", map[string]string{
		"new_name": newName,
	}, nil)
}

func (p *Proxy) ArchiveProject(ctx context.Context, name string) error {
	return p.do(ctx, "POST", "/api/v1/projects/"+url.PathEscape(name)+"/archive", nil, nil)
}

func (p *Proxy) UnarchiveProject(ctx context.Context, name string) error {
	return p.do(ctx, "POST", "/api/v1/projects/"+url.PathEscape(name)+"/unarchive", nil, nil)
}

func (p *Proxy) GetProject(ctx context.Context, name string) (*project.Config, error) {
	var cfg project.Config
	if err := p.do(ctx, "GET", "/api/v1/projects/"+url.PathEscape(name), nil, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// ListProjects forwards the daemon's server-assembled summaries verbatim.
func (p *Proxy) ListProjects(ctx context.Context) ([]backend.ProjectSummary, error) {
	return getList[backend.ProjectSummary](p, ctx, "/api/v1/projects")
}

// MatchProjects — GET /projects?dir= (absorbed /projects/match, D3). The
// server now returns summaries directly; no client-side re-join needed.
func (p *Proxy) MatchProjects(ctx context.Context, dir string) ([]backend.ProjectSummary, error) {
	return getList[backend.ProjectSummary](p, ctx, "/api/v1/projects?dir="+url.QueryEscape(dir))
}

// ── System actions ──────────────────────────────────────────────────────

func (p *Proxy) Clean(ctx context.Context, opts backend.CleanOptions) (*backend.CleanResult, error) {
	// Pipe the target filter from CLI → daemon so clean is scoped correctly.
	if opts.Target == "" {
		opts.Target = p.TargetFilter
	}
	var result backend.CleanResult
	var timeout time.Duration // default client timeout
	if opts.Checkpoints {
		timeout = proxyCheckpointCleanTimeout
	}
	if err := p.doWithTimeout(ctx, "POST", "/api/v1/clean", opts, &result, timeout); err != nil {
		return nil, err
	}
	return &result, nil
}

// ── HTTP helpers ────────────────────────────────────────────────────────

func (p *Proxy) do(ctx context.Context, method, path string, body any, out any) error {
	return p.doWithTimeout(ctx, method, path, body, out, 0)
}

func (p *Proxy) doWithTimeout(ctx context.Context, method, path string, body any, out any, timeout time.Duration) error {
	var resp *http.Response
	var err error
	if timeout > 0 {
		resp, err = p.client.DoWithTimeout(ctx, method, path, body, timeout)
	} else {
		resp, err = p.client.Do(ctx, method, path, body)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		apiErr := &APIError{Status: resp.StatusCode}
		var wire backend.ErrorResponse
		_ = json.NewDecoder(resp.Body).Decode(&wire)
		apiErr.Code = wire.Code
		apiErr.Message = wire.Error
		apiErr.Details = wire.Details
		apiErr.RetryAfterSeconds = wire.RetryAfterSeconds
		if apiErr.Message == "" {
			apiErr.Message = resp.Status
		}
		return apiErr
	}
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	if raw, ok := out.(*[]byte); ok { // non-JSON bodies (text/yaml export)
		*raw, err = io.ReadAll(resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ── Sections (rc6) ──

func (p *Proxy) ListSections(ctx context.Context, ref string) ([]store.Section, error) {
	var out struct {
		Sections []store.Section `json:"sections"`
	}
	err := p.do(ctx, "GET", "/api/v1/projects/"+url.PathEscape(ref)+"/sections", nil, &out)
	return out.Sections, err
}

func (p *Proxy) CreateSection(ctx context.Context, ref, name string) (*store.Section, error) {
	var out store.Section
	err := p.do(ctx, "POST", "/api/v1/projects/"+url.PathEscape(ref)+"/sections", map[string]string{"name": name}, &out)
	return &out, err
}

func (p *Proxy) RemoveSection(ctx context.Context, ref, name string) (int, error) {
	var out struct {
		Unsorted int `json:"unsorted"`
	}
	err := p.do(ctx, "DELETE", "/api/v1/projects/"+url.PathEscape(ref)+"/sections/"+url.PathEscape(name), nil, &out)
	return out.Unsorted, err
}

func (p *Proxy) AddSectionRule(ctx context.Context, ref, section, kind, pattern string) (*store.SectionRule, error) {
	var out store.SectionRule
	err := p.do(ctx, "POST", "/api/v1/projects/"+url.PathEscape(ref)+"/section-rules",
		map[string]string{"section": section, "kind": kind, "pattern": pattern}, &out)
	return &out, err
}

func (p *Proxy) RemoveSectionRule(ctx context.Context, ref string, ruleID int64) error {
	return p.do(ctx, "DELETE", fmt.Sprintf("/api/v1/projects/%s/section-rules/%d", url.PathEscape(ref), ruleID), nil, nil)
}

func (p *Proxy) SortSections(ctx context.Context, ref string) (int, error) {
	var out struct {
		Moved int `json:"moved"`
	}
	err := p.do(ctx, "POST", "/api/v1/projects/"+url.PathEscape(ref)+"/sections/sort", nil, &out)
	return out.Moved, err
}

func (p *Proxy) MoveJob(ctx context.Context, jobRef, section string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := p.do(ctx, "POST", "/api/v1/jobs/"+url.PathEscape(jobRef)+"/section", map[string]string{"section": section}, &out)
	return out.ID, err
}

func (p *Proxy) MoveView(ctx context.Context, projectRef, view, section string) (string, error) {
	var out struct {
		Project string `json:"project"`
	}
	err := p.do(ctx, "POST", "/api/v1/views/"+url.PathEscape(view)+"/section", map[string]string{"project": projectRef, "section": section}, &out)
	return out.Project, err
}

func (p *Proxy) SetJobTags(ctx context.Context, ref string, list []string) (string, []string, error) {
	var out struct {
		ID   string   `json:"id"`
		Tags []string `json:"tags"`
	}
	err := p.do(ctx, "PUT", "/api/v1/jobs/"+url.PathEscape(ref)+"/tags", map[string]any{"tags": nonNilTags(list)}, &out)
	return out.ID, out.Tags, err
}

func (p *Proxy) SetViewTags(ctx context.Context, projectRef, view string, list []string) (string, []string, error) {
	var out struct {
		Project string   `json:"project"`
		Tags    []string `json:"tags"`
	}
	err := p.do(ctx, "PUT", "/api/v1/views/"+url.PathEscape(view)+"/tags", map[string]any{"project": projectRef, "tags": nonNilTags(list)}, &out)
	return out.Project, out.Tags, err
}

func (p *Proxy) ProjectTags(ctx context.Context, projectRef string) (string, []tags.Count, error) {
	var out struct {
		Project string       `json:"project"`
		Tags    []tags.Count `json:"tags"`
	}
	err := p.do(ctx, "GET", "/api/v1/projects/"+url.PathEscape(projectRef)+"/tags", nil, &out)
	return out.Project, out.Tags, err
}

func nonNilTags(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func (p *Proxy) ExportJob(ctx context.Context, ref string) ([]byte, error) {
	var out []byte
	err := p.do(ctx, "GET", "/api/v1/jobs/"+url.PathEscape(ref)+"/export", nil, &out)
	return out, err
}

// ── Drafts (rc6) ──

func (p *Proxy) CreateDraft(ctx context.Context, req backend.DraftRequest) (*backend.DraftResult, error) {
	var out backend.DraftResult
	err := p.do(ctx, "POST", "/api/v1/drafts", req, &out)
	return &out, err
}

func (p *Proxy) ListDrafts(ctx context.Context, project string) ([]backend.DraftView, error) {
	var out struct {
		Drafts []backend.DraftView `json:"drafts"`
	}
	path := "/api/v1/drafts"
	if project != "" {
		path += "?project=" + url.QueryEscape(project)
	}
	err := p.do(ctx, "GET", path, nil, &out)
	return out.Drafts, err
}

func (p *Proxy) GetDraft(ctx context.Context, ref string) (*backend.DraftResult, error) {
	var out backend.DraftResult
	err := p.do(ctx, "GET", "/api/v1/drafts/"+url.PathEscape(ref), nil, &out)
	return &out, err
}

func (p *Proxy) DraftYAML(ctx context.Context, ref string) ([]byte, error) {
	var out []byte
	err := p.do(ctx, "GET", "/api/v1/drafts/"+url.PathEscape(ref)+"?format=yaml", nil, &out)
	return out, err
}

func (p *Proxy) EditDraft(ctx context.Context, ref, yamlText string) (*backend.DraftResult, error) {
	var out backend.DraftResult
	err := p.do(ctx, "PUT", "/api/v1/drafts/"+url.PathEscape(ref), map[string]string{"yaml": yamlText}, &out)
	return &out, err
}

func (p *Proxy) SubmitDraft(ctx context.Context, ref string, opts backend.DraftSubmitOptions) (*backend.DraftSubmitResult, error) {
	var out backend.DraftSubmitResult
	err := p.doWithTimeout(ctx, "POST", "/api/v1/drafts/"+url.PathEscape(ref)+"/submit", opts, &out, proxySubmitTimeout)
	return &out, err
}

func (p *Proxy) DiscardDraft(ctx context.Context, ref string) error {
	return p.do(ctx, "DELETE", "/api/v1/drafts/"+url.PathEscape(ref), nil, nil)
}

func (p *Proxy) ExpireDraft(ctx context.Context, ref, keep string) (*backend.DraftView, error) {
	var out backend.DraftView
	err := p.do(ctx, "PUT", "/api/v1/drafts/"+url.PathEscape(ref)+"/expiry", map[string]string{"keep": keep}, &out)
	return &out, err
}

var (
	_ backend.Drafter       = (*Proxy)(nil)
	_ backend.JobExporter   = (*Proxy)(nil)
	_ backend.Sectioner     = (*Proxy)(nil)
	_ backend.JobRenamer    = (*Proxy)(nil)
	_ backend.VersionPinner = (*Proxy)(nil)
)
