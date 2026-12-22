import type { FlowRunDetail, RunView, StepView, TaskCountGroup } from '@/types/api'
import { shortDuration } from '@/utils/relativeTime'
import { cellGrid } from './cellGrid'
import { groupRuns, type CellRuns, type RunGroup } from './cellRuns'
import { cellRanges } from './graphLayout'

// The folded graph's content: one node per step, whatever its run count;
// runs read from outside the flow run are dashed nodes of their own.

export interface CountPart { n: number; status: string }

export interface StepNode {
  id: string
  kind: 'run' | 'join'
  name: string
  n: number
  /** the state worth showing first: ✕ > ? > ● > ○ > ■ > ✓ */
  status: string
  upstream: string[]
  /** every run is an earlier one (reused or only read): drawn dashed */
  earlier: boolean
  /** set on a node read from outside: the run itself */
  external?: RunView
  table?: { id: string; name: string; cells: number }
  /** what its runs are, in words: "21 cells", "#2 · 4 shards", "8 cells ·
   *  2 jobs"; short: the same beside a chip's name */
  what: string
  short: string
  /** several cells: a stack; one cell in shards is one card, cut */
  stacked: boolean
  /** its runs drawn, when they are known */
  groups: RunGroup[]
  /** the same as rows of blocks, when its cells make a table with a few
   *  columns: one row per column, so it stays wide and low */
  matrix?: (CellRuns | undefined)[][]
  /** under the name: counts of a step with several states … */
  counts: CountPart[]
  /** … or one line of plain text, coloured when the step runs or failed */
  line: string
  lineStatus?: string
}

/** What a step's runs are, in words: cells, the shards of one, runs that
 *  share a scheduler job. '' for a single run. */
export function stepWhat(s: StepView, t: T): { what: string; short: string; stacked: boolean } {
  const n = s.counts.total, shards = s.shards ?? 1
  if (s.kind === 'join' || n <= 1) return { what: '', short: '', stacked: false }
  const cells = s.cells?.length ?? 0
  const units = cells || Math.max(1, Math.round(n / shards))
  const unit = cells ? 'graph.cells' : 'graph.n_runs'
  if (shards > 1) {
    const cut = t('graph.n_shards', { n: shards })
    const head = units > 1 ? `${t(unit, { n: units })} × ${cut}` : [cells ? cellRanges(s.cells!) : '', cut].filter(Boolean).join(' · ')
    return { what: head, short: units > 1 ? `×${units} · ${cut}` : cut, stacked: units > 1 }
  }
  if (s.jobs) return { what: t('graph.in_jobs', { what: t(unit, { n: units }), n: s.jobs }), short: `×${n} · ${t('graph.n_jobs', { n: s.jobs })}`, stacked: true }
  return { what: t(unit, { n: units }), short: `×${n}`, stacked: true }
}

/** Per state, in the order a reader looks for them. */
export function countParts(c: TaskCountGroup): CountPart[] {
  const killed = c.killed ?? 0
  return [
    { n: c.completed, status: 'success' }, { n: c.running, status: 'running' }, { n: c.failed - killed, status: 'failed' },
    { n: c.unknown ?? 0, status: 'unknown' }, { n: killed, status: 'killed' }, { n: c.pending, status: 'pending' },
  ].filter((p) => p.n > 0)
}

export function stepStatus(c: TaskCountGroup): string {
  const order = ['failed', 'unknown', 'running', 'pending', 'killed', 'success']
  const has = new Set(countParts(c).map((p) => p.status))
  return order.find((s) => has.has(s)) ?? 'pending'
}

type T = (key: string, named?: Record<string, unknown>) => string

/** Seconds a run has taken: its own elapsed time, else since it started. */
export function runSeconds(r: RunView, now: number): number | undefined {
  if (r.elapsed_seconds != null) return r.elapsed_seconds
  if (r.status === 'running' && r.started_at) return Math.max(0, now - r.started_at)
  return undefined
}

/** "4h 12m", and for a state that needs words, the words first. */
function runLine(r: RunView, t: T, now: number): string {
  const sec = runSeconds(r, now)
  const time = sec == null ? '' : shortDuration(sec)
  if (r.status === 'success') return time
  const word = t(r.status === 'pending' && r.waiting ? 'graph.waiting' : 'status.task.' + r.status)
  return time ? `${word} ${time}` : word
}

/** A node's blocks as a table: at most this many lines, blocks across. */
const MAX_LINES = 4, MAX_ACROSS = 14

export function stepNodes(steps: readonly StepView[], detail: Pick<FlowRunDetail, 'runs' | 'upstreams' | 'edges'> | null, t: T, now: number): StepNode[] {
  const runs = new Map((detail?.runs ?? []).map((r) => [r.id, r]))
  const nodes: StepNode[] = steps.map((s) => {
    const status = s.kind === 'join' ? '' : stepStatus(s.counts)
    const n = s.counts.total
    const cells = s.cells ?? []
    const node: StepNode = {
      id: s.name, kind: s.kind, name: s.name, n, status, upstream: [...(s.upstream ?? [])],
      earlier: s.kind === 'run' && n > 0 && (s.reused ?? 0) === n,
      counts: [], line: '', ...stepWhat(s, t), groups: [],
    }
    if (s.experiment_id) node.table = { id: s.experiment_id, name: s.table || s.experiment_id, cells: cells.length }
    if (s.kind === 'join') return node
    const parts = countParts(s.counts)
    const cell = cellRanges(cells)
    if (n === 1) {
      const r = runs.get(s.runs?.[0] ?? '')
      node.line = [cell, r ? runLine(r, t, now) : ''].filter(Boolean).join(' · ')
      if (status === 'running' || status === 'failed') node.lineStatus = status
    } else {
      node.line = node.what
      // what is cut off on a narrow node is what matters least
      if (parts.length > 1) node.counts = [...parts].sort((a, b) => LOOK_FIRST.indexOf(a.status) - LOOK_FIRST.indexOf(b.status))
      const mine = (s.runs ?? []).map((id) => runs.get(id)).filter((r): r is RunView => !!r)
      if (mine.length === n) {
        node.groups = groupRuns(mine)
        const grid = s.jobs ? null : cellGrid(mine) // an outline around a job needs its cells side by side
        if (grid?.colName && grid.cols.length <= MAX_LINES && grid.rows.length <= MAX_ACROSS) node.matrix = grid.cols.map((_, j) => grid.at.map((r) => r[j]))
      }
    }
    if (node.earlier) node.line = [node.line, t('graph.reused')].filter(Boolean).join(' · ')
    return node
  })
  // runs read from elsewhere: one node per step of the flow run they came
  // from, feeding the steps that read them
  const stepOf = new Map((detail?.runs ?? []).map((r) => [r.id, r.step ?? '']))
  const groups = new Map<string, RunView[]>()
  for (const u of detail?.upstreams ?? []) {
    const key = `ext:${u.flow_run_id ?? u.id}/${u.step ?? ''}`
    groups.set(key, [...(groups.get(key) ?? []), u])
  }
  for (const [id, us] of groups) {
    const ids = new Set(us.map((u) => u.id))
    for (const e of detail?.edges ?? []) {
      if (!ids.has(e.upstream)) continue
      const down = nodes.find((x) => x.id === stepOf.get(e.run))
      if (down && !down.upstream.includes(id)) down.upstream.push(id)
    }
    const u = us[0]
    nodes.push({
      id, kind: 'run', name: u.step || u.id, n: us.length, status: us.find((x) => x.status !== 'success')?.status ?? 'success',
      upstream: [], earlier: true, external: u, counts: [], line: us.length === 1 ? u.id : t('graph.reused'),
      what: '', short: us.length > 1 ? `×${us.length}` : '', stacked: us.length > 1, groups: us.length > 1 ? groupRuns(us) : [],
    })
  }
  return nodes
}

/** Whether anything waits for anything: without edges a flow run is drawn
 *  as a block per run, not as a graph. */
export const hasEdges = (steps: readonly StepView[] | undefined) => !!steps?.some((s) => s.upstream?.length)

/** A failure's text with the ids of known runs set apart, to link them. */
export function linkRuns(text: string, known: readonly RunView[], self = ''): { text: string; run?: RunView }[] {
  return text.split(/(tk-[0-9a-f]+)/).filter(Boolean).map((part) => {
    const run = part === self ? undefined : known.find((r) => r.id === part)
    return run ? { text: part, run } : { text: part }
  })
}

const LOOK_FIRST = ['failed', 'unknown', 'running', 'submitting', 'pending', 'killed', 'success']
/** A step's runs in the order to look at them: failures first. */
export function lookFirst(runs: readonly RunView[]): RunView[] {
  const rank = (r: RunView) => { const i = LOOK_FIRST.indexOf(r.status); return i < 0 ? 1 : i }
  return runs.map((r, i) => ({ r, i })).sort((a, b) => rank(a.r) - rank(b.r) || a.i - b.i).map((x) => x.r)
}

/** The step a graph opens on: the first that failed, else the one running,
 *  else the one stopped or still waiting, else the last. */
export function openingStep(steps: readonly StepView[]): string {
  const of = steps.filter((s) => s.kind === 'run' && s.counts.total > 0)
  for (const want of ['failed', 'unknown', 'running', 'killed', 'pending']) {
    const hit = of.find((s) => stepStatus(s.counts) === want)
    if (hit) return hit.name
  }
  return of[of.length - 1]?.name ?? ''
}
