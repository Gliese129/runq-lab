import type { JobSummary } from '@/types/api'

// Freshness: what the page shows is what runq last read from each target.
// The backend grades it in two steps and the web adds no threshold of its
// own:
//   stale  — the read is getting old. One line in the status bar; nothing
//            else changes (a running experiment still says Running).
//   frozen — runq can no longer vouch for the state (target unreachable, or
//            nothing read for ten minutes). Only now do live experiments
//            change how they look: the strip, "Needs you", no Running mark.
// Fresh data stays quiet.

const LIVE = new Set(['pending', 'running', 'paused'])

/** A live experiment whose state runq can no longer vouch for. */
export function isFrozen(j: Pick<JobSummary, 'status' | 'frozen'>): boolean {
  return !!j.frozen && LIVE.has(j.status)
}

function oldestRead(jobs: readonly JobSummary[], pick: (j: JobSummary) => boolean): Map<string, number> {
  const out = new Map<string, number>()
  for (const j of jobs) {
    if (!pick(j)) continue
    const at = j.refreshed_at ?? 0
    const prev = out.get(j.target)
    out.set(j.target, prev === undefined ? at : Math.min(prev, at))
  }
  return out
}

/** Targets with frozen experiments → the oldest read among them (unix s). */
export function frozenTargets(jobs: readonly JobSummary[]): Map<string, number> {
  return oldestRead(jobs, isFrozen)
}

/** Targets whose live experiments are stale or frozen → the oldest read:
 *  what the status bar names. */
export function agingTargets(jobs: readonly JobSummary[]): Map<string, number> {
  return oldestRead(jobs, (j) => (!!j.stale || !!j.frozen) && LIVE.has(j.status))
}
