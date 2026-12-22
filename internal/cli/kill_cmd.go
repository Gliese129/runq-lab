package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/spf13/cobra"
)

var killCmd = &cobra.Command{
	Use:   "kill <fr-…>",
	Short: "Stop a whole flow run; runs another flow run needs go on unless --shared",
	Long: `Stop a flow run. Its running runs are cancelled on their target, its pending
ones never start, and the flow run ends as killed, whatever had succeeded by
then. Runs that another flow run needs too keep going, and the output names
them; with --shared they are stopped as well, which that flow run loses.

Runs are stopped by the whole flow run, not one by one. To run part of it
again afterwards: runq draft --from fr-…`,
	Args: cobra.ExactArgs(1),
	RunE: runKill,
}

func runKill(cmd *cobra.Command, args []string) error {
	ref := args[0]
	jsonOut, _ := cmd.Flags().GetBool("json")
	stopShared, _ := cmd.Flags().GetBool("shared")
	return withBackend(cmd, func(be backend.Backend) error {
		ctx := cmd.Context()
		switch kindOf(ref) {
		case refFlowRun:
		case refRun:
			if v, err := be.GetTask(ctx, ref); err == nil {
				return fmt.Errorf("kill stops a whole flow run, not one run: %s is in %s (runq kill %s)", v.ID, v.FlowRunID, v.FlowRunID)
			}
			return wrongRef("kill", "a flow run (fr-…)", ref)
		default:
			return wrongRef("kill", "a flow run (fr-…)", ref)
		}
		d, err := be.GetFlowRun(ctx, ref)
		if err != nil {
			return err
		}
		id := d.FlowRun.ID
		running, pending := 0, 0
		kept, users := []string{}, []string{}
		for _, t := range d.Tasks {
			switch t.Status {
			case "success", "failed", "killed":
				continue
			}
			for _, u := range t.SharedWith {
				if !slices.Contains(users, u.ID) {
					users = append(users, u.ID)
				}
			}
			if len(t.SharedWith) > 0 && !stopShared {
				kept = append(kept, t.ID)
				continue
			}
			if t.Status == "pending" {
				pending++
			} else {
				running++
			}
		}
		if running+pending > 0 {
			// A partial failure ("killed 2; could not cancel 2: …") is the
			// service's own report: pass it on as it is.
			kill := be.KillFlowRun
			if stopShared {
				sk, ok := be.(backend.SharedKiller)
				if !ok {
					return fmt.Errorf("--shared: %w", backend.ErrNotSupported)
				}
				kill = sk.KillFlowRunAndShared
			}
			if err := kill(ctx, id); err != nil {
				return err
			}
		}
		if jsonOut {
			printJSON(map[string]any{"ok": true, "flow_run_id": id, "running": running, "pending": pending, "kept": kept, "shared_with": users})
			return nil
		}
		switch {
		case running+pending > 0:
			fmt.Printf("stopping %s: %d running, %d pending\n", utils.IDColor(id), running, pending)
		case len(kept) > 0:
			fmt.Printf("%s has nothing of its own left to stop\n", utils.IDColor(id))
		default:
			fmt.Printf("%s has nothing left to stop\n", utils.IDColor(id))
		}
		switch by := strings.Join(users, ", "); {
		case len(kept) > 0:
			fmt.Printf("%d shared with %s keep going: %s\n", len(kept), by, strings.Join(kept, ", "))
			fmt.Printf("stop them too: runq kill %s --shared\n", id)
		case len(users) > 0:
			fmt.Printf("%s loses the shared ones too\n", by)
		}
		return nil
	})
}

func init() {
	addJSONFlags(killCmd, "output JSON (--detail adds nothing)")
	killCmd.Flags().Bool("shared", false, "also stop the runs another flow run needs")
	killCmd.GroupID = groupDaily
	rootCmd.AddCommand(killCmd)
}
