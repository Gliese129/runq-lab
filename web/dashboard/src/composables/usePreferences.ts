import { ref, watch } from 'vue'

const PREFIX = 'runq:'

function load<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(PREFIX + key)
    return raw ? JSON.parse(raw) : fallback
  } catch {
    return fallback
  }
}

function save(key: string, value: unknown) {
  localStorage.setItem(PREFIX + key, JSON.stringify(value))
}

// --- Task status filter preference ---

const lastStatusFilter = ref(load('status-filter', ''))

watch(lastStatusFilter, (v) => save('status-filter', v))

// --- Compare sort preference ---

const compareSortDesc = ref(load('compare-desc', false))

watch(compareSortDesc, (v) => save('compare-desc', v))

// --- File browser: show hidden files (dotfiles) ---

const showHiddenFiles = ref(load('show-hidden-files', false))

watch(showHiddenFiles, (v) => save('show-hidden-files', v))

// --- Job task table: visible columns per job ---

const jobVisibleCols = ref<Record<string, string[]>>(load('job-cols', {}))

watch(jobVisibleCols, (v) => save('job-cols', v), { deep: true })

function setJobVisibleCols(jobId: string, cols: string[]) {
  jobVisibleCols.value[jobId] = cols
  const entries = Object.entries(jobVisibleCols.value)
  if (entries.length > 50) {
    jobVisibleCols.value = Object.fromEntries(entries.slice(-50))
  }
}

function getJobVisibleCols(jobId: string): string[] | null {
  return jobVisibleCols.value[jobId] || null
}

// --- Results tables: the header stays in view ---

const stickyHead = ref(load('sticky-head', true))

watch(stickyHead, (v) => save('sticky-head', v))

// --- View tables: what is shown on the values (the screen only) ---

const showError = ref(load('table-error', true))
watch(showError, (v) => save('table-error', v))

const showBest = ref(load('table-best', true))
watch(showBest, (v) => save('table-best', v))

const showHeat = ref(load('table-heat', false))
watch(showHeat, (v) => save('table-heat', v))

// --- Charts: one column wide or two, per chart ---

const chartWide = ref<Record<string, boolean>>(load('chart-wide', {}))
watch(chartWide, (v) => save('chart-wide', v))

function setChartWide(id: string, wide: boolean) {
  const { [id]: _, ...rest } = chartWide.value
  chartWide.value = Object.fromEntries([...Object.entries(rest), [id, wide] as const].slice(-200))
}
/** undefined = never chosen */
const getChartWide = (id: string): boolean | undefined => chartWide.value[id]

// --- Run curves: the metrics drawn, per PROJECT (its runs log the same
// names), and whether each gets its own chart ---

const curvePicks = ref<Record<string, string[]>>(load('curve-picks', {}))

watch(curvePicks, (v) => save('curve-picks', v))

function setCurvePicks(project: string, names: string[]) {
  const { [project]: _, ...rest } = curvePicks.value
  curvePicks.value = Object.fromEntries([...Object.entries(rest), [project, names]].slice(-50))
}

/** null = never chosen here; [] = chosen to draw nothing. */
function getCurvePicks(project: string): string[] | null {
  return curvePicks.value[project] ?? null
}

const curvesApart = ref(load('curves-apart', false))

watch(curvesApart, (v) => save('curves-apart', v))

// --- Results tables: grouping order and column widths, per table ---

export interface TableLayout { order?: string[]; widths?: Record<string, number> }

const tableLayouts = ref<Record<string, TableLayout>>(load('table-layouts', {}))

watch(tableLayouts, (v) => save('table-layouts', v))

const NO_LAYOUT: TableLayout = {}
const getTableLayout = (id: string): TableLayout => tableLayouts.value[id] ?? NO_LAYOUT

function setTableLayout(id: string, layout: TableLayout) {
  const { [id]: _, ...rest } = tableLayouts.value
  const kept = layout.order || layout.widths ? [[id, layout] as const] : []
  tableLayouts.value = Object.fromEntries([...Object.entries(rest), ...kept].slice(-100))
}

export function usePreferences() {
  return {
    lastStatusFilter,
    compareSortDesc,
    showHiddenFiles,
    setJobVisibleCols,
    getJobVisibleCols,
    stickyHead,
    setCurvePicks,
    getCurvePicks,
    curvesApart,
    showError,
    showBest,
    showHeat,
    setChartWide,
    getChartWide,
    getTableLayout,
    setTableLayout,
  }
}
