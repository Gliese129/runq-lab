import type { RunView } from '@/types/api'

/** Runs of a step as a reader counts them: a cell, or — sharded — the runs
 *  that make it up together. */
export interface CellRuns { key: string; cell?: number; runs: RunView[] }
/** Cells whose runs share one scheduler job (packed), or a cell on its own. */
export interface RunGroup { job?: number; cells: CellRuns[] }

/** A step's runs, in the order given: by scheduler job where several share
 *  one, by cell within. Shards of a cell stay together, in shard order. */
export function groupRuns(runs: readonly RunView[]): RunGroup[] {
  const groups = new Map<string, { job?: number; cells: Map<string, CellRuns> }>()
  for (const r of runs) {
    const key = (r.shard_count ?? 1) > 1 ? `${r.cell_id || JSON.stringify(r.params)}` : r.id
    const at = r.sched_job ? `job ${r.sched_job}` : key
    const g = groups.get(at) ?? { job: r.sched_job || undefined, cells: new Map() }
    groups.set(at, g)
    const c = g.cells.get(key) ?? { key: `${at}/${key}`, cell: r.cell, runs: [] }
    g.cells.set(key, c)
    c.runs.push(r)
  }
  return [...groups.values()].map((g) => ({
    job: g.job,
    cells: [...g.cells.values()].map((c) => ({ ...c, runs: [...c.runs].sort((a, b) => (a.shard_index ?? 0) - (b.shard_index ?? 0)) })),
  }))
}
