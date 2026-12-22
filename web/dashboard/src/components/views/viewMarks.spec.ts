import { describe, expect, it } from 'vitest'
import type { ViewCell, ViewRow } from '@/types/views'
import { comparedKey, heatStyle, tableMarks } from './viewMarks'

const row = (key: Record<string, unknown>, v: number | null, extra: Partial<ViewCell> = {}): ViewRow =>
  ({ key, cells: v === null ? [{ value: null, text: '—' }] : [{ value: v, text: String(v), ...extra }], updated_at: 1, empty: false })
const higher = [{ name: 'acc', better: 'higher' as const }]
const ranks = (rows: ViewRow[], keys: string[], cols = higher) => tableMarks(rows, cols, keys).map((r) => r[0]?.rank ?? null)

describe('marks of a table', () => {
  const rows = [
    row({ bench: 'easy', model: 'a' }, 97), row({ bench: 'easy', model: 'b' }, 90), row({ bench: 'easy', model: 'c' }, 95),
    row({ bench: 'hard', model: 'a' }, 20), row({ bench: 'hard', model: 'b' }, 40), row({ bench: 'hard', model: 'c' }, 30),
  ]

  it('compares the last grouping key within the others, not the whole column', () => {
    expect(ranks(rows, ['bench', 'model'])).toEqual([1, 0, 2, 0, 1, 2])
    // models outermost: each model's benchmarks compare; two values have no second
    expect(ranks(rows, ['model', 'bench'])).toEqual([1, 1, 1, 0, 0, 0])
  })

  it('compares the key before when the last one leaves rows alone', () => {
    const at = (bench: string, model: string, cond: string, v: number) => row({ bench, model, cond }, v)
    const mixed = [
      at('ja', 'a', 'q', 5), at('ja', 'a', 'en', 6), at('ja', 'b', 'q', 9), at('ja', 'b', 'en', 8), // two conditions: they compare
      at('en', 'a', 'plain', 1), at('en', 'b', 'plain', 3), at('en', 'c', 'plain', 2), // one: the models do
    ]
    expect(ranks(mixed, ['bench', 'model', 'cond'])).toEqual([0, 1, 1, 0, 0, 1, 2])
  })

  it('turns around when lower is better, and ranks nothing undeclared', () => {
    expect(ranks(rows.slice(0, 3), ['bench', 'model'], [{ name: 'acc', better: 'lower' as any }])).toEqual([0, 1, 2])
    const [m] = tableMarks(rows.slice(0, 3), [{ name: 'acc' }], ['bench', 'model'])
    expect(m[0]).toEqual({ rank: 0, heat: 1, judged: false })
  })

  it('keeps ties together, and means over fewer runs apart', () => {
    const k = (m: string) => ({ model: m })
    expect(ranks([row(k('a'), 5), row(k('b'), 5), row(k('c'), 3)], ['model'])).toEqual([1, 1, 2])
    expect(ranks([row(k('a'), 9, { n: 1 }), row(k('b'), 5, { n: 3 }), row(k('c'), 3, { n: 3 })], ['model'])).toEqual([0, 1, 0])
  })

  it('is pale when the differences are within the errors', () => {
    const at = (half: number) => tableMarks([60, 61, 62].map((v, i) => row({ model: i }, v, { text: v.toFixed(2), lo: v - half, hi: v + half })), higher, ['model'])[2][0]!.heat
    expect(at(0.1)).toBe(1)
    expect(at(5)).toBeCloseTo(0.1)
  })

  it('goes by what is printed: equal texts tie and stay uncoloured', () => {
    const at = (m: string, v: number, text: string) => row({ model: m }, v, { text })
    const m = tableMarks([at('a', 0.0001, '0.0%'), at('b', 0.0004, '0.0%'), at('c', 0.0011, '0.1%')], [{ name: 'zh', better: 'lower' }], ['model'])
    expect(m.map((r) => r[0]!.rank)).toEqual([1, 1, 2])
    expect(m[0][0]!.heat).toBeCloseTo(0)
    expect(Math.abs(m[2][0]!.heat)).toBeCloseTo(0.25)
    const same = tableMarks([at('a', 0.0001, '0.0%'), at('b', 0.0004, '0.0%')], [{ name: 'zh', better: 'lower' }], ['model'])
    expect(same.map((r) => r[0])).toEqual([null, null])
  })

  it('never compares different metrics, nor a lone or missing value', () => {
    expect(comparedKey(['model', 'metric'])).toBe('model')
    const m = tableMarks([row({ model: 'a', metric: 'acc' }, 1), row({ model: 'a', metric: 'len' }, 900), row({ model: 'b', metric: 'acc' }, null)], higher, ['model', 'metric'])
    expect(m.map((r) => r[0])).toEqual([null, null, null])
  })

  it('colours good and bad apart, the middle not at all', () => {
    expect(heatStyle({ rank: 1, heat: 1, judged: true })!.backgroundColor).toContain('--delta-better')
    expect(heatStyle({ rank: 0, heat: -0.5, judged: true })!.backgroundColor).toContain('--delta-worse')
    expect(heatStyle({ rank: 0, heat: 0, judged: true })).toBeUndefined()
    expect(heatStyle(null)).toBeUndefined()
  })
})
