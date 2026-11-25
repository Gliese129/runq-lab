import { describe, expect, it } from 'vitest'
import type { TaskCountGroup, TaskView } from '@/types/api'
import { activityMarker, changesLine, commandChanged, commandDiff, earlierOutcome, jobCells } from './jobCells'

const task = (id: string, run: string, version: number, status: string, superseded_by?: string, batch_seq = version) =>
  ({ id, run_name: run, version, status, params: {}, superseded_by, batch_seq }) as unknown as TaskView

describe('jobCells', () => {
  it('groups versions by cell and shows the one the backend selected', () => {
    const tasks = [
      task('a1', 'a', 1, 'success'),
      task('b1', 'b', 1, 'failed', 'b2'),
      task('b2', 'b', 2, 'success'),
      task('a2', 'a', 2, 'failed', 'a1'),
    ]
    const cells = jobCells(tasks, { a: 'a1' })
    expect(cells.map((c) => [c.name, c.selected.id, c.versions.length, c.pinned])).toEqual([
      ['a', 'a1', 2, true],
      ['b', 'b2', 2, false],
    ])
  })
  it('keeps unnamed (pre-rc6) tasks as cells of their own', () => {
    const tasks = [{ id: 'x', status: 'success', params: {} }, { id: 'y', status: 'success', params: {} }] as unknown as TaskView[]
    expect(jobCells(tasks).map((c) => c.name)).toEqual(['x', 'y'])
  })
  it('tells which version ran another command (the backend compared them)', () => {
    const v2 = { ...task('b2', 'b', 2, 'success'), changes: [{ key: 'command' }] } as TaskView
    expect(commandChanged(task('a2', 'a', 2, 'success'))).toBe(false)
    expect(commandChanged(v2)).toBe(true)
  })
  it('shows what a command change added and removed, not the whole command', () => {
    expect(commandDiff('python t.py --lr {{lr}} --seed {{seed}}', 'python t.py --lr {{lr}} --resume-from /ckpt/7 --seed {{seed}}'))
      .toEqual({ removed: '', added: '--resume-from /ckpt/7' })
    expect(commandDiff('python a.py --x 1', 'python b.py --x 1')).toEqual({ removed: 'a.py', added: 'b.py' })
    expect(commandDiff('python a.py', 'python  a.py')).toEqual({ removed: '', added: '' })
  })
  it('notes an earlier success under a failed or killed latest version', () => {
    const cell = (...vs: TaskView[]) => jobCells(vs)[0]
    // latest wins: the killed rerun is shown, the success is one line under it
    expect(earlierOutcome(cell(task('a1', 'a', 1, 'success', 'a2'), task('a2', 'a', 2, 'killed')))).toEqual({ version: 1, status: 'success', step: undefined })
    // killed after an earlier failure: say where that one stopped
    const failed = { ...task('b1', 'b', 1, 'failed', 'b2'), current_step: 101 } as TaskView
    expect(earlierOutcome(cell(failed, task('b2', 'b', 2, 'killed')))).toEqual({ version: 1, status: 'failed', step: 101 })
    // nothing to add when the shown version is fine or has no history
    expect(earlierOutcome(cell(task('c1', 'c', 1, 'failed', 'c2'), task('c2', 'c', 2, 'success')))).toBeNull()
    expect(earlierOutcome(cell(task('d1', 'd', 1, 'failed')))).toBeNull()
    expect(earlierOutcome(cell(task('e1', 'e', 1, 'failed', 'e2'), task('e2', 'e', 2, 'failed')))).toBeNull()
  })
  it('writes a change list as one line', () => {
    expect(changesLine([{ key: 'walltime', from: '2h', to: '4h' }, { key: 'command' }])).toBe('walltime 2h → 4h · command')
    expect(changesLine(undefined)).toBe('')
  })
})

const counts = (p: Partial<TaskCountGroup>): TaskCountGroup => ({ total: 0, pending: 0, running: 0, completed: 0, failed: 0, ...p })

describe('activityMarker', () => {
  it('says running whenever a cell runs, even with others queued', () => {
    expect(activityMarker(counts({ running: 1, pending: 3, completed: 2 }))).toBe('running')
  })
  it('says queued when every unsettled cell is queued', () => {
    expect(activityMarker(counts({ pending: 2, completed: 4, failed: 1 }))).toBe('queued')
  })
  it('says nothing when only unknown outcomes are left, or all settled', () => {
    expect(activityMarker(counts({ unknown: 1, completed: 3 }))).toBeNull()
    expect(activityMarker(counts({ pending: 1, unknown: 1 }))).toBeNull()
    expect(activityMarker(counts({ completed: 3, failed: 1 }))).toBeNull()
  })
})
