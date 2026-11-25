import type { JobSummary } from '@/types/api'

/** A section's dot (on project-page pills and in the sidebar tree) only when
 *  it says something: 'running' (blue) while one of its experiments runs,
 *  else 'failed' (red) when one failed. Partly failed, queued, done … draw
 *  nothing — a dot on almost every section carries no information. */
export function sectionDots(jobs: readonly Pick<JobSummary, 'section' | 'status'>[]): Map<string, 'running' | 'failed'> {
  const out = new Map<string, 'running' | 'failed'>()
  for (const j of jobs) {
    const sec = j.section || 'unsorted'
    if (j.status === 'running') out.set(sec, 'running')
    else if (j.status === 'failed' && out.get(sec) !== 'running') out.set(sec, 'failed')
  }
  return out
}
