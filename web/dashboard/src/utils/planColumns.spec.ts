import { describe, expect, it } from 'vitest'
import type { PlanModel } from '@/types/api'
import { diffFromBaseline, distinctPart, namedByCell, sharedPrefixes } from './planColumns'

const cell = (text: string, same = false, missing = false) => ({ text, same, missing })
const plan: PlanModel = {
  columns: ['assets', 'lr', 'stops'],
  fixed: [], scheduler: [], baseline_index: 0,
  rows: [
    { run: 'base', baseline: true, needs_code: [], cells: [cell('/home/u/fast/project/a.yaml'), cell('0.000001'), cell('∅', false, true)] },
    { run: 'lr3', baseline: false, needs_code: [], cells: [cell('/home/u/fast/project/b.yaml'), cell('0.000003'), cell('∅', false, true)] },
    { run: 'stops', baseline: false, needs_code: [], cells: [cell('/home/u/fast/project/a.yaml', true), cell('0.000001', true), cell('false')] },
  ],
}

describe('plan columns', () => {
  it('finds the directory a column of paths shares', () => {
    expect(sharedPrefixes(plan)).toEqual(['/home/u/fast/project/', '', ''])
  })
  it('says what a row changes against the baseline, and nothing for the baseline', () => {
    expect(diffFromBaseline(plan, 0)).toEqual([])
    expect(diffFromBaseline(plan, 1)).toEqual([['assets', '/home/u/fast/project/b.yaml'], ['lr', '0.000003']])
    // a param absent in both rows is not a difference
    expect(diffFromBaseline(plan, 2)).toEqual([['stops', 'false']])
  })
})

describe('distinctPart', () => {
  it('keeps what differs from the baseline, cut at separators', () => {
    expect(distinctPart('polymath_korean:medium', 'polymath_chinese:medium')).toBe('…korean…')
    expect(distinctPart('--prefix /m/still-qwen-7b', '')).toBe('--prefix /m/still-qwen-7b')
    expect(distinctPart('lr_1e-4', 'lr_3e-4')).toBe('lr_1e-4')
    expect(distinctPart('data/korean/train.json', 'data/chinese/train.json')).toBe('…korean…')
  })
  it('spots values the cell name already says', () => {
    expect(namedByCell('R1-Distill-7B KO-plain', 'KO-plain')).toBe(true)
    expect(namedByCell('R1-Distill-7B KO-plain', 'polymath_korean:medium')).toBe(false)
  })
})
