package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"syscall"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

// submitTUI is the person's way in (`runq submit flow.yaml` at a terminal):
// the flow file becomes a draft, the screen shows exactly what `runq draft`
// prints, and one key decides. Leaving without submitting throws the draft
// away. Everything it touches is injected for tests.
type submitTUI struct {
	ctx         context.Context
	d           backend.Drafter
	out         io.Writer
	width       int
	key         func() (byte, error)                // one keypress
	ask         func(prompt string) (string, error) // one typed line
	edit        func(path string) error             // $EDITOR on a file
	projects    func() ([]string, error)            // candidates, best first
	fileWarning func(project string) string         // project.yaml changed since registration
	receipt     func(*backend.DraftSubmitResult) submitJSON
	note        string
	file        string // the flow file's path, for the closing hint

	req     backend.DraftRequest // Project is set only by -p or [p]: else the file decides
	project string               // the draft's project, or the file's while it does not plan
	draft   *backend.DraftResult
	planErr error
	edited  bool   // the draft's file differs from the one on disk
	pending string // temp file holding edits that did not plan
}

func (t *submitTUI) run() error {
	defer t.discard()
	t.plan()
	t.render()
	for {
		k, err := t.key()
		if err != nil {
			return err
		}
		switch k {
		case 's', 'S':
			done, err := t.submit()
			if done || err != nil {
				return err
			}
		case 'e', 'E':
			t.editFile()
		case 'g', 'G':
			t.group()
		case 'p', 'P':
			t.pickProject()
		case 'q', 'Q', 3, 4: // q, Ctrl-C, Ctrl-D
			fmt.Fprintln(t.out, "nothing submitted; the draft is gone")
			if t.edited {
				fmt.Fprintln(t.out, "(your edits were in the draft only)")
			}
			return nil
		default:
			continue
		}
		t.render()
	}
}

// discard drops the draft on the way out, however the way out is taken. A
// submitted draft is already gone.
func (t *submitTUI) discard() {
	if t.draft != nil {
		ctx := context.WithoutCancel(t.ctx)
		_ = t.d.DiscardDraft(ctx, t.draft.Draft.ID)
		t.draft = nil
	}
	if t.pending != "" {
		os.Remove(t.pending)
	}
}

// plan makes the draft from t.req; a plan error is shown, not fatal.
func (t *submitTUI) plan() {
	t.draft, t.planErr = nil, nil
	res, err := t.d.CreateDraft(t.ctx, t.req)
	if err != nil {
		t.planErr = err
		return
	}
	t.take(res)
}

func (t *submitTUI) take(res *backend.DraftResult) {
	t.draft = res
	t.project = res.Draft.Project
	t.req.Shards, t.req.Pack = res.Draft.Shards, res.Draft.Pack
	if t.fileWarning != nil {
		if w := t.fileWarning(res.Draft.Project); w != "" {
			res.Warnings = append(res.Warnings, w)
		}
	}
}

// A different revision needs its own keypress. Keep any pending editor
// buffer separate so a reload neither loses it nor applies it silently.
func (t *submitTUI) reloadConflict(err error) bool {
	if !errors.Is(err, backend.ErrDraftConflict) {
		return false
	}
	fmt.Fprintf(t.out, "%v\n", err)
	res, readErr := t.d.GetDraft(t.ctx, t.draft.Draft.ID)
	if readErr != nil {
		fmt.Fprintf(t.out, "could not reload the changed draft: %v\n", readErr)
		return true
	}
	if res.Source != t.req.Source {
		t.req.Source, t.edited = res.Source, true
	}
	t.take(res)
	fmt.Fprintln(t.out, "review the updated plan before submitting")
	return true
}

func (t *submitTUI) render() {
	fmt.Fprintln(t.out)
	project := t.project
	if project == "" {
		project = "none"
	}
	if t.draft != nil {
		printDraft(t.out, t.draft, t.width)
		fmt.Fprintf(t.out, "\n[s] submit  [e] edit  [g] shards and jobs  [p] project (%s)  [q] quit\n", project)
		return
	}
	fmt.Fprintf(t.out, "the flow file does not plan:\n  %v\n\n[e] edit  [p] project (%s)  [q] quit\n", t.planErr, project)
}

// submit reports done once the flow run exists. A draft that went idle past
// its hour is planned again and shown again: what was read may have changed.
func (t *submitTUI) submit() (bool, error) {
	if t.draft == nil {
		fmt.Fprintln(t.out, "nothing to submit yet")
		return false, nil
	}
	res, err := t.d.SubmitDraft(t.ctx, t.draft.Draft.ID, backend.DraftSubmitOptions{Rev: t.draft.Draft.Rev, Note: t.note})
	switch {
	case errors.Is(err, backend.ErrDraftGone):
		fmt.Fprintln(t.out, "the draft sat idle too long and was planned again; look once more")
		t.plan()
		return false, nil
	case t.reloadConflict(err):
		return false, nil
	case err != nil:
		fmt.Fprintf(t.out, "not submitted: %v\n", err)
		return false, nil
	}
	t.draft = nil
	printReceipt(t.out, t.receipt(res))
	if t.edited {
		fmt.Fprintf(t.out, "%s you edited the file here; write it back with: runq export %s -o %s\n", padRight("edits", 9), res.FlowRunID, t.file)
	}
	return true, nil
}

// editFile opens the draft's flow file in the editor and plans the result.
// Edits that do not plan stay in their temp file and reopen on the next [e].
func (t *submitTUI) editFile() {
	path := t.pending
	if path == "" {
		f, err := os.CreateTemp("", "runq-flow-*.yaml")
		if err != nil {
			fmt.Fprintf(t.out, "temp file: %v\n", err)
			return
		}
		_, _ = f.WriteString(t.req.Source)
		f.Close()
		path = f.Name()
	}
	t.pending = path
	if err := t.edit(path); err != nil {
		fmt.Fprintf(t.out, "editor: %v\n", err)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(t.out, "read %s: %v\n", path, err)
		return
	}
	text := string(data)
	if text == t.req.Source {
		os.Remove(path)
		t.pending = ""
		return
	}
	if t.draft != nil {
		res, err := t.d.EditDraft(t.ctx, t.draft.Draft.ID, backend.DraftEdit{Rev: t.draft.Draft.Rev, Source: &text})
		if errors.Is(err, backend.ErrDraftGone) {
			t.draft = nil // plan the edits as a new draft below
		} else if t.reloadConflict(err) {
			fmt.Fprintln(t.out, "[e] reopens your edits")
			return
		} else if err != nil {
			fmt.Fprintf(t.out, "the edited file does not plan, so the draft is as before:\n  %v\n[e] reopens your edits\n", err)
			return
		} else {
			t.take(res)
		}
	}
	os.Remove(path)
	t.pending = ""
	t.req.Source, t.edited = text, true
	if t.draft == nil {
		t.plan()
	}
}

// group changes how many runs a step splits into and shares jobs by.
func (t *submitTUI) group() {
	if t.draft == nil {
		return
	}
	line, err := t.ask("shard or pack a step, e.g. 'shard votes=3' or 'pack eval=9' (1 = undo): ")
	if err != nil || strings.TrimSpace(line) == "" {
		return
	}
	edit := backend.DraftEdit{Rev: t.draft.Draft.Rev}
	change := map[string][]string{}
	kind := ""
	for _, w := range strings.Fields(line) {
		if w == "shard" || w == "pack" {
			kind = w
			continue
		}
		if kind == "" {
			fmt.Fprintf(t.out, "start with shard or pack: %q\n", line)
			return
		}
		change[kind] = append(change[kind], w)
	}
	for kind, terms := range change {
		g, err := parseGrouping(kind, terms)
		if err != nil {
			fmt.Fprintln(t.out, strings.ReplaceAll(err.Error(), "--", ""))
			return
		}
		if kind == "shard" {
			edit.Shards = mergeGrouping(t.draft.Draft.Shards, g)
		} else {
			edit.Pack = mergeGrouping(t.draft.Draft.Pack, g)
		}
	}
	if edit.Shards == nil && edit.Pack == nil {
		return
	}
	res, err := t.d.EditDraft(t.ctx, t.draft.Draft.ID, edit)
	if t.reloadConflict(err) {
		return
	}
	if errors.Is(err, backend.ErrDraftGone) {
		t.req.Shards, t.req.Pack = edit.Shards, edit.Pack
		t.plan()
		return
	}
	if err != nil {
		fmt.Fprintf(t.out, "not changed: %v\n", err)
		return
	}
	t.take(res)
}

// pickProject lists up to 9 projects (this directory's first, then the most
// recently used) and plans with the chosen one. A draft keeps its project,
// so the old draft goes and a new one is made.
func (t *submitTUI) pickProject() {
	names, err := t.projects()
	if err != nil {
		fmt.Fprintf(t.out, "list projects: %v\n", err)
		return
	}
	if len(names) == 0 {
		fmt.Fprintln(t.out, "no projects registered (runq project project.yaml)")
		return
	}
	names = names[:min(len(names), 9)]
	for i, n := range names {
		fmt.Fprintf(t.out, "  [%d] %s\n", i+1, n)
	}
	fmt.Fprintln(t.out, "project number (any other key keeps the current one):")
	k, err := t.key()
	if err != nil || k < '1' || int(k-'0') > len(names) {
		return
	}
	chosen := names[k-'1']
	if chosen == t.project && t.draft != nil {
		return
	}
	if t.draft != nil {
		_ = t.d.DiscardDraft(t.ctx, t.draft.Draft.ID)
	}
	t.req.Project, t.project = chosen, chosen
	t.plan()
}

// ── wiring for the real terminal ──

// interactive reports whether a person is at the terminal: stdin and stdout
// both are one. Keys come from /dev/tty.
func interactive() (*os.File, bool) {
	if !term.IsTerminal(int(os.Stdout.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, false
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, false
	}
	return tty, true
}

// ttyKey reads one keypress from tty in raw mode, restoring it after.
func ttyKey(tty *os.File) func() (byte, error) {
	return func() (byte, error) {
		fd := int(tty.Fd())
		old, err := term.MakeRaw(fd)
		if err != nil {
			return 0, err
		}
		defer term.Restore(fd, old)
		var b [8]byte // an arrow key is several bytes: read them as one press
		n, err := tty.Read(b[:])
		if err != nil {
			return 0, err
		}
		if n > 1 {
			return 0, nil
		}
		return b[0], nil
	}
}

// ttyLine reads one line the terminal's normal way (with its editing keys).
func ttyLine(tty *os.File) func(string) (string, error) {
	return func(prompt string) (string, error) {
		fmt.Fprint(tty, prompt)
		line, err := bufio.NewReader(tty).ReadString('\n')
		return strings.TrimSpace(line), err
	}
}

// openEditor runs $VISUAL / $EDITOR (default vi) on path, attached to tty.
func openEditor(tty *os.File) func(string) error {
	return func(path string) error {
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if editor == "" {
			editor = "vi"
		}
		ed := exec.Command("sh", "-c", editor+` "$1"`, "sh", path)
		ed.Stdin, ed.Stdout, ed.Stderr = tty, tty, tty
		return ed.Run()
	}
}

// projectCandidates orders projects for the picker: those whose working_dir
// holds the current directory first, each group by most recent flow run.
func projectCandidates(ctx context.Context, be backend.Backend) func() ([]string, error) {
	return func() ([]string, error) {
		all, err := be.ListProjects(ctx)
		if err != nil {
			return nil, err
		}
		recent := map[string]int64{}
		if frs, err := be.ListFlowRuns(ctx, ""); err == nil {
			for _, fr := range frs {
				recent[fr.Project] = max(recent[fr.Project], fr.CreatedAt)
			}
		}
		here := map[string]bool{}
		if wd, err := os.Getwd(); err == nil {
			if m, err := be.MatchProjects(ctx, wd); err == nil {
				for _, p := range m {
					here[p.Name] = true
				}
			}
		}
		var names []string
		for _, p := range all {
			if !p.Archived {
				names = append(names, p.Name)
			}
		}
		sort.SliceStable(names, func(i, j int) bool {
			a, b := names[i], names[j]
			if here[a] != here[b] {
				return here[a]
			}
			return recent[a] > recent[b]
		})
		return names, nil
	}
}

// runSubmitTUI is `runq submit flow.yaml` at a terminal.
func runSubmitTUI(cmd *cobra.Command, tty *os.File, file, note string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	req := backend.DraftRequest{Source: string(data), SourcePath: sourcePath(file)}
	req.Project, _ = cmd.Flags().GetString("project")
	req.Section, _ = cmd.Flags().GetString("section")
	req.Target, _ = cmd.Flags().GetString("target")
	project := req.Project
	if project == "" { // for the key line when the file does not plan
		var head struct {
			Project string `yaml:"project"`
		}
		_ = yaml.Unmarshal(data, &head)
		project = head.Project
	}
	return withBackend(cmd, func(be backend.Backend) error {
		d, ok := be.(backend.Drafter)
		if !ok {
			return fmt.Errorf("this backend does not support drafts")
		}
		ui := &submitTUI{
			ctx: cmd.Context(), d: d, out: os.Stdout, width: graphWidth(), key: ttyKey(tty), ask: ttyLine(tty), edit: openEditor(tty),
			projects:    projectCandidates(cmd.Context(), be),
			fileWarning: func(project string) string { return projectFileWarning(cmd, project) },
			receipt: func(r *backend.DraftSubmitResult) submitJSON {
				return receiptOf(cmd.Context(), be, r)
			},
			req: req, project: project, note: note, file: file,
		}
		// A closed terminal or a kill ends the wait for a key: throw the
		// draft away then too (an hour idle would, anyway).
		gone := make(chan os.Signal, 1)
		signal.Notify(gone, syscall.SIGHUP, syscall.SIGTERM)
		defer signal.Stop(gone)
		done := make(chan error, 1)
		go func() { done <- ui.run() }()
		select {
		case err := <-done:
			return err
		case <-gone:
			ui.discard()
			return fmt.Errorf("interrupted; nothing submitted")
		}
	})
}
