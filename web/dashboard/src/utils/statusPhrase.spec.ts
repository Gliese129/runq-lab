import { describe, expect, it } from 'vitest'
import type { JobSummary } from '@/types/api'
import { statusStyle } from '@/components/statusGrammar'
import { statusPhrase } from './statusPhrase'

const t = (key: string, named: Record<string, unknown>) => `${key.slice(7)}:${named.n}`
const job = (status: string, tasks: Partial<JobSummary['tasks']>) =>
  ({ status, tasks: { total: 0, pending: 0, running: 0, completed: 0, failed: 0, ...tasks } }) as JobSummary
const css = (s: string) => statusStyle('task', s).css

describe('statusPhrase', () => {
  it('says what runs and waits', () => {
    expect(statusPhrase(job('running', { running: 1, pending: 1, total: 2 }), t)?.text).toBe('running_n:1 · queued_n:1')
  })
  it('colours each count by its own state, not the whole phrase by the experiment', () => {
    const p = statusPhrase(job('partial', { completed: 34, failed: 88, killed: 86, total: 122 }), t)!
    expect(p.text).toBe('ok_n:34 · failed_n:2 · killed_n:86')
    expect(p.parts.map((x) => x.css)).toEqual([css('success'), css('failed'), css('killed')])
  })
  it('says how many succeeded when every cell did (no description to fall back on)', () => {
    expect(statusPhrase(job('done', { completed: 3, total: 3 }), t)?.parts).toEqual([{ text: 'ok_n:3', css: css('success') }])
  })
  it('says nothing for an experiment without cells', () => {
    expect(statusPhrase(job('done', {}), t)).toBeNull()
  })
})
