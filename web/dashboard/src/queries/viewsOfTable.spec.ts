import { describe, it, expect } from 'vitest'
import { QueryClient } from '@tanstack/vue-query'
import { qk, viewsOfTable } from './keys'

// Picking another flow run for a table must reach the saved views that show
// it, not only the table page.
describe('a change to a table reaches its saved views', () => {
  it('marks renders and series over a set naming the table, or the view’s own set', () => {
    const client = new QueryClient()
    const keys = {
      named: qk.viewRender('p', 'v', ['ex-1', 'ex-2']),
      own: qk.viewRender('p', 'v', []),
      series: qk.viewSeries('p', 'v', 0, ['ex-1']),
      ownSeries: qk.viewSeries('p', 'v', 1, []),
      results: qk.viewsForTable('p', 'ex-1', ['loss']),
      // a view may be named like anything, "for-table" included
      forJobView: qk.viewRender('p', 'for-table', ['ex-1']),
      forJobViewSeries: qk.viewSeries('p', 'for-table', 0, []),
      other: qk.viewRender('p', 'v', ['ex-2']),
      otherResults: qk.viewsForTable('p', 'ex-2', []),
      spec: qk.view('p', 'v'),
      list: qk.views('p'),
    }
    for (const k of Object.values(keys)) client.setQueryData(k, { ok: true })
    client.invalidateQueries({ predicate: viewsOfTable('ex-1') })
    const stale = (k: readonly unknown[]) => client.getQueryState(k)?.isInvalidated
    expect(stale(keys.named)).toBe(true)
    expect(stale(keys.own)).toBe(true)
    expect(stale(keys.series)).toBe(true)
    expect(stale(keys.ownSeries)).toBe(true)
    expect(stale(keys.results)).toBe(true)
    expect(stale(keys.forJobView)).toBe(true)
    expect(stale(keys.forJobViewSeries)).toBe(true)
    expect(stale(keys.other)).toBe(false)
    expect(stale(keys.otherResults)).toBe(false)
    expect(stale(keys.spec)).toBe(false)
    expect(stale(keys.list)).toBe(false)
  })
})
