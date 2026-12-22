package backend

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/utils"
)

// Drafts are one-shot: a flow file expanded into the exact runs a submit
// would make, held in the service's memory only. A draft is submitted
// (one flow run) or discarded; one untouched for DraftTTL is gone, and a
// restart forgets them all. No list or count shows drafts: the URL `runq
// draft` prints is the only way to one.

// DraftTTL is how long a draft lives without activity.
const DraftTTL = time.Hour

// ErrDraftGone: the draft expired, was discarded or never existed.
var ErrDraftGone = errors.New("草稿已过期 · 重新 runq draft <文件>")

// ErrDraftConflict: the rev given is not the draft's current one.
var ErrDraftConflict = errors.New("draft changed since you read it")

// Drafter is the draft service; the CLI reaches it through the proxy.
type Drafter interface {
	CreateDraft(ctx context.Context, req DraftRequest) (*DraftResult, error)
	GetDraft(ctx context.Context, id string) (*DraftResult, error)
	EditDraft(ctx context.Context, id string, edit DraftEdit) (*DraftResult, error)
	SubmitDraft(ctx context.Context, id string, opts DraftSubmitOptions) (*DraftSubmitResult, error)
	DiscardDraft(ctx context.Context, id string) error
	// RerunDraft makes a draft that runs a flow run's flow file again:
	// failed and killed runs (and what reads them) run anew by default;
	// Runs names more runs to run again, All every run.
	RerunDraft(ctx context.Context, req RerunRequest) (*DraftResult, error)
}

// DraftRequest makes a draft from a flow file.
type DraftRequest struct {
	Source     string `json:"source"` // the flow file's text
	SourcePath string `json:"source_path,omitempty"`
	// Project overrides the file's project: (required one way or the
	// other: runq does not guess).
	Project string `json:"project,omitempty"`
	Section string `json:"section,omitempty"` // overrides section:
	Target  string `json:"target,omitempty"`  // overrides target:
	// Shards and Pack start the draft with an execution grouping (as in
	// DraftEdit).
	Shards map[string]int `json:"shards,omitempty"`
	Pack   map[string]int `json:"pack,omitempty"`
}

// DraftEdit changes a draft: its flow file, or its execution grouping
// (shards per step, runs packed per scheduler job). Rev must match.
type DraftEdit struct {
	Rev    int            `json:"rev"`
	Source *string        `json:"source,omitempty"`
	Shards map[string]int `json:"shards,omitempty"` // step → shard count (1 = none)
	Pack   map[string]int `json:"pack,omitempty"`   // step → runs per scheduler job (1 = none)
}

// RerunRequest makes a draft from a flow run: its failed and killed runs
// again, and what reads them.
type RerunRequest struct {
	FlowRun string `json:"flow_run"`
	// Runs names runs to run again although they succeeded.
	Runs []string `json:"runs,omitempty"`
	// All runs everything again, whatever succeeded.
	All bool `json:"all,omitempty"`
	// Shards and Pack change steps of the grouping the flow run was
	// submitted with (1 = none); steps not named keep theirs.
	Shards map[string]int `json:"shards,omitempty"`
	Pack   map[string]int `json:"pack,omitempty"`
}

// DraftSubmitOptions: Rev > 0 must match the draft's rev.
type DraftSubmitOptions struct {
	Rev  int    `json:"rev,omitempty"`
	Note string `json:"note,omitempty"`
}

// DraftView is a draft's header.
type DraftView struct {
	ID         string         `json:"id"`
	Rev        int            `json:"rev"`
	Project    string         `json:"project"`
	Flow       string         `json:"flow"`
	Section    string         `json:"section"`
	Target     string         `json:"target"`
	SourcePath string         `json:"source_path,omitempty"`
	ParentFR   string         `json:"parent_flow_run,omitempty"`
	New        int            `json:"new"`    // runs to start (shards counted)
	Reused     int            `json:"reused"` // planned runs an earlier run stands for
	Shards     map[string]int `json:"shards,omitempty"`
	Pack       map[string]int `json:"pack,omitempty"`
	CreatedAt  int64          `json:"created_at"`
	ExpiresAt  int64          `json:"expires_at"`
}

// DraftResult is a draft with its expansion: the plan (steps, runs, edges,
// new/reuse decisions) is the preview, the same one submit uses.
type DraftResult struct {
	Draft     DraftView               `json:"draft"`
	Plan      *flow.Plan              `json:"plan"`
	Source    string                  `json:"source"`            // the flow file's text
	Cells     map[string]PlannedCell  `json:"cells,omitempty"`   // plan key → its table cell
	Preview   string                  `json:"preview,omitempty"` // the target side: data location, run.sh, submit command
	Warnings  []string                `json:"warnings,omitempty"`
	Preflight []preflight.CheckResult `json:"preflight,omitempty"`
}

// DraftSubmitResult is what a submit made.
type DraftSubmitResult struct {
	FlowRunID        string `json:"flow_run_id"`
	NewRuns          int    `json:"new_runs"`
	Reused           int    `json:"reused"`
	DraftID          string `json:"draft_id"`
	AlreadySubmitted bool   `json:"already_submitted,omitempty"`
	// PreflightWarnings are the submit's preflight warnings (it went
	// through anyway).
	PreflightWarnings []preflight.CheckResult `json:"preflight_warnings,omitempty"`
}

// draft is one draft in memory.
type draft struct {
	mu         sync.Mutex
	id         string
	rev        int
	req        DraftRequest
	parentFR   string
	fresh      map[string]bool
	shards     map[string]int
	pack       map[string]int
	planned    *plannedFlow
	created    time.Time
	touched    time.Time
	submitting bool
}

type submittedDraft struct {
	res *DraftSubmitResult
	at  time.Time
}

// draftBook holds the drafts of one service.
type draftBook struct {
	mu        sync.Mutex
	drafts    map[string]*draft
	submitted map[string]submittedDraft
	now       func() time.Time
}

func newDraftBook() *draftBook {
	return &draftBook{drafts: map[string]*draft{}, submitted: map[string]submittedDraft{}, now: time.Now}
}

// purge drops drafts (and submit receipts) idle past DraftTTL.
func (b *draftBook) purge() {
	cut := b.now().Add(-DraftTTL)
	for id, d := range b.drafts {
		if d.touched.Before(cut) && !d.submitting {
			delete(b.drafts, id)
		}
	}
	for id, s := range b.submitted {
		if s.at.Before(cut) {
			delete(b.submitted, id)
		}
	}
}

func (b *draftBook) put(d *draft) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purge()
	b.drafts[d.id] = d
}

// get returns a live draft and marks it active.
func (b *draftBook) get(id string) (*draft, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purge()
	d, ok := b.drafts[id]
	if !ok {
		return nil, fmt.Errorf("%s: %w", id, ErrDraftGone)
	}
	d.touched = b.now()
	return d, nil
}

func (b *draftBook) drop(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.drafts, id)
}

func (b *draftBook) receipt(id string) (*DraftSubmitResult, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purge()
	s, ok := b.submitted[id]
	return s.res, ok
}

func (b *draftBook) submittedNow(id string, res *DraftSubmitResult) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.drafts, id)
	b.submitted[id] = submittedDraft{res: res, at: b.now()}
}

func (m *MultiBackend) drafts() *draftBook {
	m.draftOnce.Do(func() {
		if m.draftBook == nil {
			m.draftBook = newDraftBook()
		}
	})
	return m.draftBook
}

// CreateDraft parses and expands a flow file into a draft.
func (m *MultiBackend) CreateDraft(ctx context.Context, req DraftRequest) (*DraftResult, error) {
	now := m.drafts().now()
	d := &draft{id: utils.GenerateDraftID(), rev: 1, req: req, created: now, touched: now,
		shards: cleanGrouping(req.Shards), pack: cleanGrouping(req.Pack)}
	if err := m.planDraft(ctx, d); err != nil {
		return nil, err
	}
	if err := d.checkGrouping(); err != nil {
		return nil, err
	}
	m.drafts().put(d)
	return m.draftResult(ctx, d, true)
}

// GetDraft returns a draft with its plan and preview.
func (m *MultiBackend) GetDraft(ctx context.Context, id string) (*DraftResult, error) {
	d, err := m.drafts().get(id)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return m.draftResult(ctx, d, true)
}

// EditDraft replaces a draft's flow file or grouping (rev-checked) and
// re-expands it.
func (m *MultiBackend) EditDraft(ctx context.Context, id string, edit DraftEdit) (*DraftResult, error) {
	d, err := m.drafts().get(id)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.submitting {
		return nil, fmt.Errorf("%s is being submitted", id)
	}
	if edit.Rev != d.rev {
		return nil, fmt.Errorf("%s is at rev %d, not %d: %w", id, d.rev, edit.Rev, ErrDraftConflict)
	}
	next := &draft{req: d.req, parentFR: d.parentFR, fresh: d.fresh, shards: d.shards, pack: d.pack}
	if edit.Source != nil {
		next.req.Source = *edit.Source
	}
	if edit.Shards != nil {
		next.shards = cleanGrouping(edit.Shards)
	}
	if edit.Pack != nil {
		next.pack = cleanGrouping(edit.Pack)
	}
	if err := m.planDraft(ctx, next); err != nil {
		return nil, err
	}
	if err := next.checkGrouping(); err != nil {
		return nil, err
	}
	d.req, d.shards, d.pack, d.planned = next.req, next.shards, next.pack, next.planned
	d.rev++
	return m.draftResult(ctx, d, true)
}

// checkGrouping refuses a grouping of a step the flow does not run.
func (d *draft) checkGrouping() error {
	for _, g := range []struct {
		name  string
		steps map[string]int
	}{{"shards", d.shards}, {"pack", d.pack}} {
		for step := range g.steps {
			st := d.planned.plan.Step(step)
			if st == nil {
				var names []string
				for _, s := range d.planned.plan.Steps {
					if s.Kind == flow.KindRun {
						names = append(names, s.Name)
					}
				}
				return fmt.Errorf("%s: the flow has no step %q (steps: %s)", g.name, step, strings.Join(names, ", "))
			}
			if st.Kind == flow.KindJoin {
				return fmt.Errorf("%s: %q is a join step, it runs nothing", g.name, step)
			}
		}
	}
	return nil
}

// regroup applies changes over a grouping (1 = none).
func regroup(cur, change map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range cur {
		out[k] = v
	}
	for k, v := range change {
		out[k] = v
	}
	return cleanGrouping(out)
}

func cleanGrouping(in map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range in {
		if v > 1 {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DiscardDraft drops a draft.
func (m *MultiBackend) DiscardDraft(ctx context.Context, id string) error {
	d, err := m.drafts().get(id)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.submitting {
		return fmt.Errorf("%s is being submitted", id)
	}
	m.drafts().drop(id)
	return nil
}

// SubmitDraft turns a draft into one flow run. It is idempotent: the same
// draft submitted again (within DraftTTL) returns the same flow run.
func (m *MultiBackend) SubmitDraft(ctx context.Context, id string, opts DraftSubmitOptions) (*DraftSubmitResult, error) {
	if res, ok := m.drafts().receipt(id); ok {
		again := *res
		again.AlreadySubmitted = true
		return &again, nil
	}
	d, err := m.drafts().get(id)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if opts.Rev > 0 && opts.Rev != d.rev {
		return nil, fmt.Errorf("%s is at rev %d, not %d: %w", id, d.rev, opts.Rev, ErrDraftConflict)
	}
	// Re-decide against what ran since the draft was made.
	if err := m.planDraft(ctx, d); err != nil {
		return nil, err
	}
	d.submitting = true
	defer func() { d.submitting = false }()
	res, err := m.submitPlanned(ctx, d, opts.Note)
	if err != nil {
		return nil, err
	}
	res.DraftID = id
	m.drafts().submittedNow(id, res)
	return res, nil
}

// RerunDraft makes a draft from a flow run's submitted flow file.
func (m *MultiBackend) RerunDraft(ctx context.Context, req RerunRequest) (*DraftResult, error) {
	fr, err := m.store.ResolveFlowRunRef(ctx, req.FlowRun)
	if err != nil {
		return nil, err
	}
	if fr == nil {
		return nil, fmt.Errorf("flow run %q not found", req.FlowRun)
	}
	spec, err := decodeFlowRunSpec(fr.SpecJSON)
	if err != nil {
		return nil, err
	}
	fresh := map[string]bool{}
	if req.All {
		runs, err := m.store.FlowRunRuns(ctx, fr.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range runs {
			fresh[r.ID] = true
		}
	}
	for _, ref := range req.Runs {
		id, err := m.store.ResolveRunRef(ctx, ref)
		if err != nil {
			return nil, err
		}
		fresh[id] = true
	}
	now := m.drafts().now()
	d := &draft{id: utils.GenerateDraftID(), rev: 1, created: now, touched: now, parentFR: fr.ID, fresh: fresh,
		shards: regroup(spec.Shards, req.Shards), pack: regroup(spec.Pack, req.Pack),
		// The section is the flow's own, not what the file or the rules say
		// now: a flow is its section + name, and another section would be
		// another flow with no history to reuse.
		req: DraftRequest{Source: spec.Source, SourcePath: spec.SourcePath, Project: fr.ProjectName,
			Section: sectionOrUnsorted(fr.Section), Target: fr.Target}}
	if err := m.planDraft(ctx, d); err != nil {
		return nil, err
	}
	if err := d.checkGrouping(); err != nil {
		return nil, err
	}
	m.drafts().put(d)
	return m.draftResult(ctx, d, true)
}

func (m *MultiBackend) draftResult(ctx context.Context, d *draft, withPreview bool) (*DraftResult, error) {
	pf := d.planned
	fresh, reused := 0, 0
	for _, r := range pf.plan.Runs {
		if r.Decision == flow.DecisionReuse {
			reused++
		} else {
			n := r.Starts(d.shards[r.Step])
			fresh += n
			reused += max(d.shards[r.Step], 1) - n // the shards it keeps
		}
	}
	v := DraftView{ID: d.id, Rev: d.rev, Project: pf.project.ProjectName, Flow: pf.plan.Flow, Section: sectionOrUnsorted(pf.section),
		Target: pf.target, SourcePath: d.req.SourcePath, ParentFR: d.parentFR, New: fresh, Reused: reused,
		Shards: d.shards, Pack: d.pack, CreatedAt: d.created.Unix(), ExpiresAt: d.touched.Add(DraftTTL).Unix()}
	cells, err := m.plannedCells(ctx, pf)
	if err != nil {
		return nil, err
	}
	res := &DraftResult{Draft: v, Plan: pf.plan, Source: d.req.Source, Cells: cells, Warnings: append(pf.plan.HandShards(), pf.warnings...)}
	if withPreview && fresh > 0 {
		prev, err := m.previewPlanned(ctx, d)
		if err != nil {
			res.Warnings = append(res.Warnings, "preview: "+err.Error())
		} else {
			res.Preview = prev.Preview
			res.Preflight = prev.Preflight.Results
		}
	}
	sort.Strings(res.Warnings)
	return res, nil
}

// DraftTarget is the target a draft will submit to (the remote-CLI forward
// lets a target's CLI reach only its own drafts).
func (m *MultiBackend) DraftTarget(ctx context.Context, id string) (string, error) {
	d, err := m.drafts().get(id)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.planned.target, nil
}
