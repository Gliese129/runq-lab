package cli

import (
	"fmt"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/utils"
	"github.com/spf13/cobra"
)

var archiveCmd = &cobra.Command{
	Use:   "archive <fr-… | pj-… | project-name>",
	Short: "Hide a flow run or a project from default lists (--restore brings it back)",
	Long: `Archive hides a flow run, or a project with everything in it, from default
lists. Nothing is deleted or moved; --restore undoes it. What still runs
cannot be archived: kill it or let it finish first.`,
	Example: `  runq archive fr-1a2b
  runq archive tij-slime-guru-tmp
  runq archive fr-1a2b --restore`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		restore, _ := cmd.Flags().GetBool("restore")
		verb := "archived"
		if restore {
			verb = "restored"
		}
		ref, ctx := args[0], cmd.Context()
		return withBackend(cmd, func(be backend.Backend) error {
			switch kindOf(ref) {
			case refFlowRun:
				do := be.ArchiveFlowRun
				if restore {
					do = be.UnarchiveFlowRun
				}
				id, err := resolveFlowRun(ctx, be, ref)
				if err != nil {
					return err
				}
				if err := do(ctx, id); err != nil {
					return err
				}
				fmt.Printf("%s %s\n", verb, utils.IDColor(id))
				return nil
			case refProject, refName:
				do := be.ArchiveProject
				if restore {
					do = be.UnarchiveProject
				}
				cfg, err := be.GetProject(ctx, ref)
				if err != nil {
					return err
				}
				if err := do(ctx, cfg.ProjectName); err != nil {
					return err
				}
				fmt.Printf("%s project %s %s\n", verb, utils.IDColor(cfg.ID), cfg.ProjectName)
				return nil
			}
			return wrongRef("archive", "a flow run (fr-…) or a project", ref)
		})
	},
}

func init() {
	archiveCmd.Flags().Bool("restore", false, "bring it back to the default lists")
	archiveCmd.GroupID = groupSetup
	rootCmd.AddCommand(archiveCmd)
}
