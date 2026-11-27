import type { PlanModel } from '@/types/api'

// What a plan's param columns say, apart from how a table draws them: the
// directory a column of paths shares, and what a row changes against the
// baseline.

const MIN_PREFIX = 16

/** Per column: the directory every path in it shares ("" when the column
 *  is not paths or the shared part is short). A table says it once, in the
 *  header, and the cells keep only what differs. */
export function sharedPrefixes(plan: PlanModel): string[] {
  return plan.columns.map((_, j) => {
    const texts = plan.rows.map((r) => r.cells[j]).filter((c) => c && !c.missing).map((c) => c.text)
    if (texts.length < 2 || !texts.every((x) => x.includes('/'))) return ''
    let p = texts[0]
    for (const x of texts.slice(1)) while (!x.startsWith(p)) p = p.slice(0, -1)
    p = p.slice(0, p.lastIndexOf('/') + 1)
    return p.length >= MIN_PREFIX ? p : ''
  })
}

/** What row i sets differently from the baseline row: [param, value] in
 *  column order. The baseline itself differs in nothing. */
export function diffFromBaseline(plan: PlanModel, i: number): [string, string][] {
  const base = plan.rows[plan.baseline_index]
  const row = plan.rows[i]
  if (!base || !row || i === plan.baseline_index) return []
  const out: [string, string][] = []
  plan.columns.forEach((k, j) => {
    const text = row.cells[j]?.text ?? ''
    if (text !== (base.cells[j]?.text ?? '')) out.push([k, text])
  })
  return out
}

const BOUNDARY = /[_:/\-.\s=]/

/** The part of a value that tells it apart from the baseline's: the prefix
 *  and suffix they share, cut at a separator (_ : / - . space =), give way
 *  to "…" — "polymath_korean:medium" against "polymath_chinese:medium" is
 *  "…korean…". The value itself when little is shared or what is left
 *  is too short to read alone ("1e" of lr_1e-4). */
export function distinctPart(value: string, base: string): string {
  let pre = 0
  while (pre < value.length && pre < base.length && value[pre] === base[pre]) pre++
  while (pre > 0 && !BOUNDARY.test(value[pre - 1])) pre--
  let suf = 0
  while (suf < value.length - pre && suf < base.length - pre && value[value.length - 1 - suf] === base[base.length - 1 - suf]) suf++
  while (suf > 0 && !BOUNDARY.test(value[value.length - suf])) suf--
  const mid = value.slice(pre, value.length - suf)
  if (mid.length < 3 || pre + suf < 4) return value
  return `${pre ? '…' : ''}${mid}${suf ? '…' : ''}`
}

/** A difference the cell's name already spells out ("condition=KO-plain"
 *  in "R1 KO-plain") says nothing new in the row. */
export function namedByCell(cellName: string, value: string): boolean {
  return value.length >= 3 && cellName.includes(value)
}
