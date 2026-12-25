import type { DraftResult, PlannedRun } from '@/types/api'
import { ablationColumns, type AblationColumn } from './ablation'

// What a draft would do, step by step: per planned run a verdict (new cell
// / new version / reuse) and why.

export interface PlanLine {
  key: string
  run: PlannedRun
  /** #n of its table cell (0 = in no table) */
  ordinal: number
  params: Record<string, unknown>
  verdict: 'new_cell' | 'new_version' | 'new_run' | 'reuse'
  version?: number
  /** runs a cell that already succeeded again */
  repeats: boolean
  note?: string
}

export interface PlanBlock {
  step: string
  table?: string
  upstream: string[]
  lines: PlanLine[]
  columns: AblationColumn[]
  baseline?: number
  /** runs to start, before shards */
  fresh: number
  /** shards of those that stand from an earlier run */
  kept: number
}

export function planBlocks(r: DraftResult): PlanBlock[] {
  const byStep = new Map<string, PlannedRun[]>()
  for (const p of r.plan.runs) byStep.set(p.step, [...(byStep.get(p.step) ?? []), p])
  return r.plan.steps.filter((s) => s.kind === 'run').map((s) => {
    const lines = (byStep.get(s.name) ?? []).map((run): PlanLine => {
      const cell = r.cells?.[run.key]
      const reuse = run.decision === 'reuse'
      return {
        key: run.key, run, ordinal: cell?.ordinal ?? 0, params: run.cell_params ?? {},
        verdict: reuse ? 'reuse' : !cell ? 'new_run' : cell.last_status ? 'new_version' : 'new_cell',
        version: cell?.version,
        repeats: !reuse && cell?.last_status === 'success',
        note: run.note,
      }
    })
    return {
      step: s.name, table: s.into, upstream: s.upstream ?? [], lines,
      columns: lines.length > 1 ? ablationColumns(lines).columns : ablationColumns(lines).columns.slice(0, 6),
      baseline: lines.length > 1 ? lines.find((l) => l.key === s.baseline)?.ordinal : undefined,
      fresh: lines.filter((l) => l.verdict !== 'reuse').length,
      kept: lines.reduce((n, l) => n + keptShards(l.run), 0),
    }
  })
}

/** Shards of a new run that stand from its earlier one. */
export const keptShards = (r: PlannedRun) => (r.kept ?? []).filter(Boolean).length

/** Scheduler jobs a step makes: its runs (shards counted, those that stand
 *  left out) over the pack. */
export function schedulerJobs(fresh: number, shards: number, pack: number, kept = 0): number {
  return Math.ceil((fresh * Math.max(1, shards) - kept) / Math.max(1, pack))
}

/** flow.Decide's reasons → message keys (it words them in Chinese). */
export const NOTE_KEYS: Record<string, string> = {
  上一版失败: 'failed', 上一版被终止: 'killed', 命令变了: 'command', 上游变了: 'upstream', 上游新跑: 'upstream_new', 重跑: 'rerun',
  有分片被删了: 'shard_gone', 分片数变了: 'shard_changed',
}

/** "warning: …" lines the target side put in its preview (disk space …). */
export function previewWarnings(preview = ''): string[] {
  return preview.split('\n').filter((l) => l.startsWith('warning: ')).map((l) => l.slice('warning: '.length))
}
