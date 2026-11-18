package cli

import (
	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/dashboard"
	"github.com/spf13/cobra"
)

func runTaskShow(cmd *cobra.Command, args []string) error {
	return withBackend(cmd, func(b backend.Backend) error {
		if fresh, _ := cmd.Root().PersistentFlags().GetBool("fresh"); fresh {
			if view, err := b.GetTask(cmd.Context(), args[0]); err == nil {
				applyFresh(cmd, b, view.JobID) // refresh is job-scoped
			}
		}
		view, err := b.GetTask(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		view.URL = dashboard.TaskURL(dashboardBase(cmd.Context(), b), view.Project, view.JobID, view.ID)
		if !wantDetail(cmd) {
			printJSON(compactTaskShow(*view))
			return nil
		}
		printJSON(view)
		return nil
	})
}
