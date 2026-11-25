import { describe, expect, it } from 'vitest'
import type { JobSummary } from '@/types/api'
import { agingTargets, frozenTargets, isFrozen } from './freshness'

const job = (target: string, status: string, tier: 'fresh' | 'stale' | 'frozen', refreshed_at?: number) =>
  ({ target, status, stale: tier !== 'fresh', frozen: tier === 'frozen', refreshed_at }) as JobSummary

describe('freshness', () => {
  it('freezes only live experiments the backend marks frozen', () => {
    expect(isFrozen(job('a', 'running', 'frozen'))).toBe(true)
    expect(isFrozen(job('a', 'running', 'stale'))).toBe(false)
    expect(isFrozen(job('a', 'running', 'fresh'))).toBe(false)
    expect(isFrozen(job('a', 'done', 'frozen'))).toBe(false)
  })
  it('names each frozen target once, with its oldest read', () => {
    const m = frozenTargets([
      job('a', 'running', 'frozen', 300), job('a', 'pending', 'frozen', 100),
      job('b', 'running', 'stale', 50), job('c', 'failed', 'frozen', 10),
    ])
    expect([...m]).toEqual([['a', 100]])
  })
  it('the status bar also names targets that are only getting old', () => {
    const m = agingTargets([
      job('a', 'running', 'frozen', 300), job('b', 'running', 'stale', 50),
      job('c', 'running', 'fresh', 40), job('d', 'done', 'stale', 10),
    ])
    expect([...m]).toEqual([['a', 300], ['b', 50]])
  })
})
