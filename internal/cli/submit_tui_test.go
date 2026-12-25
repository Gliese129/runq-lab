package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/api"
	"github.com/gliese129/runq-lab/internal/backend"
)

// tuiScript drives the interactive submit with canned keys, typed lines and
// editor edits, against the real draft service.
type tuiScript struct {
	s     *testService
	ui    *submitTUI
	out   bytes.Buffer
	keys  string
	lines []string
	edits []func(string) string
	saw   []string // what the editor opened with
	made  []string // drafts that were on screen
}

func newTUI(t *testing.T, s *testService, text, keys string) *tuiScript {
	t.Helper()
	p := api.NewProxy(os.Getenv("RUNQ_SOCKET"))
	x := &tuiScript{s: s, keys: keys}
	x.ui = &submitTUI{
		ctx: context.Background(), d: p, out: &x.out, width: 120, file: "lang.yaml",
		req: backend.DraftRequest{Source: text, SourcePath: "lang.yaml"},
		key: func() (byte, error) {
			if x.ui.draft != nil {
				x.made = append(x.made, x.ui.draft.Draft.ID)
			}
			if x.keys == "" {
				t.Fatalf("out of keys; screen:\n%s", x.out.String())
			}
			k := x.keys[0]
			x.keys = x.keys[1:]
			return k, nil
		},
		ask: func(string) (string, error) {
			l := x.lines[0]
			x.lines = x.lines[1:]
			return l, nil
		},
		edit: func(path string) error {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			x.saw = append(x.saw, string(data))
			text := x.edits[0](string(data))
			x.edits = x.edits[1:]
			return os.WriteFile(path, []byte(text), 0o600)
		},
		projects: projectCandidates(context.Background(), p),
		receipt: func(r *backend.DraftSubmitResult) submitJSON {
			return receiptOf(context.Background(), p, r)
		},
	}
	return x
}

func (x *tuiScript) run(t *testing.T) string {
	t.Helper()
	if err := x.ui.run(); err != nil {
		t.Fatalf("%v\n%s", err, x.out.String())
	}
	return x.out.String()
}

func TestSubmitTUIQuitDestroysTheDraft(t *testing.T) {
	s := newTestService(t)
	for name, key := range map[string]string{"q": "q", "Ctrl-C": "\x03"} {
		x := newTUI(t, s, testFlow, key)
		out := x.run(t)
		mustContain(t, out, "prep ─▶ train ×2 ─▶ eval ×6", "[s] submit", "project (p)", "the draft is gone")
		s.fails("that draft is gone", "show", x.made[0])
		if t.Failed() {
			t.Fatalf("after %s", name)
		}
	}
	mustContain(t, s.ok("ps"), "no flow runs")
}

func TestSubmitTUIGroupsEditsAndSubmits(t *testing.T) {
	s := newTestService(t)
	x := newTUI(t, s, testFlow, "ggxes")
	x.ui.note = "by hand"
	x.lines = []string{"shard prep=2 pack eval=3", "shard prep=oops"}
	x.edits = []func(string) string{func(y string) string { return strings.Replace(y, "w: [1, 2, 3]", "w: [1, 2]", 1) }}
	out := x.run(t)
	mustContain(t, out,
		"prep: each split into 2 shards", "shard \"prep=oops\": write step=N",
		"8 to run", // 2 shards of prep, 2 train, 4 eval after the edit
		"submitted fr-", "8 runs started", "runq export fr-")
	fr := find(t, out, `fr-[0-9a-f]+`)
	mustContain(t, s.ok("ps"), fr, "by hand")
	exported := s.ok("export", fr)
	mustContain(t, exported, "w: [1, 2]")
	// Submitting ends the draft; leaving afterwards does not touch anything.
	s.fails("that draft is gone", "show", x.made[len(x.made)-1])
}

// Edits that do not plan leave the draft as it was and come back on [e].
func TestSubmitTUIKeepsEditsThatDoNotPlan(t *testing.T) {
	s := newTestService(t)
	x := newTUI(t, s, testFlow, "eeq")
	broken := strings.Replace(testFlow, "{{@prep}}", "{{@nope}}", 1)
	x.edits = []func(string) string{
		func(string) string { return broken },
		func(y string) string { return strings.Replace(y, "{{@nope}}", "{{@prep}} --again", 1) },
	}
	out := x.run(t)
	mustContain(t, out, "does not plan, so the draft is as before", "nope", "your edits were in the draft only")
	if len(x.saw) != 2 || x.saw[1] != broken {
		t.Fatalf("the editor reopens the edits, got %q", x.saw)
	}
	mustContain(t, out, "train {{@prep#1}} --again a")
}

// A file that does not plan at all can be fixed, or given a project.
func TestSubmitTUIStartsFromABrokenFile(t *testing.T) {
	s := newTestService(t)
	x := newTUI(t, s, strings.Replace(testFlow, "project: p\n", "project: gone\n", 1), "sp1q")
	out := x.run(t)
	mustContain(t, out, "the flow file does not plan", `project "gone" not found`, "nothing to submit yet", "[1] p", "project (p)", "9 to run")
}

// Past its hour the draft is planned again and shown before anything runs.
func TestSubmitTUIReplansAnExpiredDraft(t *testing.T) {
	s := newTestService(t)
	x := newTUI(t, s, testFlow, "ssq")
	key := x.ui.key
	x.ui.key = func() (byte, error) {
		if len(x.keys) == 3 { // gone behind the screen's back
			s.ok("draft", "discard", x.ui.draft.Draft.ID)
		}
		return key()
	}
	out := x.run(t)
	mustContain(t, out, "planned again; look once more", "submitted fr-")
	if len(x.made) != 2 || x.made[0] == x.made[1] {
		t.Fatalf("drafts on screen = %v", x.made)
	}
}

func TestSubmitTUIRequiresAnotherKeyAfterRevisionChange(t *testing.T) {
	s := newTestService(t)
	x := newTUI(t, s, testFlow, "sq")
	key := x.ui.key
	x.ui.key = func() (byte, error) {
		if len(x.keys) == 2 {
			s.ok("draft", "edit", x.ui.draft.Draft.ID, "--shard", "prep=2")
		}
		return key()
	}
	out := x.run(t)
	mustContain(t, out, "rev 1", "review the updated plan", "rev 2", "10 to run", "nothing submitted")
	mustContain(t, s.ok("ps"), "no flow runs")
}

// An edit of the file's project: counts, unless -p or [p] chose one.
func TestSubmitTUIProjectComesFromTheFile(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	s.ok("project", s.write(filepath.Join(dir, "p2.yaml"), "project_name: p2\nworking_dir: /w2\ntarget: fake\n"))
	text := strings.Replace(testFlow, "section: main\n", "", 1)
	x := newTUI(t, s, text, "eq")
	x.edits = []func(string) string{func(y string) string { return strings.Replace(y, "project: p\n", "project: p2\n", 1) }}
	mustContain(t, x.run(t), "project p → fake", "project p2 → fake", "project (p2)")
}
