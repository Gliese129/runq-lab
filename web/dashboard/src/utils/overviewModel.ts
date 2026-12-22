import type { FlowRunSummary } from '@/types/api'
import { isStale, staleTargets } from './freshness'
import { lastActivity } from './lastActivity'

// The overview answers "what needs me, what is running" across projects;
// browsing a study is the project page's job. Pure, so the rules are tested
// apart from the page. Drafts never appear here.

/** flow runs that failed in this window still ask for a look */
export const ATTENTION_WINDOW_S = 7 * 86400
/** "recently finished" reaches this far back */
export const RECENT_WINDOW_S = 2 * 86400
export const RECENT_MAX = 8

const LIVE = new Set(['pending', 'running', 'paused'])
const NEEDS_LOOK = new Set(['failed', 'partial'])

/** flow run id → the finished_at the viewer has seen (a later finish asks again) */
export type SeenFailures = Record<string, number>

export type Attention =
  | { kind: 'failed'; run: FlowRunSummary }
  | { kind: 'stale'; target: string; since: number }

export interface ProjectTile {
  name: string
  /** each flow's latest run, oldest flow first */
  flows: FlowRunSummary[]
  running: number
  queued: number
  failed: number
  /** newest submit or finish (unix s) */
  last: number
}

export interface OverviewModel {
  attention: Attention[]
  running: FlowRunSummary[]
  projects: ProjectTile[]
  recent: FlowRunSummary[]
}

const flowKey = (f: FlowRunSummary) => `${f.project}\n${f.section}\n${f.flow}`

export function buildOverview(runs: readonly FlowRunSummary[], seen: SeenFailures, now: number): OverviewModel {
  const latest = new Map<string, FlowRunSummary>()
  for (const f of runs) {
    const was = latest.get(flowKey(f))
    if (!was || f.seq > was.seq) latest.set(flowKey(f), f)
  }
  // a target gone quiet first (it puts every state below in doubt), then
  // failures newest first; one the flow has been submitted again since is
  // already handled
  const attention: Attention[] = [...staleTargets(runs)].map(([target, since]) => ({ kind: 'stale', target, since }))
  attention.push(...runs
    .filter((f) => NEEDS_LOOK.has(f.status) && now - (f.finished_at ?? 0) < ATTENTION_WINDOW_S && seen[f.id] !== f.finished_at && latest.get(flowKey(f)) === f)
    .sort((a, b) => (b.finished_at ?? 0) - (a.finished_at ?? 0))
    .map((run): Attention => ({ kind: 'failed', run })))

  const running = runs.filter((f) => LIVE.has(f.status))
    .sort((a, b) => Number(isStale(a)) - Number(isStale(b)) || b.created_at - a.created_at)

  const tiles = new Map<string, ProjectTile>()
  for (const f of [...latest.values()].sort((a, b) => a.created_at - b.created_at)) {
    const p = tiles.get(f.project) ?? { name: f.project, flows: [], running: 0, queued: 0, failed: 0, last: 0 }
    tiles.set(f.project, p)
    p.flows.push(f)
    if (f.status === 'running') p.running++
    else if (LIVE.has(f.status)) p.queued++
    else if (NEEDS_LOOK.has(f.status)) p.failed++
  }
  for (const f of runs) {
    const p = tiles.get(f.project)
    if (p) p.last = Math.max(p.last, lastActivity(f))
  }
  const recent = runs.filter((f) => !LIVE.has(f.status) && f.finished_at && now - f.finished_at < RECENT_WINDOW_S)
    .sort((a, b) => (b.finished_at ?? 0) - (a.finished_at ?? 0))
    .slice(0, RECENT_MAX)
  return { attention, running, projects: [...tiles.values()].sort((a, b) => b.last - a.last), recent }
}
