// Tags: labels that cut across sections (kind of run, benchmark). The
// project page filters its experiments and views by them; picking several
// keeps what carries all of them.

/** Whether something tagged `has` carries every picked tag. */
export function hasAllTags(has: readonly string[] | undefined, picked: readonly string[]): boolean {
  return picked.every((tg) => has?.includes(tg))
}

/** The tags used across `items`, most used first (then by name). */
export function tagCounts(items: readonly { tags?: string[] }[]): { tag: string; n: number }[] {
  const n = new Map<string, number>()
  for (const it of items) for (const tg of it.tags ?? []) n.set(tg, (n.get(tg) ?? 0) + 1)
  return [...n.entries()].map(([tag, k]) => ({ tag, n: k })).sort((a, b) => b.n - a.n || a.tag.localeCompare(b.tag))
}

/** ?tag= in the URL ↔ the picked tags (comma-separated, normalized). */
export function parseTagQuery(q: unknown): string[] {
  const raw = Array.isArray(q) ? q.join(',') : typeof q === 'string' ? q : ''
  return [...new Set(raw.split(',').map((s) => s.trim().toLowerCase()).filter(Boolean))]
}
