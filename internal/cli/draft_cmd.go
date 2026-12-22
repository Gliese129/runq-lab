package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/dashboard"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/spf13/cobra"
)

// ── runq draft (approach/draft-submit-two-stage, draft-ephemeral) ──

var draftCmd = &cobra.Command{
	Use:   "draft <flow.yaml | -> | draft --from <fr-…>",
	Short: "Plan a flow file: what runs, what is reused; split long runs (--shard), pack short ones (--pack)",
	Long: `Expand a flow file ('-' reads stdin) into a draft: the run graph, what each
cell does (run anew, or reuse an earlier run) and why, the checks, and how
runs are grouped into scheduler jobs. It is exactly what submitting does.

The project must be explicit: the file's project:, or -p.

--from runs a flow run's failed and killed runs again, with the flow file it
was submitted with; of a run split into shards, only the shards that failed.
What succeeded is reused, unless you name it with --run or force everything
with --all. Runs that read a run that starts anew start anew too.

--shard step=N splits each run of a step into N runs (the script reads
RUNQ_SHARD and RUNQ_NUM_SHARDS; their results fill one cell). --pack step=N
puts N runs of a step into one scheduler job, one after another: the job's time
limit must cover all N, and they must ask the scheduler for the same things.
The grouping belongs to the draft, never to the flow file.

A draft lives in the runq service's memory: submitting or discarding ends it,
and so does an hour without activity or a service restart.`,
	Example: `  runq draft flows/lang-reward.yaml
  runq draft flow.yaml --shard votes=3 --pack eval=9
  runq draft --from fr-1a2b3c4d
  runq draft --from fr-1a2b3c4d --run tk-5e6f7a8b
  runq draft edit dr-8f2b0a1c -f flow.yaml
  runq submit dr-8f2b0a1c`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		from, _ := cmd.Flags().GetString("from")
		if len(args) == 0 && from == "" {
			return cmd.Help()
		}
		shards, pack, err := groupingFlags(cmd)
		if err != nil {
			return err
		}
		if from != "" {
			return draftFrom(cmd, args, from, shards, pack)
		}
		for _, f := range []string{"all", "run"} {
			if cmd.Flags().Changed(f) {
				return fmt.Errorf("--%s picks runs of a flow run: use it with --from fr-…", f)
			}
		}
		if k := kindOf(args[0]); k == refFlowRun {
			return fmt.Errorf("to run %s again: runq draft --from %s [--run tk-… | --all]", args[0], args[0])
		}
		data, err := readSource(args[0])
		if err != nil {
			return err
		}
		req := backend.DraftRequest{Source: string(data), SourcePath: sourcePath(args[0]), Shards: shards, Pack: pack}
		req.Project, _ = cmd.Flags().GetString("project")
		req.Section, _ = cmd.Flags().GetString("section")
		req.Target, _ = cmd.Flags().GetString("target")
		return withDrafter(cmd, func(d backend.Drafter) error {
			res, err := d.CreateDraft(cmd.Context(), req)
			if err != nil {
				return err
			}
			if w := projectFileWarning(cmd, res.Draft.Project); w != "" {
				res.Warnings = append(res.Warnings, w)
			}
			return showDraftResult(cmd, d, res)
		})
	},
}

func draftFrom(cmd *cobra.Command, args []string, from string, shards, pack map[string]int) error {
	if len(args) > 0 {
		return fmt.Errorf("give a flow file or --from, not both: --from uses the flow file %s was submitted with", from)
	}
	for _, f := range []string{"project", "section", "target"} {
		if cmd.Flags().Changed(f) {
			return fmt.Errorf("--from keeps the flow run's %s; to change it, runq export %s -o flow.yaml and draft the file", f, from)
		}
	}
	if kindOf(from) != refFlowRun {
		return wrongRef("--from", "a flow run (fr-…)", from)
	}
	all, _ := cmd.Flags().GetBool("all")
	runs, _ := cmd.Flags().GetStringArray("run")
	if all && len(runs) > 0 {
		return fmt.Errorf("give --all or --run, not both")
	}
	for _, r := range runs {
		if kindOf(r) != refRun {
			return wrongRef("--run", "a run (tk-…)", r)
		}
	}
	req := backend.RerunRequest{FlowRun: from, Runs: runs, All: all, Shards: shards, Pack: pack}
	return withDrafter(cmd, func(d backend.Drafter) error {
		res, err := d.RerunDraft(cmd.Context(), req)
		if err != nil {
			return err
		}
		return showDraftResult(cmd, d, res)
	})
}

func readSource(src string) ([]byte, error) {
	if src == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(src)
}

// sourcePath is the path recorded with a flow ("" for stdin): it names a
// flow without name: and is what section rules on paths match.
func sourcePath(arg string) string {
	if arg == "-" {
		return ""
	}
	return filepath.ToSlash(arg)
}

// showDraftResult prints a draft the same way wherever it comes from: made,
// edited or shown.
func showDraftResult(cmd *cobra.Command, d backend.Drafter, res *backend.DraftResult) error {
	base := ""
	if be, ok := d.(backend.Backend); ok {
		base = dashboardBase(cmd.Context(), be)
	}
	url := dashboard.DraftURL(base, res.Draft.ID)
	if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
		printJSONOr(cmd, struct {
			*backend.DraftResult
			URL string `json:"url,omitempty"`
		}{res, url}, func() any { return compactDraft(res, url) })
		return nil
	}
	printDraft(os.Stdout, res, graphWidth())
	if url != "" {
		fmt.Printf("%s %s\n", padRight("review", 9), url)
	}
	fmt.Printf("%s runq submit %s\n", padRight("next", 9), res.Draft.ID)
	return nil
}

// withDrafter runs fn with the draft service. A draft that is gone answers
// in terms of what to do next.
func withDrafter(cmd *cobra.Command, fn func(backend.Drafter) error) error {
	return withBackend(cmd, func(be backend.Backend) error {
		d, ok := be.(backend.Drafter)
		if !ok {
			return fmt.Errorf("this backend does not support drafts")
		}
		return draftError(fn(d))
	})
}

func draftError(err error) error {
	switch {
	case errors.Is(err, backend.ErrDraftGone):
		return errGone{err}
	case errors.Is(err, backend.ErrDraftConflict):
		return fmt.Errorf("%w; look at it again with runq show dr-…", err)
	}
	return err
}

// errGone keeps the sentinel and says it in the CLI's words.
type errGone struct{ error }

func (e errGone) Unwrap() error { return e.error }
func (e errGone) Error() string {
	return "that draft is gone: it was submitted or discarded, sat idle for an hour, or the service restarted. Make it again: runq draft <flow.yaml>"
}

func showDraft(cmd *cobra.Command, id string) error {
	return withDrafter(cmd, func(d backend.Drafter) error {
		res, err := d.GetDraft(cmd.Context(), id)
		if err != nil {
			return err
		}
		if y, _ := cmd.Flags().GetBool("yaml"); y {
			_, err := io.WriteString(os.Stdout, res.Source)
			return err
		}
		if p, _ := cmd.Flags().GetBool("preview"); p {
			_, err := io.WriteString(os.Stdout, res.Preview)
			return err
		}
		return showDraftResult(cmd, d, res)
	})
}

var draftEditCmd = &cobra.Command{
	Use:   "edit <dr-…> [-f flow.yaml] [--shard step=N] [--pack step=N]",
	Short: "Replace a draft's flow file, or change its grouping into runs and jobs",
	Long: `-f replaces the flow file the draft expands ('-' reads stdin); the file on disk
stays as it is. --shard and --pack change the named steps (N=1 undoes it) and
leave the others. Read the draft's current file with: runq show dr-… --yaml

--rev N refuses if the draft has changed since you read rev N.`,
	Example: `  runq draft edit dr-8f2b0a1c --shard votes=3 --pack eval=9
  runq show dr-8f2b0a1c --yaml > flow.yaml && runq draft edit dr-8f2b0a1c -f flow.yaml`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if kindOf(args[0]) != refDraft {
			return wrongRef("draft edit", "a draft (dr-…)", args[0])
		}
		shards, pack, err := groupingFlags(cmd)
		if err != nil {
			return err
		}
		file, _ := cmd.Flags().GetString("file")
		if file == "" && shards == nil && pack == nil {
			return fmt.Errorf("nothing to change: give -f <flow.yaml>, --shard step=N or --pack step=N")
		}
		var edit backend.DraftEdit
		if file != "" {
			data, err := readSource(file)
			if err != nil {
				return err
			}
			text := string(data)
			edit.Source = &text
		}
		edit.Rev, _ = cmd.Flags().GetInt("rev")
		return withDrafter(cmd, func(d backend.Drafter) error {
			cur, err := d.GetDraft(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if edit.Rev == 0 {
				edit.Rev = cur.Draft.Rev
			}
			edit.Shards = mergeGrouping(cur.Draft.Shards, shards)
			edit.Pack = mergeGrouping(cur.Draft.Pack, pack)
			res, err := d.EditDraft(cmd.Context(), args[0], edit)
			if err != nil {
				return err
			}
			return showDraftResult(cmd, d, res)
		})
	},
}

// groupingFlags reads --shard and --pack (step=N, repeatable).
func groupingFlags(cmd *cobra.Command) (shards, pack map[string]int, err error) {
	s, _ := cmd.Flags().GetStringArray("shard")
	p, _ := cmd.Flags().GetStringArray("pack")
	if shards, err = parseGrouping("shard", s); err != nil {
		return nil, nil, err
	}
	pack, err = parseGrouping("pack", p)
	return shards, pack, err
}

func parseGrouping(flag string, terms []string) (map[string]int, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	out := map[string]int{}
	for _, t := range terms {
		step, n, ok := strings.Cut(t, "=")
		k, err := strconv.Atoi(strings.TrimSpace(n))
		if step = strings.TrimSpace(step); !ok || err != nil || k < 1 || step == "" {
			return nil, fmt.Errorf("--%s %q: write step=N with N ≥ 1 (1 = none), e.g. --%s eval=3", flag, t, flag)
		}
		out[step] = k
	}
	return out, nil
}

// mergeGrouping applies changes over the draft's grouping: the edit API
// takes the whole grouping, the flags name only what changes. nil = no edit.
func mergeGrouping(cur, change map[string]int) map[string]int {
	if change == nil {
		return nil
	}
	out := map[string]int{}
	for k, v := range cur {
		out[k] = v
	}
	for k, v := range change {
		out[k] = v
	}
	return out
}

var draftDiscardCmd = &cobra.Command{
	Use:   "discard <dr-…>",
	Short: "Throw a draft away now instead of letting it expire",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withDrafter(cmd, func(d backend.Drafter) error {
			if err := d.DiscardDraft(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Printf("discarded %s\n", args[0])
			return nil
		})
	},
}

func addGroupingFlags(cmd *cobra.Command) {
	cmd.Flags().StringArray("shard", nil, "step=N: split each run of the step into N runs (repeatable)")
	cmd.Flags().StringArray("pack", nil, "step=N: N runs of the step per scheduler job (repeatable)")
}

func init() {
	draftCmd.Flags().StringP("project", "p", "", "project (name or pj-…); default: the flow file's project:")
	draftCmd.Flags().StringP("section", "s", "", "section to file the flow under (must exist); default: section:, else the project's rules")
	draftCmd.Flags().StringP("target", "t", "", "run on this target instead of the flow file's or the project's")
	draftCmd.Flags().String("from", "", "run this flow run (fr-…) again")
	draftCmd.Flags().Bool("all", false, "with --from: every run again, also what succeeded")
	draftCmd.Flags().StringArray("run", nil, "with --from: this run (tk-…) again although it succeeded, along with the failed ones (repeatable)")
	addGroupingFlags(draftCmd)
	addJSONFlags(draftCmd, "output JSON")
	draftEditCmd.Flags().StringP("file", "f", "", "the new flow file ('-' = stdin)")
	addGroupingFlags(draftEditCmd)
	draftEditCmd.Flags().Int("rev", 0, "refuse unless the draft is still at this rev")
	addJSONFlags(draftEditCmd, "output JSON")
	draftCmd.AddCommand(draftEditCmd, draftDiscardCmd)
	draftCmd.GroupID = groupAdvanced
	rootCmd.AddCommand(draftCmd)
}

// projectFileWarning: runq never re-reads project.yaml, so when the file a
// project was registered from has changed since, say how to apply it.
func projectFileWarning(cmd *cobra.Command, project string) string {
	var out string
	_ = withBackend(cmd, func(be backend.Backend) error {
		cfg, err := be.GetProject(cmd.Context(), project)
		if err != nil || cfg.SourcePath == "" || cfg.SourceSHA == "" {
			return nil
		}
		data, err := os.ReadFile(cfg.SourcePath)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != cfg.SourceSHA {
			out = fmt.Sprintf("%s changed since project %s was registered; apply it with: runq project %s", cfg.SourcePath, project, utils.ShellQuote(cfg.SourcePath))
		}
		return nil
	})
	return out
}
