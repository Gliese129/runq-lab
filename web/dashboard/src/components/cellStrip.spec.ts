import { describe, expect, it } from 'vitest'
import type { TaskView } from '@/types/api'
import { jobCells } from '@/utils/jobCells'
import { stripColumns } from './cellStrip'
import { blockStyle, OLD_OPACITY, statusStyle } from './statusGrammar'

const task = (id: string, run: string, version: number, status: string, superseded_by?: string) =>
  ({ id, run_name: run, version, status, params: {}, superseded_by }) as unknown as TaskView

describe('stripColumns', () => {
  it('draws a column per cell in the given order, the shown version on top, older ones under it', () => {
    const cells = jobCells([
      task('a1', 'a', 1, 'success', 'a3'), task('a2', 'a', 2, 'killed', 'a3'), task('a3', 'a', 3, 'running'),
      task('b1', 'b', 1, 'failed'),
    ])
    expect(stripColumns(cells).map((c) => [c.name, c.blocks.map((b) => `v${b.version} ${b.status}${b.old ? ' old' : ''}`)])).toEqual([
      ['a', ['v3 running', 'v2 killed old', 'v1 success old']],
      ['b', ['v1 failed']],
    ])
  })
  it('puts a pinned older version on top: it is what the cell shows', () => {
    const cells = jobCells([task('a1', 'a', 1, 'success'), task('a2', 'a', 2, 'failed', 'a1')], { a: 'a1' })
    expect(stripColumns(cells)[0].blocks.map((b) => [b.version, b.old])).toEqual([[1, false], [2, true]])
  })
})

describe('blockStyle', () => {
  it('fills a block with its status colour — success is not a pale tint', () => {
    expect(blockStyle('task', 'success')).toEqual({ background: statusStyle('task', 'success').css })
    expect(blockStyle('task', 'failed')).toEqual({ background: statusStyle('task', 'failed').css })
  })
  it('outlines queued and killed: neither ran to an end', () => {
    expect(blockStyle('task', 'pending')).toEqual({ border: `1px solid ${statusStyle('task', 'pending').css}` })
    expect(blockStyle('task', 'killed')).toEqual({ border: `1.5px solid ${statusStyle('task', 'killed').css}` })
  })
  it('keeps light for older versions only', () => {
    expect(blockStyle('task', 'success', { old: true })).toEqual({ background: statusStyle('task', 'success').css, opacity: OLD_OPACITY })
    expect(blockStyle('task', 'killed', { old: true }).opacity).toBe(OLD_OPACITY)
    expect(blockStyle('task', 'running').opacity).toBeUndefined()
  })
})
