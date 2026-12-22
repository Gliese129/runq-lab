import type { FlowRunSummary } from '@/types/api'

/** A section's dot (on project-page pills and in the sidebar tree) only when
 *  it says something: 'running' (blue) while one of its flows runs,
 *  else 'failed' (red) when one failed. Partly failed, queued, done … draw
 *  nothing — a dot on almost every section carries no information. */
export function sectionDots(flowRuns: readonly Pick<FlowRunSummary, 'section' | 'status'>[]): Map<string, 'running' | 'failed'> {
  const out = new Map<string, 'running' | 'failed'>()
  for (const fr of flowRuns) {
    const sec = fr.section || 'unsorted'
    if (fr.status === 'running') out.set(sec, 'running')
    else if (fr.status === 'failed' && out.get(sec) !== 'running') out.set(sec, 'failed')
  }
  return out
}
