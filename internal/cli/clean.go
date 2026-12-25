package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/utils"
)

// ── runq clean（issue 397203ea…7caa7c）──
//
// 删除语义 all-or-nothing：run 目录整个 + DB 记录，不可撤销。不提供
// 部分删除——目录布局自解释，要外科手术自己 cd。交互路径是层级 TUI
// （project → 流程运行 → 确认），预览尺寸全部来自账本（checkpoints 表 +
// ingest mark），选择阶段零 FS/SSH 接触。--yes 是脚本/cron 的非交互出口。

var cleanCmd = &cobra.Command{
	Use:   "clean",
	Short: "Delete runs and ALL their files (irreversible)",
	Long: `Delete the runs the selectors match: the whole run directory, its log, its
records, and flow runs left empty. THIS CANNOT BE UNDONE. Only settled runs
are deleted. Runs still in use keep all files, including checkpoints.
The preview lists what uses them.

Selectors (at least one required):
  --older-than <dur>   Runs that finished longer ago than this
  --orphan             Runs whose directory is gone
  --archived           Runs of archived flow runs
  --flow-run <fr-…>    Every run a flow run started (not the ones it reused)
  --run <tk-…>         One run

Modifiers:
  --checkpoints        Delete only <run dir>/checkpoints/* (keep logs,
                       results, outputs and records)
  --show               Preview what would be deleted (non-interactive)
  --yes                Skip the interactive flow and confirmations

Without --yes on a terminal, an interactive picker walks
project → flow run → confirmation.

Duration format: additive segments like 7d, 1m2w, 2w3d4h
  h = hours, d = days, w = weeks (7d), m = months (30d), y = years (365d)

Examples:
  runq clean --older-than 7d           # interactive picker
  runq clean --older-than 7d --show    # preview only
  runq clean --older-than 7d --yes     # delete everything matched (cron)
  runq clean --flow-run fr-1a2b --yes
  runq clean --checkpoints --older-than 7d --show   # checkpoint bytes + free space`,
	RunE: runClean,
}

func init() {
	cleanCmd.Flags().String("older-than", "", "Age threshold, e.g. 7d, 1m2w, 2w3d4h")
	cleanCmd.Flags().Bool("orphan", false, "Select runs whose directory is gone")
	cleanCmd.Flags().Bool("archived", false, "Select runs of archived flow runs")
	cleanCmd.Flags().String("flow-run", "", "Select every run this flow run (fr-…) started")
	cleanCmd.Flags().String("run", "", "Select one run (tk-…)")
	cleanCmd.Flags().Bool("checkpoints", false, "Delete only the runs' checkpoints/ contents; keep logs, results, outputs and records")
	cleanCmd.Flags().Bool("show", false, "Preview what would be deleted without deleting")
	cleanCmd.Flags().BoolP("yes", "y", false, "Skip the interactive flow and confirmations")
	cleanCmd.Flags().StringP("target", "t", "", "Only runs on this target")

	cleanCmd.GroupID = groupSetup
	rootCmd.AddCommand(cleanCmd)
}

func buildCleanOptions(cmd *cobra.Command) (backend.CleanOptions, error) {
	var opts backend.CleanOptions

	olderThan, _ := cmd.Flags().GetString("older-than")
	if olderThan != "" {
		dur, err := utils.ParseHumanDuration(olderThan)
		if err != nil {
			return opts, err
		}
		cutoff := time.Now().Add(-dur)
		opts.OlderThan = &cutoff
	}

	opts.Orphan, _ = cmd.Flags().GetBool("orphan")
	opts.Archived, _ = cmd.Flags().GetBool("archived")
	opts.JobID, _ = cmd.Flags().GetString("flow-run")
	opts.TaskID, _ = cmd.Flags().GetString("run")
	opts.Checkpoints, _ = cmd.Flags().GetBool("checkpoints")
	showOnly, _ := cmd.Flags().GetBool("show")
	opts.DryRun = showOnly

	// At least one selector must be given.
	if !opts.Orphan && !opts.Archived && opts.JobID == "" && opts.TaskID == "" && opts.OlderThan == nil {
		return opts, fmt.Errorf("at least one selector required: --older-than, --orphan, --archived, --flow-run, --run")
	}

	return opts, nil
}

// resolveCleanRefs turns --flow-run/--run short ids into full ids: the clean
// selectors match exactly, and a prefix that matched nothing would delete
// nothing without saying why.
func resolveCleanRefs(ctx context.Context, be backend.Backend, opts *backend.CleanOptions) error {
	var err error
	if opts.JobID != "" {
		if kindOf(opts.JobID) != refFlowRun {
			return wrongRef("--flow-run", "a flow run (fr-…)", opts.JobID)
		}
		if opts.JobID, err = resolveFlowRun(ctx, be, opts.JobID); err != nil {
			return err
		}
	}
	if opts.TaskID != "" {
		if kindOf(opts.TaskID) != refRun {
			return wrongRef("--run", "a run (tk-…)", opts.TaskID)
		}
		if opts.TaskID, err = resolveRun(ctx, be, opts.TaskID); err != nil {
			return err
		}
	}
	return nil
}

func runClean(cmd *cobra.Command, args []string) error {
	opts, err := buildCleanOptions(cmd)
	if err != nil {
		return err
	}

	return withBackend(cmd, func(be backend.Backend) error {
		if err := resolveCleanRefs(cmd.Context(), be, &opts); err != nil {
			return err
		}
		if opts.Checkpoints {
			return runCleanCheckpoints(cmd, be, opts)
		}
		// Always preview first — the ledger-backed dry run is cheap.
		previewOpts := opts
		previewOpts.DryRun = true
		result, err := be.Clean(cmd.Context(), previewOpts)
		if err != nil {
			return err
		}

		yes, _ := cmd.Flags().GetBool("yes")
		if !yes || opts.DryRun || len(result.Preview) == 0 {
			printCleanSkipped(result.Skipped)
		}
		if len(result.Preview) == 0 {
			fmt.Println("Nothing to clean.")
			return nil
		}

		// --show: print and stop.
		if opts.DryRun {
			printCleanPreview(result.Preview)
			return nil
		}

		execOpts := opts
		if !yes {
			if term.IsTerminal(int(os.Stdin.Fd())) {
				ids, ok := cleanPickerFlow(result.Preview, opts.OlderThan)
				if !ok {
					fmt.Println("Aborted.")
					return nil
				}
				// Exact-set execute: only what the user confirmed.
				execOpts = backend.CleanOptions{TaskIDs: ids, Target: opts.Target}
			} else {
				printCleanPreview(result.Preview)
				if !confirmYN(fmt.Sprintf("Delete %d runs and ALL their files? This cannot be undone.", len(result.Preview))) {
					fmt.Println("Aborted.")
					return nil
				}
				execOpts = cleanSelection(opts, result.Preview)
			}
		}

		result, err = be.Clean(cmd.Context(), execOpts)
		if err != nil {
			return err
		}

		printCleanSkipped(result.Skipped)
		fmt.Printf("Deleted %d runs, %d flow runs", result.Tasks, result.Jobs)
		if result.FreedBytes > 0 {
			fmt.Printf(", freed %s", humanBytes(result.FreedBytes))
		}
		fmt.Println()
		return cleanFailures(result)
	})
}

// runCleanCheckpoints is `clean --checkpoints`: list each flow run's
// checkpoint bytes and its filesystem's free space (measured on the target), confirm,
// delete. --yes skips the listing's du pass and deletes directly.
func runCleanCheckpoints(cmd *cobra.Command, be backend.Backend, opts backend.CleanOptions) error {
	yes, _ := cmd.Flags().GetBool("yes")
	execOpts := opts
	if !yes || opts.DryRun {
		previewOpts := opts
		previewOpts.DryRun = true
		result, err := be.Clean(cmd.Context(), previewOpts)
		if err != nil {
			return err
		}
		printCleanSkipped(result.Skipped)
		if len(result.CheckpointJobs) == 0 {
			fmt.Println("No checkpoints to clean.")
			return nil
		}
		total := printCheckpointPreview(result)
		if opts.DryRun {
			return nil
		}
		if !confirmYN(fmt.Sprintf("Delete the checkpoints listed above (%s)? Logs, results and outputs stay. This cannot be undone.", humanBytes(total))) {
			fmt.Println("Aborted.")
			return nil
		}
		execOpts = cleanSelection(opts, result.Preview)
	}
	result, err := be.Clean(cmd.Context(), execOpts)
	if err != nil {
		return err
	}
	printCleanSkipped(result.Skipped)
	if result.Tasks == 0 && len(result.Failures) == 0 {
		fmt.Println("No checkpoints to clean.")
		return nil
	}
	fmt.Printf("Deleted checkpoints of %d runs in %d flow runs, freed %s\n", result.Tasks, result.Jobs, humanBytes(result.FreedBytes))
	return cleanFailures(result)
}

// Confirming a listing must never add a previously protected run that
// became cleanable while the prompt was open.
func cleanSelection(opts backend.CleanOptions, preview []backend.CleanPreviewItem) backend.CleanOptions {
	exec := backend.CleanOptions{Target: opts.Target, Checkpoints: opts.Checkpoints}
	for _, p := range preview {
		exec.TaskIDs = append(exec.TaskIDs, p.TaskID)
	}
	return exec
}

func printCleanSkipped(skipped []backend.CleanSkip) {
	for _, s := range skipped {
		fmt.Printf("  kept %s (%s): %s\n", s.TaskID, s.JobID, s.Reason)
	}
}

// cleanFailures lists what a clean could not delete and fails the command:
// the records are gone, but those files may still take space.
func cleanFailures(r *backend.CleanResult) error {
	if len(r.Failures) == 0 {
		return nil
	}
	for _, f := range r.Failures {
		fmt.Fprintf(os.Stderr, "  not deleted: %s\n", f)
	}
	return fmt.Errorf("%d deletion(s) failed; the files above may still be on disk", len(r.Failures))
}

// printCheckpointPreview lists flow runs and filesystems; returns the total
// checkpoint bytes.
func printCheckpointPreview(r *backend.CleanResult) int64 {
	var total int64
	w := newTable()
	fmt.Fprintln(w, "FLOW RUN\tPROJECT\tRUNS\tCHECKPOINTS\tFILES\tFILESYSTEM")
	for _, j := range r.CheckpointJobs {
		if j.Bytes > 0 {
			total += j.Bytes
		}
		files := "unknown"
		if j.Files >= 0 {
			files = strconv.FormatInt(j.Files, 10)
		}
		mount := j.Mount
		if mount == "" {
			mount = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\n", j.JobID, j.Project, j.Tasks, humanBytes(j.Bytes), files, mount)
	}
	_ = w.Flush()
	if len(r.Filesystems) > 0 {
		fmt.Println("\nFree space now:")
		for _, f := range r.Filesystems {
			line := fmt.Sprintf("  %s on %s: %s free of %s (%.0f%%)", f.Mount, f.Target,
				humanBytes(f.FreeBytes), humanBytes(f.TotalBytes), 100*f.FreeBytesFrac())
			if f.InodesKnown {
				line += fmt.Sprintf(", %d of %d inodes free (%.0f%%)", f.FreeInodes, f.TotalInodes, 100*f.FreeInodesFrac())
			}
			fmt.Println(line)
		}
	}
	fmt.Printf("\nTotal: %s of checkpoints in %d flow runs\n", humanBytes(total), len(r.CheckpointJobs))
	return total
}

// ── hierarchical picker: project → flow run → confirm ────────────────────────

type cleanFlowRun struct {
	jobID   string
	tasks   []backend.CleanPreviewItem
	metricB int64
}

func (g cleanFlowRun) bytes() int64 { return g.metricB }

// cleanPickerFlow walks project → flow run (or Clear All) → confirmation
// and returns the exact set of run ids to delete.
func cleanPickerFlow(preview []backend.CleanPreviewItem, olderThan *time.Time) ([]string, bool) {
	// Group: project → flow runs (insertion-ordered, then sorted for stability).
	byProject := map[string]map[string]*cleanFlowRun{}
	for _, p := range preview {
		proj := p.Project
		if proj == "" {
			proj = "(unknown project)"
		}
		if byProject[proj] == nil {
			byProject[proj] = map[string]*cleanFlowRun{}
		}
		g := byProject[proj][p.JobID]
		if g == nil {
			g = &cleanFlowRun{jobID: p.JobID}
			byProject[proj][p.JobID] = g
		}
		g.tasks = append(g.tasks, p)
		g.metricB += p.MetricsBytes
	}

	// Level 1: project (skipped when there is only one).
	projects := make([]string, 0, len(byProject))
	for name := range byProject {
		projects = append(projects, name)
	}
	sort.Strings(projects)
	project := projects[0]
	if len(projects) > 1 {
		lines := make([]string, len(projects))
		for i, name := range projects {
			n := 0
			for _, g := range byProject[name] {
				n += len(g.tasks)
			}
			lines[i] = fmt.Sprintf("%-24s (%d runs found)", name, n)
		}
		idx, ok := selectOne("Select project", lines)
		if !ok {
			return nil, false
		}
		project = projects[idx]
	}

	// Level 2: flow runs of the project, plus Clear All on top.
	groups := make([]*cleanFlowRun, 0, len(byProject[project]))
	for _, g := range byProject[project] {
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].jobID < groups[j].jobID })

	totalTasks, totalBytes := 0, int64(0)
	for _, g := range groups {
		totalTasks += len(g.tasks)
		totalBytes += g.bytes()
	}

	lines := make([]string, 0, len(groups)+1)
	lines = append(lines, fmt.Sprintf("Clear All  (%d runs, %s)", totalTasks, humanBytes(totalBytes)))
	for _, g := range groups {
		lines = append(lines, fmt.Sprintf("%-12s %-20s metrics: %s; %d runs",
			g.jobID, groupReason(g), humanBytes(g.metricB), len(g.tasks)))
	}
	idx, ok := selectOne(fmt.Sprintf("Delete from %s — pick a flow run, or Clear All", project), lines)
	if !ok {
		return nil, false
	}

	// Level 3: confirmation (defaults to No; irreversibility spelled out).
	if idx == 0 {
		cutoff := ""
		if olderThan != nil {
			cutoff = fmt.Sprintf(" older than the cutoff (before %s)", olderThan.Format("2006-01-02 15:04"))
		}
		warn := fmt.Sprintf("WARNING: this cannot be undone!\nDelete ALL %d runs of %s%s — every file and record (%s)?",
			totalTasks, project, cutoff, humanBytes(totalBytes))
		if !confirmYN(warn) {
			return nil, false
		}
		ids := make([]string, 0, totalTasks)
		for _, g := range groups {
			for _, p := range g.tasks {
				ids = append(ids, p.TaskID)
			}
		}
		return ids, true
	}

	g := groups[idx-1]
	path := "(no files on disk)"
	if dir := firstTaskDir(g); dir != "" {
		path = filepath.Dir(dir) // the flow run's directory
	}
	warn := fmt.Sprintf("Delete flow run %s (%d runs, %s, path: %s)?\nThis cannot be undone — all files will be removed.",
		g.jobID, len(g.tasks), humanBytes(g.bytes()), path)
	if !confirmYN(warn) {
		return nil, false
	}
	ids := make([]string, 0, len(g.tasks))
	for _, p := range g.tasks {
		ids = append(ids, p.TaskID)
	}
	return ids, true
}

// groupReason says why a flow run's runs were selected.
func groupReason(g *cleanFlowRun) string {
	if len(g.tasks) > 0 {
		return cleanReason(g.tasks[0].Reason)
	}
	return ""
}

// cleanReason names a selector as the flags do (the service still says job
// and task).
func cleanReason(r string) string {
	switch r {
	case "job":
		return "flow-run"
	case "task":
		return "run"
	}
	return r
}

func firstTaskDir(g *cleanFlowRun) string {
	for _, p := range g.tasks {
		if p.TaskDir != "" {
			return p.TaskDir
		}
	}
	return ""
}

func printCleanPreview(items []backend.CleanPreviewItem) {
	fmt.Printf("%d runs:\n", len(items))
	for _, p := range items {
		detail := "all files"
		if p.Action == backend.CleanActionDBOnly {
			detail = "no files"
		}
		orphanTag := ""
		if p.Orphan {
			orphanTag = " [orphan]"
		}
		finished := ""
		if p.FinishedAt != nil {
			finished = " finished=" + time.Unix(*p.FinishedAt, 0).Format("2006-01-02 15:04")
		}
		size := ""
		if b := p.MetricsBytes; b > 0 {
			size = " ~" + humanBytes(b)
		}
		fmt.Printf("  %s  %-8s  (%s)%s%s  reason=%s%s\n",
			p.TaskID, p.Status, detail, size, orphanTag, cleanReason(p.Reason), finished)
	}
}

// confirmYN prints a warning and reads a y/N answer (default No).
func confirmYN(prompt string) bool {
	fmt.Printf("%s [y/N] ", prompt)
	reader := bufio.NewReader(os.Stdin)
	line, _ := reader.ReadString('\n')
	line = strings.TrimSpace(strings.ToLower(line))
	return line == "y" || line == "yes"
}
