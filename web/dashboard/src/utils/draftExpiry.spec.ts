import { describe, expect, it } from 'vitest'
import { draftExpiry } from './draftExpiry'

describe('draftExpiry', () => {
  it('says hours under two days, days after, nothing when kept', () => {
    expect(draftExpiry(0, 1000)).toBeNull()
    expect(draftExpiry(1000 + 23 * 3600, 1000)).toEqual({ key: 'hours', n: 23 })
    expect(draftExpiry(1000 + 10, 1000)).toEqual({ key: 'hours', n: 1 })
    expect(draftExpiry(1000 + 3 * 86400, 1000)).toEqual({ key: 'days', n: 3 })
  })
})
