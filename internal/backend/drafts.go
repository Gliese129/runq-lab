package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gliese129/runq-lab/internal/job"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/remote"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/gliese129/runq-lab/internal/tags"
	"github.com/gliese129/runq-lab/internal/utils"
	"gopkg.in/yaml.v3"
)

// Drafts (rc6): `runq draft job.yaml` plans and validates without side
// effects (no sync, no scheduler, no repo writes; preflight runs and only
// warns) and keeps
// the plan server-side as dr…; `runq submit dr…` freezes it into a job.
// Humans and agents edit the same draft (rev-checked).

// Drafter is the draft service; the CLI reaches it through the proxy.
type Drafter interface {
	CreateDraft(ctx context.Context, req DraftRequest) (*DraftResult, error)
	ListDrafts(ctx context.Context, project string) ([]DraftView, error)
	GetDraft(ctx context.Context, ref string) (*DraftResult, error)
	DraftYAML(ctx context.Context, ref string) ([]byte, error)
	EditDraft(ctx context.Context, ref, yamlText string) (*DraftResult, error)
	SubmitDraft(ctx context.Context, ref string, opts DraftSubmitOptions) (*DraftSubmitResult, error)
	DiscardDraft(ctx context.Context, ref string) error
	// ExpireDraft sets when an open draft is discarded: keep is a duration
	// from now ("12h", "3d") or "never".
	ExpireDraft(ctx context.Context, ref, keep string) (*DraftView, error)
}

type DraftRequest struct {
	JobYAML    string `json:"job_yaml"`
	SourcePath string `json:"source_path,omitempty"`
	Project    string `json:"project,omitempty"` // overrides job.yaml project:
	Section    string `json:"section,omitempty"` // overrides job.yaml section:
	Name       string `json:"name,omitempty"`    // overrides job.yaml name:
	Target     string `json:"target,omitempty"`  // -t
	// Into makes the draft an append to that job (id or unique prefix);
	// Rerun names succeeded cells to run again. RetiredRerunFailed is the
	// old rerun_failed, refused with a pointer to the new default.
	Into               string   `json:"into,omitempty"`
	Rerun              []string `json:"rerun,omitempty"`
	RetiredRerunFailed bool     `json:"rerun_failed,omitempty"`
}

// DraftSubmitOptions: Rev > 0 must match the draft's rev; Into and Rerun
// set (or confirm) the draft's append. (A pre-rc6 client's no_preflight is
// ignored: preflight only warns.)
type DraftSubmitOptions struct {
	Rev                int      `json:"rev,omitempty"`
	Into               string   `json:"into,omitempty"`
	Rerun              []string `json:"rerun,omitempty"`
	RetiredRerunFailed bool     `json:"rerun_failed,omitempty"`
}

type DraftView struct {
	ID          string   `json:"id"`
	Project     string   `json:"project"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Note        string   `json:"note,omitempty"`
	Section     string   `json:"section,omitempty"`
	Target      string   `json:"target"`
	Into        string   `json:"into,omitempty"`
	Rerun       []string `json:"rerun,omitempty"`
	Rows        int      `json:"rows"`
	NeedsCode   int      `json:"needs_code"`
	Rev         int      `json:"rev"`
	Edited      bool     `json:"edited"`
	Status      string   `json:"status"`
	JobID       string   `json:"job_id,omitempty"`
	SourcePath  string   `json:"source_path,omitempty"`
	CreatedAt   int64    `json:"created_at"`
	UpdatedAt   int64    `json:"updated_at"`
	// ExpiresAt is when an open draft is discarded (unix seconds); 0 = kept
	// until discarded or submitted.
	ExpiresAt int64 `json:"expires_at"`
}

type DraftResult struct {
	Draft DraftView `json:"draft"`
	Table string    `json:"table"` // plan table (run × varying params)
	// Plan is the same table as a model (the dashboard draws it).
	Plan     job.PlanModel `json:"plan"`
	Rows     []job.Row     `json:"rows"` // the same plan, structured (dashboard)
	Baseline string        `json:"baseline"`
	Preview  string        `json:"preview,omitempty"` // full rendered preview (create/edit, GetDraftPreview)
	// YAML is the editable form (`runq show dr… --yaml`) of this same rev,
	// so a page never pairs a table with another rev's text.
	YAML     string   `json:"yaml"`
	Warnings []string `json:"warnings,omitempty"`
	// Preflight is every check's result for this plan (warnings only, never
	// blocking).
	Preflight []preflight.CheckResult `json:"preflight,omitempty"`
	// Append is set for a draft with into: what each row would do now.
	Append *job.AppendSummary `json:"append,omitempty"`
}

type DraftSubmitResult struct {
	JobID            string `json:"job_id"`
	TotalTasks       int    `json:"total_tasks"`
	DraftID          string `json:"draft_id"`
	AlreadySubmitted bool   `json:"already_submitted,omitempty"`
	// Append is set when the draft was appended to an existing job.
	Append *job.AppendSummary `json:"append,omitempty"`
	// PreflightWarnings are the submit's preflight warnings (it went
	// through anyway).
	PreflightWarnings []preflight.CheckResult `json:"preflight_warnings,omitempty"`
}

var draftLocks sync.Map // draft id → *sync.Mutex: submit, edit and discard take turns

// lockDraft serializes the writes to one draft, so a submit never freezes
// a rev an edit replaced underneath it.
func lockDraft(id string) func() {
	mu, _ := draftLocks.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

func (m *MultiBackend) CreateDraft(ctx context.Context, req DraftRequest) (*DraftResult, error) {
	cfg, warns, err := parseDraftYAML(req.JobYAML)
	if err != nil {
		return nil, err
	}
	if req.Project != "" {
		cfg.Project = req.Project
	}
	if req.Section != "" {
		cfg.Section = req.Section
	}
	if req.Name != "" {
		cfg.Name = req.Name
	}
	if req.Into != "" {
		cfg.Into = req.Into
	}
	cfg.Rerun = job.MergeNames(cfg.Rerun, req.Rerun)
	cfg.RetiredRerunFailed = cfg.RetiredRerunFailed || req.RetiredRerunFailed
	if strings.TrimSpace(cfg.Project) == "" && cfg.Into == "" {
		return nil, fmt.Errorf("draft needs an explicit project: set project: in the job file or pass -p <project>")
	}
	cfg.SourcePath = req.SourcePath
	out, frozen, err := m.planDraft(ctx, cfg, req.Target)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(frozen)
	sum := sha256.Sum256([]byte(req.JobYAML))
	row := &store.DraftRow{Project: frozen.Project, Target: out.Target, ConfigJSON: string(raw),
		SourcePath: req.SourcePath, SourceSHA: hex.EncodeToString(sum[:])}
	if err := m.store.CreateDraft(ctx, row); err != nil {
		return nil, err
	}
	res, err := m.draftResult(ctx, row)
	if err != nil {
		return nil, err
	}
	if out.Append != nil {
		res.Append = out.Append
	}
	res.Preview, res.Warnings, res.Preflight = out.Preview, append(warns, m.planWarnings(ctx, frozen, res.Append)...), out.Preflight.Results
	return res, nil
}

// planDraft validates cfg exactly as submit would (target, section, rows,
// templates, choices, types; preflight warns) without side effects, and returns
// the frozen form: the resolved target, every row explicit under tasks:,
// sweep and fixed_params folded in.
func (m *MultiBackend) planDraft(ctx context.Context, cfg job.JobConfig, target string) (PreviewResult, job.JobConfig, error) {
	if len(m.snapshot()) == 0 { // nothing could run it: say what to do first
		return PreviewResult{}, job.JobConfig{}, noTargetConfiguredError()
	}
	if err := cfg.CheckAppendFields(); err != nil {
		return PreviewResult{}, job.JobConfig{}, err
	}
	if cfg.Into != "" {
		if _, err := m.resolveInto(ctx, &cfg, target); err != nil {
			return PreviewResult{}, job.JobConfig{}, err
		}
	}
	name, err := m.registry.Resolve(ctx, cfg.Project)
	if err != nil {
		return PreviewResult{}, job.JobConfig{}, err
	}
	cfg.Project = name
	out, err := m.PreviewSubmitForTarget(ctx, target, cfg)
	if err != nil {
		return PreviewResult{}, job.JobConfig{}, err
	}
	// The draft freezes the plan the preview built: its resolved target,
	// and its rows named as that plan names them (scheduler params are not
	// part of a cell's name).
	var sched, infra map[string]bool
	if out.Plan != nil {
		sched, infra = map[string]bool{}, map[string]bool{}
		for _, n := range out.Plan.SchedulerParams {
			sched[n] = true
		}
		for _, n := range out.Plan.InfraParams {
			infra[n] = true
		}
	} else {
		sched, infra = m.schedulerParams(ctx, cfg.Project, out.Target), m.infraParams(ctx, cfg.Project)
	}
	rows, err := job.PlanRows(&cfg, job.CommandRules{Exclude: sched, Infra: infra}.NotCell())
	if err != nil {
		return PreviewResult{}, job.JobConfig{}, err
	}
	frozen := cfg
	frozen.Target = out.Target
	frozen.Sweep, frozen.FixedParams, frozen.Tasks = nil, nil, make([]job.TaskRow, len(rows))
	for i, r := range rows {
		frozen.Tasks[i] = job.TaskRow{Run: r.Run, NeedsCode: r.NeedsCode, Params: r.Params}
	}
	if frozen.Baseline == "" && len(rows) > 0 {
		frozen.Baseline = rows[0].Run
	}
	frozen.Draft, frozen.Rev, frozen.FromJob, frozen.SectionID = "", 0, "", ""
	return out, frozen, nil
}

func parseDraftYAML(text string) (job.JobConfig, []string, error) {
	var cfg job.JobConfig
	if err := yaml.Unmarshal([]byte(text), &cfg); err != nil {
		return cfg, nil, fmt.Errorf("parse job yaml: %w", err)
	}
	t, err := tags.Normalize(cfg.Tags)
	if err != nil {
		return cfg, nil, err
	}
	cfg.Tags = t
	warns := cfg.NormalizeLegacy()
	if cfg.Into != "" && len(cfg.Tags) > 0 {
		warns = append(warns, `"tags:" in an --into draft is ignored: the experiment keeps its tags (change them with runq tag <ex…> <tag…>)`)
	}
	return cfg, warns, nil
}

func (m *MultiBackend) draftResult(ctx context.Context, d *store.DraftRow) (*DraftResult, error) {
	if d.Project == "" {
		if fresh, err := m.store.GetDraft(ctx, d.ID); err == nil {
			d = fresh
		}
	}
	var cfg job.JobConfig
	if err := json.Unmarshal([]byte(d.ConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("draft %s: %w", d.ID, err)
	}
	rows, err := job.Rows(&cfg)
	if err != nil {
		return nil, err
	}
	view := draftView(d, cfg, rows)
	var order []string
	if proj, err := m.registry.GetCached(ctx, d.Project); err == nil {
		for _, p := range proj.Params {
			order = append(order, p.Name)
		}
	}
	text, err := m.draftYAML(ctx, d, cfg, rows)
	if err != nil {
		return nil, err
	}
	infra := m.infraParams(ctx, d.Project)
	plan := job.BuildPlan(rows, cfg.Baseline, order, job.CommandRules{Exclude: m.schedulerParams(ctx, d.Project, d.Target), Infra: infra}.NotCell())
	plan.MarkInfra(infra)
	res := &DraftResult{Draft: view, Table: job.RenderPlan(plan), Plan: plan, Rows: rows, YAML: string(text)}
	if len(rows) > 0 {
		res.Baseline = rows[job.BaselineIndex(rows, cfg.Baseline)].Run
	}
	if cfg.Into != "" && d.Status == "open" {
		if s, err := m.storedAppendSummary(ctx, cfg, rows, d.Target); err == nil {
			res.Append = s
		}
	}
	return res, nil
}

func draftView(d *store.DraftRow, cfg job.JobConfig, rows []job.Row) DraftView {
	v := DraftView{ID: d.ID, Project: d.Project, Name: cfg.Name, Description: cfg.Description, Note: cfg.Note, Section: cfg.Section,
		Target: d.Target, Into: cfg.Into, Rerun: cfg.Rerun, Rows: len(rows), Rev: d.Rev, Edited: d.Rev > 1, Status: d.Status, JobID: d.JobID,
		SourcePath: d.SourcePath, CreatedAt: d.CreatedAt.Unix(), UpdatedAt: d.UpdatedAt.Unix()}
	if d.Status == "open" && !d.ExpiresAt.IsZero() {
		v.ExpiresAt = d.ExpiresAt.Unix()
	}
	for _, r := range rows {
		if len(r.NeedsCode) > 0 {
			v.NeedsCode++
		}
	}
	return v
}

func (m *MultiBackend) ListDrafts(ctx context.Context, project string) ([]DraftView, error) {
	if project != "" {
		name, err := m.registry.Resolve(ctx, project)
		if err != nil {
			return nil, err
		}
		project = name
	}
	list, err := m.store.ListDrafts(ctx, project)
	if err != nil {
		return nil, err
	}
	out := make([]DraftView, 0, len(list))
	for i := range list {
		var cfg job.JobConfig
		_ = json.Unmarshal([]byte(list[i].ConfigJSON), &cfg)
		out = append(out, draftView(&list[i], cfg, rowsOrNil(&cfg)))
	}
	return out, nil
}

func rowsOrNil(cfg *job.JobConfig) []job.Row {
	rows, _ := job.Rows(cfg)
	return rows
}

func (m *MultiBackend) GetDraft(ctx context.Context, ref string) (*DraftResult, error) {
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return nil, err
	}
	return m.draftResult(ctx, d)
}

// GetDraftPreview is GetDraft plus the plan's full preview and preflight,
// re-planned now (side-effect free) — what the draft page opens with. An
// open draft only: a submitted one is history.
func (m *MultiBackend) GetDraftPreview(ctx context.Context, ref string) (*DraftResult, error) {
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return nil, err
	}
	res, err := m.draftResult(ctx, d)
	if err != nil || d.Status != "open" {
		return res, err
	}
	var cfg job.JobConfig
	if err := json.Unmarshal([]byte(d.ConfigJSON), &cfg); err != nil {
		return nil, err
	}
	out, _, err := m.planDraft(ctx, cfg, d.Target)
	if err != nil { // the plan no longer validates (project or target changed)
		res.Warnings = append(res.Warnings, "the plan does not validate now: "+err.Error())
		return res, nil
	}
	res.Preview, res.Preflight = out.Preview, out.Preflight.Results
	return res, nil
}

// DraftYAML is the draft's editable form: the export layout headed by
// draft/rev, so `runq draft edit -f` knows what it edits.
func (m *MultiBackend) DraftYAML(ctx context.Context, ref string) ([]byte, error) {
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return nil, err
	}
	var cfg job.JobConfig
	if err := json.Unmarshal([]byte(d.ConfigJSON), &cfg); err != nil {
		return nil, err
	}
	rows, err := job.Rows(&cfg)
	if err != nil {
		return nil, err
	}
	return m.draftYAML(ctx, d, cfg, rows)
}

func (m *MultiBackend) draftYAML(ctx context.Context, d *store.DraftRow, cfg job.JobConfig, rows []job.Row) ([]byte, error) {
	in := job.ExportInput{DraftID: d.ID, Rev: d.Rev, Into: cfg.Into, Rerun: cfg.Rerun, Note: cfg.Note, Project: d.Project, Name: cfg.Name, Description: cfg.Description,
		Section: cfg.Section, Tags: cfg.Tags, Target: d.Target, Command: cfg.Command, Overrides: cfg.Overrides,
		Baseline: cfg.Baseline, Rows: rows}
	if proj, err := m.registry.GetCached(ctx, d.Project); err == nil {
		for _, p := range proj.Params {
			in.ParamOrder = append(in.ParamOrder, p.Name)
		}
		in.Rules.Flags = proj.FlagParams()
	}
	in.Rules.Exclude = m.schedulerParams(ctx, d.Project, d.Target)
	in.Rules.Infra = m.infraParams(ctx, d.Project)
	return job.ExportYAML(in)
}

// EditDraft replaces the draft's plan with yamlText (its editable form).
// The rev in the text must be current; project and target stay fixed.
func (m *MultiBackend) EditDraft(ctx context.Context, ref, yamlText string) (*DraftResult, error) {
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return nil, err
	}
	cfg, warns, err := parseDraftYAML(yamlText)
	if err != nil {
		return nil, err
	}
	if cfg.Draft != "" && cfg.Draft != d.ID {
		return nil, fmt.Errorf("the file is draft %s, not %s", cfg.Draft, d.ID)
	}
	if cfg.Rev == 0 {
		return nil, fmt.Errorf("the file has no rev: line; start from: runq show %s --yaml", d.ID)
	}
	if cfg.Project == "" {
		cfg.Project = d.Project
	}
	if name, err := m.registry.Resolve(ctx, cfg.Project); err != nil || name != d.Project {
		return nil, fmt.Errorf("a draft keeps its project (%s); start a new draft for another project", d.Project)
	}
	if cfg.Target != "" && cfg.Target != d.Target {
		return nil, fmt.Errorf("a draft keeps its target (%s); start a new draft for another target", d.Target)
	}
	// The editable YAML has no source metadata: the draft keeps the job
	// file it came from, so path section rules still apply after an edit.
	cfg.SourcePath = d.SourcePath
	out, frozen, err := m.planDraft(ctx, cfg, d.Target)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(frozen)
	unlock := lockDraft(d.ID)
	_, err = m.store.UpdateDraft(ctx, d.ID, cfg.Rev, string(raw))
	unlock()
	if err != nil {
		return nil, err
	}
	d, err = m.store.GetDraft(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	res, err := m.draftResult(ctx, d)
	if err != nil {
		return nil, err
	}
	res.Preview, res.Warnings, res.Preflight = out.Preview, append(warns, m.planWarnings(ctx, frozen, res.Append)...), out.Preflight.Results
	return res, nil
}

// planWarnings point out two slips in naming a plan's cells, each a hint
// the agent sees while it reads the draft: cell names that repeat the
// experiment's name (a cell is named by what tells it apart in the table),
// and a new cell that is an existing one run another way (only infra or
// external params differ — keeping that cell's name makes a new version).
func (m *MultiBackend) planWarnings(ctx context.Context, cfg job.JobConfig, s *job.AppendSummary) []string {
	var out []string
	name := cfg.Name
	if name == "" && cfg.Into != "" {
		if j, err := m.store.ResolveJobRef(ctx, cfg.Into); err == nil {
			name = j.Name
		}
	}
	if w := job.CellNamesRepeat(name, rowsOrNil(&cfg)); w != "" {
		out = append(out, w)
	}
	if s != nil {
		for _, c := range s.Cells {
			if c.LooksLike != "" {
				out = append(out, fmt.Sprintf("new cell %q has the experiment params of %q; only infra/external params differ — to run %q another way, keep its name (a new version)", c.Run, c.LooksLike, c.LooksLike))
			}
		}
	}
	return out
}

// SubmitDraft freezes an open draft into a new job. Idempotent: submitting
// a submitted draft (again, or concurrently) returns the same job. rev > 0
// must match the draft's current rev.
func (m *MultiBackend) SubmitDraft(ctx context.Context, ref string, opts DraftSubmitOptions) (*DraftSubmitResult, error) {
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer lockDraft(d.ID)()
	if d, err = m.store.GetDraft(ctx, d.ID); err != nil {
		return nil, err
	}
	if d.Status == "submitted" {
		total := 0
		if j, err := m.store.GetJob(ctx, d.JobID); err == nil && j != nil {
			total = j.TotalTasks
		}
		return &DraftSubmitResult{JobID: d.JobID, TotalTasks: total, DraftID: d.ID, AlreadySubmitted: true}, nil
	}
	// A submit that landed its job but lost the draft mark (the caller went
	// away in between) is finished here, not submitted twice.
	if b, err := m.store.DraftBatch(ctx, d.ID); err != nil {
		return nil, err
	} else if b != nil {
		// freeze it as the submission ran: the batch's config holds the
		// --into/--rerun its submit added
		if err := m.store.MarkDraftSubmitted(ctx, d.ID, b.JobID, b.ConfigJSON); err != nil && !errors.Is(err, store.ErrDraftSubmitted) {
			return nil, err
		}
		return &DraftSubmitResult{JobID: b.JobID, TotalTasks: b.TaskCount, DraftID: d.ID, AlreadySubmitted: true}, nil
	}
	if opts.Rev > 0 && opts.Rev != d.Rev {
		return nil, fmt.Errorf("%w (now rev %d)", store.ErrDraftChanged, d.Rev)
	}
	var cfg job.JobConfig
	if err := json.Unmarshal([]byte(d.ConfigJSON), &cfg); err != nil {
		return nil, err
	}
	if opts.Into != "" {
		j, err := m.store.ResolveJobRef(ctx, opts.Into)
		if err != nil {
			return nil, fmt.Errorf("--into: %w", err)
		}
		if cfg.Into != "" && cfg.Into != j.ID {
			return nil, fmt.Errorf("draft %s appends to %s, not %s; edit its into: line to change it", d.ID, cfg.Into, j.ID)
		}
		cfg.Into = j.ID
	}
	cfg.Rerun = job.MergeNames(cfg.Rerun, opts.Rerun)
	cfg.RetiredRerunFailed = cfg.RetiredRerunFailed || opts.RetiredRerunFailed
	if err := cfg.CheckAppendFields(); err != nil {
		return nil, err
	}
	cfg.Project, cfg.DraftID = d.Project, d.ID
	var appended job.AppendSummary
	var report preflight.Report
	sub := SubmitOptions{Target: d.Target, Preflight: &report}
	if cfg.Into != "" {
		sub.Append = &appended
	}
	jobID, n, err := m.SubmitJob(ctx, cfg, sub)
	if err != nil {
		return nil, err
	}
	// The job exists now: record that even if the caller has gone away.
	// The frozen draft reads as what was submitted, flags included.
	submitted, _ := json.Marshal(cfg)
	if err := m.store.MarkDraftSubmitted(context.WithoutCancel(ctx), d.ID, jobID, string(submitted)); err != nil && !errors.Is(err, store.ErrDraftSubmitted) {
		return nil, err
	}
	out := &DraftSubmitResult{JobID: jobID, TotalTasks: n, DraftID: d.ID, PreflightWarnings: report.Warnings()}
	if sub.Append != nil {
		out.Append = sub.Append
	}
	return out, nil
}

func (m *MultiBackend) DiscardDraft(ctx context.Context, ref string) error {
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return err
	}
	defer lockDraft(d.ID)()
	return m.store.DiscardDraft(ctx, d.ID)
}

// ParseDraftKeep reads how long to keep a draft: "never" (or "0") keeps it
// until discarded or submitted (zero time); otherwise a duration from now
// such as "12h", "3d", "1w".
func ParseDraftKeep(keep string, now time.Time) (time.Time, error) {
	switch k := strings.TrimSpace(strings.ToLower(keep)); k {
	case "never", "0", "forever":
		return time.Time{}, nil
	case "":
		return time.Time{}, fmt.Errorf("say how long to keep the draft: a duration such as 12h, 3d, 1w, or never")
	default:
		d, err := utils.ParseHumanDuration(k)
		if err != nil {
			return time.Time{}, err
		}
		if d <= 0 {
			return time.Time{}, fmt.Errorf("keep a draft for a positive duration, or never")
		}
		return now.Add(d), nil
	}
}

func (m *MultiBackend) ExpireDraft(ctx context.Context, ref, keep string) (*DraftView, error) {
	at, err := ParseDraftKeep(keep, time.Now())
	if err != nil {
		return nil, err
	}
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer lockDraft(d.ID)()
	if err := m.store.SetDraftExpiry(ctx, d.ID, at); err != nil {
		return nil, err
	}
	if d, err = m.store.GetDraft(ctx, d.ID); err != nil {
		return nil, err
	}
	var cfg job.JobConfig
	_ = json.Unmarshal([]byte(d.ConfigJSON), &cfg)
	v := draftView(d, cfg, rowsOrNil(&cfg))
	return &v, nil
}

// DraftTarget is the forward guard's ownership lookup.
func (m *MultiBackend) DraftTarget(ctx context.Context, ref string) (string, error) {
	d, err := m.store.GetDraft(ctx, ref)
	if err != nil {
		return "", err
	}
	return d.Target, nil
}

// OpenDraftCount backs the "N open drafts" line under `runq ps`.
func (m *MultiBackend) OpenDraftCount(ctx context.Context) (int, error) {
	return m.store.CountOpenDrafts(ctx)
}

var _ Drafter = (*MultiBackend)(nil)

// storedAppendSummary classifies a draft's rows against its job from the
// ledger alone (no target round trip) — what `show dr…` and the draft
// page show. Submit classifies again under the job's append lock.
func (m *MultiBackend) storedAppendSummary(ctx context.Context, cfg job.JobConfig, rows []job.Row, target string) (*job.AppendSummary, error) {
	tasks, err := m.store.ListTasks(ctx, store.TaskFilter{JobID: cfg.Into})
	if err != nil {
		return nil, err
	}
	picks, err := m.store.CellPicks(ctx, cfg.Into)
	if err != nil {
		return nil, err
	}
	batches, err := m.store.ListJobBatches(ctx, cfg.Into)
	if err != nil {
		return nil, err
	}
	seq, err := m.store.NextBatchSeq(ctx, cfg.Into)
	if err != nil {
		return nil, err
	}
	exclude := m.schedulerParams(ctx, cfg.Project, target)
	for name := range job.SubmittedSchedulerParams(batchConfigJSON(batches)) {
		exclude[name] = true
	}
	infra := m.infraParams(ctx, cfg.Project)
	for name := range job.SubmittedInfraParams(batchConfigJSON(batches)) {
		infra[name] = true
	}
	rules := job.CommandRules{Exclude: exclude, Infra: infra}
	projectCmd := ""
	if proj, err := m.registry.GetCached(ctx, cfg.Project); err == nil {
		projectCmd, rules.Flags = proj.CmdTemplate, proj.FlagParams()
	}
	command := cfg.Command
	if command == "" {
		command = projectCmd
	}
	cells, err := job.ClassifyCells(rows, remote.ExistingCells(tasks, picks, batches, rules), rules, cfg.Rerun, command)
	if err != nil {
		return nil, err
	}
	s := job.SummarizeCells(cfg.Into, seq, cells)
	return &s, nil
}

// schedulerParams are the params only the scheduler reads — declared scope:
// scheduler in the project, or referenced by a target's submit template —
// across the given targets. They do not make a cell (walltime, reservation).
func (m *MultiBackend) schedulerParams(ctx context.Context, project string, targets ...string) map[string]bool {
	out := map[string]bool{}
	if proj, err := m.registry.GetCached(ctx, project); err == nil {
		for _, p := range proj.Params {
			if p.IsExternal() {
				out[p.Name] = true
			}
		}
	}
	for _, target := range targets {
		if be, ok := m.get(target); ok {
			if sp, ok := be.(interface{ SchedulerParamRefs() []string }); ok {
				for _, name := range sp.SchedulerParamRefs() {
					out[name] = true
				}
			}
		}
	}
	return out
}

// infraParams are the params the project declares scope: infra: they reach
// the command but versions of a cell may differ in them.
func (m *MultiBackend) infraParams(ctx context.Context, project string) map[string]bool {
	if proj, err := m.registry.GetCached(ctx, project); err == nil {
		return proj.InfraParams()
	}
	return map[string]bool{}
}

func batchConfigJSON(batches []store.JobBatch) []string {
	out := make([]string, len(batches))
	for i, b := range batches {
		out[i] = b.ConfigJSON
	}
	return out
}
