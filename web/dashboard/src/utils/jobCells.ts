import type { PlanModel, TaskCountGroup, TaskView, VersionChange } from '@/types/api'

/** One cell of an experiment: its versions (oldest first) and the one it
 *  shows — the pinned one, else the latest whatever its status (the backend
 *  marks every other version with superseded_by). */
export interface CellView {
  name: string
  versions: TaskView[]
  selected: TaskView
  pinned: boolean
}

/** The experiment's cells in order of first appearance (same rule as
 *  `runq show` / `runq export`). Pre-rc6 tasks without a name are cells of
 *  their own. */
export function jobCells(tasks: readonly TaskView[], pinned: Record<string, string> = {}): CellView[] {
  const byName = new Map<string, TaskView[]>()
  for (const t of tasks) {
    const key = t.run_name || t.id
    const list = byName.get(key)
    if (list) list.push(t)
    else byName.set(key, [t])
  }
  return [...byName.entries()].map(([name, versions]) => {
    const sorted = [...versions].sort((a, b) => (a.version ?? 0) - (b.version ?? 0))
    const selected = sorted.find((v) => !v.superseded_by) ?? sorted[sorted.length - 1]
    return { name, versions: sorted, selected, pinned: !!pinned[name] }
  })
}

/** Whether a version ran another command than its cell's previous one (the
 *  backend compares the templates as shell words: VersionChange "command"). */
export function commandChanged(v: TaskView): boolean {
  return !!v.changes?.some((c) => c.key === 'command')
}

/** A change list as one short line: `walltime 2h → 4h · command`. */
export function changesLine(changes: readonly VersionChange[] = []): string {
  return changes.map((c) => (c.from === undefined ? c.key : `${c.key} ${c.from} → ${c.to}`)).join(' · ')
}

/** What differs between two command templates, word by word: the words only
 *  the old one has and the words only the new one has (the shared head and
 *  tail are dropped). Both empty: the texts differ only in spacing. */
export function commandDiff(before: string, after: string): { removed: string; added: string } {
  const a = before.trim().split(/\s+/)
  const b = after.trim().split(/\s+/)
  let head = 0
  while (head < a.length && head < b.length && a[head] === b[head]) head++
  let tail = 0
  while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++
  return { removed: a.slice(head, a.length - tail).join(' '), added: b.slice(head, b.length - tail).join(' ') }
}

/** What an earlier version did, worth one small line under the status when
 *  the shown version failed or was killed: the latest earlier success, else
 *  (shown version killed) the latest earlier failure. */
export function earlierOutcome(cell: CellView): { version: number; status: 'success' | 'failed'; step?: number } | null {
  const shown = cell.selected
  if (shown.status !== 'failed' && shown.status !== 'killed') return null
  // newest first
  const earlier = cell.versions.filter((v) => (v.version ?? 0) < (shown.version ?? 0)).sort((x, y) => (y.version ?? 0) - (x.version ?? 0))
  const hit = earlier.find((v) => v.status === 'success')
    ?? (shown.status === 'killed' ? earlier.find((v) => v.status === 'failed') : undefined)
  return hit ? { version: hit.version ?? 1, status: hit.status as 'success' | 'failed', step: hit.current_step } : null
}

/** Cells in the order of the backend's plan rows (a cell is named by its
 *  run name, a pre-rc6 version by its id), so per-row props line up. */
export function inPlanOrder(cells: CellView[], plan?: PlanModel): CellView[] {
  if (!plan) return cells
  const byName = new Map(cells.map((c) => [c.name, c]))
  const out = plan.rows.map((r) => byName.get(r.run)).filter((c): c is CellView => !!c)
  return out.length === plan.rows.length ? out : cells
}

/** The experiment's one activity marker: running beats queued; none when
 *  every cell has settled or only unknown outcomes are left. */
export function activityMarker(c: TaskCountGroup): 'running' | 'queued' | null {
  if (c.running > 0) return 'running'
  const unsettled = c.running + c.pending + (c.unknown ?? 0)
  return c.pending > 0 && c.pending === unsettled ? 'queued' : null
}
