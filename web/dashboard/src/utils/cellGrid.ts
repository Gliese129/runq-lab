import type { RunView } from '@/types/api'
import { ablationColumns, valueText, type AblationColumn } from './ablation'
import { groupRuns, type CellRuns } from './cellRuns'

// A step's cells as a small table with named rows and columns, found in the
// params themselves: seven models under three conditions are a 7 × 3 table,
// whatever else (weights, flags) changes along with the model.

export interface GridLine { label: string; /** the whole value */ full: string }
export interface CellGrid {
  /** the params the rows and columns stand for ('' = none) */
  rowName: string
  colName: string
  rows: GridLine[]
  cols: GridLine[]
  /** [row][column]; undefined = no such cell */
  at: (CellRuns | undefined)[][]
  /** params that differ but follow from the row and column */
  rest: AblationColumn[]
}

/** More columns than this do not fit beside each other. */
const MAX_COLS = 8
/** Few enough to go either way. */
const FEW = 4
/** Below this share of filled places it is no table. */
const MIN_FILL = 0.7

/** The rows and columns of these runs, or null when their params make no
 *  table: three params that vary on their own, or too many holes. */
export function cellGrid(runs: readonly RunView[]): CellGrid | null {
  const cells = groupRuns(runs).flatMap((g) => g.cells).map((c, i) => ({ c, i })).sort((a, b) => (a.c.cell ?? 0) - (b.c.cell ?? 0) || a.i - b.i).map((x) => x.c)
  if (!cells.length) return null
  if (cells.length === 1) {
    const label = cells[0].cell ? `#${cells[0].cell}` : ''
    return { rowName: '', colName: '', rows: [{ label, full: label }], cols: [{ label: '', full: '' }], at: [[cells[0]]], rest: [] }
  }
  const { columns } = ablationColumns(cells.map((c) => ({ params: c.runs[0].params ?? {} })))
  const value = (c: CellRuns, name: string) => valueText(c.runs[0].params?.[name])

  // `a` says `b`: each value of a goes with one value of b
  const says = (a: AblationColumn, b: AblationColumn) => {
    const seen = new Map<string, string>()
    return cells.every((c) => {
      const [x, y] = [value(c, a.name), value(c, b.name)]
      if (!seen.has(x)) seen.set(x, y)
      return seen.get(x) === y
    })
  }
  // params that say each other are one; the shortest to read stands for them
  const size = (c: AblationColumn) => c.values.reduce((n, v) => n + v.length, 0) / c.values.length
  const axes: AblationColumn[] = []
  for (const c of [...columns].sort((a, b) => size(a) - size(b))) if (!axes.some((a) => says(a, c) && says(c, a))) axes.push(c)

  const count = (c: AblationColumn) => new Set(cells.map((x) => value(x, c.name))).size
  const apart = (...names: string[]) => new Set(cells.map((c) => JSON.stringify(names.map((n) => value(c, n))))).size === cells.length
  let best: { row: AblationColumn; col: AblationColumn; fill: number } | null = null
  let crossed = false // two params vary on their own
  for (let i = 0; i < axes.length; i++) {
    for (let j = i + 1; j < axes.length; j++) {
      const [a, b] = [axes[i], axes[j]]
      if (says(a, b) || says(b, a)) continue
      crossed = true
      if (!apart(a.name, b.name)) continue
      // fewer values go across; with few of both, the shorter names do, so a
      // flow that gains models keeps its table the same way round (axes
      // stand shortest first)
      const [row, col] = count(a) <= FEW && count(b) <= FEW ? [b, a] : count(a) >= count(b) ? [a, b] : [b, a]
      const fill = cells.length / (count(a) * count(b))
      if (count(col) <= MAX_COLS && fill >= MIN_FILL && (!best || fill > best.fill)) best = { row, col, fill }
    }
  }
  const row = best?.row ?? (crossed ? undefined : axes.find((a) => apart(a.name)))
  if (!row) return null
  const col = best?.col

  const lines = (c: AblationColumn): GridLine[] => [...new Set(cells.map((x) => value(x, c.name)))].map((full) => ({ full, label: full.slice(c.prefix.length) || '—' }))
  const rows = lines(row), cols = col ? lines(col) : [{ label: '', full: '' }]
  const at = rows.map((r) => cols.map((k) => cells.find((c) => value(c, row.name) === r.full && (!col || value(c, col.name) === k.full))))
  return { rowName: row.name, colName: col?.name ?? '', rows, cols, at, rest: columns.filter((c) => c !== row && c !== col) }
}

/** The cell a run belongs to, by its row and column: "Swallow-RL · JA-q". */
export function gridLabel(g: CellGrid | null, runId: string): string {
  if (!g) return ''
  for (const [i, line] of g.at.entries()) {
    const j = line.findIndex((c) => c?.runs.some((r) => r.id === runId))
    if (j >= 0) return [g.rows[i].label, g.cols[j].label].filter(Boolean).join(' · ')
  }
  return ''
}
