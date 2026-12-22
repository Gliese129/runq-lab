// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createVuetify } from 'vuetify'
import * as vComponents from 'vuetify/components'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/en.json'
import type { JobResultsResponse } from '@/types/api'
import RawResults from './RawResults.vue'

const res: JobResultsResponse = {
  source: '', parsed: 4, skipped: 0, truncated: false, updated_at: 1, n: 4,
  schema: {
    groups: [{ key: 'tk-1', offset: 0, count: 4 }], tasks: [{ id: 'tk-1', offset: 0, count: 4 }],
    axes: { condition: { type: 'str', role: 'label', vocab: ['EN', 'JA'] }, step: { type: 'num', role: 'x' } },
    x_axes: ['step'], metrics: ['acc', 'acc.stderr', 'acc.n'], units: { acc: 'pct' },
  },
  cols: {
    ts: [1, 1, 2, 2], axes: { condition: [0, 1, 0, 1], step: [30, 30, 60, 60] },
    metrics: { acc: [0.9, 0.7, 0.875, 0.725], 'acc.stderr': [0.03, 0.06, 0.04, 0.062], 'acc.n': [40, 40, 40, 40] },
  },
}

const render = () => mount(RawResults, {
  props: { res, loading: false, error: '', cellNames: {}, layoutId: "t" },
  global: { plugins: [createVuetify({ components: vComponents }), createI18n({ legacy: false, locale: 'en', messages: { en } })] },
})
const body = (w: ReturnType<typeof render>) => w.findAll('tbody tr').map((tr) => tr.findAll('td').map((td) => td.text().replace(/\s+/g, ' ')))

describe('RawResults', () => {
  it('has one column per metric and a row per condition, statistics under the value', () => {
    const w = render()
    expect(w.findAll('thead th').map((th) => th.text())).toEqual(['condition', 'step', 'acc'])
    expect(body(w)).toEqual([['EN', '60', '87.5% ± 4.0%n 40'], ['JA', '60', '72.5% ± 6.2%n 40']])
  })

  it('lists every record when asked', async () => {
    const w = render()
    await w.findAll('.seg button')[1].trigger('click')
    expect(body(w)).toHaveLength(4)
  })

  it('compares with the base record', async () => {
    const w = render()
    await w.find('.delta input').setValue(true)
    expect(body(w)[1][2]).toBe('−15%')
  })
})
