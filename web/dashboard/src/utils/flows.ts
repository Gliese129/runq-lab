import type { ExperimentView, FlowRunSummary, SearchResult } from '@/types/api'
import { cellRanges } from './graphLayout'
import { lastActivity } from './lastActivity'
import { middleEllipsis } from './middleEllipsis'

// A project's page lists flows, not submissions: each flow with its latest
// run and the tables it fills.

export interface FlowItem {
  key: string
  project: string
  flow: string
  section: string
  latest: FlowRunSummary
  /** how many times it was submitted */
  submissions: number
  tables: ExperimentView[]
  tags: string[]
  /** newest submit or finish of any of its runs (unix s) */
  last: number
}

export function flowsOf(runs: readonly FlowRunSummary[], tables: readonly ExperimentView[]): FlowItem[] {
  const by = new Map<string, FlowItem>()
  for (const fr of runs) {
    const key = `${fr.project}\n${fr.section}\n${fr.flow}`
    const f = by.get(key)
    if (!f) {
      by.set(key, { key, project: fr.project, flow: fr.flow, section: fr.section, latest: fr, submissions: 1, tables: [], tags: [], last: lastActivity(fr) })
      continue
    }
    f.submissions++
    if (fr.seq > f.latest.seq) f.latest = fr
    f.last = Math.max(f.last, lastActivity(fr))
  }
  for (const t of tables) {
    const f = by.get(`${t.project}\n${t.section}\n${t.flow}`)
    if (!f) continue
    f.tables.push(t)
    for (const tag of t.tags ?? []) if (!f.tags.includes(tag)) f.tags.push(tag)
  }
  return [...by.values()].sort((a, b) => b.last - a.last)
}

export type Bucket = 'running' | 'today' | 'yesterday' | 'week' | 'earlier'
export const BUCKETS: Bucket[] = ['running', 'today', 'yesterday', 'week', 'earlier']
const LIVE = new Set(['running', 'pending', 'paused'])

/** Live flows first (whatever their age), then by the day of their latest
 *  activity. */
export function bucketOf(f: Pick<FlowItem, 'latest' | 'last'>, now: Date): Bucket {
  if (LIVE.has(f.latest.status)) return 'running'
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() / 1000
  const day = 86400
  if (f.last >= today) return 'today'
  if (f.last >= today - day) return 'yesterday'
  if (f.last >= today - 6 * day) return 'week'
  return 'earlier'
}

export function groupFlows(flows: readonly FlowItem[], now: Date): { bucket: Bucket; flows: FlowItem[] }[] {
  const by = new Map<Bucket, FlowItem[]>()
  for (const f of flows) {
    const b = bucketOf(f, now)
    by.set(b, [...(by.get(b) ?? []), f])
  }
  return BUCKETS.filter((b) => by.has(b)).map((b) => ({ bucket: b, flows: by.get(b)! }))
}

/** A flow's tables by name; its only table is not named again when it has
 *  the flow's name. */
export function tableNames(flow: string, tables: readonly string[]): string[] {
  return tables.length === 1 && tables[0] === flow ? [] : [...tables]
}

/** Names shown side by side, without the words they all start with:
 *  "Peers at 32K, Japanese questions" → "… Japanese questions". */
export function apartNames(names: readonly string[]): Map<string, string> {
  const all = [...new Set(names)]
  const words = all.map((n) => n.split(/(?<=\s)/))
  let k = 0
  while (all.length > 1 && words.every((w) => w.length > k + 1 && w[k] === words[0][k])) k++
  const shared = words[0]?.slice(0, k).join('').length ?? 0
  return new Map(all.map((n) => [n, shared >= 8 ? `… ${n.slice(shared)}` : n]))
}

/** `target:x` in a query is exactly that target (links from the Targets
 *  page); the other words are looked for. */
export function parseSearch(query: string): { targets: string[]; words: string[] } {
  const all = query.toLowerCase().split(/\s+/).filter(Boolean)
  return { targets: all.filter((w) => w.startsWith('target:')).map((w) => w.slice(7)), words: all.filter((w) => !w.startsWith('target:')) }
}

/** Every word is in what the page knows of the flow: its name, note,
 *  section and tags, its tables' names and ids. `found`: the flows the
 *  server found by the rest — a run, a job number, a cell's param. */
export function matchesFlow(f: FlowItem, query: string, found?: { has(key: string): boolean }): boolean {
  const { targets, words } = parseSearch(query)
  if (targets.some((x) => f.latest.target.toLowerCase() !== x)) return false
  const hay = [f.flow, f.latest.id, f.latest.note, f.section, ...f.tags, ...f.tables.flatMap((x) => [x.name, x.id])].join('\n').toLowerCase()
  return words.every((w) => hay.includes(w)) || !!found?.has(f.key)
}

export interface Found {
  /** flow key → why, when a name does not already say it ("#2 kl=0.05") */
  why: Map<string, string>
  /** found, and not among the page's flows: archived */
  away: { key: string; label: string; mark: string; to: object }[]
}

/** The server's answer, by flow. */
export function foundFlows(res: SearchResult | null | undefined, flows: readonly FlowItem[]): Found {
  const known = new Set(flows.map((f) => f.key))
  const why = new Map<string, string>()
  const away = new Map<string, Found['away'][number]>()
  const put = (h: { project: string; section: string; flow: string }, reason: string, mark: string, to: object) => {
    const key = `${h.project}\n${h.section}\n${h.flow}`
    if (!known.has(key)) { if (!away.has(key)) away.set(key, { key, label: h.flow, mark: mark || reason, to }) }
    else if (!why.get(key)) why.set(key, reason)
  }
  for (const h of res?.flow_runs ?? []) put(h, '', `#${h.seq}`, { name: 'flow-run', params: { project: h.project, flowRunId: h.id } })
  for (const h of res?.tables ?? []) put(h, h.match ? `${cellRanges(h.cells ?? [])} ${middleEllipsis(h.match, 44)}` : '', '', { name: 'table', params: { project: h.project, tableId: h.id } })
  for (const h of res?.runs ?? []) put(h, [h.id, h.external_id].filter(Boolean).join(' · '), '', { name: 'flow-run', params: { project: h.project, flowRunId: h.flow_run_id, runId: h.id } })
  return { why, away: [...away.values()] }
}
