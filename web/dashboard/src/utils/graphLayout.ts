// Where a flow run's folded graph puts its nodes and lines: columns left to
// right in dependency order, few crossings, straight lines where the graph
// allows them, and no line through a node. What holds a step up is its
// longest chain, and that chain is the drawing's main line. An edge the chain
// already implies (a → c beside a → b → c) moves nothing: it is a curve under
// the nodes. An edge that skips columns without being implied gets a lane of
// its own there. Pure geometry — no Vue, no status.

export interface GraphNode {
  id: string
  /** a join is a small diamond */
  kind?: 'run' | 'join'
  w: number
  h: number
  /** room kept above / below the node (a table's frame and its card) */
  padTop?: number
  padBottom?: number
  /** and on each side (a frame wider than its node) */
  padSide?: number
}
export interface GraphEdge { from: string; to: string }

export interface PlacedNode extends GraphNode { x: number; y: number; col: number }
export interface PlacedEdge { from: string; to: string; /** SVG path */ d: string; /** a longer path says it too: drawn as a curve */ implied?: boolean }
export interface GraphLayout { width: number; height: number; nodes: PlacedNode[]; edges: PlacedEdge[] }

export interface LayoutOptions {
  /** between two columns / two nodes of a column */
  colGap: number
  rowGap: number
  /** around the whole drawing */
  padX: number
  padY: number
  /** room for the arrow head before a target */
  arrow: number
  /** leave implied edges out (a thumbnail) */
  mainOnly?: boolean
}

interface Slot {
  id: string
  /** a skipping edge's lane through this column */
  lane: boolean
  w: number
  side: number
  top: number // above its centre
  bottom: number // below its centre
  col: number
  x: number
  cy: number
}

/** Column of every node: the longest path to it; a node nothing feeds sits
 *  right before the first one it feeds. Edges that would close a cycle are
 *  ignored (a flow has none). */
export function columns(ids: readonly string[], edges: readonly GraphEdge[]): Map<string, number> {
  const ups = new Map<string, string[]>(ids.map((id) => [id, []]))
  for (const e of edges) if (ups.has(e.to) && ups.has(e.from) && e.from !== e.to) ups.get(e.to)!.push(e.from)
  const col = new Map<string, number>()
  const visiting = new Set<string>()
  const walk = (id: string): number => {
    const known = col.get(id)
    if (known !== undefined) return known
    visiting.add(id)
    let c = 0
    for (const u of ups.get(id)!) if (!visiting.has(u)) c = Math.max(c, walk(u) + 1)
    visiting.delete(id)
    col.set(id, c)
    return c
  }
  ids.forEach(walk)
  for (const id of ids) {
    if (ups.get(id)!.length) continue
    const downs = edges.filter((e) => e.from === id && col.has(e.to)).map((e) => col.get(e.to)!)
    if (downs.length) col.set(id, Math.max(0, Math.min(...downs) - 1))
  }
  return col
}

const keyOf = (e: GraphEdge) => `${e.from}\n${e.to}`

/** The edges a longer path says too, as "from\nto". */
export function impliedEdges(edges: readonly GraphEdge[]): Set<string> {
  const downs = new Map<string, Set<string>>()
  for (const e of edges) if (e.from !== e.to) downs.set(e.from, (downs.get(e.from) ?? new Set()).add(e.to))
  const out = new Set<string>()
  for (const [from, first] of downs) {
    // everything two or more steps away from `from`
    const far = new Set<string>()
    const todo = [...first].flatMap((d) => [...downs.get(d) ?? []])
    while (todo.length) {
      const id = todo.pop()!
      if (far.has(id) || id === from) continue
      far.add(id)
      todo.push(...downs.get(id) ?? [])
    }
    for (const to of first) if (far.has(to)) out.add(keyOf({ from, to }))
  }
  return out
}

export function layoutGraph(nodes: readonly GraphNode[], edges: readonly GraphEdge[], o: LayoutOptions): GraphLayout {
  const known = new Set(nodes.map((n) => n.id))
  const implied = impliedEdges(edges)
  let curved = [...new Map(edges.filter((e) => implied.has(keyOf(e)) && known.has(e.from) && known.has(e.to)).map((e) => [keyOf(e), e])).values()]
  let main = edges.filter((e) => !implied.has(keyOf(e)))
  for (;;) {
    const g = layoutMain(nodes, main, o)
    if (o.mainOnly || !curved.length) return g
    const { edges: arcs, low, stuck } = drawArcs(g.nodes, curved)
    if (!stuck.length) return { ...g, height: Math.max(g.height, Math.ceil(low + o.padY)), edges: [...g.edges, ...arcs] }
    // no free way under its ends: it takes a lane after all
    main = [...main, ...stuck]
    curved = curved.filter((e) => !stuck.includes(e))
  }

  function drawArcs(placed: readonly PlacedNode[], list: readonly GraphEdge[]) {
    const at = new Map(placed.map((p) => [p.id, p]))
    const foot = (p: PlacedNode) => p.y + p.h
    const blocked = (p: PlacedNode) => placed.some((q) => q.col === p.col && q.y > p.y)
    const stuck = list.filter((e) => blocked(at.get(e.from)!) || blocked(at.get(e.to)!) || at.get(e.from)!.col >= at.get(e.to)!.col)
    if (stuck.length) return { edges: [], low: 0, stuck }
    // straight down out of one node, level under everything between, straight
    // up into the other; short ones first, a longer one runs below them
    const span = (e: GraphEdge) => at.get(e.to)!.col - at.get(e.from)!.col
    const out: PlacedEdge[] = []
    const drawn: { a: number; b: number; level: number }[] = []
    const used = new Map<string, number>()
    const slot = (key: string) => { const n = used.get(key) ?? 0; used.set(key, n + 1); return 32 + 14 * Math.min(n, 4) }
    let low = 0
    for (const e of [...list].sort((x, y) => span(x) - span(y))) {
      const a = at.get(e.from)!, b = at.get(e.to)!
      const sx = a.x + a.w - slot(`out\n${a.id}`), ex = b.x + slot(`in\n${b.id}`)
      const level = Math.max(
        ...placed.filter((p) => p.col >= a.col && p.col <= b.col).map((p) => foot(p) + (p.padBottom ?? 0) + 16),
        ...drawn.filter((d) => d.a < b.col && d.b > a.col).map((d) => d.level + 10),
      )
      drawn.push({ a: a.col, b: b.col, level })
      low = Math.max(low, level)
      out.push({ from: e.from, to: e.to, implied: true, d: rounded([[sx, foot(a)], [sx, level], [ex, level], [ex, foot(b) + o.arrow - 2]], 14) })
    }
    return { edges: out, low, stuck }
  }
}

function layoutMain(nodes: readonly GraphNode[], edges: readonly GraphEdge[], o: LayoutOptions): GraphLayout {
  if (!nodes.length) return { width: 0, height: 0, nodes: [], edges: [] }
  const col = columns(nodes.map((n) => n.id), edges)
  const slots = new Map<string, Slot>()
  const cols: Slot[][] = []
  const put = (s: Slot) => { slots.set(s.id, s); (cols[s.col] ??= []).push(s) }
  for (const n of nodes) {
    put({ id: n.id, lane: false, w: n.w, side: n.padSide ?? 0, top: n.h / 2 + (n.padTop ?? 0), bottom: n.h / 2 + (n.padBottom ?? 0), col: col.get(n.id)!, x: 0, cy: 0 })
  }
  // each edge as a chain of column-to-column hops
  const seen = new Set<string>()
  const chains: { from: string; to: string; chain: string[] }[] = []
  for (const e of edges) {
    const key = `${e.from}\n${e.to}`
    const a = slots.get(e.from), b = slots.get(e.to)
    if (!a || !b || a.lane || b.lane || seen.has(key) || a.col >= b.col) continue
    seen.add(key)
    const chain = [e.from]
    for (let c = a.col + 1; c < b.col; c++) {
      const id = `lane\n${key}\n${c}`
      put({ id, lane: true, w: 0, side: 0, top: 4, bottom: 4, col: c, x: 0, cy: 0 })
      chain.push(id)
    }
    chain.push(e.to)
    chains.push({ from: e.from, to: e.to, chain })
  }
  const ups = new Map<string, string[]>(), downs = new Map<string, string[]>()
  for (const { chain } of chains) {
    for (let i = 1; i < chain.length; i++) {
      ups.set(chain[i], [...(ups.get(chain[i]) ?? []), chain[i - 1]])
      downs.set(chain[i - 1], [...(downs.get(chain[i - 1]) ?? []), chain[i]])
    }
  }
  const mean = (xs: number[]) => xs.reduce((a, b) => a + b, 0) / xs.length

  // order within a column: by the mean position of the neighbours, both ways
  for (let sweep = 0; sweep < 6; sweep++) {
    const forward = sweep % 2 === 0
    const near = forward ? ups : downs
    const walk = forward ? cols.slice(1) : cols.slice(0, -1).reverse()
    for (const c of walk) {
      const at = new Map<string, number>()
      for (const other of cols) other.forEach((s, i) => at.set(s.id, i / Math.max(1, other.length - 1 || 1)))
      const want = new Map(c.map((s) => [s.id, near.get(s.id)?.length ? mean(near.get(s.id)!.map((u) => at.get(u)!)) : at.get(s.id)!]))
      c.sort((a, b) => want.get(a.id)! - want.get(b.id)!)
    }
  }

  // heights: each node as close to its neighbours' centre as the column's
  // order and spacing allow
  const place = (c: Slot[], want: number[]) => {
    const at: number[] = []
    c.forEach((s, i) => {
      at.push(i === 0 ? want[0] : Math.max(want[i], at[i - 1] + c[i - 1].bottom + o.rowGap + s.top))
    })
    // pushed down by the spacing: give half of it back
    const shift = mean(want.map((w, i) => w - at[i]))
    c.forEach((s, i) => { s.cy = at[i] + shift })
  }
  for (const c of cols) place(c, c.map((_, i) => i * 1e-3))
  for (let pass = 0; pass < 8; pass++) {
    const forward = pass % 2 === 0
    const walk = forward ? cols : [...cols].reverse()
    for (const c of walk) {
      place(c, c.map((s) => {
        const near = [...(forward ? ups : downs).get(s.id) ?? []]
        return near.length ? mean(near.map((u) => slots.get(u)!.cy)) : s.cy
      }))
    }
  }

  let x = o.padX
  for (const c of cols) {
    const w = Math.max(...c.map((s) => s.w + 2 * s.side), 0)
    for (const s of c) { s.x = x + (w - s.w) / 2; if (s.lane) { s.x = x; s.w = w } }
    x += w + o.colGap
  }
  const all = [...slots.values()]
  const top = Math.min(...all.map((s) => s.cy - s.top))
  const bottom = Math.max(...all.map((s) => s.cy + s.bottom))
  for (const s of all) s.cy = Math.round(s.cy - top + o.padY)

  return {
    width: Math.round(x - o.colGap + o.padX),
    height: Math.round(bottom - top + 2 * o.padY),
    nodes: nodes.map((n) => {
      const s = slots.get(n.id)!
      return { ...n, x: Math.round(s.x), y: Math.round(s.cy - n.h / 2), col: s.col }
    }),
    edges: chains.map(({ from, to, chain }) => ({ from, to, d: pathOf(chain.map((id) => slots.get(id)!), trunks(cols, downs, slots, o), o) })),
  }
}

/** Where in the gap after its column a node's line turns. Nodes with the
 *  same targets share one trunk (a fan-in reads as one line); others that
 *  would overlap get their own, a few pixels apart. */
function trunks(cols: Slot[][], downs: Map<string, string[]>, slots: Map<string, Slot>, o: LayoutOptions): Map<string, number> {
  const out = new Map<string, number>()
  for (const c of cols) {
    const right = Math.max(...c.map((s) => s.x + s.w + s.side))
    const groups = new Map<string, { ids: string[]; lo: number; hi: number }>()
    for (const s of c) {
      const d = downs.get(s.id)
      if (!d?.length) continue
      const key = [...d].sort().join('\n\n')
      const ys = [s.cy, ...d.map((t) => slots.get(t)!.cy)]
      const g = groups.get(key) ?? { ids: [], lo: Infinity, hi: -Infinity }
      g.ids.push(s.id)
      g.lo = Math.min(g.lo, ...ys)
      g.hi = Math.max(g.hi, ...ys)
      groups.set(key, g)
    }
    const lanes: { lo: number; hi: number }[][] = []
    const turning = [...groups.values()].filter((g) => g.hi - g.lo > 1)
    const laneOf = new Map<{ ids: string[] }, number>()
    for (const g of turning) {
      let l = lanes.findIndex((used) => used.every((u) => u.hi < g.lo || u.lo > g.hi))
      if (l < 0) { l = lanes.length; lanes.push([]) }
      lanes[l].push(g)
      laneOf.set(g, l)
    }
    const step = Math.min(8, (o.colGap - 24) / Math.max(1, lanes.length))
    for (const g of groups.values()) {
      const l = laneOf.get(g) ?? 0
      const at = right + o.colGap / 2 + (l - (lanes.length - 1) / 2) * step
      for (const id of g.ids) out.set(id, Math.round(at))
    }
  }
  return out
}

const R = 6
function pathOf(chain: Slot[], turn: Map<string, number>, o: LayoutOptions): string {
  const pts: [number, number][] = [[chain[0].x + chain[0].w, chain[0].cy]]
  for (let i = 1; i < chain.length; i++) {
    const tx = turn.get(chain[i - 1].id)!
    const prev = pts[pts.length - 1][1], cy = chain[i].cy
    if (Math.abs(prev - cy) > 0.5) pts.push([tx, prev], [tx, cy])
    if (i === chain.length - 1) pts.push([chain[i].x - o.arrow, cy])
  }
  return rounded(pts, R)
}

/** A line through the points, its corners rounded. */
function rounded(pts: readonly [number, number][], radius: number): string {
  let d = `M ${round(pts[0][0])} ${round(pts[0][1])}`
  for (let i = 1; i < pts.length - 1; i++) {
    const [ax, ay] = pts[i - 1], [bx, by] = pts[i], [cx, cy] = pts[i + 1]
    const r = Math.min(radius, (Math.abs(bx - ax) + Math.abs(by - ay)) / 2, (Math.abs(cx - bx) + Math.abs(cy - by)) / 2)
    const p = (tx: number, ty: number) => {
      const len = Math.hypot(tx - bx, ty - by) || 1
      return `${round(bx + ((tx - bx) / len) * r)} ${round(by + ((ty - by) / len) * r)}`
    }
    d += ` L ${p(ax, ay)} Q ${round(bx)} ${round(by)} ${p(cx, cy)}`
  }
  const last = pts[pts.length - 1]
  return `${d} L ${round(last[0])} ${round(last[1])}`
}
const round = (n: number) => Math.round(n * 10) / 10

/** Cell numbers as short ranges: [1,2,3,7] → "#1–3, 7". */
export function cellRanges(cells: readonly number[]): string {
  if (!cells.length) return ''
  const sorted = [...new Set(cells)].sort((a, b) => a - b)
  const parts: string[] = []
  for (let i = 0; i < sorted.length;) {
    let j = i
    while (j + 1 < sorted.length && sorted[j + 1] === sorted[j] + 1) j++
    parts.push(j === i ? String(sorted[i]) : j === i + 1 ? `${sorted[i]}, ${sorted[j]}` : `${sorted[i]}–${sorted[j]}`)
    i = j + 1
  }
  return '#' + parts.join(', ')
}
