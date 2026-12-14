package atlas

import (
	"cmp"
	"math"
	"slices"
)

// Aspect is the map's width over its height. Book.X runs from 0 to 1
// across the width and Book.Y from 0 to 1 down the height, so a page
// draws the map in a box of this shape to keep its discs round.
const Aspect = 1.6

// fill is the share of the map the neighbourhoods' discs cover, and
// labelRoom the gap left between two discs for a name, as a share of the
// map's height.
const (
	fill      = 0.30
	labelRoom = 0.07
)

// layout places every book on the map, neighbourhood by neighbourhood,
// so each one reads as an island with room for its name.
//
// Each neighbourhood is a disc, its area in proportion to its books. The
// discs start where their centroids' two principal components put them,
// so neighbourhoods that read alike start near each other, and are then
// pushed apart until none overlap. Within a disc a book's direction from
// the middle comes from the neighbourhood's own principal components and
// its distance from the middle from how typical it is: the books nearest
// the centroid sit at the centre. A book in no neighbourhood sits among
// its nearest books on the map. Nothing in it is random, so the same
// books always draw the same map.
func layout(m *Map, unit [][]float32) {
	if len(m.Books) == 0 {
		return
	}
	pos := make([][2]float64, len(m.Books))
	placed := make([]bool, len(m.Books))
	if len(m.Hoods) == 0 {
		for i := range pos {
			pos[i] = [2]float64{Aspect / 2, 0.5}
		}
		write(m, pos)
		return
	}

	// The discs.
	members := make([][]int, len(m.Hoods))
	for h, hood := range m.Hoods {
		members[h] = append(slices.Clone(hood.Finished), hood.Backlog...)
		slices.Sort(members[h])
	}
	centroids := make([][]float32, len(m.Hoods))
	for h := range m.Hoods {
		centroids[h] = m.Hoods[h].Centroid
	}
	centre := principal(centroids)
	radius := make([]float64, len(m.Hoods))
	for h := range m.Hoods {
		radius[h] = math.Sqrt(float64(len(members[h])) / math.Pi)
		centre[h][0] *= Aspect // the map is wider than tall
	}
	// The gap between discs, in their units: labelRoom at the scale the
	// discs will roughly be drawn.
	var area float64
	for _, r := range radius {
		area += math.Pi * r * r
	}
	gap := labelRoom / math.Sqrt(fill*Aspect/area)
	spread(centre, radius, gap)
	frame(centre, radius)

	// The books in each disc.
	for h := range m.Hoods {
		local := principal(subset(unit, members[h]))
		type spot struct {
			i     int
			angle float64
			sim   float64
		}
		spots := make([]spot, len(members[h]))
		for k, i := range members[h] {
			spots[k] = spot{i, math.Atan2(local[k][1], local[k][0]), dot(unit[i], m.Hoods[h].Centroid)}
		}
		slices.SortFunc(spots, func(a, b spot) int {
			if c := cmp.Compare(b.sim, a.sim); c != 0 {
				return c
			}
			return cmp.Compare(a.i, b.i)
		})
		// The k-th most typical book sits at a radius that gives every
		// book an equal share of the disc's area.
		for k, s := range spots {
			r := radius[h] * 0.92 * math.Sqrt((float64(k)+0.5)/float64(len(spots)))
			pos[s.i] = [2]float64{centre[h][0] + r*math.Cos(s.angle), centre[h][1] + r*math.Sin(s.angle)}
			placed[s.i] = true
		}
		relax(pos, members[h], centre[h], radius[h])
		m.Hoods[h].X, m.Hoods[h].Y, m.Hoods[h].R = centre[h][0]/Aspect, centre[h][1], radius[h]
	}

	// The books between neighbourhoods.
	var loose, anchors []int
	for i := range m.Books {
		if placed[i] {
			anchors = append(anchors, i)
		} else {
			loose = append(loose, i)
		}
	}
	for a, near := range nearest(unit, loose, anchors, 5) {
		var x, y, w float64
		for _, n := range near {
			wt := math.Max(n.sim, 0.01)
			x += wt * pos[anchors[n.to]][0]
			y += wt * pos[anchors[n.to]][1]
			w += wt
		}
		// A little way off the point between them, by a fixed turn per
		// book, so two loose books with the same neighbours don't stack.
		turn := float64(a) * math.Pi * (3 - math.Sqrt(5))
		pos[loose[a]] = [2]float64{x/w + 0.012*math.Cos(turn), y/w + 0.012*math.Sin(turn)}
	}
	write(m, pos)
}

// write stores the positions on the books, x scaled to run from 0 to 1.
func write(m *Map, pos [][2]float64) {
	for i := range pos {
		m.Books[i].X = clamp(pos[i][0]/Aspect, 0.005, 0.995)
		m.Books[i].Y = clamp(pos[i][1], 0.005, 0.995)
	}
}

func clamp(x, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, x)) }

func subset(unit [][]float32, idx []int) [][]float32 {
	out := make([][]float32, len(idx))
	for k, i := range idx {
		out[k] = unit[i]
	}
	return out
}

// spread pushes discs apart until no two overlap, leaving gap between
// them.
func spread(centre [][2]float64, radius []float64, gap float64) {
	// Start the centres at a scale where the discs roughly fit.
	lo, hi := bounds(centre)
	span := math.Max(hi[0]-lo[0], hi[1]-lo[1])
	var area float64
	for _, r := range radius {
		area += math.Pi * r * r
	}
	if span > 0 {
		scale := math.Sqrt(area/fill) / span
		for h := range centre {
			centre[h][0] *= scale
			centre[h][1] *= scale
		}
	}
	for iter := 0; iter < 500; iter++ {
		moved := false
		for a := range centre {
			for b := a + 1; b < len(centre); b++ {
				dx, dy := centre[b][0]-centre[a][0], centre[b][1]-centre[a][1]
				d := math.Hypot(dx, dy)
				want := radius[a] + radius[b] + gap
				if d >= want {
					continue
				}
				if d < 1e-9 { // the same spot: part them along a fixed direction
					dx, dy, d = float64(b-a), 1, math.Hypot(float64(b-a), 1)
				}
				push := (want - d) / 2
				centre[a][0] -= dx / d * push
				centre[a][1] -= dy / d * push
				centre[b][0] += dx / d * push
				centre[b][1] += dy / d * push
				moved = true
			}
		}
		if !moved {
			break
		}
		// A gentle pull to the middle keeps the islands together.
		for h := range centre {
			centre[h][0] *= 0.998
			centre[h][1] *= 0.998
		}
	}
}

// frame scales the discs, centres and radii together, to fit a map
// Aspect wide and 1 tall with a margin, and centres them on it.
func frame(centre [][2]float64, radius []float64) {
	lo := [2]float64{math.Inf(1), math.Inf(1)}
	hi := [2]float64{math.Inf(-1), math.Inf(-1)}
	for h, c := range centre {
		for axis := 0; axis < 2; axis++ {
			lo[axis] = math.Min(lo[axis], c[axis]-radius[h])
			hi[axis] = math.Max(hi[axis], c[axis]+radius[h])
		}
	}
	// A margin each side, and more above for the top discs' names.
	const margin = 0.03
	w, h := hi[0]-lo[0], hi[1]-lo[1]
	scale := math.Min((Aspect-2*margin)/math.Max(w, 1e-9), (1-3*margin)/math.Max(h, 1e-9))
	offX := (Aspect - w*scale) / 2
	offY := 2*margin + (1-3*margin-h*scale)/2
	for i := range centre {
		centre[i][0] = offX + (centre[i][0]-lo[0])*scale
		centre[i][1] = offY + (centre[i][1]-lo[1])*scale
		radius[i] *= scale
	}
	// One axis has room to spare: spread the centres along it, which only
	// moves discs further apart, until the discs fill it.
	stretch(centre, radius, 0, margin, Aspect-margin)
	stretch(centre, radius, 1, 2*margin, 1-margin)
}

// stretch spreads the centres along one axis about their middle, as far
// as keeps every disc between lo and hi.
func stretch(centre [][2]float64, radius []float64, axis int, lo, hi float64) {
	var mid float64
	for _, c := range centre {
		mid += c[axis] / float64(len(centre))
	}
	fits := func(f float64) bool {
		for i, c := range centre {
			x := mid + (c[axis]-mid)*f
			if x-radius[i] < lo-1e-9 || x+radius[i] > hi+1e-9 {
				return false
			}
		}
		return true
	}
	a, b := 1.0, 3.0
	if !fits(a) {
		return
	}
	for range 40 {
		if f := (a + b) / 2; fits(f) {
			a = f
		} else {
			b = f
		}
	}
	for i := range centre {
		centre[i][axis] = mid + (centre[i][axis]-mid)*a
	}
}

func bounds(pts [][2]float64) (lo, hi [2]float64) {
	lo = [2]float64{math.Inf(1), math.Inf(1)}
	hi = [2]float64{math.Inf(-1), math.Inf(-1)}
	for _, p := range pts {
		for axis := 0; axis < 2; axis++ {
			lo[axis] = math.Min(lo[axis], p[axis])
			hi[axis] = math.Max(hi[axis], p[axis])
		}
	}
	return lo, hi
}

// relax nudges a disc's books apart where two nearly touch, keeping each
// inside the disc.
func relax(pos [][2]float64, idx []int, centre [2]float64, radius float64) {
	if len(idx) < 2 {
		return
	}
	minGap := radius * 1.6 / math.Sqrt(float64(len(idx)))
	for iter := 0; iter < 40; iter++ {
		for a := 0; a < len(idx); a++ {
			for b := a + 1; b < len(idx); b++ {
				p, q := &pos[idx[a]], &pos[idx[b]]
				dx, dy := q[0]-p[0], q[1]-p[1]
				d := math.Hypot(dx, dy)
				if d >= minGap {
					continue
				}
				if d < 1e-9 {
					dx, dy, d = 1, float64(b-a), math.Hypot(1, float64(b-a))
				}
				push := (minGap - d) / 4
				p[0] -= dx / d * push
				p[1] -= dy / d * push
				q[0] += dx / d * push
				q[1] += dy / d * push
			}
		}
		for _, i := range idx {
			dx, dy := pos[i][0]-centre[0], pos[i][1]-centre[1]
			if d := math.Hypot(dx, dy); d > radius {
				pos[i][0] = centre[0] + dx/d*radius
				pos[i][1] = centre[1] + dy/d*radius
			}
		}
	}
}

// principal projects each vector onto the first two principal components
// of them all, found by power iteration from a fixed start. Each
// component's sign is chosen so its projections lean positive, which
// keeps the map from flipping between builds.
func principal(unit [][]float32) [][2]float64 {
	n := len(unit)
	out := make([][2]float64, n)
	if n == 0 {
		return out
	}
	dim := len(unit[0])
	mean := make([]float64, dim)
	for _, v := range unit {
		for d, x := range v {
			mean[d] += float64(x) / float64(n)
		}
	}
	x := make([][]float64, n)
	for i, v := range unit {
		x[i] = make([]float64, dim)
		for d := range v {
			x[i][d] = float64(v[d]) - mean[d]
		}
	}
	var comps [][]float64
	for c := 0; c < 2; c++ {
		v := make([]float64, dim)
		for d := range v {
			v[d] = math.Sin(float64(d+1) * float64(c+1))
		}
		for iter := 0; iter < 60; iter++ {
			// v = Xᵀ X v, less what earlier components explain.
			proj := make([]float64, n)
			for i := range x {
				proj[i] = dotf(x[i], v)
			}
			next := make([]float64, dim)
			for i := range x {
				for d := range next {
					next[d] += x[i][d] * proj[i]
				}
			}
			for _, u := range comps {
				p := dotf(next, u)
				for d := range next {
					next[d] -= p * u[d]
				}
			}
			norm := math.Sqrt(dotf(next, next))
			if norm < 1e-12 {
				break
			}
			for d := range next {
				next[d] /= norm
			}
			v = next
		}
		var skew float64
		for i := range x {
			p := dotf(x[i], v)
			skew += p * p * p
		}
		if skew < 0 {
			for d := range v {
				v[d] = -v[d]
			}
		}
		comps = append(comps, v)
	}
	for i := range x {
		out[i] = [2]float64{dotf(x[i], comps[0]), dotf(x[i], comps[1])}
	}
	return out
}

func dotf(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}
