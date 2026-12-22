import { describe, it, expect } from 'vitest'
import type { JobResultsResponse } from '@/types/api'
import {
  bestIndex, chartSeries, labelColumns, latestIdx, metricColumns, metricsAt, resolveBaseIdx, resultsMarkdown,
  seriesLabel, seriesOf, tableRows, valueText, xOptions,
} from './resultsView'

/** Two groups: "base" has steps 100,200 + one off-axis tail record;
 *  "wide" has a single step 100 (lagging). One str label axis "data". */
function fixture(): JobResultsResponse {
  return {
    source: 'runq.record(**axes)',
    parsed: 4, skipped: 0, truncated: false, updated_at: 1000, n: 4,
    schema: {
      groups: [
        { key: 's:base', offset: 0, count: 3 },
        { key: 's:wide', offset: 3, count: 1 },
      ],
      tasks: [
        { id: 't1', offset: 0, count: 3 },
        { id: 't2', offset: 3, count: 1 },
      ],
      axes: {
        model: { type: 'str', role: 'identity', vocab: ['base', 'wide'] },
        step: { type: 'num', role: 'x' },
        data: { type: 'str', role: 'label', vocab: ['c4'] },
      },
      x_axes: ['step'],
      metrics: ['loss', 'acc'],
    },
    cols: {
      ts: [1, 2, 3, 4],
      axes: {
        model: [0, 0, 0, 1],
        step: [100, 200, null, 100],
        data: [0, 0, 0, null],
      },
      metrics: {
        loss: [2.5, 2.1, null, 2.31],
        acc: [0.6, 0.7, 0.72, 0.65],
      },
    },
  }
}

/** One run scored under two conditions at steps 30 and 60, as estimates. */
function conditions(): JobResultsResponse {
  return {
    source: '', parsed: 4, skipped: 0, truncated: false, updated_at: 1, n: 4,
    schema: {
      groups: [{ key: 'tk-1 · dev', offset: 0, count: 4 }],
      tasks: [{ id: 'tk-1', offset: 0, count: 4 }],
      axes: {
        condition: { type: 'str', role: 'label', vocab: ['EN', 'JA'] },
        section: { type: 'str', role: 'label', vocab: ['dev'] },
        step: { type: 'num', role: 'x' },
      },
      x_axes: ['step'],
      metrics: ['acc', 'acc.std', 'acc.stderr', 'acc.n', 'acc.ci95_lo', 'acc.ci95_hi', 'loss.std'],
      units: { acc: 'pct' },
    },
    cols: {
      ts: [1, 1, 2, 2],
      axes: { condition: [0, 1, 0, 1], section: [0, 0, 0, 0], step: [30, 30, 60, 60] },
      metrics: {
        acc: [0.9, 0.7, 0.875, 0.725], 'acc.std': [null, null, null, 0.3914142667368274], 'acc.stderr': [null, null, null, 0.06188802957865282],
        'acc.n': [40, 40, 40, 40], 'acc.ci95_lo': [null, null, null, 0.6037016909516909], 'acc.ci95_hi': [null, null, null, 0.846298309048309],
        'loss.std': [null, null, null, 1],
      },
    },
  }
}

describe('seriesOf', () => {
  it('keeps every condition of a section: the latest of one never stands for the others', () => {
    const res = conditions()
    const series = seriesOf(res)
    expect(labelColumns(series)).toEqual(['condition'])
    expect(tableRows(res, series).map((r) => [r.labels.condition, r.xs.step, r.metrics.acc])).toEqual([['EN', 60, 0.875], ['JA', 60, 0.725]])
    expect(tableRows(res, series, true)).toHaveLength(4)
  })

  it('names the cell of each run and drops derived sections', () => {
    const res = fixture()
    res.schema.axes.section = { type: 'str', role: 'label', vocab: ['auto-1a2b'] }
    res.cols.axes.section = [0, 0, 0, 0]
    const series = seriesOf(res, (r) => ({ t1: '#1', t2: '#2' })[r]!)
    expect(series.map((s) => s.labels.cell)).toEqual(['#1', '#2'])
    expect(series[0].labels.section).toBe('')
    expect(seriesLabel(series[0], labelColumns(series))).toBe('#1 · base · c4')
  })
})

describe('latestIdx', () => {
  it('skips the tail without an x', () => {
    const res = fixture()
    expect(seriesOf(res).map((s) => latestIdx(res, s))).toEqual([1, 3])
  })
  it('is the last record when none has an x', () => {
    const res = fixture()
    res.cols.axes.step = [null, null, null, null]
    expect(latestIdx(res, seriesOf(res)[0])).toBe(2)
  })
})

describe('tableRows', () => {
  it('marks the rows whose latest record trails', () => {
    const res = fixture()
    expect(tableRows(res, seriesOf(res)).map((r) => [r.atX, r.behind, r.metrics.loss])).toEqual([[200, false, 2.1], [100, true, 2.31]])
  })
})

describe('valueText', () => {
  it('folds an estimate into its value, error and statistics', () => {
    const res = conditions()
    expect(metricColumns(res)).toEqual(['acc', 'loss.std'])
    const [en, ja] = tableRows(res, seriesOf(res))
    expect(valueText(res, ja, 'acc')).toMatchObject({ text: '72.5% ± 6.2%', stats: 'std 39% · n 40 · CI [60%, 85%]' })
    expect(valueText(res, ja, 'acc')!.full).toContain('stderr 6.188802957865282%')
    expect(valueText(res, en, 'acc')).toMatchObject({ text: '87.5%', stats: 'n 40' })
    expect(valueText(res, en, 'loss.std')).toBeNull()
  })
})

describe('bestIndex', () => {
  it('honors direction and skips holes', () => {
    const res = fixture()
    const rows = tableRows(res, seriesOf(res))
    expect(bestIndex(rows, 'loss', 'min')).toBe(0)
    expect(bestIndex(rows, 'loss', 'max')).toBe(1)
  })
})

describe('the Δ base', () => {
  it('offers only the records of its series that have an x', () => {
    const res = fixture()
    expect(xOptions(res, seriesOf(res)[0])).toEqual([{ idx: 0, xv: 100 }, { idx: 1, xv: 200 }])
  })

  it('still reads the same record after an earlier series grew', () => {
    const v1 = fixture()
    const key = seriesOf(v1)[1].key
    expect(metricsAt(v1, resolveBaseIdx(v1, seriesOf(v1), key, 100)!).loss).toBe(2.31)
    const v2 = fixture()
    v2.schema.groups = [{ key: 's:base', offset: 0, count: 4 }, { key: 's:wide', offset: 4, count: 1 }]
    v2.schema.tasks = [{ id: 't1', offset: 0, count: 4 }, { id: 't2', offset: 4, count: 1 }]
    v2.cols.axes.model = [0, 0, 0, 0, 1]
    v2.cols.axes.step = [100, 200, 300, null, 100]
    v2.cols.axes.data = [0, 0, 0, 0, null]
    v2.cols.metrics.loss = [2.5, 2.1, 1.9, null, 2.31]
    const idx = resolveBaseIdx(v2, seriesOf(v2), key, 100)
    expect(idx).toBe(4)
  })

  it('falls back to the latest for a vanished x, null for a vanished series', () => {
    const res = fixture()
    const series = seriesOf(res)
    expect(resolveBaseIdx(res, series, series[0].key, 999)).toBe(1)
    expect(resolveBaseIdx(res, series, series[0].key, null)).toBe(1)
    expect(resolveBaseIdx(res, series, 'gone', 100)).toBeNull()
  })
})

describe('resultsMarkdown', () => {
  it('writes the visible table, best bold only where a direction was declared', () => {
    const res = fixture()
    const series = seriesOf(res)
    const rows = tableRows(res, series)
    const md = resultsMarkdown(res, rows, ['model'], ['loss'], { loss: 'min' })
    expect(md.split('\n')).toEqual(['| model | step | loss ↓ |', '| --- | ---: | ---: |', '| base | 200 | **2.1** |', '| wide | 100 | 2.31 |'])
    expect(resultsMarkdown(res, rows, ['model'], ['loss'], {})).not.toContain('**')
  })
})

describe('chartSeries', () => {
  it('draws one line per series, without the records that miss a value', () => {
    const res = fixture()
    expect(chartSeries(res, seriesOf(res), 'loss', 'step').map((s) => s.points)).toEqual([[{ x: 100, y: 2.5 }, { x: 200, y: 2.1 }], [{ x: 100, y: 2.31 }]])
    const c = conditions()
    expect(chartSeries(c, seriesOf(c), 'acc', 'step').map((s) => s.points.length)).toEqual([2, 2])
  })
})
