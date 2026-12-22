package backend

import (
	"context"

	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/store"
)

// storeQueries groups the store + registry fields and the Backend methods
// that are pure delegation to the project registry, store-level clean, and
// dry-run assembly.
//
// Embed this in concrete backends to avoid duplicating ~11 methods.
type storeQueries struct {
	store *store.Store
	reg   *project.Registry
}

// setProjectRegistry swaps in the multi-backend's routed registry (RQ-65)
// so every lane resolves project yaml on the project's home filesystem.
func (b *storeQueries) setProjectRegistry(reg *project.Registry) { b.reg = reg }

// ── Project CRUD ─────────────────────────────────────────────────────────

func (b *storeQueries) GetProject(ctx context.Context, name string) (*project.Config, error) {
	return b.reg.Get(ctx, name)
}

func (b *storeQueries) CreateProject(ctx context.Context, cfg project.Config) error {
	return b.reg.Add(ctx, cfg)
}

func (b *storeQueries) UpdateProject(ctx context.Context, cfg project.Config) error {
	return b.reg.Update(ctx, cfg)
}

func (b *storeQueries) RenameProject(ctx context.Context, oldName, newName string) error {
	return b.reg.Rename(ctx, oldName, newName)
}

func (b *storeQueries) ArchiveProject(ctx context.Context, name string) error {
	return b.reg.Archive(ctx, name)
}

func (b *storeQueries) UnarchiveProject(ctx context.Context, name string) error {
	return b.reg.Unarchive(ctx, name)
}

// ── MatchProjects ────────────────────────────────────────────────────────

func (b *storeQueries) MatchProjects(ctx context.Context, dir string) ([]ProjectSummary, error) {
	configs, err := b.reg.Match(ctx, dir)
	if err != nil {
		return nil, err
	}
	return b.configsToSummaries(ctx, configs)
}

// configsToSummaries converts a slice of project configs into ProjectSummary
// values, enriching with job counts and archive status from the store.
func (b *storeQueries) configsToSummaries(ctx context.Context, configs []project.Config) ([]ProjectSummary, error) {
	frs, _ := b.store.ListFlowRuns(ctx, store.FlowRunListOptions{Archived: "all"})
	jobCounts := make(map[string]int, len(configs))
	for _, fr := range frs {
		jobCounts[fr.ProjectName]++
	}
	archived, _ := b.reg.ArchivedNames(ctx)
	out := make([]ProjectSummary, 0, len(configs))
	for _, c := range configs {
		out = append(out, ProjectSummary{
			ID:       c.ID,
			Name:     c.ProjectName,
			WorkDir:  c.WorkingDir,
			JobCount: jobCounts[c.ProjectName],
			Archived: archived[c.ProjectName],
		})
	}
	return out, nil
}

// ── DryRun ───────────────────────────────────────────────────────────────

// ── Clean ─────────────────────────────────────────────────────────

func (b *storeQueries) Clean(ctx context.Context, opts CleanOptions) (*CleanResult, error) {
	// Single-target lane path: all indexed artifacts are in this store.
	// Cross-target FS routing lives in MultiBackend.Clean.
	return PerformClean(ctx, b.store, nil, opts)
}
