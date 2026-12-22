// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import type { FlowRunSummary } from '@/types/api'
import { flashingFlowRuns, installFailureWatch } from './useFailureWatch'

const run = (id: string, failed: number) =>
  ({ id, runs: { total: 4, pending: 0, running: 0, completed: 4 - failed, failed } }) as FlowRunSummary

describe('failure watch', () => {
  it('flashes a flow run whose failures go up, and counts them in the title while hidden', async () => {
    vi.useFakeTimers()
    const list = ref<FlowRunSummary[] | undefined>([run('a', 0), run('b', 1)])
    installFailureWatch(list)
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
    list.value = [run('a', 2), run('b', 1)]
    await nextTick()
    expect(flashingFlowRuns.value.has('a')).toBe(true)
    expect(flashingFlowRuns.value.has('b')).toBe(false)
    expect(document.title).toContain('2')
    vi.advanceTimersByTime(1700)
    expect(flashingFlowRuns.value.has('a')).toBe(false)
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
    document.dispatchEvent(new Event('visibilitychange'))
    expect(document.title).toBe('runq')
    vi.useRealTimers()
  })
})
