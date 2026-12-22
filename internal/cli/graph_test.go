package cli

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func nodesOf(spec string) []graphNode {
	var out []graphNode
	for _, line := range strings.Split(strings.TrimSpace(spec), "\n") {
		name, ups, _ := strings.Cut(strings.TrimSpace(line), "<")
		n := graphNode{id: strings.TrimSpace(name), label: strings.TrimSpace(name)}
		n.ups = strings.Fields(ups)
		out = append(out, n)
	}
	return out
}

func TestDrawGraph(t *testing.T) {
	for _, c := range []struct{ name, spec, want string }{
		{"the design's flow", `
			votes
			tk-3c0e91
			aux-cache < votes tk-3c0e91
			train < aux-cache
			eval < train`, `
votes ─────┐
tk-3c0e91 ─┴─▶ aux-cache ─▶ train ─▶ eval`},
		{"fan out and join, with a step read again later", `
			prep
			a < prep
			b < prep
			ready < a b
			report < ready prep`, `
prep ─┬─────────────────┐
      ├─▶ a ─┐          │
      └─▶ b ─┴─▶ ready ─┴─▶ report`},
		{"independent steps", `
			x
			y`, `
x
y`},
		// both read votes, only one reads other: the lines must not suggest
		// that other reaches report
		{"partly shared upstreams", `
			votes
			other
			aux < votes other
			report < votes`, `
other ───┐
votes ─┬─┴─▶ aux
       └───▶ report`},
	} {
		got := strings.Join(drawGraph(nodesOf(c.spec), 120), "\n")
		if got != strings.TrimPrefix(c.want, "\n") {
			t.Errorf("%s:\n%s\nwant:\n%s", c.name, got, strings.TrimPrefix(c.want, "\n"))
		}
	}
}

// A graph that cannot be drawn so that it reads right, or not within the
// width, is a list.
func TestGraphFallsBackToAList(t *testing.T) {
	nodes := nodesOf(`
		a
		b < a`)
	if got := drawGraph(nodes, 3); strings.Join(got, "\n") != "a\nb  ← a" {
		t.Fatalf("narrow: %q", got)
	}
}

// Whatever the graph, a drawing that comes out says exactly its edges: read
// each drawn picture back and compare.
func TestDrawnGraphsReadBack(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	drawn := 0
	for i := 0; i < 400; i++ {
		var nodes []graphNode
		n := 2 + r.Intn(7)
		for k := 0; k < n; k++ {
			node := graphNode{id: fmt.Sprintf("s%d", k), label: fmt.Sprintf("s%d", k)}
			for u := 0; u < k; u++ {
				if r.Intn(3) == 0 {
					node.ups = append(node.ups, fmt.Sprintf("s%d", u))
				}
			}
			nodes = append(nodes, node)
		}
		lines := drawGraph(nodes, 200)
		text := strings.Join(lines, "\n")
		if strings.Contains(text, "←") {
			continue
		}
		drawn++
		got := readGraph(lines)
		want := map[string]bool{}
		for _, node := range nodes {
			for _, u := range node.ups {
				want[u+">"+node.id] = true
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("graph %+v\ndrawn:\n%s\nreads as %v, want %v", nodes, text, got, want)
		}
	}
	if drawn < 200 {
		t.Errorf("only %d of 400 graphs were drawn", drawn)
	}
}

// readGraph is a reader: from each node's right end it follows the lines,
// never leftwards, turning only at junctions, to the arrow heads.
func readGraph(lines []string) map[string]bool {
	grid := make([][]rune, len(lines))
	for i, l := range lines {
		grid[i] = []rune(l)
	}
	at := func(r, c int) rune {
		if r < 0 || r >= len(grid) || c < 0 || c >= len(grid[r]) {
			return ' '
		}
		return grid[r][c]
	}
	opensUp, opensDown, opensRight := "┴┼┘└┤├│", "┬┼┐┌┤├│", "─┴┬┼└┌├"
	out := map[string]bool{}
	for r := range grid {
		for c := 0; c < len(grid[r]); c++ {
			if at(r, c) != 's' {
				continue
			}
			src := string(grid[r][c : c+2])
			type state struct {
				r, c int
				dir  byte // how it got here: right, up, down
			}
			seen := map[state]bool{}
			var walk func(state)
			walk = func(s state) {
				if seen[s] {
					return
				}
				seen[s] = true
				ch := at(s.r, s.c)
				if ch == '▶' {
					out[src+">"+string(grid[s.r][s.c+2:s.c+4])] = true
					return
				}
				vertical := s.dir != 'r'
				if ch == '│' && !vertical { // crossing: straight on
					walk(state{s.r, s.c + 1, 'r'})
					return
				}
				if strings.ContainsRune(opensRight, ch) && ch != '│' {
					if next := at(s.r, s.c+1); next != ' ' {
						walk(state{s.r, s.c + 1, 'r'})
					}
				}
				if strings.ContainsRune(opensUp, ch) && s.dir != 'd' {
					walk(state{s.r - 1, s.c, 'u'})
				}
				if strings.ContainsRune(opensDown, ch) && s.dir != 'u' {
					walk(state{s.r + 1, s.c, 'd'})
				}
			}
			if at(r, c+3) == '─' {
				walk(state{r, c + 3, 'r'})
			}
		}
	}
	return out
}
