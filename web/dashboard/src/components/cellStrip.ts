import type { TaskView } from '@/types/api'
import type { CellView } from '@/utils/jobCells'

/** Past this many cells a block per cell would be a sliver: draw the bar. */
export const MAX_BLOCKS = 40

export interface StripBlock {
  id: string
  version: number
  status: string
  /** an older version of its cell: drawn lighter */
  old: boolean
}

export interface StripColumn {
  name: string
  /** the version the cell shows first, then its other versions newest first */
  blocks: StripBlock[]
}

/** The experiment's progress in two dimensions: a column per cell, in the
 *  order given (the plan's); the top block is the version the cell shows,
 *  the others follow below it, newest first. */
export function stripColumns(cells: readonly CellView[], statusOf: (v: TaskView) => string = (v) => v.status): StripColumn[] {
  return cells.map((c) => {
    const block = (v: TaskView, old: boolean): StripBlock => ({ id: v.id, version: v.version ?? 1, status: statusOf(v), old })
    const others = c.versions.filter((v) => v.id !== c.selected.id).sort((a, b) => (b.version ?? 0) - (a.version ?? 0))
    return { name: c.name, blocks: [block(c.selected, false), ...others.map((v) => block(v, true))] }
  })
}
