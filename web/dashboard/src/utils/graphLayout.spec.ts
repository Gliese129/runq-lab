import { describe, expect, it } from 'vitest'
import { cellRanges, columns, impliedEdges, layoutGraph, type GraphNode } from './graphLayout'

const O = { colGap: 64, rowGap: 24, padX: 24, padY: 16, arrow: 8 }
const node = (id: string, extra: Partial<GraphNode> = {}): GraphNode => ({ id, w: 168, h: 64, ...extra })
const edges = (s: string) => s.split(' ').map((e) => { const [from, to] = e.split('>'); return { from, to } })
const at = (g: ReturnType<typeof layoutGraph>, id: string) => g.nodes.find((n) => n.id === id)!
const mid = (g: ReturnType<typeof layoutGraph>, id: string) => at(g, id).y + at(g, id).h / 2

// the long flow of the design: candidates → votes → translation →
// {cache, solvability} → join → baseline → pilot
const LONG = ['cand', 'votes', 'trans', 'cache', 'solv', 'ready', 'base', 'pilot']
const LONG_E = edges('cand>votes votes>trans trans>cache trans>solv cache>ready solv>ready ready>base base>pilot')

describe('graph layout', () => {
  it('puts each step one column after the last thing it waits for', () => {
    const c = columns(LONG, LONG_E)
    expect(LONG.map((id) => c.get(id))).toEqual([0, 1, 2, 3, 3, 4, 5, 6])
  })

  it('puts a source right before what it feeds, not in the first column', () => {
    const c = columns(['votes', 'old', 'aux', 'train'], edges('votes>aux aux>train old>train'))
    expect(c.get('old')).toBe(1)
  })

  it('keeps a straight flow straight and a fork symmetric around it', () => {
    const g = layoutGraph(LONG.map((id) => (id === 'ready' ? node(id, { kind: 'join', w: 28, h: 28 }) : node(id))), LONG_E, O)
    for (const id of ['votes', 'trans', 'ready', 'base', 'pilot']) expect(Math.abs(mid(g, id) - mid(g, 'cand'))).toBeLessThanOrEqual(1)
    expect(mid(g, 'cache') + mid(g, 'solv')).toBeCloseTo(2 * mid(g, 'cand'), -1)
    // straight = one horizontal segment, no turns
    expect(g.edges.find((e) => e.from === 'cand')!.d).not.toContain('Q')
  })

  it('never overlaps two nodes of a column, frames included', () => {
    const ids = ['a', 'b', 'c', 'd']
    const g = layoutGraph([node('s'), ...ids.map((id) => node(id, { padTop: 44, padBottom: 16 }))], ids.map((to) => ({ from: 's', to })), O)
    const col = ids.map((id) => at(g, id)).sort((a, b) => a.y - b.y)
    for (let i = 1; i < col.length; i++) expect(col[i].y - 44).toBeGreaterThanOrEqual(col[i - 1].y + 64 + 16)
    expect(col[0].y - 44).toBeGreaterThanOrEqual(0)
    expect(g.height).toBeGreaterThanOrEqual(col[3].y + 64 + 16)
  })

  // the corners and ends of a drawn line
  const points = (d: string) => [...d.matchAll(/(?:[ML]|Q) (-?[\d.]+) (-?[\d.]+)/g)].map((m) => [Number(m[1]), Number(m[2])])

  it('keeps the chain straight when an edge says what the chain already does', () => {
    // screen → aux → votes, and votes reads screen too
    const framed = { padTop: 44, padBottom: 16, padSide: 24 }
    const nodes = [node('cand'), node('screen', framed), node('aux'), node('votes', framed)]
    const chain = edges('cand>screen screen>aux aux>votes')
    const g = layoutGraph(nodes, [...chain, { from: 'screen', to: 'votes' }], O)
    const plain = layoutGraph(nodes, chain, O)
    expect(g.nodes).toEqual(plain.nodes)
    expect(new Set(nodes.map((n) => mid(g, n.id))).size).toBe(1)
    const curve = g.edges.find((e) => e.implied)!
    expect([curve.from, curve.to]).toEqual(['screen', 'votes'])
    // down out of screen, level below both frames, up into votes
    const [screen, votes] = [at(g, 'screen'), at(g, 'votes')]
    const pts = points(curve.d), level = Math.max(...pts.map((p) => p[1]))
    expect(pts[0][1]).toBe(screen.y + screen.h)
    expect(pts[0][0] - screen.x).toBe(votes.x + votes.w - pts[pts.length - 1][0])
    expect(level).toBeGreaterThan(screen.y + screen.h + 16)
    expect(level).toBeLessThan(g.height)
  })

  it('nests implied edges, and leaves them out of a thumbnail', () => {
    const e = edges('a>b b>c c>d a>c a>d b>d')
    const nodes = ['a', 'b', 'c', 'd'].map((id) => node(id))
    const g = layoutGraph(nodes, e, O)
    expect([...impliedEdges(e)].sort()).toEqual(['a\nc', 'a\nd', 'b\nd'])
    const low = (from: string, to: string) => Math.max(...points(g.edges.find((x) => x.from === from && x.to === to)!.d).map((p) => p[1]))
    expect(low('a', 'd')).toBeGreaterThan(low('a', 'c'))
    expect(low('a', 'd')).toBeGreaterThan(low('b', 'd'))
    expect(layoutGraph(nodes, e, { ...O, mainOnly: true }).edges).toHaveLength(3)
  })

  it('keeps every edge when a node stands under a curve\'s end', () => {
    const e = edges('s>a s>x a>b b>c a>c x>c')
    const g = layoutGraph(['s', 'a', 'x', 'b', 'c'].map((id) => node(id)), e, O)
    expect(g.edges.map((x) => `${x.from}>${x.to}`).sort()).toEqual(['a>b', 'a>c', 'b>c', 's>a', 's>x', 'x>c'])
  })

  it('routes an edge no chain implies around the nodes it passes', () => {
    // a short chain beside a long one, to the same end
    const g = layoutGraph(['s', 'a', 'b', 'c', 'q', 'end'].map((id) => node(id)), edges('s>a a>b b>c c>end s>q q>end'), O)
    const b = at(g, 'b')
    const ys = [...g.edges.find((e) => e.from === 'q')!.d.matchAll(/[ML] ([\d.]+) ([\d.]+)/g)].map((m) => [Number(m[1]), Number(m[2])])
    for (let i = 1; i < ys.length; i++) {
      const [x0, y0] = ys[i - 1], [x1, y1] = ys[i]
      if (y0 === y1 && Math.min(x0, x1) < b.x + b.w && Math.max(x0, x1) > b.x) expect(y0 < b.y || y0 > b.y + b.h).toBe(true)
    }
  })

  it('untangles two parallel chains given in crossed order', () => {
    const g = layoutGraph(['a1', 'b1', 'b2', 'a2'].map((id) => node(id)), edges('a1>a2 b1>b2'), O)
    expect(mid(g, 'a1') < mid(g, 'b1')).toBe(mid(g, 'a2') < mid(g, 'b2'))
    for (const e of g.edges) expect(e.d).not.toContain('Q')
  })

  it('survives unknown steps, duplicate edges and a cycle', () => {
    const g = layoutGraph([node('a'), node('b')], edges('a>b a>b b>a x>b'), O)
    expect(g.nodes).toHaveLength(2)
    expect(g.edges.length).toBeLessThanOrEqual(1)
    expect(layoutGraph([], [], O).width).toBe(0)
  })
})

describe('cell ranges', () => {
  it('folds runs of numbers', () => {
    expect(cellRanges([1])).toBe('#1')
    expect(cellRanges([2, 1])).toBe('#1, 2')
    expect(cellRanges([1, 2, 3, 7, 8, 9, 12])).toBe('#1–3, 7–9, 12')
    expect(cellRanges([])).toBe('')
  })
})
