import { describe, expect, it } from 'vitest'
import { cellGrid, gridLabel } from './cellGrid'
import type { RunView } from '@/types/api'

const runs = (params: Record<string, unknown>[], extra: (i: number) => Partial<RunView> = () => ({})): RunView[] =>
  params.map((p, i) => ({ id: `tk-${i + 1}`, status: 'success', cell: i + 1, params: p, ...extra(i) }))
const shape = (rs: RunView[]) => {
  const g = cellGrid(rs)
  return g && { row: g.rowName, col: g.colName, rows: g.rows.map((r) => r.label), cols: g.cols.map((c) => c.label) }
}

describe('rows and columns of a step', () => {
  const models = ['original', 'A1', 'R1-Distill']
  const evals = models.flatMap((model) => ['plain', 'q'].map((condition) => ({
    model, condition, weights: `/gs/bs/team/cache/${model}/snapshots/0123456789`, extra: model === 'R1-Distill' ? '--family r1' : '', seed: 1,
  })))

  it('finds models by conditions; what follows from the model takes no room', () => {
    expect(shape(runs(evals))).toEqual({ row: 'model', col: 'condition', rows: models, cols: ['plain', 'q'] })
    const g = cellGrid(runs(evals))!
    expect(g.rest.map((c) => c.name).sort()).toEqual(['extra', 'weights'])
    expect(g.at.map((l) => l.map((c) => c?.cell))).toEqual([[1, 2], [3, 4], [5, 6]])
    expect(gridLabel(g, 'tk-4')).toBe('A1 · q')
  })

  it('keeps the order of the cell numbers, whatever order the runs come in', () => {
    const rs = runs(evals)
    expect(shape([...rs.slice(4), ...rs.slice(0, 4)])!.rows).toEqual(models)
  })

  it('stays the same way round when a flow gains models', () => {
    const of = (n: number) => shape(runs(['original', 'AUX-A1R-u240', 'Swallow-RL', 'M-Thinker', 'R1-Distill'].slice(0, n).flatMap((model) => ['ja', 'q', 'en'].map((c) => ({ model, c })))))
    for (const n of [2, 3, 4, 5]) expect(of(n)).toMatchObject({ row: 'model', col: 'c' })
  })

  it('is one column when one param varies', () => {
    expect(shape(runs(models.map((model) => ({ model }))))).toEqual({ row: 'model', col: '', rows: models, cols: [''] })
  })

  it('sees through a name made of the others', () => {
    expect(shape(runs(evals.map((e) => ({ ...e, tag: `${e.model}-${e.condition}` }))))).toMatchObject({ row: 'model', col: 'condition' })
  })

  it('leaves a hole for a cell that is not there', () => {
    const g = cellGrid(runs(evals.slice(0, 5)))!
    expect(g.at[2][1]).toBeUndefined()
  })

  it('is no table with three params on their own, or mostly holes', () => {
    const cube = [1, 2].flatMap((a) => [1, 2].flatMap((b) => [1, 2].map((c) => ({ a, b, c }))))
    expect(cellGrid(runs(cube))).toBeNull()
    expect(cellGrid(runs(cube.map((p, i) => ({ ...p, name: `run-${i}` }))))).toBeNull()
    expect(cellGrid(runs([[1, 1], [2, 2], [3, 3], [1, 2], [4, 4]].map(([a, b]) => ({ a, b }))))).toBeNull()
    expect(cellGrid([])).toBeNull()
  })

  it('puts the shards of a cell in one place', () => {
    const rs = [0, 1].flatMap((c) => [0, 1, 2].map((s): RunView => ({
      id: `tk-${c}${s}`, status: 'running', cell: c + 1, cell_id: `ce-${c}`, shard_index: s, shard_count: 3, params: { lr: c ? 0.1 : 0.2 },
    })))
    const g = cellGrid(rs)!
    expect(g.at.map((l) => l[0]!.runs.length)).toEqual([3, 3])
    expect(shape(rs.slice(0, 3))).toEqual({ row: '', col: '', rows: ['#1'], cols: [''] })
  })
})
