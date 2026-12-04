package backend

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/job"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
)

type countingLane struct {
	v2PreviewLane
	submits atomic.Int32
}

func (l *countingLane) SubmitJob(ctx context.Context, cfg job.JobConfig, opts SubmitOptions) (string, int, error) {
	n := l.submits.Add(1)
	l.received = cfg
	if opts.Preflight != nil {
		*opts.Preflight = preflight.Report{Results: []preflight.CheckResult{
			{Name: "entry", Status: "warning", Detail: "t.py does not exist"}, {Name: "data_dirs", Status: "passed"}}}
	}
	return fmt.Sprintf("jb%08d", n), len(cfg.Tasks), nil
}

func newDraftBackend(t *testing.T) (*MultiBackend, *countingLane, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lane := &countingLane{v2PreviewLane: v2PreviewLane{UnavailableBackend: NewUnavailableBackend(nil)}}
	m, err := NewMultiBackend(map[string]Backend{"a": lane}, st, "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreateProject(context.Background(), project.Config{ProjectName: "kl", Target: "a", WorkingDir: t.TempDir(), CmdTemplate: "python t.py {{args}}"}); err != nil {
		t.Fatal(err)
	}
	return m, lane, st
}

const sweepYAML = `
project: kl
name: kl sweep
fixed_params: { lr: 0.000001 }
sweep:
  - method: grid
    parameters: { kl: [0.0, 0.1], seed: [1, 2] }
`

func TestDraftCreateRetentionAndYAML(t *testing.T) {
	ctx := context.Background()
	m, lane, _ := newDraftBackend(t)
	res, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML, SourcePath: "exp/kl.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Draft.Rows != 4 || res.Draft.Rev != 1 || res.Draft.Target != "a" || !strings.Contains(res.Table, "base (baseline)") {
		t.Fatalf("draft = %+v\n%s", res.Draft, res.Table)
	}
	if lane.submits.Load() != 0 {
		t.Fatal("creating a draft must not submit")
	}
	if _, err := m.CreateDraft(ctx, DraftRequest{JobYAML: "name: x\nfixed_params: {a: 1}"}); err == nil || !strings.Contains(err.Error(), "explicit project") {
		t.Fatalf("project must be explicit, got %v", err)
	}

	// The editable YAML is stable: a draft made from it renders identically.
	first, err := m.DraftYAML(ctx, res.Draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	again, err := m.CreateDraft(ctx, DraftRequest{JobYAML: string(first)})
	if err != nil {
		t.Fatal(err)
	}
	second, _ := m.DraftYAML(ctx, again.Draft.ID)
	body := func(b []byte) string {
		s := string(b)
		return s[strings.Index(s, "project:"):]
	}
	if body(first) != body(second) {
		t.Fatalf("draft YAML not stable:\n%s\n---\n%s", first, second)
	}

	// Retention is by time, not count: five more open drafts all stay.
	before, _ := m.ListDrafts(ctx, "kl")
	for i := 0; i < 5; i++ {
		if _, err = m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML}); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := m.ListDrafts(ctx, "kl"); len(list) != len(before)+5 {
		t.Fatalf("open drafts = %d, want %d (no count cap)", len(list), len(before)+5)
	}
}

func TestDraftExpiry(t *testing.T) {
	m, _, st := newDraftBackend(t)
	ctx := context.Background()
	res, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Draft.ID
	if left := time.Until(time.Unix(res.Draft.ExpiresAt, 0)); left < 23*time.Hour || left > 25*time.Hour {
		t.Fatalf("new draft expires in %v, want about a day", left)
	}

	// Kept longer by hand; an edit never pulls it back to a day.
	v, err := m.ExpireDraft(ctx, id, "3d")
	if err != nil {
		t.Fatal(err)
	}
	three := v.ExpiresAt
	if left := time.Until(time.Unix(three, 0)); left < 71*time.Hour {
		t.Fatalf("3d keep expires in %v", left)
	}
	text, err := m.DraftYAML(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	edited, err := m.EditDraft(ctx, id, strings.Replace(string(text), "kl sweep", "kl sweep 2", 1))
	if err != nil {
		t.Fatal(err)
	}
	if edited.Draft.ExpiresAt != three {
		t.Fatalf("edit moved a later expiry: %d -> %d", three, edited.Draft.ExpiresAt)
	}

	// never: kept until discarded or submitted, edits keep it kept.
	if v, err = m.ExpireDraft(ctx, id, "never"); err != nil || v.ExpiresAt != 0 {
		t.Fatalf("never: %+v %v", v, err)
	}
	if _, err := m.ExpireDraft(ctx, id, "soon"); err == nil {
		t.Fatal("a non-duration keep should be refused")
	}

	// Past its expiry a draft is gone from list and lookup.
	if _, err := st.DB().ExecContext(ctx, `UPDATE drafts SET expires_at = ? WHERE id = ?`, time.Now().Add(-time.Minute).Unix(), id); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.ListDrafts(ctx, "kl"); len(list) != 0 {
		t.Fatalf("expired draft still listed: %d", len(list))
	}
	if _, err := m.GetDraft(ctx, id); !errors.Is(err, store.ErrDraftNotFound) || !strings.Contains(err.Error(), "runq draft expire") {
		t.Fatalf("expired draft lookup: %v", err)
	}
}

func TestDraftEditIsRevChecked(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newDraftBackend(t)
	res, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := m.DraftYAML(ctx, res.Draft.ID)
	edited := strings.Replace(string(text), "{cell: base}", "{cell: B0, lr: 0.000003}", 1)

	ok, err := m.EditDraft(ctx, res.Draft.ID, edited)
	if err != nil {
		t.Fatal(err)
	}
	if ok.Draft.Rev != 2 || !ok.Draft.Edited || !strings.Contains(ok.Table, "B0") {
		t.Fatalf("edit not applied: %+v\n%s", ok.Draft, ok.Table)
	}
	if _, err := m.EditDraft(ctx, res.Draft.ID, edited); !errors.Is(err, store.ErrDraftChanged) {
		t.Fatalf("stale rev must be refused, got %v", err)
	}
	bad := strings.Replace(edited, "rev: 1", "rev: 2", 1)
	if _, err := m.EditDraft(ctx, res.Draft.ID, strings.Replace(bad, "{cell: seed=2", "{cell: B0", 1)); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("invalid plan must be refused, got %v", err)
	}
	if _, err := m.EditDraft(ctx, res.Draft.ID, strings.Replace(bad, "project: kl", "project: other", 1)); err == nil {
		t.Fatal("project is fixed")
	}
	if cur, _ := m.GetDraft(ctx, res.Draft.ID); cur.Draft.Rev != 2 {
		t.Fatalf("refused edits must leave the draft alone, rev %d", cur.Draft.Rev)
	}
}

func TestDraftSubmitIsIdempotent(t *testing.T) {
	ctx := context.Background()
	m, lane, st := newDraftBackend(t)
	res, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{Rev: 7}); !errors.Is(err, store.ErrDraftChanged) {
		t.Fatalf("wrong rev must be refused, got %v", err)
	}

	var wg sync.WaitGroup
	ids := make([]string, 5)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := m.SubmitDraft(ctx, res.Draft.ID[:5], DraftSubmitOptions{})
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = r.JobID
		}(i)
	}
	wg.Wait()
	if lane.submits.Load() != 1 {
		t.Fatalf("concurrent submits made %d jobs, want 1", lane.submits.Load())
	}
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("submits disagree on the job: %v", ids)
		}
	}
	if lane.received.DraftID != res.Draft.ID || len(lane.received.Tasks) != 4 {
		t.Fatalf("lane got %+v", lane.received)
	}
	again, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
	if err != nil || !again.AlreadySubmitted || again.JobID != ids[0] {
		t.Fatalf("resubmit = %+v, %v", again, err)
	}
	text, _ := m.DraftYAML(ctx, res.Draft.ID)
	if _, err := m.EditDraft(ctx, res.Draft.ID, string(text)); !errors.Is(err, store.ErrDraftSubmitted) {
		t.Fatalf("a submitted draft is frozen, got %v", err)
	}
	if err := m.DiscardDraft(ctx, res.Draft.ID); !errors.Is(err, store.ErrDraftSubmitted) {
		t.Fatalf("a submitted draft cannot be discarded, got %v", err)
	}
	if n, _ := st.CountOpenDrafts(ctx); n != 0 {
		t.Fatalf("open drafts = %d", n)
	}
}

type hookLane struct {
	*countingLane
	hook     func(cfg job.JobConfig)
	admitted job.JobConfig
}

func (l *hookLane) SubmitJob(ctx context.Context, cfg job.JobConfig, opts SubmitOptions) (string, int, error) {
	id, n, err := l.countingLane.SubmitJob(ctx, cfg, opts)
	l.admitted = cfg
	if l.hook != nil {
		l.hook(cfg)
	}
	return id, n, err
}

// An edit racing a submit waits for it and then finds the draft frozen:
// the stored draft is the rev that was submitted.
func TestDraftEditDuringSubmitWaits(t *testing.T) {
	ctx := context.Background()
	m, lane, _ := newDraftBackend(t)
	d, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := m.DraftYAML(ctx, d.Draft.ID)
	edited := strings.Replace(string(raw), "name: kl sweep", "name: changed during submit", 1)
	editErr := make(chan error, 1)
	m.targets["a"] = &hookLane{countingLane: lane, hook: func(job.JobConfig) {
		go func() { _, err := m.EditDraft(ctx, d.Draft.ID, edited); editErr <- err }()
		time.Sleep(20 * time.Millisecond) // let the edit reach the draft lock
	}}
	if _, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{Rev: 1}); err != nil {
		t.Fatal(err)
	}
	if err := <-editErr; !errors.Is(err, store.ErrDraftSubmitted) {
		t.Fatalf("edit during submit = %v, want ErrDraftSubmitted", err)
	}
	got, _ := m.GetDraft(ctx, d.Draft.ID)
	if got.Draft.Rev != 1 || got.Draft.Name != "kl sweep" {
		t.Fatalf("stored draft = rev %d %q, want the submitted rev 1", got.Draft.Rev, got.Draft.Name)
	}
}

// A submit whose caller goes away after the job landed still marks the
// draft; and a retry over a landed-but-unmarked draft returns that job.
func TestDraftSubmitSurvivesCancelAfterAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, lane, st := newDraftBackend(t)
	d, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	m.targets["a"] = &hookLane{countingLane: lane, hook: func(job.JobConfig) { cancel() }}
	first, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := m.SubmitDraft(context.Background(), d.Draft.ID, DraftSubmitOptions{})
	if err != nil || !again.AlreadySubmitted || again.JobID != first.JobID || lane.submits.Load() != 1 {
		t.Fatalf("retry = %+v, %v (admissions %d)", again, err, lane.submits.Load())
	}

	// The job row landed but the mark did not (the daemon died in between).
	d2, err := m.CreateDraft(context.Background(), DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InsertJob(context.Background(), &store.JobRow{ID: "jblanded1", ProjectName: "kl", ConfigJSON: "{}", Status: "pending",
		Target: "a", CreatedAt: time.Now(), TotalTasks: 4, DraftID: d2.Draft.ID}); err != nil {
		t.Fatal(err)
	}
	res, err := m.SubmitDraft(context.Background(), d2.Draft.ID, DraftSubmitOptions{})
	if err != nil || !res.AlreadySubmitted || res.JobID != "jblanded1" || res.TotalTasks != 4 || lane.submits.Load() != 1 {
		t.Fatalf("submit over a landed job = %+v, %v (admissions %d)", res, err, lane.submits.Load())
	}
	if got, _ := m.GetDraft(context.Background(), d2.Draft.ID); got.Draft.Status != "submitted" {
		t.Fatalf("draft status = %s", got.Draft.Status)
	}
}

// updated_at is stored in ns; reads must agree with the create response.
func TestDraftTimestampsAgree(t *testing.T) {
	m, _, _ := newDraftBackend(t)
	d, err := m.CreateDraft(context.Background(), DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.GetDraft(context.Background(), d.Draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Draft.UpdatedAt != d.Draft.UpdatedAt {
		t.Fatalf("updated_at: create %d, reread %d", d.Draft.UpdatedAt, got.Draft.UpdatedAt)
	}
}

// Drafts run preflight (they used to skip it): the result carries every
// check, and a submit hands back its warnings without blocking.
func TestDraftRunsPreflightAndSubmitWarns(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newDraftBackend(t)
	res, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	var entry *preflight.CheckResult
	for i, c := range res.Preflight {
		if c.Name == "entry" {
			entry = &res.Preflight[i]
		}
	}
	if entry == nil || entry.Status != "warning" || !strings.Contains(entry.Detail, "t.py does not exist") {
		t.Fatalf("draft preflight: %+v", res.Preflight)
	}

	sub, err := m.SubmitDraft(ctx, res.Draft.ID, DraftSubmitOptions{})
	if err != nil {
		t.Fatalf("warnings must not block the submit: %v", err)
	}
	if len(sub.PreflightWarnings) != 1 || sub.PreflightWarnings[0].Name != "entry" {
		t.Fatalf("submit warnings: %+v", sub.PreflightWarnings)
	}
}

// The draft page opens with the preview and preflight (re-planned), and its
// YAML is the same rev as its table.
func TestGetDraftPreviewCarriesPreviewAndYAML(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newDraftBackend(t)
	d, err := m.CreateDraft(ctx, DraftRequest{JobYAML: sweepYAML})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := m.GetDraft(ctx, d.Draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Preview != "" || !strings.Contains(plain.YAML, "rev: 1") {
		t.Fatalf("GetDraft: preview %q, yaml %q", plain.Preview, plain.YAML)
	}
	got, err := m.GetDraftPreview(ctx, d.Draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Preview == "" || len(got.Preflight) == 0 || got.YAML != plain.YAML {
		t.Fatalf("GetDraftPreview: preview %q, preflight %v, yaml same rev: %v", got.Preview, got.Preflight, got.YAML == plain.YAML)
	}
}

// A draft is the plan it was created with: the -t target that overrode the
// file's target: and the job file's path both survive an unchanged edit,
// and submit uses them.
func TestDraftKeepsResolvedTargetAndSourceAcrossEdit(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	a := &countingLane{v2PreviewLane: v2PreviewLane{UnavailableBackend: NewUnavailableBackend(nil)}}
	b := &countingLane{v2PreviewLane: v2PreviewLane{UnavailableBackend: NewUnavailableBackend(nil)}}
	m, err := NewMultiBackend(map[string]Backend{"a": a, "b": b}, st, "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CreateProject(ctx, project.Config{ProjectName: "kl", Target: "a", Targets: []string{"a", "b"},
		WorkingDir: t.TempDir(), CmdTemplate: "python t.py {{args}}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateSection(ctx, "kl", "probe"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddSectionRule(ctx, "kl", "probe", "path", "experiments/probe/*"); err != nil {
		t.Fatal(err)
	}
	d, err := m.CreateDraft(ctx, DraftRequest{JobYAML: "project: kl\ntarget: b\nfixed_params: {x: 1}\n",
		Target: "a", SourcePath: "experiments/probe/job.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Draft.Target != "a" || !strings.Contains(d.YAML, "target: a") || strings.Contains(d.YAML, "target: b") {
		t.Fatalf("the editable YAML must say the draft's target a:\n%s", d.YAML)
	}
	edited, err := m.EditDraft(ctx, d.Draft.ID, d.YAML)
	if err != nil {
		t.Fatalf("saving the draft's own YAML unchanged: %v", err)
	}
	row, _ := st.GetDraft(ctx, d.Draft.ID)
	if !strings.Contains(row.ConfigJSON, `"source_path":"experiments/probe/job.yaml"`) {
		t.Fatalf("edit dropped the source path: %s", row.ConfigJSON)
	}
	if !strings.Contains(edited.Preview, "section: probe (rule") {
		t.Fatalf("the path rule must still place the edited draft:\n%s", edited.Preview)
	}
	if _, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{}); err != nil {
		t.Fatal(err)
	}
	if a.submits.Load() != 1 || b.submits.Load() != 0 {
		t.Fatalf("submit went to a=%d b=%d, want the draft's target a", a.submits.Load(), b.submits.Load())
	}
	if a.received.Target != "a" || a.received.SectionID == "" {
		t.Fatalf("submitted target %q section %q", a.received.Target, a.received.SectionID)
	}
}

// The draft names its cells as submit's plan does: a scope: scheduler param
// is not in a generated name, and the table, rows and YAML agree.
func TestDraftCellNamesSkipSchedulerParams(t *testing.T) {
	ctx := context.Background()
	m, lane, _ := newDraftBackend(t)
	if err := m.CreateProject(ctx, project.Config{ProjectName: "hp", Target: "a", WorkingDir: t.TempDir(), CmdTemplate: "python t.py {{args}}",
		Params: []project.ParamDef{{Name: "h_rt", Type: "int", Scope: "scheduler"}, {Name: "lr", Type: "float"}}}); err != nil {
		t.Fatal(err)
	}
	d, err := m.CreateDraft(ctx, DraftRequest{JobYAML: "project: hp\nsweep:\n  - method: list\n    parameters: {lr: [0.1, 0.2], h_rt: [1, 2]}\n"})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Rows) != 2 || d.Rows[0].Run != "base" || d.Rows[1].Run != "lr=0.2" {
		t.Fatalf("rows = %+v", d.Rows)
	}
	if strings.Contains(d.YAML, "cell: h_rt") || !strings.Contains(d.YAML, "cell: lr=0.2") ||
		slices.Contains(d.Plan.Columns, "h_rt") || len(d.Plan.Scheduler) != 1 || d.Plan.Scheduler[0] != [2]string{"h_rt", "1 / 2"} ||
		!strings.Contains(d.Table, "scheduler: h_rt=1 / 2") {
		t.Fatalf("table/YAML disagree with the rows:\n%s\n%s\n%+v", d.Table, d.YAML, d.Plan)
	}
	if _, err := m.SubmitDraft(ctx, d.Draft.ID, DraftSubmitOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := lane.received.Tasks; len(got) != 2 || got[1].Run != "lr=0.2" {
		t.Fatalf("submitted cells = %+v", got)
	}
	_, err = m.CreateDraft(ctx, DraftRequest{JobYAML: "project: hp\nsweep:\n  - method: grid\n    parameters: {lr: [0.1], h_rt: [1, 2]}\n"})
	if err == nil || !strings.Contains(err.Error(), "differ only in scheduler params (h_rt)") {
		t.Fatalf("one cell planned twice must be a plan error, got %v", err)
	}
}

// A draft whose cell names repeat the experiment name says so while the
// agent reads it.
func TestDraftWarnsCellNamesRepeatExperiment(t *testing.T) {
	m, _, _ := newDraftBackend(t)
	yamlText := "project: kl\nname: kl sweep\nfixed_params: { lr: 0.000001 }\ncells:\n  - {cell: kl sweep base, kl: 0.0}\n  - {cell: kl sweep strong, kl: 0.1}\n"
	res, err := m.CreateDraft(context.Background(), DraftRequest{JobYAML: yamlText})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range res.Warnings {
		found = found || strings.Contains(w, `repeat the experiment name "kl sweep"`)
	}
	if !found {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}
