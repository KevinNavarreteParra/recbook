package atlas

import (
	"cmp"
	"slices"
)

// graph is an undirected weighted graph over nodes 0..n-1.
type graph struct {
	adj []map[int]float64
}

func newGraph(n int) *graph {
	g := &graph{adj: make([]map[int]float64, n)}
	for i := range g.adj {
		g.adj[i] = map[int]float64{}
	}
	return g
}

// link joins a and b with weight w. A pair joined twice (each among the
// other's nearest) keeps the larger weight.
func (g *graph) link(a, b int, w float64) {
	if a == b || w <= 0 {
		return
	}
	if w > g.adj[a][b] {
		g.adj[a][b] = w
		g.adj[b][a] = w
	}
}

// communities groups the nodes by modularity (Louvain), at resolution
// res: above 1 it finds more, smaller groups. A group holding
// more than maxShare of the nodes is split again on its own, at a finer
// resolution if need be, and a group smaller than minSize is dropped: its
// nodes belong to none. Groups come largest first, each in node order.
func (g *graph) communities(res, maxShare float64, minSize int) [][]int {
	n := len(g.adj)
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	groups := g.split(all, res)
	for depth := 0; depth < 3; depth++ {
		var next [][]int
		changed := false
		for _, grp := range groups {
			if float64(len(grp)) <= maxShare*float64(n) || len(grp) < 2*minSize {
				next = append(next, grp)
				continue
			}
			parts := g.splitFiner(grp, res, minSize)
			if len(parts) > 1 {
				changed = true
			}
			next = append(next, parts...)
		}
		groups = next
		if !changed {
			break
		}
	}
	var out [][]int
	for _, grp := range groups {
		if len(grp) >= minSize {
			out = append(out, grp)
		}
	}
	slices.SortStableFunc(out, func(a, b []int) int {
		if c := cmp.Compare(len(b), len(a)); c != 0 {
			return c
		}
		return cmp.Compare(a[0], b[0])
	})
	return out
}

// splitFiner splits a group at rising resolutions until at least two of
// its parts are big enough to keep, or gives the group back whole.
func (g *graph) splitFiner(grp []int, res float64, minSize int) [][]int {
	for _, r := range []float64{1, 1.5, 2, 3} {
		parts := g.split(grp, res*r)
		big := 0
		for _, p := range parts {
			if len(p) >= minSize {
				big++
			}
		}
		if big >= 2 {
			return parts
		}
	}
	return [][]int{grp}
}

// split runs Louvain on the subgraph induced by nodes, at resolution res,
// and returns its communities as lists of the original nodes.
func (g *graph) split(nodes []int, res float64) [][]int {
	local := map[int]int{}
	for i, v := range nodes {
		local[v] = i
	}
	// The working graph: weighted adjacency between super-nodes, and each
	// super-node's original members.
	adj := make([]map[int]float64, len(nodes))
	members := make([][]int, len(nodes))
	for i, v := range nodes {
		adj[i] = map[int]float64{}
		members[i] = []int{v}
		for u, w := range g.adj[v] {
			if j, ok := local[u]; ok {
				adj[i][j] = w
			}
		}
	}
	for {
		comm, moved := louvainPass(adj, res)
		if !moved {
			break
		}
		adj, members = aggregate(adj, members, comm)
	}
	out := make([][]int, 0, len(members))
	for _, m := range members {
		s := slices.Clone(m)
		slices.Sort(s)
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b []int) int { return cmp.Compare(a[0], b[0]) })
	return out
}

// louvainPass moves each node, in order and repeatedly, to the
// neighbouring community that raises modularity most, until none moves.
// It returns each node's community, numbered from 0, and whether any
// node moved.
func louvainPass(adj []map[int]float64, res float64) ([]int, bool) {
	n := len(adj)
	comm := make([]int, n)
	degree := make([]float64, n)
	tot := make([]float64, n) // the total degree of each community
	var m2 float64
	for i := range adj {
		comm[i] = i
		for j, w := range adj[i] {
			degree[i] += w
			if j == i {
				degree[i] += w // a self-loop counts at both ends
			}
		}
		tot[i] = degree[i]
		m2 += degree[i]
	}
	if m2 == 0 {
		return comm, false
	}
	movedAny := false
	for pass := 0; pass < 100; pass++ {
		moved := false
		for i := 0; i < n; i++ {
			// The weight from i to each neighbouring community.
			links := map[int]float64{}
			for j, w := range adj[i] {
				if j != i {
					links[comm[j]] += w
				}
			}
			own := comm[i]
			tot[own] -= degree[i]
			best, gain := own, links[own]-res*tot[own]*degree[i]/m2
			cands := make([]int, 0, len(links))
			for c := range links {
				cands = append(cands, c)
			}
			slices.Sort(cands)
			for _, c := range cands {
				if g := links[c] - res*tot[c]*degree[i]/m2; g > gain+1e-12 {
					best, gain = c, g
				}
			}
			tot[best] += degree[i]
			if best != own {
				comm[i] = best
				moved, movedAny = true, true
			}
		}
		if !moved {
			break
		}
	}
	// Number the communities from 0 in order of first appearance.
	renum := map[int]int{}
	for i, c := range comm {
		if _, ok := renum[c]; !ok {
			renum[c] = len(renum)
		}
		comm[i] = renum[c]
	}
	return comm, movedAny && len(renum) < n
}

// aggregate turns each community into one node, summing the weights
// between communities and keeping those within as self-loops.
func aggregate(adj []map[int]float64, members [][]int, comm []int) ([]map[int]float64, [][]int) {
	k := 0
	for _, c := range comm {
		k = max(k, c+1)
	}
	nadj := make([]map[int]float64, k)
	nmem := make([][]int, k)
	for c := range nadj {
		nadj[c] = map[int]float64{}
	}
	for i := range adj {
		ci := comm[i]
		nmem[ci] = append(nmem[ci], members[i]...)
		for j, w := range adj[i] {
			cj := comm[j]
			if ci == cj && i != j {
				nadj[ci][ci] += w / 2 // each internal edge is seen from both ends
			} else {
				nadj[ci][cj] += w
			}
		}
	}
	return nadj, nmem
}
