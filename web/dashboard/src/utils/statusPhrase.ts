import type { JobSummary } from '@/types/api'
import { statusStyle } from '@/components/statusGrammar'

// What an experiment's dot means, said in a few words from its cell counts:
// "2 running · 1 queued", "1 succeeded · 2 failed". Each count is drawn in
// its own state's colour — the same rule as the experiment header and its
// blocks: succeeded green, failed red, running blue, killed and queued
// neutral, unknown amber. The separators stay neutral.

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

export function statusPhrase(j: Pick<JobSummary, 'status' | 'tasks'>, t: Translate): StatusPhrase | null {
  const c = j.tasks
  const killed = c.killed ?? 0
  const failed = c.failed - killed
  const parts: PhrasePart[] = []
  const add = (n: number, key: string, status: string) => {
    if (n > 0) parts.push({ text: t(key, { n }), css: statusStyle('task', status).css })
  }
  add(c.running, 'phrase.running_n', 'running')
  add(c.pending, 'phrase.queued_n', 'pending')
  add(c.unknown ?? 0, 'phrase.unknown_n', 'unknown')
  add(c.completed, 'phrase.ok_n', 'success')
  add(failed, 'phrase.failed_n', 'failed')
  add(killed, 'phrase.killed_n', 'killed')
  if (!parts.length) return null
  return { text: parts.map((p) => p.text).join(' · '), parts }
}
