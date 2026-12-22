package cli

import (
	"fmt"
	"sort"
	"strings"
)

// ── the run graph in characters ──
//
// One node per step (approach/graph-fold-expand), laid out left to right by
// dependency depth:
//
//	votes ────────────────┐
//	tk-3c0e91 (existing) ─┴─▶ aux-cache ─▶ train ×2 ─▶ eval ×12
//
// A drawing is only kept if it reads back as the graph: every channel
// between two columns is checked by following the lines as a reader would
// (rightwards, turning at junctions; │ crossing ─ is not a junction). Among
// a few layouts the plainest one that reads right wins; when none does, or
// it would be too wide, the graph is a list of "step ← what it waits on".

type graphNode struct {
	id    string
	label string
	ups   []string // ids of the nodes it waits on
}

// drawGraph renders nodes (upstreams before their readers) as lines of at
// most maxWidth columns.
func drawGraph(nodes []graphNode, maxWidth int) []string {
	var out []string
	for _, comp := range components(nodes) {
		lines, ok := drawComponent(comp, maxWidth)
		if !ok {
			return listGraph(nodes)
		}
		out = append(out, lines...)
	}
	return out
}

func listGraph(nodes []graphNode) []string {
	label := map[string]string{}
	w := 0
	for _, n := range nodes {
		label[n.id] = n.label
		w = max(w, displayWidth(n.label))
	}
	var out []string
	for _, n := range nodes {
		line := n.label
		if len(n.ups) > 0 {
			ups := make([]string, len(n.ups))
			for i, u := range n.ups {
				ups[i] = label[u]
			}
			line = padRight(n.label, w) + "  ← " + strings.Join(ups, ", ")
		}
		out = append(out, line)
	}
	return out
}

// components splits the nodes into connected groups, in first-node order.
func components(nodes []graphNode) [][]graphNode {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if parent[x] != x {
			parent[x] = find(parent[x])
		}
		return parent[x]
	}
	for _, n := range nodes {
		parent[n.id] = n.id
	}
	for _, n := range nodes {
		for _, u := range n.ups {
			parent[find(u)] = find(n.id)
		}
	}
	index := map[string]int{}
	var out [][]graphNode
	for _, n := range nodes {
		root := find(n.id)
		i, ok := index[root]
		if !ok {
			i = len(out)
			index[root] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], n)
	}
	return out
}

// slot is one place of a layer: a node, or a line passing through it (the
// output of node src on its way to a later layer).
type slot struct {
	label string
	pass  bool
	ups   []int // slots of the layer before
	row   int
	out   bool
}

func drawComponent(nodes []graphNode, maxWidth int) ([]string, bool) {
	var best []string
	bestCost := -1
	for _, reversed := range []bool{false, true} {
		for pick := 0; pick < 4; pick++ {
			lines, cost, ok := drawLayout(layered(nodes, reversed, pick))
			if !ok || lineWidth(lines) > maxWidth {
				continue
			}
			if bestCost < 0 || cost < bestCost {
				best, bestCost = lines, cost
			}
		}
	}
	return best, bestCost >= 0
}

func lineWidth(lines []string) int {
	w := 0
	for _, l := range lines {
		w = max(w, displayWidth(l))
	}
	return w
}

// layered places the nodes: a node sits one layer after its last upstream,
// a root right before its first reader; a line that skips layers gets a
// pass-through slot in each. pick chooses which upstream's row a node tries
// to sit on (upper median, lower median, first, last).
func layered(nodes []graphNode, reversed bool, pick int) [][]*slot {
	byID := map[string]graphNode{}
	layer := map[string]int{}
	readers := map[string][]string{}
	for _, n := range nodes {
		byID[n.id] = n
		for _, u := range n.ups {
			layer[n.id] = max(layer[n.id], layer[u]+1)
			readers[u] = append(readers[u], n.id)
		}
	}
	depth := 0
	for _, n := range nodes {
		if len(n.ups) == 0 && len(readers[n.id]) > 0 {
			first := layer[readers[n.id][0]]
			for _, r := range readers[n.id] {
				first = min(first, layer[r])
			}
			layer[n.id] = first - 1
		}
		depth = max(depth, layer[n.id]+1)
	}
	layers := make([][]*slot, depth)
	at := make([]map[string]int, depth) // node id → its slot (or pass-through) in the layer
	for i := range at {
		at[i] = map[string]int{}
	}
	add := func(l int, id string, s *slot) {
		at[l][id] = len(layers[l])
		layers[l] = append(layers[l], s)
	}
	order := append([]graphNode(nil), nodes...)
	if reversed {
		for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
			order[i], order[j] = order[j], order[i]
		}
	}
	for _, n := range order {
		l := layer[n.id]
		add(l, n.id, &slot{label: n.label, out: len(readers[n.id]) > 0})
		last := l
		for _, r := range readers[n.id] {
			last = max(last, layer[r])
		}
		for k := l + 1; k < last; k++ {
			add(k, n.id, &slot{pass: true, out: true})
		}
	}
	for l := 1; l < depth; l++ {
		for id, i := range at[l] {
			s := layers[l][i]
			if s.pass {
				s.ups = []int{at[l-1][id]}
				continue
			}
			for _, u := range byID[id].ups {
				s.ups = append(s.ups, at[l-1][u])
			}
			sort.Ints(s.ups)
		}
	}
	// Order each layer by its upstreams' places, then give out rows.
	for l, slots := range layers {
		if l == 0 {
			for i, s := range slots {
				s.row = i
			}
			continue
		}
		prev := layers[l-1]
		want := map[*slot]int{}
		mean := map[*slot]float64{}
		for _, s := range slots {
			var rows []int
			for _, u := range s.ups {
				rows = append(rows, prev[u].row)
				mean[s] += float64(prev[u].row)
			}
			if len(rows) == 0 {
				want[s], mean[s] = len(slots), float64(len(prev))
				continue
			}
			mean[s] /= float64(len(rows))
			sort.Ints(rows)
			want[s] = rows[[]int{len(rows) / 2, (len(rows) - 1) / 2, 0, len(rows) - 1}[pick]]
		}
		sorted := append([]*slot(nil), slots...)
		sort.SliceStable(sorted, func(i, j int) bool { return mean[sorted[i]] < mean[sorted[j]] })
		row := -1
		for _, s := range sorted {
			s.row = max(row+1, want[s])
			row = s.row
		}
		// later layers index into this one: keep slots where at[] put them
	}
	return layers
}

// bundle is the wiring of the sources that share one set of targets.
type bundle struct {
	src, dst []int // rows
	lo, hi   int   // its vertical's span (lo == hi: a straight line, no track)
}

func (n bundle) touches(row int) bool {
	for _, r := range n.src {
		if r == row {
			return true
		}
	}
	for _, r := range n.dst {
		if r == row {
			return true
		}
	}
	return false
}

// drawLayout draws the layers; cost prefers few crossings, then few rows,
// then few columns. ok is false when a channel cannot be drawn so that it
// reads right.
func drawLayout(layers [][]*slot) (lines []string, cost int, ok bool) {
	height := 0
	for _, l := range layers {
		for _, s := range l {
			height = max(height, s.row+1)
		}
	}
	out := make([]string, height)
	crossings := 0
	for li, l := range layers {
		byRow := map[int]*slot{}
		w := 0
		for _, s := range l {
			byRow[s.row] = s
			w = max(w, displayWidth(s.label))
		}
		for r := range out {
			s := byRow[r]
			switch {
			case s == nil:
				out[r] += strings.Repeat(" ", w+1)
			case s.pass:
				out[r] += strings.Repeat("─", w+1)
			case s.out:
				out[r] += s.label + " " + strings.Repeat("─", w-displayWidth(s.label))
			default:
				out[r] += padRight(s.label, w+1)
			}
		}
		if li == len(layers)-1 {
			break
		}
		channel, n, good := drawChannel(l, layers[li+1], height)
		if !good {
			return nil, 0, false
		}
		crossings += n
		for r := range out {
			out[r] += channel[r]
		}
	}
	for r := range out {
		out[r] = strings.TrimRight(out[r], " ")
	}
	return out, crossings*10000 + height*100 + lineWidth(out), true
}

// drawChannel wires one layer to the next.
func drawChannel(from, to []*slot, height int) ([]string, int, bool) {
	targets := map[int][]int{} // source row → target rows
	isPass := map[int]bool{}
	for _, t := range to {
		for _, u := range t.ups {
			targets[from[u].row] = append(targets[from[u].row], t.row)
		}
		isPass[t.row] = t.pass
	}
	var srcRows []int
	for r := range targets {
		sort.Ints(targets[r])
		srcRows = append(srcRows, r)
	}
	sort.Ints(srcRows)
	var straight, tracked []bundle
	index := map[string]int{}
	var all []bundle
	for _, r := range srcRows {
		key := fmt.Sprint(targets[r])
		i, ok := index[key]
		if !ok {
			i = len(all)
			index[key] = i
			all = append(all, bundle{dst: targets[r], lo: height, hi: -1})
		}
		all[i].src = append(all[i].src, r)
	}
	for _, n := range all {
		for _, r := range append(append([]int(nil), n.src...), n.dst...) {
			n.lo, n.hi = min(n.lo, r), max(n.hi, r)
		}
		if n.lo == n.hi {
			straight = append(straight, n)
		} else {
			tracked = append(tracked, n)
		}
	}
	if len(tracked) > 6 {
		return nil, 0, false
	}
	var best *wiring
	bestCross := 0
	permute(len(tracked), func(order []int) {
		w := newWiring(height, straight, tracked, order)
		if !w.readsAs(targets) {
			return
		}
		if c := w.crossings(); best == nil || c < bestCross {
			best, bestCross = w, c
		}
	})
	if best == nil {
		return nil, 0, false
	}
	out := make([]string, height)
	arrives := map[int]bool{}
	for _, t := range to {
		if len(t.ups) > 0 {
			arrives[t.row] = true
		}
	}
	for r := range out {
		out[r] = best.row(r)
		switch {
		case arrives[r] && isPass[r]:
			out[r] += "───"
		case arrives[r]:
			out[r] += "─▶ "
		default:
			out[r] += "   "
		}
	}
	return out, bestCross, true
}

func permute(n int, fn func([]int)) {
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	var rec func(int)
	rec = func(k int) {
		if k == n {
			fn(order)
			return
		}
		for i := k; i < n; i++ {
			order[k], order[i] = order[i], order[k]
			rec(k + 1)
			order[k], order[i] = order[i], order[k]
		}
	}
	rec(0)
}

// wiring is a channel: tracks (one vertical each) and the horizontal lines
// in the gaps between them. line[g][r]: gap g (before track g; the last one
// after every track) has a line on row r.
type wiring struct {
	tracks []bundle
	line   [][]bool
}

func newWiring(height int, straight, tracked []bundle, order []int) *wiring {
	w := &wiring{}
	for _, i := range order {
		w.tracks = append(w.tracks, tracked[i])
	}
	w.line = make([][]bool, len(w.tracks)+1)
	for g := range w.line {
		w.line[g] = make([]bool, height)
		for _, n := range straight {
			w.line[g][n.lo] = true
		}
		for t, n := range w.tracks {
			if g <= t {
				for _, r := range n.src {
					w.line[g][r] = true
				}
			} else {
				for _, r := range n.dst {
					w.line[g][r] = true
				}
			}
		}
	}
	return w
}

// readsAs follows every line as a reader does and compares where it ends
// with where it should.
func (w *wiring) readsAs(targets map[int][]int) bool {
	for src, want := range targets {
		at := map[int]bool{src: true}
		for t, n := range w.tracks {
			next := map[int]bool{}
			turned := false
			for r := range at {
				if n.touches(r) {
					turned = true
				}
				if w.line[t+1][r] {
					next[r] = true
				}
			}
			if turned {
				for _, r := range append(append([]int(nil), n.src...), n.dst...) {
					if w.line[t+1][r] {
						next[r] = true
					}
				}
			}
			at = next
		}
		if len(at) != len(want) {
			return false
		}
		for _, r := range want {
			if !at[r] {
				return false
			}
		}
	}
	return true
}

func (w *wiring) crossings() int {
	c := 0
	for t, n := range w.tracks {
		for r := n.lo; r <= n.hi; r++ {
			if w.line[t][r] && w.line[t+1][r] && !n.touches(r) {
				c++
			}
		}
	}
	return c
}

// junctions by which sides are connected: left, right, up, down.
var junctions = map[[4]bool]string{
	{true, true, false, false}: "─", {true, true, true, false}: "┴", {true, true, false, true}: "┬",
	{true, true, true, true}: "┼", {true, false, true, false}: "┘", {true, false, false, true}: "┐",
	{false, true, true, false}: "└", {false, true, false, true}: "┌", {true, false, true, true}: "┤",
	{false, true, true, true}: "├", {false, false, true, true}: "│",
}

func (w *wiring) row(r int) string {
	var b strings.Builder
	seg := func(g int) {
		if w.line[g][r] {
			b.WriteString("─")
		} else {
			b.WriteString(" ")
		}
	}
	for t, n := range w.tracks {
		seg(t)
		switch {
		case r < n.lo || r > n.hi:
			if w.line[t][r] && w.line[t+1][r] {
				b.WriteString("─")
			} else {
				b.WriteString(" ")
			}
		case n.touches(r):
			b.WriteString(junctions[[4]bool{w.line[t][r], w.line[t+1][r], r > n.lo, r < n.hi}])
		default:
			b.WriteString("│")
		}
	}
	return b.String()
}
