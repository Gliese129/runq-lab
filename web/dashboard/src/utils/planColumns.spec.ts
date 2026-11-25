import { describe, expect, it } from 'vitest'
import type { PlanModel } from '@/types/api'
import { diffFromBaseline, sharedPrefixes } from './planColumns'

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
