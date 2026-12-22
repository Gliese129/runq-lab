package cli

import (
	"fmt"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/spf13/cobra"
)

var renameCmd = &cobra.Command{
	Use:   "rename <pj-… | project-name> <new-name>",
	Short: "Rename a project (its id never changes)",
	Long: `Rename a project. Its id goes on naming directories and links, so nothing
moves. Set project_name: in project.yaml to the new name too, or the next
'runq project' refuses the file.

Flows and tables are named by the flow file (name:, into:): a new name there
is a new flow or table, with no history to reuse.`,
	Example: `  runq rename pj-3f2a kl-ablation
  runq rename tij-slime-guru-a1-tmp tij-guru-a1`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		ref, newName := args[0], strings.TrimSpace(args[1])
		if k := kindOf(ref); k != refProject && k != refName {
			return fmt.Errorf("rename takes a project (pj-… or its name); %s is %s, named by its flow file (name:, into:)", ref, k)
		}
		return withBackend(cmd, func(be backend.Backend) error {
			ctx := cmd.Context()
			before, err := be.GetProject(ctx, ref)
			if err != nil {
				return err
			}
			if err := be.RenameProject(ctx, before.ProjectName, newName); err != nil {
				return err
			}
			fmt.Printf("project %s renamed %q → %q\n", before.ID, before.ProjectName, newName)
			return nil
		})
	},
}

func init() {
	renameCmd.GroupID = groupSetup
	rootCmd.AddCommand(renameCmd)
}
