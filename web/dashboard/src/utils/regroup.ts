// A table grouped by its leading columns, in the order the reader gives them.

/** `keys` in a remembered order; ones it does not know stay after the key
 *  they stood behind. */
export function inOrder(keys: readonly string[], order: readonly string[] | undefined): string[] {
  if (!order?.length) return [...keys]
  const out = order.filter((k) => keys.includes(k))
  keys.forEach((k, i) => {
    if (out.includes(k)) return
    const before = i ? out.indexOf(keys[i - 1]) : -1
    out.splice(before + 1, 0, k)
  })
  return out
}

/** `list` with `item` moved beside `target`. */
export function moved(list: readonly string[], item: string, target: string, after: boolean): string[] {
  if (item === target || !list.includes(item) || !list.includes(target)) return [...list]
  const out = list.filter((k) => k !== item)
  out.splice(out.indexOf(target) + (after ? 1 : 0), 0, item)
  return out
}

/** The rows with equal values together, outermost key first. Values keep the
 *  order they first appear in: who made the table chose it. */
export function regroup<T>(rows: readonly T[], keys: readonly string[], value: (row: T, key: string) => unknown): T[] {
  const ranks = keys.map((k) => {
    const rank = new Map<string, number>()
    for (const r of rows) { const v = JSON.stringify(value(r, k)) ?? ''; if (!rank.has(v)) rank.set(v, rank.size) }
    return rank
  })
  const at = rows.map((r) => keys.map((k, i) => ranks[i].get(JSON.stringify(value(r, k)) ?? '')!))
  return rows.map((_, i) => i).sort((a, b) => {
    for (let i = 0; i < keys.length; i++) if (at[a][i] !== at[b][i]) return at[a][i] - at[b][i]
    return a - b
  }).map((i) => rows[i])
}
