import type { FlowRunSummary, SearchResult } from '@/types/api'
import type { ViewSummary } from '@/types/views'
import { cellRanges } from './graphLayout'
import { middleEllipsis } from './middleEllipsis'

// What ⌘K lists: the runs a number or id names come first (someone is
// holding a line of qstat), then flows, tables (also by a param of their
// cells) and views by name.

export interface Hit {
  key: string
  kind: 'run' | 'flow' | 'table' | 'view'
  label: string
  sub: string
  /** why it matched: a run's scheduler job number and name, a cell's param */
  mark?: string
  archived?: boolean
  /** a run's state */
  status?: string
  to: object
}

const place = (...parts: (string | undefined)[]) => parts.filter((p) => p && p !== 'unsorted').join(' · ')
const latestOf = (runs: readonly FlowRunSummary[]) => {
  const by = new Map<string, FlowRunSummary>()
  for (const f of runs) {
    const k = `${f.project}\n${f.section}\n${f.flow}`
    if ((by.get(k)?.seq ?? -1) < f.seq) by.set(k, f)
  }
  return [...by.values()]
}

export function jumpHits(o: {
  query: string
  /** the project on screen: its things come first */
  project: string
  /** the server's answer for the query (null: none asked) */
  found: SearchResult | null
  recent: readonly FlowRunSummary[]
  views: readonly ViewSummary[]
}): Hit[] {
  const here = <T extends { project: string }>(xs: readonly T[]) => [...xs].sort((a, b) => Number(b.project === o.project) - Number(a.project === o.project))
  const words = o.query.toLowerCase().split(/\s+/).filter(Boolean)
  const flowHit = (f: { id: string; project: string; section: string; flow: string; seq: number; archived?: boolean }): Hit => ({
    key: 'f' + f.id, kind: 'flow', label: f.flow, mark: `#${f.seq}`, sub: place(f.project, f.section), archived: f.archived,
    to: { name: 'flow-run', params: { project: f.project, flowRunId: f.id } },
  })
  const views: Hit[] = here(o.views)
    .filter((v) => words.every((w) => [v.title, v.name, v.project, v.in_section, ...(v.tags ?? [])].join('\n').toLowerCase().includes(w)))
    .map((v) => ({
      key: `v${v.project}/${v.name}`, kind: 'view', label: v.title || v.name, sub: place(v.project, v.in_section),
      to: { name: 'view', params: { project: v.project, name: v.name } },
    }))
  if (!words.length) {
    const flows = here(latestOf(o.recent).sort((a, b) => b.created_at - a.created_at)).slice(0, 8).map(flowHit)
    return [...flows, ...views.slice(0, 8)]
  }
  const runs: Hit[] = (o.found?.runs ?? []).map((r) => ({
    key: 'r' + r.id, kind: 'run', status: r.status,
    label: r.table ? `${r.table} #${r.cell}` : `${r.flow} / ${r.step}`,
    mark: [r.external_id, r.sched_name].filter(Boolean).join(' · ') || r.id,
    sub: place(r.id, r.project),
    to: { name: 'flow-run', params: { project: r.project, flowRunId: r.flow_run_id, runId: r.id } },
  }))
  const tables: Hit[] = here(o.found?.tables ?? []).map((x) => ({
    key: 't' + x.id, kind: 'table', label: x.name, sub: place(x.project, x.section, x.flow), archived: x.archived,
    mark: x.match ? `${cellRanges(x.cells ?? [])} · ${middleEllipsis(x.match, 44)}` : undefined,
    to: { name: 'table', params: { project: x.project, tableId: x.id } },
  }))
  return [...runs, ...here(o.found?.flow_runs ?? []).map(flowHit), ...tables, ...views].slice(0, 30)
}
