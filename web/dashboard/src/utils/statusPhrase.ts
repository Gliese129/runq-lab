import type { FlowRunSummary, StepView, TaskCountGroup } from '@/types/api'
import { statusStyle } from '@/components/statusGrammar'

// A flow run said in a few words from its run counts: "1 succeeded ·
// 1 running · 14 waiting". Each count is drawn in its own state's colour —
// the same rule as the graph's nodes; the separators stay neutral.

type Translate = (key: string, named: Record<string, unknown>) => string

export interface PhrasePart {
  text: string
  /** the colour of this count's state */
  css: string
}

export interface StatusPhrase {
  /** the whole phrase as one string (accessible names, plain text) */
  text: string
  parts: PhrasePart[]
}

/** waiting: how many of the pending runs wait for an upstream run (the
 *  rest wait for the scheduler). */
export function statusPhrase(c: TaskCountGroup, t: Translate, waiting = 0): StatusPhrase | null {
  const killed = c.killed ?? 0
  const parts: PhrasePart[] = []
  const add = (n: number, key: string, status: string) => {
    if (n > 0) parts.push({ text: t(key, { n }), css: statusStyle('task', status).css })
  }
  add(c.completed, 'phrase.ok_n', 'success')
  add(c.running, 'phrase.running_n', 'running')
  add(c.failed - killed, 'phrase.failed_n', 'failed')
  add(c.unknown ?? 0, 'phrase.unknown_n', 'unknown')
  add(killed, 'phrase.killed_n', 'killed')
  add(c.pending - waiting, 'phrase.queued_n', 'pending')
  add(waiting, 'phrase.waiting_n', 'pending')
  if (!parts.length) return null
  return { text: parts.map((p) => p.text).join(' · '), parts }
}

/** A flow run's phrase. A cancelled one says so first: its counts alone
 *  ("7 succeeded · 5 killed") read like a run that came to its end. */
export function flowRunPhrase(f: Pick<FlowRunSummary, 'status' | 'runs' | 'steps'>, t: Translate): StatusPhrase | null {
  const counts = statusPhrase(f.runs, t, waitingIn(f.steps))
  if (f.status !== 'killed') return counts
  const lead: PhrasePart = { text: t('status.job.killed', {}), css: statusStyle('job', 'killed').css }
  const parts = [lead, ...(counts?.parts ?? [])]
  return { text: parts.map((p) => p.text).join(' · '), parts }
}

/** How many of a flow run's pending runs wait for an upstream run. */
export function waitingIn(steps: readonly StepView[] | undefined): number {
  return (steps ?? []).reduce((n, s) => n + (s.waiting ?? 0), 0)
}
