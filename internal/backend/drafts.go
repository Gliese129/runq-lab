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

// ErrDraftConflict: the draft needs review at its current revision.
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

// DraftSubmitOptions: Rev > 0 must match the draft's rev. A revision is
// required after submit detected a material change in the plan.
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
	Reused     int            `json:"reused"` // existing runs (shards counted)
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
	mu          sync.Mutex
	id          string
	rev         int
	req         DraftRequest
	parentFR    string
	decide      flow.DecideOptions
	pack        map[string]int
	planned     *plannedFlow
	created     time.Time
	touched     time.Time
	needsReview bool
}

type submittedDraft struct {
	res    DraftSubmitResult
	target string
	at     time.Time
}

// draftBook.mu protects membership and receipts. A draft's own mutex
// protects all its mutable fields, including touched. Never wait for a
// draft under the book lock: previews and submissions can involve SSH.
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
		if !d.mu.TryLock() {
			continue
		}
		if d.touched.Before(cut) {
			delete(b.drafts, id)
		}
		d.mu.Unlock()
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

// lock returns a live draft with its mutex held. A request queued behind
// submit or discard must not act on the now detached draft.
func (b *draftBook) lock(id string) (*draft, error) {
	b.mu.Lock()
	b.purge()
	d := b.drafts[id]
	b.mu.Unlock()
	if d != nil {
		d.mu.Lock()
		b.mu.Lock()
		live := b.drafts[id] == d
		b.mu.Unlock()
		if live {
			d.touched = b.now()
			return d, nil
		}
		d.mu.Unlock()
	}
	return nil, fmt.Errorf("%s: %w", id, ErrDraftGone)
}

// finish atomically retires a locked draft, keeping a receipt on submit.
func (b *draftBook) finish(d *draft, res *DraftSubmitResult) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.drafts, d.id)
	if res != nil {
		b.submitted[d.id] = submittedDraft{res: *res, target: d.planned.target, at: b.now()}
	}
}

func (b *draftBook) receipt(id string) (submittedDraft, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.submitted[id]
	return s, ok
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
	return m.createDraft(ctx, &draft{req: req, decide: flow.DecideOptions{Shards: cleanGrouping(req.Shards)}, pack: cleanGrouping(req.Pack)})
}

func (m *MultiBackend) createDraft(ctx context.Context, d *draft) (*DraftResult, error) {
	now := m.drafts().now()
	d.id, d.rev, d.created, d.touched = utils.GenerateDraftID(), 1, now, now
	if err := m.planDraft(ctx, d); err != nil {
		return nil, err
	}
	if err := d.checkGrouping(); err != nil {
		return nil, err
	}
	res, err := m.draftResult(ctx, d)
	if err == nil {
		m.drafts().put(d)
	}
	return res, err
}

// GetDraft returns a draft with its plan and preview.
func (m *MultiBackend) GetDraft(ctx context.Context, id string) (*DraftResult, error) {
	d, err := m.drafts().lock(id)
	if err != nil {
		return nil, err
	}
	defer d.mu.Unlock()
	return m.draftResult(ctx, d)
}

// EditDraft replaces a draft's flow file or grouping (rev-checked) and
// re-expands it.
func (m *MultiBackend) EditDraft(ctx context.Context, id string, edit DraftEdit) (*DraftResult, error) {
	d, err := m.drafts().lock(id)
	if err != nil {
		return nil, err
	}
	defer d.mu.Unlock()
	if edit.Rev != d.rev {
		return nil, d.staleRevision(edit.Rev)
	}
	next := &draft{req: d.req, parentFR: d.parentFR, decide: d.decide, pack: d.pack}
	if edit.Source != nil {
		next.req.Source = *edit.Source
	}
	if edit.Shards != nil {
		next.decide.Shards = cleanGrouping(edit.Shards)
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
	d.req, d.decide, d.pack, d.planned = next.req, next.decide, next.pack, next.planned
	d.rev++
	return m.draftResult(ctx, d)
}

// checkGrouping refuses a grouping of a step the flow does not run.
func (d *draft) checkGrouping() error {
	for _, g := range []struct {
		name  string
		steps map[string]int
	}{{"shards", d.decide.Shards}, {"pack", d.pack}} {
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
	d, err := m.drafts().lock(id)
	if err != nil {
		return err
	}
	defer d.mu.Unlock()
	m.drafts().finish(d, nil)
	return nil
}

// SubmitDraft turns a draft into one flow run. It is idempotent: the same
// draft submitted again (within DraftTTL) returns the same flow run.
func (m *MultiBackend) SubmitDraft(ctx context.Context, id string, opts DraftSubmitOptions) (*DraftSubmitResult, error) {
	b := m.drafts()
	d, err := b.lock(id)
	if err != nil {
		if receipt, ok := b.receipt(id); ok {
			receipt.res.AlreadySubmitted = true
			return &receipt.res, nil
		}
		return nil, err
	}
	defer d.mu.Unlock()
	if opts.Rev > 0 && opts.Rev != d.rev {
		return nil, d.staleRevision(opts.Rev)
	}
	if d.needsReview && opts.Rev != d.rev {
		return nil, d.reviewError("the updated plan needs confirmation")
	}
	// Keep the same target generation from recheck through dispatch.
	m.routingMu.RLock()
	defer m.routingMu.RUnlock()
	reviewed := d.planned
	if err := m.planDraft(ctx, d); err != nil {
		return nil, err
	}
	if change := reviewed.changeSincePreview(d.planned); change != "" {
		d.rev++
		d.needsReview = true
		return nil, d.reviewError(change)
	}
	res, err := m.submitPlanned(ctx, d, opts.Note)
	if err != nil {
		d.planned = reviewed
		return nil, err
	}
	res.DraftID = id
	b.finish(d, res)
	return res, nil
}

func (d *draft) staleRevision(rev int) error {
	return fmt.Errorf("%w: %s is at rev %d, not %d. Review with runq show %s before retrying with --rev %d",
		ErrDraftConflict, d.id, d.rev, rev, d.id, d.rev)
}

func (d *draft) reviewError(change string) error {
	return fmt.Errorf("%w: %s. Review with runq show %s, then confirm with runq submit %s --rev %d", ErrDraftConflict, change, d.id, d.id, d.rev)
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
	selected := map[string]bool{}
	for _, ref := range req.Runs {
		id, err := m.store.ResolveRunRef(ctx, ref)
		if err != nil {
			return nil, err
		}
		selected[id] = true
	}
	fresh, err := spec.rerunShards(selected)
	if err != nil {
		return nil, fmt.Errorf("flow run %s: %w", fr.ID, err)
	}
	return m.createDraft(ctx, &draft{parentFR: fr.ID,
		decide: flow.DecideOptions{All: req.All, Fresh: fresh, Shards: regroup(spec.Shards, req.Shards)},
		pack:   regroup(spec.Pack, req.Pack),
		// The section is the flow's own, not what the file or the rules say
		// now: a flow is its section + name, and another section would be
		// another flow with no history to reuse.
		req: DraftRequest{Source: spec.Source, SourcePath: spec.SourcePath, Project: fr.ProjectName,
			Section: sectionOrUnsorted(fr.Section), Target: fr.Target}})
}

func (m *MultiBackend) draftResult(ctx context.Context, d *draft) (*DraftResult, error) {
	pf := d.planned
	fresh, reused := pf.plan.Counts()
	v := DraftView{ID: d.id, Rev: d.rev, Project: pf.project.ProjectName, Flow: pf.plan.Flow, Section: sectionOrUnsorted(pf.section),
		Target: pf.target, SourcePath: d.req.SourcePath, ParentFR: d.parentFR, New: fresh, Reused: reused,
		Shards: d.decide.Shards, Pack: d.pack, CreatedAt: d.created.Unix(), ExpiresAt: d.touched.Add(DraftTTL).Unix()}
	cells, err := m.plannedCells(ctx, pf)
	if err != nil {
		return nil, err
	}
	res := &DraftResult{Draft: v, Plan: pf.plan, Source: d.req.Source, Cells: cells, Warnings: append(pf.plan.HandShards(), pf.warnings...)}
	if fresh > 0 {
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
	b := m.drafts()
	d, err := b.lock(id)
	if err != nil {
		// A retry through the remote CLI guard still needs the owner.
		if receipt, ok := b.receipt(id); ok {
			return receipt.target, nil
		}
		return "", err
	}
	defer d.mu.Unlock()
	return d.planned.target, nil
}
