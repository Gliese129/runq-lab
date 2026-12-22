import type { FlowRunSummary } from '@/types/api'

/** When a flow run last did something: submitted or finished — what lists
 *  group and sort by (unix s). */
export function lastActivity(fr: Pick<FlowRunSummary, 'created_at' | 'finished_at'>): number {
  return Math.max(fr.created_at, fr.finished_at ?? 0)
}
