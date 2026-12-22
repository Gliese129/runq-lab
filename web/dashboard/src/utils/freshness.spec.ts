import { describe, expect, it } from 'vitest'
import type { FlowRunSummary } from '@/types/api'
import { isStale, lastReads, staleTargets } from './freshness'

const job = (target: string, status: string, stale: boolean, refreshed_at?: number) =>
  ({ target, status, stale, refreshed_at }) as FlowRunSummary

describe('freshness', () => {
  it('marks only live experiments the backend calls stale', () => {
    expect(isStale(job('a', 'running', true))).toBe(true)
    expect(isStale(job('a', 'running', false))).toBe(false)
    expect(isStale(job('a', 'done', true))).toBe(false)
  })
  it('names each stale target once, with its oldest read', () => {
    const m = staleTargets([
      job('a', 'running', true, 300), job('a', 'pending', true, 100),
      job('b', 'running', false, 50), job('c', 'failed', true, 10),
    ])
    expect([...m]).toEqual([['a', 100]])
  })
  it('keeps each target\'s latest read for the status bar hover', () => {
    expect([...lastReads([job('a', 'running', false, 300), job('a', 'done', false, 500), job('b', 'running', false)])]).toEqual([['a', 500]])
  })
})
