package remote

import (
	"fmt"
	"slices"
)

// GraphNode is one node of a flow run's graph as submission sees it: a run,
// or a join (a step with no command, e.g. ready: {wait: [@a, @b]}) that only
// gathers its upstreams (approach/graph-fold-expand).
type GraphNode struct {
	ID        string
	Upstreams []string // ids of the nodes it waits for
	Join      bool
}

// ExpandJoins removes the joins: a node that waited for a join now waits for
// all of the join's upstreams (through chains of joins), in order, without
// repeats. Joins produce no scheduler job, so a downstream {{deps}} names
// every upstream job directly.
func ExpandJoins(nodes []GraphNode) ([]GraphNode, error) {
	byID := make(map[string]GraphNode, len(nodes))
	for _, n := range nodes {
		if _, dup := byID[n.ID]; dup {
			return nil, fmt.Errorf("graph: node %s appears twice", n.ID)
		}
		byID[n.ID] = n
	}
	expanded := map[string][]string{} // join id → its runs
	var expand func(id string, stack []string) ([]string, error)
	expand = func(id string, stack []string) ([]string, error) {
		n, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("graph: unknown upstream %s", id)
		}
		if !n.Join {
			return []string{id}, nil
		}
		if got, ok := expanded[id]; ok {
			return got, nil
		}
		if slices.Contains(stack, id) {
			return nil, fmt.Errorf("graph: cycle through %s", id)
		}
		var runs []string
		for _, up := range n.Upstreams {
			got, err := expand(up, append(stack, id))
			if err != nil {
				return nil, err
			}
			for _, r := range got {
				if !slices.Contains(runs, r) {
					runs = append(runs, r)
				}
			}
		}
		expanded[id] = runs
		return runs, nil
	}
	var out []GraphNode
	for _, n := range nodes {
		if n.Join {
			if _, err := expand(n.ID, nil); err != nil {
				return nil, err
			}
			continue
		}
		var ups []string
		for _, up := range n.Upstreams {
			got, err := expand(up, nil)
			if err != nil {
				return nil, err
			}
			for _, r := range got {
				if !slices.Contains(ups, r) {
					ups = append(ups, r)
				}
			}
		}
		out = append(out, GraphNode{ID: n.ID, Upstreams: ups})
	}
	return out, nil
}

// TopoOrder orders nodes so every node comes after its upstreams: the order
// a flow run is submitted in, so an upstream has its job id before any run
// that names it in {{deps}}. Ties keep the input order. A cycle or an
// upstream outside the graph is an error.
func TopoOrder(nodes []GraphNode) ([]string, error) {
	index := make(map[string]int, len(nodes))
	for i, n := range nodes {
		index[n.ID] = i
	}
	indeg := make([]int, len(nodes))
	down := make([][]int, len(nodes))
	for i, n := range nodes {
		var seen []string
		for _, up := range n.Upstreams {
			j, ok := index[up]
			if !ok {
				return nil, fmt.Errorf("graph: %s waits for unknown %s", n.ID, up)
			}
			if slices.Contains(seen, up) {
				continue
			}
			seen = append(seen, up)
			indeg[i]++
			down[j] = append(down[j], i)
		}
	}
	var order []string
	done := make([]bool, len(nodes))
	for len(order) < len(nodes) {
		next := -1
		for i := range nodes {
			if !done[i] && indeg[i] == 0 {
				next = i
				break
			}
		}
		if next < 0 {
			var stuck []string
			for i, n := range nodes {
				if !done[i] {
					stuck = append(stuck, n.ID)
				}
			}
			return nil, fmt.Errorf("graph: cycle among %v", stuck)
		}
		done[next] = true
		order = append(order, nodes[next].ID)
		for _, d := range down[next] {
			indeg[d]--
		}
	}
	return order, nil
}
