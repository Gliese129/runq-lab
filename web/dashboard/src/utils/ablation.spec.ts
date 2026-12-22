import { describe, expect, it } from 'vitest'
import { ablationColumns, cellLabel, commonDir, valueText } from './ablation'

const rows = [
  { params: { label: 'C1', task: 'ja:high', seed: 1, ckpt: '/gs/bs/team/runs/a/240' } },
  { params: { label: 'C1', task: 'ja:low', seed: 1, ckpt: '/gs/bs/team/runs/a/300' } },
  { params: { label: 'C2', task: 'ja:high', seed: 1, ckpt: '/gs/bs/team/runs/b/240' } },
]

describe('ablation table', () => {
  it('makes a column of every param that differs, and lists the rest once', () => {
    const { columns, same } = ablationColumns(rows)
    expect(columns.map((c) => c.name)).toEqual(['label', 'task', 'ckpt'])
    expect(same).toEqual([['seed', '1']])
    expect(columns[0].slots!.get('C2')).toBe(1)
  })
  it('keeps a column with many values grey', () => {
    const many = Array.from({ length: 6 }, (_, i) => ({ params: { w: `w${i}` } }))
    expect(ablationColumns(many).columns[0].slots).toBeNull()
  })
  it('treats a missing param as a difference', () => {
    expect(ablationColumns([{ params: { a: 1 } }, { params: {} }]).columns.map((c) => c.name)).toEqual(['a'])
  })
  it('shows every param of a one-cell table', () => {
    expect(ablationColumns([rows[0]]).columns).toHaveLength(4)
  })
  it('says a long shared directory once', () => {
    expect(commonDir(['/gs/bs/team/runs/a/240', '/gs/bs/team/runs/b/240'])).toBe('/gs/bs/team/runs/')
    expect(commonDir(['ja:high', 'ja:low'])).toBe('')
    expect(cellLabel(rows[2].params, ablationColumns(rows).columns)).toBe('C2 · ja:high · b/240')
  })
  it('names the param of a bare number or switch', () => {
    const r = [{ params: { prune: 'on', depth: 2 } }, { params: { prune: 'off', depth: 4 } }]
    expect(cellLabel(r[1].params, ablationColumns(r).columns)).toBe('prune off · depth 4')
  })
  it('writes values as they are', () => {
    expect([valueText(0.1), valueText(true), valueText([1, 2]), valueText(null)]).toEqual(['0.1', 'true', '[1,2]', 'null'])
  })
})
