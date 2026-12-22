// Query key factory — the single vocabulary for the server-state cache.
// Hierarchy matters: invalidating ['flow-runs'] hits every list variant,
// ['table', id] the table and everything read off it.
export const qk = {
  flowRuns: ['flow-runs'] as const,
  flowRunsArchived: ['flow-runs', 'archived'] as const,
  projectFlowRuns: (project: string) => ['flow-runs', 'project', project] as const,
  flowRun: (id: string) => ['flow-run', id] as const,
  activity: (id: string) => ['flow-run', id, 'activity'] as const,
  tables: (project: string) => ['tables', project] as const,
  table: (id: string) => ['table', id] as const,
  results: (id: string) => ['table', id, 'results'] as const,
  defaultViews: (id: string) => ['table', id, 'default-views'] as const,
  curves: (id: string) => ['table', id, 'curves'] as const,
  metricKeys: (id: string) => ['table', id, 'metric-keys'] as const,
  run: (id: string) => ['run', id] as const,
  runCurves: (id: string, keys: string[]) => ['run', id, 'curves', ...keys] as const,
  runInputs: (id: string) => ['run', id, 'inputs'] as const,
  sections: (project: string) => ['sections', project] as const,
  draft: (id: string) => ['draft', id] as const,
  search: (q: string, project = '') => ['search', project, q] as const,
  gpu: ['gpu'] as const,
  targets: ['targets'] as const,
  health: ['health'] as const,
  views: (project: string) => ['views', project] as const,
  view: (project: string, name: string) => ['views', project, name] as const,
  viewRender: (project: string, name: string, tables: readonly string[]) => ['views', project, name, 'render', ...tables] as const,
  viewSeries: (project: string, name: string, chart: number, tables: readonly string[]) => ['views', project, name, 'series', chart, ...tables] as const,
  // A table's Results list: the object sits where a view name would, so no
  // view name (not even "for-table") reads as it.
  viewsForTable: (project: string, tableId: string, metricKeys: readonly string[]) => ['views', project, { forTable: tableId }, ...metricKeys] as const,
}

/** Matches the cached view results a change to table id can alter: renders
 *  and series over a set that names it — or over the view's own set (none
 *  given) — and the table's Results list. */
export function viewsOfTable(id: string) {
  return (q: { queryKey: readonly unknown[] }) => {
    const k = q.queryKey
    if (k[0] !== 'views') return false
    const forTable = k[2]
    if (typeof forTable === 'object' && forTable !== null) return (forTable as { forTable?: string }).forTable === id
    const tables = k[3] === 'render' ? k.slice(4) : k[3] === 'series' ? k.slice(5) : null
    return tables !== null && (tables.length === 0 || tables.includes(id))
  }
}
