import type { JobSummary } from '@/types/api'
import { commonWords } from '@/utils/noteTokens'
import { lastActivity } from '@/utils/lastActivity'

export type Bucket = 'running' | 'today' | 'yesterday' | 'week' | 'earlier'
export const BUCKETS: Bucket[] = ['running', 'today', 'yesterday', 'week', 'earlier']

const LIVE = new Set(['running', 'pending', 'paused'])

/** Every whitespace-separated term must match the id prefix, note,
 *  description or project (case-insensitive). */
/** From this width, experiment lists show the picked experiment beside
 *  the list (Overview and project pages alike); narrower, a click opens it. */
export const SPLIT_MIN_WIDTH = 1280

export function matchesQuery(j: JobSummary, query: string): boolean {
  const terms = query.toLowerCase().split(/\s+/).filter(Boolean)
  if (!terms.length) return true
  const hay = [j.name, j.description ?? '', j.project].join('\n').toLowerCase()
  const id = j.id.toLowerCase()
  // `target:<name>` matches the target exactly (links from the Targets page)
  return terms.every((t) => (t.startsWith('target:')
    ? (j.target ?? '').toLowerCase() === t.slice(7)
    : id.startsWith(t) || hay.includes(t)))
}

export function filterJobs(jobs: readonly JobSummary[], query: string, projects: ReadonlySet<string>): JobSummary[] {
  return jobs.filter((j) => (!projects.size || projects.has(j.project)) && matchesQuery(j, query))
}

/** Live jobs first (whatever their age), then by the day of their latest
 *  activity (created, appended to, finished). */
export function bucketOf(j: JobSummary, now: Date): Bucket {
  if (LIVE.has(j.status)) return 'running'
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() / 1000
  const day = 86400
  const at = lastActivity(j)
  if (at >= startOfToday) return 'today'
  if (at >= startOfToday - day) return 'yesterday'
  if (at >= startOfToday - 6 * day) return 'week'
  return 'earlier'
}

export function groupJobs(jobs: readonly JobSummary[], now: Date): { bucket: Bucket; jobs: JobSummary[] }[] {
  const by = new Map<Bucket, JobSummary[]>()
  for (const j of [...jobs].sort((a, b) => lastActivity(b) - lastActivity(a))) {
    const b = bucketOf(j, now)
    if (!by.has(b)) by.set(b, [])
    by.get(b)!.push(j)
  }
  return BUCKETS.filter((b) => by.has(b)).map((b) => ({ bucket: b, jobs: by.get(b)! }))
}

/** Per project: the words most of its notes share (to be shown muted). */
export function commonWordsByProject(jobs: readonly JobSummary[]): Map<string, Set<string>> {
  const notes = new Map<string, string[]>()
  for (const j of jobs) {
    if (!notes.has(j.project)) notes.set(j.project, [])
    notes.get(j.project)!.push(j.name)
  }
  return new Map([...notes].map(([p, n]) => [p, commonWords(n)]))
}
