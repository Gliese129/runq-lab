import { describe, expect, it } from 'vitest'
import { jumpHits } from './jump'
import type { FlowRunSummary, SearchResult } from '@/types/api'

const found: SearchResult = {
  runs: [{
    id: 'tk-7d08c2aa', flow_run_id: 'fr-1', project: 'think-lang', section: 'ar10350', flow: 'AR 10350', step: 'aux-cache', status: 'running',
    target: 'tsubame', external_id: '9762133', sched_name: 'rq-tk-7d08c2aa', created_at: 1,
  }],
  flow_runs: [], tables: [{ id: 'ex-1', project: 'other', section: 'unsorted', flow: 'f', name: '评测' }, { id: 'ex-2', project: 'p', section: 's', flow: 'f', name: '训练' }],
}
const fr = (id: string, flow: string, seq: number, created: number) =>
  ({ id, project: 'p', section: 's', flow, seq, created_at: created }) as FlowRunSummary

describe('⌘K', () => {
  it('takes a scheduler job number to its run, and says why it matched', () => {
    const [hit] = jumpHits({ query: '9762133', project: '', found, recent: [], views: [] })
    expect(hit).toMatchObject({ kind: 'run', label: 'AR 10350 / aux-cache', mark: '9762133 · rq-tk-7d08c2aa', status: 'running' })
    expect(hit.to).toEqual({ name: 'flow-run', params: { project: 'think-lang', flowRunId: 'fr-1', runId: 'tk-7d08c2aa' } })
  })
  it('puts the project on screen first', () => {
    const hits = jumpHits({ query: 'x', project: 'p', found: { ...found, runs: [] }, recent: [], views: [] })
    expect(hits.map((h) => h.label)).toEqual(['训练', '评测'])
    expect(hits[1].sub).toBe('other · f')
  })
  it('offers each flow once before anything is typed', () => {
    const hits = jumpHits({ query: '', project: '', found: null, recent: [fr('fr-1', 'a', 1, 1), fr('fr-2', 'a', 2, 5), fr('fr-3', 'b', 1, 9)], views: [] })
    expect(hits.map((h) => h.key)).toEqual(['ffr-3', 'ffr-2'])
  })
  it('matches every word of a view title', () => {
    const views = [{ project: 'p', name: 'acc', title: 'Accuracy by seed', updated_at: 0, source_path: '' }]
    expect(jumpHits({ query: 'seed acc', project: '', found: null, recent: [], views })).toHaveLength(1)
    expect(jumpHits({ query: 'seed loss', project: '', found: null, recent: [], views })).toHaveLength(0)
  })
})

describe('⌘K by a param', () => {
  it('says which cells and which value, and that a table is archived', () => {
    const tables = [{ id: 'ex-1', project: 'p', section: 's', flow: 'f', name: '训练', cells: [1, 2, 5], match: 'kl=0.05', archived: true }]
    const [hit] = jumpHits({ query: 'kl=0.05', project: 'p', found: { runs: [], flow_runs: [], tables }, recent: [], views: [] })
    expect(hit).toMatchObject({ kind: 'table', label: '训练', mark: '#1, 2, 5 · kl=0.05', archived: true })
  })
  it('finds a view by its tag', () => {
    const views = [{ project: 'p', name: 'acc', title: 'Accuracy', tags: ['polymath'], updated_at: 0, source_path: '' }]
    expect(jumpHits({ query: 'polymath', project: '', found: null, recent: [], views })).toHaveLength(1)
  })
})
