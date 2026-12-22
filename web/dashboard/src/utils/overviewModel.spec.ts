import { describe, expect, it } from 'vitest'
import type { FlowRunSummary } from '@/types/api'
import { buildOverview } from './overviewModel'

const NOW = 1_000_000
const fr = (id: string, status: string, extra: Partial<FlowRunSummary> = {}): FlowRunSummary => ({
  id, project: 'p', flow: id, seq: 1, section: 'unsorted', status, target: 'tsubame', archived: false, created_at: NOW - 5000,
  runs: { total: 1, pending: 0, running: 0, completed: 0, failed: 0 }, new: 1, reused: 0, ...extra,
})

describe('overview', () => {
  it('asks about failures the viewer has not seen, newest first', () => {
    const runs = [fr('a', 'failed', { finished_at: NOW - 100 }), fr('b', 'partial', { finished_at: NOW - 50 }), fr('c', 'failed', { finished_at: NOW - 10 }), fr('old', 'failed', { finished_at: NOW - 8 * 86400 })]
    const ids = (seen = {}) => buildOverview(runs, seen, NOW).attention.map((a) => (a.kind === 'failed' ? a.run.id : a.target))
    expect(ids()).toEqual(['c', 'b', 'a'])
    expect(ids({ c: NOW - 10 })).toEqual(['b', 'a'])
    expect(ids({ c: NOW - 999 })).toContain('c')
  })
  it('stops asking once the flow was submitted again', () => {
    const runs = [fr('1', 'failed', { flow: 'x', finished_at: NOW - 100 }), fr('2', 'running', { flow: 'x', seq: 2 })]
    expect(buildOverview(runs, {}, NOW).attention).toEqual([])
  })
  it('does not ask about a cancelled flow run, whatever had failed in it', () => {
    const m = buildOverview([fr('k', 'killed', { finished_at: NOW - 100, runs: { total: 3, pending: 0, running: 0, completed: 1, failed: 2, killed: 1 } })], {}, NOW)
    expect(m.attention).toEqual([])
    expect(m.projects[0]).toMatchObject({ running: 0, queued: 0, failed: 0 })
    expect(m.recent.map((f) => f.id)).toEqual(['k'])
  })
  it('puts a target gone quiet before everything', () => {
    const runs = [fr('a', 'failed', { finished_at: NOW - 100 }), fr('r', 'running', { stale: true, refreshed_at: NOW - 4000 })]
    expect(buildOverview(runs, {}, NOW).attention[0]).toEqual({ kind: 'stale', target: 'tsubame', since: NOW - 4000 })
  })
  it('lists every live flow run, stale ones last', () => {
    const runs = [fr('s', 'running', { stale: true, created_at: NOW }), fr('q', 'pending', { created_at: NOW - 10 }), fr('r', 'running', { created_at: NOW - 20 }), fr('d', 'done')]
    expect(buildOverview(runs, {}, NOW).running.map((f) => f.id)).toEqual(['q', 'r', 's'])
  })
  it('counts a project by its flows, each by its latest run', () => {
    const runs = [fr('1', 'failed', { flow: 'x', finished_at: NOW - 100 }), fr('2', 'running', { flow: 'x', seq: 2 }), fr('3', 'pending', { flow: 'y' }), fr('4', 'partial', { flow: 'z', project: 'q', finished_at: NOW - 5 })]
    const m = buildOverview(runs, {}, NOW)
    expect(m.projects.map((p) => p.name)).toEqual(['q', 'p'])
    expect(m.projects[1]).toMatchObject({ running: 1, queued: 1, failed: 0 })
    expect(m.projects[1].flows.map((f) => f.id)).toEqual(['2', '3'])
  })
  it('keeps two days of what finished', () => {
    const runs = [fr('a', 'done', { finished_at: NOW - 100 }), fr('b', 'done', { finished_at: NOW - 3 * 86400 }), fr('c', 'killed', { finished_at: NOW - 50 })]
    expect(buildOverview(runs, {}, NOW).recent.map((f) => f.id)).toEqual(['c', 'a'])
  })
})
