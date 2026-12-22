import { describe, expect, it } from 'vitest'
import { inOrder, moved, regroup } from './regroup'

const rows = ['ja-en', 'ja-plain'].flatMap((cond) => ['A1', 'Swallow', 'original'].map((model) => ({ cond, model })))
const by = (keys: string[]) => regroup(rows, keys, (r, k) => r[k as 'cond' | 'model']).map((r) => `${r.model}/${r.cond}`)

describe('regrouping a table', () => {
  it('keeps equal values together, in the order they first appear', () => {
    expect(by(['model', 'cond'])).toEqual(['A1/ja-en', 'A1/ja-plain', 'Swallow/ja-en', 'Swallow/ja-plain', 'original/ja-en', 'original/ja-plain'])
    expect(by(['cond', 'model'])).toEqual(rows.map((r) => `${r.model}/${r.cond}`))
  })
  it('keeps the order of rows no key tells apart', () => {
    expect(regroup([{ k: 1, n: 1 }, { k: 0, n: 2 }, { k: 1, n: 3 }], ['k'], (r) => r.k).map((r) => r.n)).toEqual([1, 3, 2])
  })
  it('moves a key beside another', () => {
    expect(moved(['a', 'b', 'c'], 'c', 'a', false)).toEqual(['c', 'a', 'b'])
    expect(moved(['a', 'b', 'c'], 'a', 'c', true)).toEqual(['b', 'c', 'a'])
    expect(moved(['a', 'b'], 'a', 'gone', true)).toEqual(['a', 'b'])
  })
  it('remembers an order across keys that come and go', () => {
    expect(inOrder(['a', 'b', 'c'], undefined)).toEqual(['a', 'b', 'c'])
    expect(inOrder(['a', 'b', 'c'], ['c', 'gone', 'a'])).toEqual(['c', 'a', 'b'])
    expect(inOrder(['new', 'a'], ['a'])).toEqual(['new', 'a'])
  })
})
