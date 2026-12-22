package backend

import (
	"context"
	"fmt"

	"github.com/gliese129/runq-lab/internal/logfile"
	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/workspace"
)

type UnavailableBackend struct {
	err error
}

func NewUnavailableBackend(err error) *UnavailableBackend {
	return &UnavailableBackend{err: err}
}

// Capabilities: everything false — an unreachable backend honestly has no
// capabilities. StateModel "push" keeps the GUI from rendering staleness UI
// on top of the connection-error state.
func (b *UnavailableBackend) Capabilities() Capabilities {
	return Capabilities{StateModel: "push"}
}

func (b *UnavailableBackend) RefreshFlowRun(ctx context.Context, flowRunID string) error {
	return b.wrap()
}

func (b *UnavailableBackend) ListFlowRuns(ctx context.Context, project string) ([]FlowRunSummary, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) GetFlowRun(ctx context.Context, flowRunID string) (*FlowRunDetail, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) CompareMetrics(ctx context.Context, jobID, key string, desc bool) ([]CompareRow, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) GPUStatus(ctx context.Context) ([]GPUSlot, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) GetTask(ctx context.Context, taskID string) (*TaskView, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) ListTasks(ctx context.Context, opts TaskListOptions) ([]TaskView, int, error) {
	return nil, 0, b.wrap()
}

func (b *UnavailableBackend) TaskMetrics(ctx context.Context, taskID string, afterTS int64) ([]MetricPoint, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) MetricKeys(ctx context.Context, jobID string) ([]string, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) TaskMetricBuckets(ctx context.Context, taskID, key string, fromTS, toTS int64, maxBuckets int) ([]workspace.PyramidBucket, string, error) {
	return nil, "", b.wrap()
}

func (b *UnavailableBackend) TaskLogRead(ctx context.Context, taskID string, offset int64, maxLines int) (*LogPage, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) TaskLogTail(ctx context.Context, taskID string, maxLines int) (*LogPage, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) TaskLogPage(ctx context.Context, taskID string, req logfile.PageRequest) (*LogPage, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) TaskLogFollow(ctx context.Context, taskID string, offset int64) (LogFollower, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) FlowRunLogSearch(ctx context.Context, flowRunID, query string) ([]LogMatch, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) FlowRunActivity(ctx context.Context, flowRunID string) (*JobActivity, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) ExperimentResults(ctx context.Context, experimentID string) (*JobResults, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) KillTask(ctx context.Context, taskID string) error {
	return b.wrap()
}

func (b *UnavailableBackend) KillFlowRun(ctx context.Context, flowRunID string) error {
	return b.wrap()
}

func (b *UnavailableBackend) ListArchivedFlowRuns(context.Context) ([]FlowRunSummary, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) ArchiveFlowRun(context.Context, string) error { return b.wrap() }

func (b *UnavailableBackend) UnarchiveFlowRun(context.Context, string) error { return b.wrap() }

func (b *UnavailableBackend) ArchiveProject(context.Context, string) error { return b.wrap() }

func (b *UnavailableBackend) UnarchiveProject(context.Context, string) error { return b.wrap() }

func (b *UnavailableBackend) GetProject(ctx context.Context, name string) (*project.Config, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) ListProjects(ctx context.Context) ([]ProjectSummary, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) MatchProjects(ctx context.Context, dir string) ([]ProjectSummary, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) CreateProject(ctx context.Context, cfg project.Config) error {
	return b.wrap()
}

func (b *UnavailableBackend) UpdateProject(ctx context.Context, cfg project.Config) error {
	return b.wrap()
}

func (b *UnavailableBackend) RenameProject(ctx context.Context, oldName, newName string) error {
	return b.wrap()
}

func (b *UnavailableBackend) Clean(ctx context.Context, opts CleanOptions) (*CleanResult, error) {
	return nil, b.wrap()
}

func (b *UnavailableBackend) wrap() error {
	return fmt.Errorf("dashboard backend unavailable: %w", b.err)
}
