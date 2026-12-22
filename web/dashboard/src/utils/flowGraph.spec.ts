// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { countParts, hasEdges, linkRuns, lookFirst, openingStep, stepNodes, stepWhat } from './flowGraph'
import { groupRuns } from './cellRuns'
import type { RunView, StepView, TaskCountGroup } from '@/types/api'

const t = (k: string, named?: Record<string, unknown>) => {
  const w = k.replace('status.task.', '').replace('graph.', '')
  return named ? `${named.what ? `${named.what} ` : ''}${w} ${named.n}` : w
}
const counts = (c: Partial<TaskCountGroup>): TaskCountGroup => {
  const full = { pending: 0, running: 0, completed: 0, failed: 0, ...c }
  return { total: full.pending + full.running + full.completed + full.failed, ...full }
}
const step = (name: string, c: Partial<TaskCountGroup>, extra: Partial<StepView> = {}): StepView => ({ name, kind: 'run', counts: counts(c), ...extra })
const run = (id: string, status: string, extra: Partial<RunView> = {}): RunView => ({ id, status, params: {}, ...extra })

describe('why a run never ran', () => {
  it('links the runs it names, keeps the text', () => {
    const up = run('tk-0000000a', 'killed', { flow_run_id: 'fr-1' })
    const parts = linkRuns('上游失败：tk-0000000a（killed）, tk-0000000b（failed）', [up])
    expect(parts.map((p) => p.text).join('')).toBe('上游失败：tk-0000000a（killed）, tk-0000000b（failed）')
    expect(parts.filter((p) => p.run).map((p) => p.run!.id)).toEqual(['tk-0000000a'])
    expect(linkRuns('', [])).toEqual([])
  })
})

describe('folded graph', () => {
  it('folds a step with several states into counts, killed apart from failed', () => {
    const [n] = stepNodes([step('pilot', { completed: 1, running: 1, failed: 2, killed: 1 })], null, t, 0)
    expect(n.status).toBe('failed')
    expect(n.counts).toEqual([{ n: 1, status: 'failed' }, { n: 1, status: 'running' }, { n: 1, status: 'killed' }, { n: 1, status: 'success' }])
  })

  it('says cells, shards and shared jobs each their own way', () => {
    const many = (extra: Partial<StepView>, n: number) => stepWhat(step('s', { pending: n }, extra), t)
    expect(many({ cells: [1, 2, 3] }, 3)).toEqual({ what: 'cells 3', short: '×3', stacked: true })
    expect(many({ cells: [2], shards: 4 }, 4)).toEqual({ what: '#2 · n_shards 4', short: 'n_shards 4', stacked: false })
    expect(many({ cells: [1, 2], shards: 4 }, 8)).toMatchObject({ what: 'cells 2 × n_shards 4', stacked: true })
    expect(many({ cells: [1, 2, 3, 4], jobs: 2 }, 4)).toMatchObject({ what: 'cells 4 in_jobs 2', stacked: true })
    expect(many({}, 5).what).toBe('n_runs 5')
    expect(many({ cells: [1] }, 1).what).toBe('')
  })

  it('groups runs by shared job, then by cell, shards in order', () => {
    const shard = (id: string, cell: string, i: number) => run(id, 'pending', { cell_id: cell, shard_index: i, shard_count: 2 })
    const cut = groupRuns([shard('b', 'ce-1', 1), shard('a', 'ce-1', 0), shard('c', 'ce-2', 0), shard('d', 'ce-2', 1)])
    expect(cut.map((g) => g.cells.map((c) => c.runs.map((r) => r.id)))).toEqual([[['a', 'b']], [['c', 'd']]])
    const packed = groupRuns([run('1', 'running', { sched_job: 7 }), run('2', 'pending', { sched_job: 7 }), run('3', 'pending')])
    expect(packed.map((g) => [g.job, g.cells.length])).toEqual([[7, 2], [undefined, 1]])
  })

  it('draws models by conditions as rows of blocks, a condition each', () => {
    const rs = ['a', 'b', 'c'].flatMap((model, i) => ['x', 'y'].map((cond, j) => run(`tk-${i}${j}`, 'success', { step: 'eval', cell: 2 * i + j + 1, params: { model, cond } })))
    const s = step('eval', { completed: 6 }, { runs: rs.map((r) => r.id), cells: [1, 2, 3, 4, 5, 6] })
    const of = (extra: Partial<StepView>) => stepNodes([{ ...s, ...extra }], { runs: rs, edges: [] }, t, 0)[0].matrix?.map((l) => l.map((c) => c?.cell))
    expect(of({})).toEqual([[1, 3, 5], [2, 4, 6]])
    expect(of({ jobs: 2 })).toBeUndefined()
  })

  it('labels a waiting table step with its cells', () => {
    const [n] = stepNodes([step('eval', { pending: 12 }, { waiting: 12, cells: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12], experiment_id: 'ex-1', table: '评测' })], null, t, 0)
    expect(n.line).toBe('cells 12')
    expect(n.table).toEqual({ id: 'ex-1', name: '评测', cells: 12 })
  })

  it('says how long a single run took, and since when it runs', () => {
    const detail = { runs: [run('tk-1', 'success', { step: 'votes', elapsed_seconds: 15120 }), run('tk-2', 'running', { step: 'aux', started_at: 1000 })], edges: [] }
    const nodes = stepNodes([step('votes', { completed: 1 }, { runs: ['tk-1'] }), step('aux', { running: 1 }, { runs: ['tk-2'], upstream: ['votes'] })], detail, t, 1720)
    expect(nodes[0].line).toBe('4h 12m')
    expect(nodes[1].line).toBe('running 12m')
    expect(nodes[1].lineStatus).toBe('running')
  })

  it('draws a run read from outside as a dashed node before its reader', () => {
    const detail = {
      runs: [run('tk-2', 'running', { step: 'aux' })],
      upstreams: [run('tk-9', 'success', { step: 'cache', flow_run_id: 'fr-old' })],
      edges: [{ run: 'tk-2', upstream: 'tk-9', kind: 'read' as const }],
    }
    const nodes = stepNodes([step('aux', { running: 1 }, { runs: ['tk-2'] })], detail, t, 0)
    expect(nodes).toHaveLength(2)
    expect(nodes[1]).toMatchObject({ name: 'cache', earlier: true, line: 'tk-9' })
    expect(nodes[0].upstream).toEqual([nodes[1].id])
  })

  it('marks a step as earlier only when every run is reused', () => {
    expect(stepNodes([step('a', { completed: 2 }, { reused: 1 })], null, t, 0)[0].earlier).toBe(false)
    expect(stepNodes([step('a', { completed: 2 }, { reused: 2 })], null, t, 0)[0].earlier).toBe(true)
  })

  it('opens on what needs a look and lists failures first', () => {
    const steps = [step('a', { completed: 1 }), step('b', { running: 1 }), step('c', { failed: 1, completed: 2 })]
    expect(openingStep(steps)).toBe('c')
    expect(openingStep(steps.slice(0, 2))).toBe('b')
    expect(openingStep([step('a', { completed: 1 }), step('z', { completed: 1 }), { name: 'j', kind: 'join', counts: counts({}) }])).toBe('z')
    expect(lookFirst([run('1', 'success'), run('2', 'running'), run('3', 'failed'), run('4', 'success')]).map((r) => r.id)).toEqual(['3', '2', '1', '4'])
  })

  it('counts nothing as nothing', () => {
    expect(countParts(counts({}))).toEqual([])
    expect(hasEdges([step('a', {}), step('b', {})])).toBe(false)
    expect(hasEdges([step('a', {}), step('b', {}, { upstream: ['a'] })])).toBe(true)
  })
})
