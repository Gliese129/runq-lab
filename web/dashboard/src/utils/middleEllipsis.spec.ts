import { describe, expect, it } from 'vitest'
import { fitMiddle, middleEllipsis } from './middleEllipsis'

describe('middleEllipsis', () => {
  it('keeps short names and the distinguishing tail of long ones', () => {
    expect(middleEllipsis('short')).toBe('short')
    const a = middleEllipsis('think-in-japanese-qwen3-8b')
    const b = middleEllipsis('think-in-japanese-qwen3-8b-resume-ar9094')
    expect(a).not.toBe(b)
    expect(b.endsWith('resume-ar9094')).toBe(true)
    expect(b.length).toBe(22)
    expect(middleEllipsis('think-in-japanese-qwen3-8b-resume-ar9094', 18).endsWith('ar9094')).toBe(true)
  })
})

describe('cut to a width', () => {
  it('keeps a name that fits, else as much as does', () => {
    expect(fitMiddle('JA-plain', 60, '14px sans')).toBe('JA-plain')
    const cut = fitMiddle('polymath_japanese_N4:medium', 100, '14px sans')
    expect(cut).toHaveLength(13)
    expect(cut.endsWith('medium')).toBe(true)
  })
})
