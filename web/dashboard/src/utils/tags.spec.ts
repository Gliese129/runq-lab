import { describe, expect, it } from 'vitest'
import { hasAllTags, parseTagQuery, tagCounts } from './tags'

describe('tags', () => {
  it('keeps what carries every picked tag (several = intersection)', () => {
    expect(hasAllTags(['eval', 'polymath'], ['eval'])).toBe(true)
    expect(hasAllTags(['eval', 'polymath'], ['eval', 'polymath'])).toBe(true)
    expect(hasAllTags(['eval'], ['eval', 'polymath'])).toBe(false)
    expect(hasAllTags(undefined, ['eval'])).toBe(false)
    expect(hasAllTags(undefined, [])).toBe(true)
  })
  it('counts the tags in use, most used first', () => {
    expect(tagCounts([{ tags: ['eval', 'polymath'] }, { tags: ['eval'] }, {}, { tags: ['train'] }])).toEqual([
      { tag: 'eval', n: 2 }, { tag: 'polymath', n: 1 }, { tag: 'train', n: 1 },
    ])
  })
  it('reads ?tag= as a comma list', () => {
    expect(parseTagQuery('eval, Polymath,eval')).toEqual(['eval', 'polymath'])
    expect(parseTagQuery(['eval', 'train'])).toEqual(['eval', 'train'])
    expect(parseTagQuery(undefined)).toEqual([])
  })
})
