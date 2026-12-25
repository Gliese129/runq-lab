package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/dashboard"
	"github.com/gliese129/runq-lab/internal/preflight"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/spf13/cobra"
)

var submitCmd = &cobra.Command{
	Use:   "submit <dr-…> | submit <flow.yaml>",
	Short: "Submit a draft as one flow run; at a terminal, review a flow file and submit it",
	Long: `Submit a draft made by 'runq draft': it becomes one flow run (fr-…), made of
the runs it starts and the earlier runs it reuses. Submitting the same draft
again within the hour returns the same flow run while the service stays up.
--rev N submits only the revision you reviewed. If the plan grows or its
inputs or execution settings change, runq stops and updates the draft.
Review it with 'runq show dr-…' and submit with the new --rev.

At a terminal, 'runq submit flow.yaml' shows the draft and waits for a key:

  s submit   e edit the flow file   g group runs into shards and jobs
  p project  q quit (the draft is thrown away)

Scripts and agents use 'runq draft flow.yaml', then 'runq submit dr-…'.`,
	Example: `  runq draft flow.yaml && runq submit dr-8f2b0a1c
  runq submit dr-8f2b0a1c --note "lr swept again after the cache fix" --json
  runq submit flow.yaml`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var opts backend.DraftSubmitOptions
		opts.Rev, _ = cmd.Flags().GetInt("rev")
		opts.Note, _ = cmd.Flags().GetString("note")
		switch k := kindOf(args[0]); k {
		case refDraft:
			for _, f := range []string{"project", "section", "target"} {
				if cmd.Flags().Changed(f) {
					return fmt.Errorf("a draft keeps the %s it was made with; make another one: runq draft <flow.yaml> --%s …", f, f)
				}
			}
			return submitDraft(cmd, args[0], opts)
		case refName:
		default:
			return wrongRef("submit", "a draft (dr-…) or a flow file", args[0])
		}
		jsonOut, _ := cmd.Flags().GetBool("json")
		tty, ok := interactive()
		if !ok || jsonOut {
			return fmt.Errorf("outside a terminal, submit takes a draft: runq draft %s, then runq submit dr-…", args[0])
		}
		defer tty.Close()
		if opts.Rev > 0 {
			return fmt.Errorf("--rev goes with a draft (dr-…)")
		}
		return runSubmitTUI(cmd, tty, args[0], opts.Note)
	},
}

// submitJSON is the submit receipt with where to look next.
type submitJSON struct {
	*backend.DraftSubmitResult
	Tables []tableRefJSON `json:"tables,omitempty"`
	URL    string         `json:"url,omitempty"`
}

type tableRefJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func submitDraft(cmd *cobra.Command, id string, opts backend.DraftSubmitOptions) error {
	return withDrafter(cmd, func(d backend.Drafter) error {
		res, err := d.SubmitDraft(cmd.Context(), id, opts)
		if err != nil {
			return err
		}
		be, _ := d.(backend.Backend)
		receipt := receiptOf(cmd.Context(), be, res)
		if jsonOut, _ := cmd.Flags().GetBool("json"); jsonOut {
			writeJSON(os.Stdout, receipt)
			return nil
		}
		printReceipt(os.Stdout, receipt)
		printGPUHint(cmd.Context(), be)
		return nil
	})
}

// receiptOf adds the tables the flow run fills and its page: what a person
// or an agent reaches for next. Both are best-effort; the submit is done.
func receiptOf(ctx context.Context, be backend.Backend, res *backend.DraftSubmitResult) submitJSON {
	out := submitJSON{DraftSubmitResult: res}
	if be == nil {
		return out
	}
	d, err := be.GetFlowRun(ctx, res.FlowRunID)
	if err != nil {
		return out
	}
	out.Tables = tablesOf(d)
	out.URL = dashboard.FlowRunURL(dashboardBase(ctx, be), d.FlowRun.Project, d.FlowRun.ID)
	return out
}

func tablesOf(d *backend.FlowRunDetail) []tableRefJSON {
	var out []tableRefJSON
	for _, st := range d.Steps {
		if st.ExperimentID != "" {
			out = append(out, tableRefJSON{ID: st.ExperimentID, Name: st.Table})
		}
	}
	return out
}

func printReceipt(w io.Writer, r submitJSON) {
	verb := "submitted"
	if r.AlreadySubmitted {
		verb = "already submitted"
	}
	fmt.Fprintf(w, "%s %s · %d runs started, %d reused\n", verb, utils.IDColor(r.FlowRunID), r.NewRuns, r.Reused)
	for i, t := range r.Tables {
		fmt.Fprintf(w, "%s %s %s\n", padRight(firstOnly(i, "tables"), 9), utils.IDColor(t.ID), t.Name)
	}
	printPreflightWarnings(w, r.PreflightWarnings)
	if r.URL != "" {
		fmt.Fprintf(w, "%s %s\n", padRight("page", 9), r.URL)
	}
	fmt.Fprintf(w, "%s runq ps %s\n", padRight("next", 9), r.FlowRunID)
}

// printPreflightWarnings lists a submit's preflight warnings: it went
// through anyway; they say what may fail once it runs.
func printPreflightWarnings(w io.Writer, warns []preflight.CheckResult) {
	if len(warns) == 0 {
		return
	}
	fmt.Fprintf(w, "%s submitted with %d warning(s):\n", padRight("checks", 9), len(warns))
	for _, l := range strings.Split(strings.TrimRight(preflight.Format(warns), "\n"), "\n") {
		fmt.Fprintf(w, "  %s\n", l)
	}
}

// printGPUHint says whether the new runs will wait for a GPU (local GPU
// targets only; HPC backends report no slots and stay silent).
func printGPUHint(ctx context.Context, be backend.Backend) {
	if be == nil {
		return
	}
	gpus, err := be.GPUStatus(ctx)
	if err != nil || len(gpus) == 0 {
		return
	}
	free := 0
	for _, g := range gpus {
		if g.TaskID == "" {
			free++
		}
	}
	if free < len(gpus) {
		fmt.Printf("%s %d of %d free; runs queue for the rest\n", padRight("gpus", 9), free, len(gpus))
	}
}

func init() {
	submitCmd.Flags().Int("rev", 0, "with dr-…: refuse unless the draft is still at this rev")
	submitCmd.Flags().StringP("note", "n", "", "why this flow run (shown with it)")
	submitCmd.Flags().StringP("project", "p", "", "with a flow file: project (default: the file's project:)")
	submitCmd.Flags().StringP("section", "s", "", "with a flow file: section to file the flow under")
	submitCmd.Flags().StringP("target", "t", "", "with a flow file: run on this target")
	addJSONFlags(submitCmd, "output JSON (--detail adds nothing)")
	submitCmd.GroupID = groupDaily
	rootCmd.AddCommand(submitCmd)
}
