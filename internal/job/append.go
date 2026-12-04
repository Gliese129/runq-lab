package job

import (
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
)

// Appending to a job (`runq draft job.yaml --into jb…`): one experiment = one
// job that keeps growing. A cell is a run name. A planned row whose name the
// job already has is a new version of that cell, and it must keep the cell's
// params apart from the scheduler-only ones (walltime, reservation id …);
// the command may change and is only flagged.

const (
	CellNew        = "new"
	CellNewVersion = "new_version" // the selected version failed or was killed
	CellSkipped    = "skipped"     // succeeded, or a version is queued or running
	CellRerun      = "rerun"       // succeeded, run again on request (--rerun)
)

// ExistingCell is a cell of the target job, described by its selected version.
type ExistingCell struct {
	Name     string
	TaskID   string // the selected version
	Status   string // its status
	InFlight bool   // some version is still queued or running
	Params   TaskParams
	Command  string // the command template its version was submitted with
	// Rules its version's command rendered under (SubmittedRules); nil:
	// the planned rules.
	Rules *CommandRules
}

// CellClass is the verdict for one planned row.
type CellClass struct {
	Run    string `json:"run"`
	Class  string `json:"class"`
	TaskID string `json:"task_id,omitempty"` // the cell's selected version
	Status string `json:"status,omitempty"`  // its status
	// CommandChanged: this version runs another command than the cell's
	// selected one (allowed, shown next to the cell).
	CommandChanged bool `json:"command_changed,omitempty"`
	// LooksLike: a new cell whose experiment params are those of this
	// existing cell — only infra or external params differ, so it is most
	// likely that cell run another way (a new version under its name).
	LooksLike string `json:"looks_like,omitempty"`
}

// AppendSummary is what an append would do (preview) or did (submit).
type AppendSummary struct {
	Into       string      `json:"into"`
	Batch      int         `json:"batch"` // the submission number it gets
	New        int         `json:"new"`
	NewVersion int         `json:"new_version"`
	Skipped    int         `json:"skipped"`
	Rerun      int         `json:"rerun"`
	Cells      []CellClass `json:"cells"`
}

// Submits reports how many versions the append creates.
func (s AppendSummary) Submits() int { return s.New + s.NewVersion + s.Rerun }

// Line is the one-line count used by CLI output and previews.
func (s AppendSummary) Line() string {
	line := fmt.Sprintf("new %d, new_version %d, skipped %d", s.New, s.NewVersion, s.Skipped)
	if s.Rerun > 0 {
		line += fmt.Sprintf(", rerun %d", s.Rerun)
	}
	return line
}

// SameCommand reports whether two command templates run the same command
// for a cell with these params: both are rendered as a submission renders
// them (rules.Render, the one path from template to what runs: scheduler
// params left out, flags as bare switches) and the results compared as
// written. '$VAR' and "$VAR" differ, as do 'a  b' and 'a b', and `--sample`
// and `--sample=true`; a template that cannot render (an unknown
// placeholder) is compared as written.
func SameCommand(a, b string, params TaskParams, rules CommandRules) bool {
	return SameCommandUnder(a, rules, b, rules, params)
}

// SameCommandUnder is SameCommand for two submissions, each rendered under
// the rules it ran with (SubmittedRules): a flag spelled `--sample` then
// and `--sample=true` now differs even after the project changes style.
func SameCommandUnder(a string, ra CommandRules, b string, rb CommandRules, params TaskParams) bool {
	if a == b && sameRules(ra, rb) {
		return true
	}
	outA, errA := ra.Render(a, params)
	outB, errB := rb.Render(b, params)
	if errA != nil || errB != nil {
		return false
	}
	return outA == outB
}

// deref is *p, or def when p is nil.
func deref[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

func sameRules(a, b CommandRules) bool {
	return maps.Equal(a.Exclude, b.Exclude) && maps.Equal(a.Flags, b.Flags)
}

// paramDiff lists the params (those in exclude left out) whose values
// differ between a planned row and the cell it names.
func paramDiff(row, cell TaskParams, exclude map[string]bool) []string {
	keys := map[string]bool{}
	for k := range row {
		keys[k] = true
	}
	for k := range cell {
		keys[k] = true
	}
	var out []string
	for k := range keys {
		if exclude[k] {
			continue
		}
		a, inRow := row[k]
		b, inCell := cell[k]
		switch {
		case inRow && inCell && SameValue(a, b):
		case !inCell:
			out = append(out, fmt.Sprintf("%s=%s (the cell has none)", k, FormatValue(a)))
		case !inRow:
			out = append(out, fmt.Sprintf("%s (the cell has %s)", k, FormatValue(b)))
		default:
			out = append(out, fmt.Sprintf("%s=%s (the cell has %s)", k, FormatValue(a), FormatValue(b)))
		}
	}
	sort.Strings(out)
	return out
}

// ClassifyCells sorts planned rows against the job's cells. rerun names
// succeeded cells to run again; command is this submission's template. A row
// that names a cell with other params, or a rerun of a cell that is not
// there or still running, is a plan error.
func ClassifyCells(rows []Row, existing []ExistingCell, rules CommandRules, rerun []string, command string) ([]CellClass, error) {
	byName := make(map[string]ExistingCell, len(existing))
	for _, e := range existing {
		byName[e.Name] = e
	}
	again := map[string]bool{}
	var problems []string
	for _, name := range rerun {
		e, ok := byName[name]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("--rerun %q: the job has no such cell", name))
		case e.InFlight:
			problems = append(problems, fmt.Sprintf("--rerun %q: a version is still queued or running; kill it first", name))
		}
		again[name] = true
	}
	notCell := rules.NotCell()
	out := make([]CellClass, len(rows))
	for i, r := range rows {
		c := CellClass{Run: r.Run, Class: CellNew}
		e, ok := byName[r.Run]
		if !ok {
			c.LooksLike = sameCellAs(r, existing, rules, command)
		}
		if ok {
			if diff := paramDiff(r.Params, e.Params, notCell); len(diff) > 0 {
				problems = append(problems, fmt.Sprintf("row %q names an existing cell with other params: %s — if these only change how the cell runs (parallelism, GPUs, memory, output directory), mark them `scope: infra` in project.yaml and keep the name; if they change what the cell is, it is a new cell: give the row a new name", r.Run, strings.Join(diff, ", ")))
			}
			c.TaskID, c.Status = e.TaskID, e.Status
			switch {
			case e.InFlight:
				c.Class = CellSkipped
			case e.Status == "success" && again[r.Run]:
				c.Class = CellRerun
			case e.Status == "success":
				c.Class = CellSkipped
			default:
				c.Class = CellNewVersion
			}
			if c.Class != CellSkipped && command != "" && e.Command != "" && !SameCommandUnder(command, rules, e.Command, deref(e.Rules, rules), r.Params) {
				c.CommandChanged = true
			}
		}
		out[i] = c
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "\n"))
	}
	return out, nil
}

// sameCellAs names the existing cell whose experiment params and command
// equal the row's (external and infra params left out), or "" when none
// does: cells that differ only in their command (another eval script) are
// different cells.
func sameCellAs(r Row, existing []ExistingCell, rules CommandRules, command string) string {
	notCell := rules.NotCell()
	if r.Command != "" {
		command = r.Command
	}
	for _, e := range existing {
		if len(paramDiff(r.Params, e.Params, notCell)) > 0 {
			continue
		}
		if command != "" && e.Command != "" && !SameCommandUnder(command, rules, e.Command, deref(e.Rules, rules), r.Params) {
			continue
		}
		return e.Name
	}
	return ""
}

// SummarizeCells counts the verdicts.
func SummarizeCells(into string, batch int, cells []CellClass) AppendSummary {
	s := AppendSummary{Into: into, Batch: batch, Cells: cells}
	for _, c := range cells {
		switch c.Class {
		case CellNew:
			s.New++
		case CellNewVersion:
			s.NewVersion++
		case CellSkipped:
			s.Skipped++
		case CellRerun:
			s.Rerun++
		}
	}
	return s
}

// ErrNothingToAppend: every planned cell already succeeded or is running.
var ErrNothingToAppend = errors.New("nothing to append")

// NothingToAppendError explains ErrNothingToAppend for s.
func NothingToAppendError(s AppendSummary) error {
	return fmt.Errorf("%w: all %d cells in %s already succeeded or are still running (--rerun <cell> runs a succeeded one again)", ErrNothingToAppend, len(s.Cells), s.Into)
}

// Report is the append block of previews and `show dr…`: the counts, then
// one line per cell that gets a new version or is skipped.
func (s AppendSummary) Report() string {
	out := fmt.Sprintf("append to %s as submission %d: %s\n", s.Into, s.Batch, s.Line())
	for _, c := range s.Cells {
		note := ""
		if c.CommandChanged {
			note = " (command differs from the selected version)"
		}
		switch c.Class {
		case CellNew:
			if c.LooksLike != "" {
				out += fmt.Sprintf("  new cell %q has the experiment params of %q (only infra/external params differ): to run that cell another way, keep its name %q\n", c.Run, c.LooksLike, c.LooksLike)
			}
		case CellSkipped:
			out += fmt.Sprintf("  skip %q: version %s is %s\n", c.Run, c.TaskID, c.Status)
		case CellNewVersion:
			out += fmt.Sprintf("  new version of %q: the selected one (%s) %s%s\n", c.Run, c.TaskID, c.Status, note)
		case CellRerun:
			out += fmt.Sprintf("  rerun %q: new version after %s%s\n", c.Run, c.TaskID, note)
		}
	}
	return out
}
