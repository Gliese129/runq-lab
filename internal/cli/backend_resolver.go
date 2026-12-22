package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/gliese129/runq-lab/internal/api"
	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/spf13/cobra"
)

// withBackend runs fn against the runq service's Unix socket: the one entry
// point of every command that needs the service. The command's -t/--target
// becomes the proxy's filter for lists (flow runs, runs) and clean; a
// draft's target travels in its request instead.
func withBackend(cmd *cobra.Command, fn func(backend.Backend) error) error {
	be := api.NewProxy(getSocketPath())
	be.TargetFilter = resolveTarget(cmd)
	return fn(be)
}

// applyFresh implements the global --fresh flag (spec §7, D22) for one flow
// run: before the command's read, force a TTL-bypassing refresh. It reports
// whether the read should be done again.
func applyFresh(cmd *cobra.Command, be backend.Backend, flowRunID string) bool {
	if fresh, _ := cmd.Root().PersistentFlags().GetBool("fresh"); !fresh {
		return false
	}
	p, ok := be.(*api.Proxy)
	if !ok {
		return false
	}
	receipt, err := p.RefreshFlowRunReceipt(cmd.Context(), flowRunID)
	return reportRefresh(flowRunID, receipt, err)
}

// refreshTargets force-refreshes targets one after the other; true when any
// was really polled.
func refreshTargets(cmd *cobra.Command, be backend.Backend, targets []string) bool {
	p, ok := be.(*api.Proxy)
	if !ok {
		return false
	}
	any := false
	for _, t := range targets {
		receipt, err := p.RefreshTarget(cmd.Context(), t)
		any = reportRefresh(t, receipt, err) || any
	}
	return any
}

// reportRefresh surfaces a refresh honestly: when the server's 5min floor
// blocked it, say so instead of silently reading stale data. A failure never
// blocks the command (its read surfaces real connectivity problems).
func reportRefresh(what string, receipt *api.RefreshReceipt, err error) bool {
	if err != nil {
		fmt.Fprintf(os.Stderr, "--fresh: %s not refreshed (%v); reading what runq has\n", what, err)
		return false
	}
	if !receipt.Refreshed {
		ago := time.Now().Unix() - receipt.RefreshedAt
		fmt.Fprintf(os.Stderr, "--fresh: %s was refreshed %ds ago, not again (%s)\n", what, ago, receipt.Reason)
	}
	return receipt.Refreshed
}

// resolveTarget is the target the command line names with -t/--target;
// "" means none: a list covers every target, a draft keeps the flow's.
func resolveTarget(cmd *cobra.Command) string {
	if f := cmd.Flags().Lookup("target"); f != nil && cmd.Flags().Changed("target") {
		t, _ := cmd.Flags().GetString("target")
		return t
	}
	return ""
}
