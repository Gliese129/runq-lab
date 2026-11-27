import type { JobSummary } from '@/types/api'

/** When an experiment last did something: created, submitted again (an
 *  --into append) or finished — what lists group and sort by (unix s). */
export function lastActivity(j: Pick<JobSummary, 'created_at' | 'last_submitted_at' | 'finished_at'>): number {
  return Math.max(j.created_at, j.last_submitted_at ?? 0, j.finished_at ?? 0)
}
