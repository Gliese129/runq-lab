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
