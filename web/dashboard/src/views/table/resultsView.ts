// The raw records (columnar wire, internal/backend/results.go) as table rows
// and chart lines. Pure functions: RawResults.vue renders, this decides.
import { fullNumber } from '@/components/views/viewFormat'
import { errorDecimals, errorText, fixedText, unitText } from '@/utils/numText'
import type { JobResultsResponse, ResultAxis } from '@/types/api'

/** First x candidate is the wire's sort key (schema.x_axes order). */
export function primaryX(res: JobResultsResponse): string {
  return res.schema.x_axes[0] ?? ''
}

function toNum(v: number | boolean | null | undefined): number | null {
  return typeof v === 'number' && Number.isFinite(v) ? v : null
}

/** Decode one axis cell: vocab lookup for str, plain rendering otherwise.
 *  null (hole or type-conflict nulling) reads as an em-dash. */
export function axisCell(ax: ResultAxis, v: number | boolean | null | undefined): string {
  if (v === null || v === undefined) return '—'
  if (ax.type === 'str') {
    const i = typeof v === 'number' ? v : -1
    return i >= 0 && i < (ax.vocab?.length ?? 0) ? ax.vocab![i] : '?'
  }
  return String(v)
}

/** One line of records: a cell's run, scored one way (section, condition,
 *  model, …). Records of two conditions are never one series: the latest
 *  of the mix would show one condition and hide the rest. */
export interface Series {
  /** Stable across polls, unlike record indexes. */
  key: string
  /** "cell", then every non-x axis; '' = the records do not have it. */
  labels: Record<string, string>
  /** Record indexes in wire order (x first, then time). */
  idxs: number[]
}

/** The label axes in reading order. */
function labelAxes(res: JobResultsResponse): string[] {
  const first = ['section', 'producer', 'model']
  const names = Object.entries(res.schema.axes).filter(([, ax]) => ax.role !== 'x').map(([name]) => name)
  return [...first.filter((n) => names.includes(n)), ...names.filter((n) => !first.includes(n))]
}

/** cellName: what a run's cell is called (default: the run id). */
export function seriesOf(res: JobResultsResponse, cellName: (run: string) => string = (r) => r): Series[] {
  const axes = labelAxes(res)
  const out = new Map<string, Series>()
  const tasks = res.schema.tasks
  let ti = 0
  for (const g of res.schema.groups) {
    for (let i = g.offset; i < g.offset + g.count; i++) {
      while (ti < tasks.length - 1 && i >= tasks[ti].offset + tasks[ti].count) ti++
      const run = tasks[ti]?.id ?? ''
      const labels: Record<string, string> = { cell: cellName(run) }
      for (const name of axes) {
        const v = res.cols.axes[name]?.[i]
        const text = v === null || v === undefined ? '' : axisCell(res.schema.axes[name], v)
        // "auto-…" is derived from the record's keys, not a name anyone chose
        labels[name] = name === 'section' && text.startsWith('auto-') ? '' : text
      }
      const key = JSON.stringify([run, g.key ?? '', ...axes.map((n) => labels[n])])
      const s = out.get(key)
      if (s) s.idxs.push(i)
      else out.set(key, { key, labels, idxs: [i] })
    }
  }
  return [...out.values()]
}

/** The label columns worth a column: those that tell rows apart. */
export function labelColumns(series: readonly Series[]): string[] {
  const names = Object.keys(series[0]?.labels ?? {})
  const varying = names.filter((n) => series.some((s) => s.labels[n] !== series[0].labels[n]))
  return varying.length ? varying : names.slice(0, 1)
}

export const seriesLabel = (s: Pick<Series, 'labels'>, columns: readonly string[]) =>
  columns.map((n) => s.labels[n]).filter(Boolean).join(' · ')

/** The series' latest record: the last with an x (those without one are a
 *  tail in time order), else the last. */
export function latestIdx(res: JobResultsResponse, s: Series): number {
  const col = res.cols.axes[primaryX(res)]
  if (col) for (let i = s.idxs.length - 1; i >= 0; i--) if (toNum(col[s.idxs[i]]) !== null) return s.idxs[i]
  return s.idxs[s.idxs.length - 1]
}

export interface ResultRow {
  /** the series' key */
  key: string
  labels: Record<string, string>
  /** record index */
  idx: number
  /** Primary-x value at idx. */
  atX: number | null
  /** Only the latest record is shown, and it trails the furthest row's. */
  behind: boolean
  xs: Record<string, number | null>
  metrics: Record<string, number | null>
}

/** A row per series at its latest record, or (all) one per record. */
export function tableRows(res: JobResultsResponse, series: readonly Series[], all = false): ResultRow[] {
  const x = primaryX(res)
  const rows = series.flatMap((s) => (all ? s.idxs : [latestIdx(res, s)]).map((idx): ResultRow => ({
    key: s.key,
    labels: s.labels,
    idx,
    atX: x ? toNum(res.cols.axes[x]?.[idx]) : null,
    behind: false,
    xs: Object.fromEntries(res.schema.x_axes.map((n) => [n, toNum(res.cols.axes[n]?.[idx])])),
    metrics: metricsAt(res, idx),
  })))
  if (all) return rows
  const maxX = rows.reduce<number | null>((acc, r) => (r.atX !== null && (acc === null || r.atX > acc) ? r.atX : acc), null)
  for (const r of rows) r.behind = maxX !== null && r.atX !== null && r.atX < maxX
  return rows
}

const PARTS = ['std', 'stderr', 'n', 'ci95_lo', 'ci95_hi'] as const

/** The metrics as written: an estimate's parts ("accuracy.std") belong to
 *  its value's column. */
export function metricColumns(res: JobResultsResponse): string[] {
  const names = new Set(res.schema.metrics)
  return res.schema.metrics.filter((m) => !PARTS.some((p) => m.endsWith('.' + p) && names.has(m.slice(0, -p.length - 1))))
}

export interface ValueText {
  /** "72.5% ± 6.2%", the value in full decimal */
  text: string
  /** the rest of the estimate: "std 39% · n 40 · CI [60%, 85%]" */
  stats: string
  /** every part in full, for hover */
  full: string
}

/** A row's value of one metric with its statistics; null = not recorded.
 *  ± is the standard error, or the std when that is all there is. */
export function valueText(res: JobResultsResponse, row: ResultRow, metric: string): ValueText | null {
  const v = row.metrics[metric]
  if (v === null || v === undefined) return null
  const unit = res.schema.units?.[metric]
  const part = (p: (typeof PARTS)[number]) => row.metrics[`${metric}.${p}`] ?? null
  const std = part('std'), sem = part('stderr'), n = part('n'), lo = part('ci95_lo'), hi = part('ci95_hi')
  const err = sem ?? std
  const stats: string[] = []
  const full = [unitText(v, unit)]
  if (sem !== null) full.push(`stderr ${unitText(sem, unit)}`)
  if (std !== null) {
    full.push(`std ${unitText(std, unit)}`)
    if (sem !== null) stats.push(`std ${errorText(std, unit)}`)
  }
  if (n !== null) { stats.push(`n ${n}`); full.push(`n ${n}`) }
  if (lo !== null && hi !== null) {
    const d = errorDecimals((hi - lo) / 2, unit)
    stats.push(`CI [${fixedText(lo, d, unit)}, ${fixedText(hi, d, unit)}]`)
    full.push(`CI95 [${unitText(lo, unit)}, ${unitText(hi, unit)}]`)
  }
  return { text: unitText(v, unit) + (err === null ? '' : ` ± ${errorText(err, unit)}`), stats: stats.join(' · '), full: full.join('\n') }
}

/** Index (into rows) of the best value for a column, or -1. */
export function bestIndex(rows: ResultRow[], col: string, dir: 'min' | 'max'): number {
  let best = -1
  let bv = 0
  rows.forEach((r, i) => {
    const v = r.metrics[col]
    if (v === null) return
    if (best === -1 || (dir === 'min' ? v < bv : v > bv)) { best = i; bv = v }
  })
  return best
}

/** The x-bearing records of a series, for the Δ-base step picker. */
export function xOptions(res: JobResultsResponse, s: Series): { idx: number; xv: number }[] {
  const col = res.cols.axes[primaryX(res)]
  return s.idxs.flatMap((idx) => {
    const xv = toNum(col?.[idx])
    return xv === null ? [] : [{ idx, xv }]
  })
}

/** Resolve a base selection, (series key, x value), to a record index now:
 *  a poll that grows an earlier series shifts every later index, so a
 *  stored one would silently read another series' record. A vanished x
 *  falls back to the series' latest; a vanished series gives null. */
export function resolveBaseIdx(res: JobResultsResponse, series: readonly Series[], key: string, x: number | null): number | null {
  const s = series.find((v) => v.key === key)
  if (!s) return null
  return (x === null ? undefined : xOptions(res, s).filter((o) => o.xv === x).pop()?.idx) ?? latestIdx(res, s)
}

/** Metric record at an arbitrary record index (the Δ base). */
export function metricsAt(res: JobResultsResponse, idx: number): Record<string, number | null> {
  const out: Record<string, number | null> = {}
  for (const m of res.schema.metrics) out[m] = toNum(res.cols.metrics[m]?.[idx])
  return out
}

/** GitHub-flavored markdown of the visible table. */
export function resultsMarkdown(
  res: JobResultsResponse, rows: ResultRow[], labels: readonly string[], metrics: readonly string[],
  dirs: Record<string, 'min' | 'max' | undefined>,
): string {
  // Direction and best only where the reader declared one; never guessed.
  const arrow = (c: string) => (dirs[c] === 'min' ? ' ↓' : dirs[c] === 'max' ? ' ↑' : '')
  const xs = res.schema.x_axes
  const line = (cells: string[]) => `| ${cells.join(' | ')} |`
  const best = metrics.map((c) => (dirs[c] ? bestIndex(rows, c, dirs[c]!) : -1))
  return [
    line([...labels, ...xs, ...metrics.map((c) => c + arrow(c))]),
    line([...labels.map(() => '---'), ...xs.map(() => '---:'), ...metrics.map(() => '---:')]),
    ...rows.map((r, i) => line([
      ...labels.map((n) => r.labels[n]),
      ...xs.map((x) => (r.xs[x] === null ? '' : fullNumber(r.xs[x]!))),
      ...metrics.map((c, ci) => {
        const text = valueText(res, r, c)?.text ?? '—'
        return best[ci] === i ? `**${text}**` : text
      }),
    ])),
  ].join('\n')
}

/** One chart line per series for (metric, x): the records with both,
 *  ordered by x. */
export function chartSeries(res: JobResultsResponse, series: readonly Series[], metric: string, x: string): { key: string; labels: Record<string, string>; points: { x: number; y: number }[] }[] {
  const mcol = res.cols.metrics[metric], xcol = res.cols.axes[x]
  if (!mcol || !xcol) return []
  return series.map((s) => ({
    key: s.key,
    labels: s.labels,
    points: s.idxs.flatMap((i) => {
      const xv = toNum(xcol[i]), yv = toNum(mcol[i])
      return xv === null || yv === null ? [] : [{ x: xv, y: yv }]
    }).sort((a, b) => a.x - b.x),
  })).filter((s) => s.points.length)
}
