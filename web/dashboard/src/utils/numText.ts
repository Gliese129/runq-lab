/** How a measured value is written on screen: at most SIG significant
 *  digits (the whole number on hover), the values of a metric with the same
 *  decimals, their error in two significant digits beside them. Only for
 *  measured values: ids, seeds and params print as they are. */
import { fullNumber } from '@/components/views/viewFormat'

const SIG = 5

/** A plain decimal cut to `sig` significant digits. The integer part is
 *  never rounded away (12345.678 → 12346, not 12350). */
export function shortNumber(text: string, sig = SIG): string {
  const m = /^-?(\d+)\.(\d+)$/.exec(text)
  if (!m) return text
  const whole = m[1].replace(/^0+/, '')
  const decimals = whole ? Math.max(0, sig - whole.length) : /^0*/.exec(m[2])![0].length + sig
  if (m[2].length <= decimals) return text
  const s = Number(text).toFixed(Math.min(decimals, 100))
  return s.includes('.') ? s.replace(/\.?0+$/, '') : s
}

/** A fraction as a percentage in full decimal: the point moves two places
 *  in the digits, so 0.5598 is 55.98, never 55.980000000000004. */
export function plainPct(v: number): string {
  const s = fullNumber(Math.abs(v))
  const [whole, frac = ''] = s.split('.')
  const f = frac.padEnd(2, '0')
  const w = (whole + f.slice(0, 2)).replace(/^0+(?=\d)/, '')
  const rest = f.slice(2).replace(/0+$/, '')
  const out = rest ? `${w}.${rest}` : w
  return (v < 0 && Number(out) !== 0 ? '-' : '') + out
}

/** A value in full, in its unit. */
export function unitText(v: number, unit?: string): string {
  return unit === 'pct' ? `${plainPct(v)}%` : fullNumber(v)
}

/** The decimal place (in the printed unit) of an error's second
 *  significant digit: 3.4, 12, 0.057. */
export function errorDecimals(err: number, unit?: string): number {
  const e = Math.abs(unit === 'pct' ? err * 100 : err)
  if (!(e > 0) || !Number.isFinite(e)) return 0
  let d = 1 - Math.floor(Math.log10(e))
  if (Math.round(e * 10 ** d) >= 100) d--
  return Math.min(100, Math.max(0, d))
}

/** v to a fixed number of decimals, in its unit. */
export function fixedText(v: number, decimals: number, unit?: string): string {
  return unit === 'pct' ? `${(v * 100).toFixed(decimals)}%` : v.toFixed(decimals)
}

export const errorText = (err: number, unit?: string) => fixedText(err, errorDecimals(err, unit), unit)

/** One cell's number in its parts. */
export interface NumText {
  main: string
  /** characters before the value: every cell is as wide as the column's
   *  widest, so a centred column still lines up */
  lead: number
  /** "± 3.4%", "[38.5%, 47.5%]", "(n=3)" */
  err: string
  /** characters before the error, or in its place, so the values and the
   *  errors of the column each end at one edge */
  errGap: number
  /** digits were cut: show the whole text on hover */
  cut: boolean
}

const NUMBER = /^(-?\d+(?:\.\d+)?)(%?)(?:\s(± .+|\[.+|\(n=.+))?$/

/** The decimals a group of values shares, so their points line up: what its
 *  largest value keeps at SIG digits, no more than any of them has. null =
 *  their scales are too far apart (0.5 and 0.00001): each keeps its own. */
function sharedDecimals(digits: readonly string[]): number | null {
  const own = Math.max(0, ...digits.map((d) => d.split('.')[1]?.length ?? 0))
  const top = Math.max(0, ...digits.map((d) => Math.abs(Number(d))))
  const decimals = Math.min(own, top > 0 ? Math.max(0, SIG - 1 - Math.floor(Math.log10(top))) : own)
  const lost = digits.some((d) => {
    const v = Math.abs(Number(d))
    return v > 0 && Number(shortNumber(d)) !== Number(Number(d).toFixed(decimals)) && v < 10 ** (1 - decimals)
  })
  return lost ? null : decimals
}

/** The cells of one column, lined up. null = not a plain number (a
 *  duration, text, a dash): written as it is. groups: values that share
 *  their decimals (a metric's, where rows are metrics). keep: the column has
 *  its own format, so its digits are what was asked for. */
export function alignNumbers(texts: readonly string[], keep = false, groups: readonly unknown[] = []): (NumText | null)[] {
  const matches = texts.map((text) => NUMBER.exec(text))
  const byGroup = new Map<unknown, string[]>()
  matches.forEach((m, i) => { if (m) byGroup.set(groups[i], [...(byGroup.get(groups[i]) ?? []), m[1]]) })
  const decimals = new Map([...byGroup].map(([g, digits]) => [g, sharedDecimals(digits)]))
  const parts = matches.map((m, i) => {
    if (!m) return null
    const d = decimals.get(groups[i]) ?? null
    const digits = keep ? m[1] : d === null ? shortNumber(m[1]) : Number(m[1]).toFixed(d)
    const err = (m[3] ?? '').replace(/^± (\d+\.\d+)(%?)/, (whole, e: string, unit: string) => {
      if (keep || e.replace(/^0\.?0*/, '').replace('.', '').length <= 3) return whole
      return `± ${errorText(Number(e))}${unit}`
    })
    return { main: digits + m[2], err, cut: Number(digits) !== Number(m[1]) || err !== (m[3] ?? '') }
  })
  const err = Math.max(0, ...parts.map((p) => p?.err.length ?? 0))
  const main = Math.max(0, ...parts.map((p) => p?.main.length ?? 0))
  return parts.map((p) => p && { main: p.main, lead: main - p.main.length, err: p.err, errGap: err - p.err.length, cut: p.cut })
}
