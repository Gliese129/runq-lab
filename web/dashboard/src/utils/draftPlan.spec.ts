import { describe, expect, it } from 'vitest'
import { planBlocks, previewWarnings, schedulerJobs } from './draftPlan'
import type { DraftResult, PlannedRun } from '@/types/api'

const run = (key: string, extra: Partial<PlannedRun> = {}): PlannedRun =>
  ({ key, step: key.split('#')[0], params: {}, cell_params: {}, command: '', shards: 1, decision: 'new', ...extra })
const draft = (runs: PlannedRun[], cells: DraftResult['cells'] = {}): DraftResult => ({
  draft: {} as DraftResult['draft'], source: '', cells,
  plan: { flow: 'f', runs, steps: [
    { name: 'prep', kind: 'run' }, { name: 'ready', kind: 'join', upstream: ['prep'] },
    { name: 'train', kind: 'run', into: '训练', upstream: ['ready'], baseline: 'train#1' },
  ] },
})

describe('draft plan', () => {
  const blocks = planBlocks(draft([
    run('prep#1', { decision: 'reuse', reused: ['tk-1'] }),
    run('train#1', { cell_params: { model: 'a' }, decision: 'reuse' }),
    run('train#2', { cell_params: { model: 'b' }, note: '上一版失败' }),
    run('train#3', { cell_params: { model: 'c' } }),
    run('train#4', { cell_params: { model: 'd' }, note: '重跑' }),
  ], {
    'train#1': { ordinal: 1, version: 1, last_status: 'success' },
    'train#2': { ordinal: 2, version: 2, last_status: 'failed' },
    'train#3': { ordinal: 3, version: 1 },
    'train#4': { ordinal: 4, version: 3, last_status: 'success' },
  }))

  it('makes a block per step that runs, joins left out', () => {
    expect(blocks.map((b) => b.step)).toEqual(['prep', 'train'])
    expect(blocks[1]).toMatchObject({ table: '训练', fresh: 3, baseline: 1 })
    expect(blocks[1].columns.map((c) => c.name)).toEqual(['model'])
  })
  it('gives each run its verdict', () => {
    expect(blocks[0].lines[0].verdict).toBe('reuse')
    expect(blocks[1].lines.map((l) => l.verdict)).toEqual(['reuse', 'new_version', 'new_cell', 'new_version'])
    expect(blocks[1].lines.map((l) => l.repeats)).toEqual([false, false, false, true])
    expect(blocks[1].lines[1].version).toBe(2)
  })
  it('counts scheduler jobs from shards and packs', () => {
    expect(schedulerJobs(9, 1, 1)).toBe(9)
    expect(schedulerJobs(1, 3, 1)).toBe(3)
    expect(schedulerJobs(10, 1, 4)).toBe(3)
  })
  it('leaves out the shards that stand', () => {
    const [, train] = planBlocks(draft([run('train#1', { kept: ['tk-1', '', 'tk-3'], note: '上一版失败' }), run('train#2')]))
    expect(train.kept).toBe(2)
    expect(schedulerJobs(train.fresh, 3, 1, train.kept)).toBe(4)
  })
  it('finds the target side warnings in the preview', () => {
    expect(previewWarnings('warning: /gs 3% free\ndata: /x\nwarning: inode')).toEqual(['/gs 3% free', 'inode'])
  })
})
