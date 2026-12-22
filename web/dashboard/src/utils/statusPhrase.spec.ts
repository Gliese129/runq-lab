import { describe, expect, it } from 'vitest'
import type { TaskCountGroup } from '@/types/api'
import { statusStyle } from '@/components/statusGrammar'
import { flowRunPhrase, statusPhrase, waitingIn } from './statusPhrase'

const t = (key: string, n: Record<string, unknown>) => `${key.replace('phrase.', '')}:${n.n}`
const counts = (c: Partial<TaskCountGroup>): TaskCountGroup => ({ total: 0, pending: 0, running: 0, completed: 0, failed: 0, ...c })
const css = (s: string) => statusStyle('task', s).css

describe('statusPhrase', () => {
  it('says the settled part first and tells waiting from queued', () => {
    expect(statusPhrase(counts({ completed: 1, running: 1, pending: 14 }), t, 12)?.text).toBe('ok_n:1 · running_n:1 · queued_n:2 · waiting_n:12')
  })
  it('colours each count by its own state, killed apart from failed', () => {
    const p = statusPhrase(counts({ completed: 34, failed: 88, killed: 86 }), t)!
    expect(p.text).toBe('ok_n:34 · failed_n:2 · killed_n:86')
    expect(p.parts.map((x) => x.css)).toEqual([css('success'), css('failed'), css('killed')])
  })
  it('says nothing about nothing', () => {
    expect(statusPhrase(counts({}), t)).toBeNull()
  })
  it('says first that a flow run was cancelled, even when most of it succeeded', () => {
    const p = flowRunPhrase({ status: 'killed', runs: counts({ completed: 7, failed: 5, killed: 5 }) }, t)!
    expect(p.text).toBe('status.job.killed:undefined · ok_n:7 · killed_n:5')
    expect(p.parts[0].css).toBe(statusStyle('job', 'killed').css)
    // killed runs alone do not make a cancel: the status says which it was
    expect(flowRunPhrase({ status: 'done', runs: counts({ completed: 7, failed: 5, killed: 5 }) }, t)!.text).toBe('ok_n:7 · killed_n:5')
  })
  it('adds up what waits over the steps', () => {
    expect(waitingIn([{ name: 'a', kind: 'run', counts: counts({}), waiting: 2 }, { name: 'b', kind: 'run', counts: counts({}) }])).toBe(2)
    expect(waitingIn(undefined)).toBe(0)
  })
})
