// The static ablation table: which params make the columns, and how a value
// is drawn. A value keeps one colour down its column; a column with many
// values stays grey (colours would not help anyone tell ten apart).

export interface AblationRow {
  ordinal: number
  params: Record<string, unknown>
}

export interface AblationColumn {
  name: string
  /** distinct values in order of first appearance, as text */
  values: string[]
  /** colour slot per value; null = the column is grey */
  slots: Map<string, number> | null
  /** a long directory every value shares, said once in the header */
  prefix: string
}

/** Values told apart by colour, at most. */
export const MAX_COLOURS = 5

/** One text per value: numbers and strings as written, the rest as JSON. */
export function valueText(v: unknown): string {
  if (v === undefined) return ''
  if (typeof v === 'string') return v
  if (v === null || typeof v === 'number' || typeof v === 'boolean') return String(v)
  return JSON.stringify(v)
}

/** The directory all values share, worth saying once (≥ 12 characters). */
export function commonDir(values: readonly string[]): string {
  const set = values.filter((v) => v !== '')
  if (set.length < 2) return ''
  let p = set[0]
  for (const v of set) while (p && !v.startsWith(p)) p = p.slice(0, -1)
  p = p.slice(0, p.lastIndexOf('/') + 1)
  return p.length >= 12 ? p : ''
}

/** Columns = the params whose value differs between cells, the ones with
 *  fewest values first; `same` = the others. One cell compares nothing: all its
 *  params are columns. */
export function ablationColumns(rows: readonly { params: Record<string, unknown> }[]): { columns: AblationColumn[]; same: [string, string][] } {
  const names: string[] = []
  for (const r of rows) for (const k of Object.keys(r.params)) if (!names.includes(k)) names.push(k)
  const columns: AblationColumn[] = []
  const same: [string, string][] = []
  for (const name of names) {
    const texts = rows.map((r) => valueText(r.params[name]))
    const values = [...new Set(texts.filter((v) => v !== ''))]
    if (rows.length > 1 && values.length < 2 && texts.every((v) => v === texts[0])) {
      same.push([name, texts[0]])
      continue
    }
    columns.push({
      name,
      values,
      slots: values.length <= MAX_COLOURS ? new Map(values.map((v, i) => [v, i])) : null,
      prefix: commonDir(values),
    })
  }
  // The outer grouping first: a param with two values before one with eight.
  columns.sort((a, b) => a.values.length - b.values.length)
  return { columns, same }
}

/** A value that says nothing without its param's name. */
const BARE = /^(-?[\d.]+(e-?\d+)?|true|false|on|off|yes|no|none|null)$/i

/** A cell in a few words: its values in column order, a bare number or
 *  switch with its param's name. */
export function cellLabel(params: Record<string, unknown>, columns: readonly AblationColumn[]): string {
  return columns.map((c) => {
    const v = valueText(params[c.name]).slice(c.prefix.length)
    return v && BARE.test(v) ? `${c.name} ${v}` : v
  }).filter(Boolean).join(' · ')
}
