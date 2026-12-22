package dashboard

import "github.com/gliese129/runq-lab/internal/utils"

// BaseURL turns the dashboard listen address into the URL a browser on
// the same machine opens (utils.DashboardBase).
func BaseURL(listen string) string { return utils.DashboardBase(listen) }

// Page paths mirror web/dashboard/src/plugins/router.ts.

// FlowRunURL is a flow run's graph page. Empty base → "" (no UI served).
func FlowRunURL(base, project, flowRunID string) string {
	if base == "" || project == "" || flowRunID == "" {
		return ""
	}
	return pageURL(base, "projects", project, flowRunID)
}

// ExperimentURL is a table's page; the id's prefix (ex-…) tells it from a
// flow run's. Empty base → "".
func ExperimentURL(base, project, experimentID string) string {
	if base == "" || project == "" || experimentID == "" {
		return ""
	}
	return pageURL(base, "projects", project, experimentID)
}

// ProjectURL is a project's page. Empty base → "".
func ProjectURL(base, project string) string {
	if base == "" || project == "" {
		return ""
	}
	return pageURL(base, "projects", project)
}

// RunURL is a run's page, inside the flow run it was born in. Empty base → "".
func RunURL(base, project, flowRunID, runID string) string {
	if base == "" || project == "" || flowRunID == "" || runID == "" {
		return ""
	}
	return pageURL(base, "projects", project, flowRunID, runID)
}

// DraftURL is a draft's review page. Empty base → "".
func DraftURL(base, draftID string) string {
	if base == "" || draftID == "" {
		return ""
	}
	return pageURL(base, "drafts", draftID)
}

// ViewURL is a project view page. Empty base → "".
func ViewURL(base, project, name string) string {
	if base == "" || project == "" || name == "" {
		return ""
	}
	return pageURL(base, "projects", project, "views", name)
}

func pageURL(base string, segments ...string) string {
	return utils.DashboardPage(base, segments...)
}
