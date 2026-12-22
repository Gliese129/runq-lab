import type { ViewCell, ViewColumn, ViewRow } from '@/types/views'
import { cellNumber } from './viewFormat'

// How the values of a table stand to each other, for the screen only (the
// exports carry what the view's spec asks for). Values are compared where a
// reader compares them: in one column, among the rows that differ only in
// the last grouping key — models within a benchmark and condition.

export interface Mark {
  /** 1 = best, 2 = second; 0 = neither, or no direction is declared */
  rank: 0 | 1 | 2
  /** −1 (worst here) … 1 (best here); without a direction 0 … 1 by size */
  heat: number
  /** a direction is declared: heat says good or bad, not large or small */
  judged: boolean
}

/** The key whose values are compared: the last that is not the metric. */
export function comparedKey(keys: readonly string[]): string | undefined {
  return [...keys].reverse().find((k) => k !== 'metric')
}

const median = (xs: readonly number[]) => {
  const s = [...xs].sort((a, b) => a - b), m = s.length >> 1
  return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2
}
/** half the band a value's error spans */
const error = (c: ViewCell) => (c.lo !== undefined && c.hi !== undefined ? (c.hi - c.lo) / 2 : c.sem ?? 0)

/** The number as the cell prints it, and the step of its last digit: values
 *  that read the same are the same, whatever their hidden digits say. */
function printed(c: ViewCell): { v: number; step: number } | null {
  const v = cellNumber(c)
  if (v === null) return null
  const m = /^-?\d+(?:\.(\d+))?(%?)/.exec(c.text)
  if (!m) return { v, step: 0 }
  const unit = m[2] ? 0.01 : 1
  return { v: Number.parseFloat(m[0]) * unit, step: unit * 10 ** -(m[1]?.length ?? 0) }
}

/** marks[row][column]; null = no number there, or nothing to compare. */
export function tableMarks(rows: readonly ViewRow[], columns: readonly ViewColumn[], keys: readonly string[]): (Mark | null)[][] {
  const out: (Mark | null)[][] = rows.map(() => columns.map(() => null))
  // the last key; a row it leaves alone (a benchmark run under one condition)
  // is compared by the key before it, with others left alone
  const compared = keys.filter((k) => k !== 'metric').reverse().slice(0, 2)
  const blockOf = (r: ViewRow, own: string | undefined) => JSON.stringify(keys.filter((k) => k !== own).map((k) => r.key[k]))
  columns.forEach((col, ci) => {
    let left = rows.flatMap((r, ri) => {
      const p = r.empty ? null : printed(r.cells[ci])
      return p ? [{ ri, ...p, cell: r.cells[ci] }] : []
    })
    const found: (typeof left)[] = []
    for (const own of compared) {
      const blocks = new Map<string, typeof left>()
      for (const b of left) { const id = blockOf(rows[b.ri], own); blocks.set(id, [...(blocks.get(id) ?? []), b]) }
      found.push(...[...blocks.values()].filter((b) => b.length > 1))
      left = [...blocks.values()].filter((b) => b.length === 1).flat()
    }
    for (const block of found) {
      const vs = block.map((b) => b.v)
      const lo = Math.min(...vs), hi = Math.max(...vs)
      if (lo === hi) continue
      const mid = median(vs), far = Math.max(hi - mid, mid - lo)
      // differences no larger than the errors, or than a few last digits, stay pale
      const noise = 4 * Math.max(median(block.map((b) => error(b.cell))), Math.max(...block.map((b) => b.step)))
      const strength = noise > 0 ? Math.min(1, (hi - lo) / noise) : 1
      for (const b of block) {
        const better = b.cell.better ?? col.better
        const heat = (better ? ((b.v - mid) / far) * (better === 'lower' ? -1 : 1) : (b.v - lo) / (hi - lo)) * strength
        // a mean over fewer runs is not ranked against one over more
        const peers = better ? block.filter((x) => (x.cell.show || b.cell.show ? true : x.cell.n === b.cell.n)) : []
        const ahead = new Set(peers.filter((x) => (better === 'lower' ? x.v < b.v : x.v > b.v)).map((x) => x.v)).size
        const rank = peers.length < 2 ? 0 : ahead === 0 ? 1 : ahead === 1 && peers.length > 2 ? 2 : 0
        out[b.ri][ci] = { rank, heat, judged: !!better }
      }
    }
  })
  return out
}

/** A cell's background for its heat: blue better, orange worse, grey by size. */
export function heatStyle(m: Mark | null | undefined): { backgroundColor: string } | undefined {
  const pct = m ? Math.round(Math.abs(m.heat) * (m.judged ? 42 : 20)) : 0
  if (!pct) return undefined
  const tone = !m!.judged ? 'rgb(var(--v-theme-on-surface))' : m!.heat > 0 ? 'var(--delta-better)' : 'var(--delta-worse)'
  return { backgroundColor: `color-mix(in srgb, ${tone} ${pct}%, transparent)` }
}
