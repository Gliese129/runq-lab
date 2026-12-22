import type { FlowRunSummary } from '@/types/api'

// Freshness: what the page shows is what runq last read from each target.
// Reads minutes old are the normal sync rhythm and say nothing. Only the
// backend decides when something is wrong (`stale`: the target is
// unreachable, its last sync attempt failed, or nothing was read for two
// sync periods); the web adds no threshold of its own. Then — and only
// then — live flow runs change how they look: a strip on the page, an
// entry in "Needs you", no Running mark, a named target in the status bar.

const LIVE = new Set(['pending', 'running', 'paused'])

/** A live flow run whose state runq cannot vouch for right now. */
export function isStale(j: Pick<FlowRunSummary, 'status' | 'stale'>): boolean {
  return !!j.stale && LIVE.has(j.status)
}

/** Targets with stale flow runs → the oldest read among them (unix s). */
export function staleTargets(flowRuns: readonly FlowRunSummary[]): Map<string, number> {
  const out = new Map<string, number>()
  for (const j of flowRuns) {
    if (!isStale(j)) continue
    const at = j.refreshed_at ?? 0
    const prev = out.get(j.target)
    out.set(j.target, prev === undefined ? at : Math.min(prev, at))
  }
  return out
}

/** Each target's latest read of its flow runs (unix s): for the status
 *  bar's hover, never shown on the page. */
export function lastReads(flowRuns: readonly FlowRunSummary[]): Map<string, number> {
  const out = new Map<string, number>()
  for (const j of flowRuns) {
    if (!j.refreshed_at) continue
    out.set(j.target, Math.max(out.get(j.target) ?? 0, j.refreshed_at))
  }
  return out
}

/** Where a stale read stopped: "as of 2h ago", or that nothing was ever
 *  read (a target that has not answered since the submission). */
export function staleText(t: (key: string, named?: Record<string, unknown>) => string, at: number | undefined, ago: (ts: number) => string): string {
  return at ? t('fresh.stopped_at', { time: ago(at) }) : t('fresh.never_read')
}
