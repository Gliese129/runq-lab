import { describe, expect, it } from 'vitest'
import { apartNames, bucketOf, flowsOf, foundFlows, groupFlows, matchesFlow, tableNames } from './flows'
import type { ExperimentView, FlowRunSummary, SearchResult } from '@/types/api'

const fr = (id: string, flow: string, seq: number, extra: Partial<FlowRunSummary> = {}): FlowRunSummary => ({
  id, project: 'p', flow, seq, section: 'main', status: 'done', target: 'tsubame', archived: false, created_at: 1000 * seq,
  runs: { total: 1, pending: 0, running: 0, completed: 1, failed: 0 }, new: 1, reused: 0, ...extra,
})
const table = (id: string, flow: string, name: string, tags: string[] = []): ExperimentView =>
  ({ id, project: 'p', flow, section: 'main', name, tags, archived: false, cell_count: 2, cells: [], flow_runs: [] })

describe('flows of a project', () => {
  const runs = [fr('fr-1', 'a', 1), fr('fr-2', 'a', 2), fr('fr-3', 'b', 1, { status: 'running' }), fr('fr-4', 'a', 1, { section: 'other' })]
  const flows = flowsOf(runs, [table('ex-1', 'a', '训练', ['train']), table('ex-2', 'a', '评测', ['eval', 'train'])])

  it('lists a flow once, with its latest run and its tables', () => {
    const a = flows.find((f) => f.flow === 'a' && f.section === 'main')!
    expect(a.latest.id).toBe('fr-2')
    expect(a.submissions).toBe(2)
    expect(a.tables.map((t) => t.id)).toEqual(['ex-1', 'ex-2'])
    expect(a.tags).toEqual(['train', 'eval'])
  })
  it('does not repeat the flow\'s name for its only table', () => {
    expect(tableNames('a', ['a'])).toEqual([])
    expect(tableNames('a', ['b'])).toEqual(['b'])
    expect(tableNames('a', ['a', 'b'])).toEqual(['a', 'b'])
    expect(tableNames('a', [])).toEqual([])
    const apart = (...n: string[]) => [...apartNames(n).values()]
    expect(apart('Peers at 32K, Japanese questions', 'Peers at 32K, English questions')).toEqual(['… Japanese questions', '… English questions'])
    expect(apart('eval ja', 'eval en')).toEqual(['eval ja', 'eval en'])
    expect(apart('Clean pool screen', 'Clean pool screen votes')).toEqual(['… screen', '… screen votes'])
    expect(apart('only one table')).toEqual(['only one table'])
  })
  it('keeps the same name in two sections apart', () => {
    expect(flows.filter((f) => f.flow === 'a')).toHaveLength(2)
  })
  it('groups live ones first, then by day', () => {
    const now = new Date(2026, 11, 15, 12)
    const day = now.getTime() / 1000
    expect(bucketOf({ latest: fr('x', 'x', 1, { status: 'running' }), last: 0 }, now)).toBe('running')
    expect(bucketOf({ latest: fr('x', 'x', 1), last: day - 3600 }, now)).toBe('today')
    expect(bucketOf({ latest: fr('x', 'x', 1), last: day - 86400 }, now)).toBe('yesterday')
    expect(groupFlows(flows, now).map((g) => g.bucket)).toEqual(['running', 'earlier'])
  })
  it('finds a flow by its name, a table of it, or its target', () => {
    const a = flows.find((f) => f.tables.length)!
    expect(matchesFlow(a, '评测')).toBe(true)
    expect(matchesFlow(a, 'ex-1')).toBe(true)
    expect(matchesFlow(a, 'target:tsubame')).toBe(true)
    expect(matchesFlow(a, 'target:tsu')).toBe(false)
    expect(matchesFlow(a, 'nope')).toBe(false)
  })
})

describe('searching a project', () => {
  const flows = flowsOf([fr('fr-2', 'a', 2, { note: '续跑到 u240' }), fr('fr-3', 'b', 1, { section: 'other', target: 'abci' })], [table('ex-1', 'a', '训练', ['polymath'])])
  const names = (q: string, res?: SearchResult) => { const f = foundFlows(res, flows); return flows.filter((x) => matchesFlow(x, q, f.why)).map((x) => x.flow) }
  const none: SearchResult = { runs: [], flow_runs: [], tables: [] }

  it('looks at tags, notes and sections, not only names', () => {
    expect(names('polymath')).toEqual(['a'])
    expect(names('u240 训练')).toEqual(['a'])
    expect(names('other')).toEqual(['b'])
    expect(names('target:abci')).toEqual(['b'])
  })

  it('takes what the server found by a param, says which, and keeps target:', () => {
    const res = { ...none, tables: [{ id: 'ex-1', project: 'p', section: 'main', flow: 'a', name: '训练', cells: [2, 3], match: 'kl=0.05' }] }
    expect(names('kl=0.05', res)).toEqual(['a'])
    expect(names('kl=0.05 target:abci', res)).toEqual([])
    expect(foundFlows(res, flows).why.get('p\nmain\na')).toBe('#2, 3 kl=0.05')
  })

  it('lists an archived flow apart, once', () => {
    const at = { project: 'p', section: 'main', flow: 'gone' }
    const res = { ...none, flow_runs: [{ ...at, id: 'fr-9', seq: 4, status: 'done', archived: true, created_at: 1 }], tables: [{ ...at, id: 'ex-9', name: 't' }] }
    expect(foundFlows(res, flows).away).toEqual([{ key: 'p\nmain\ngone', label: 'gone', mark: '#4', to: { name: 'flow-run', params: { project: 'p', flowRunId: 'fr-9' } } }])
  })
})
