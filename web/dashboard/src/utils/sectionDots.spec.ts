import { describe, expect, it } from 'vitest'
import { sectionDots } from './sectionDots'

describe('sectionDots', () => {
  it('draws blue for running, red for failed, nothing for the rest', () => {
    const m = sectionDots([
      { section: 'a', status: 'partial' }, { section: 'a', status: 'pending' },
      { section: 'b', status: 'failed' }, { section: 'b', status: 'done' },
      { section: 'c', status: 'failed' }, { section: 'c', status: 'running' },
      { section: '', status: 'done' },
    ])
    expect([...m]).toEqual([['b', 'failed'], ['c', 'running']])
  })
})
