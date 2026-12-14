package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/atlas"
	vectors "github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

// The map's drawing box, in SVG units: atlas.Aspect wide for 1 tall.
const (
	mapW = 1600
	mapH = mapW / atlas.Aspect
)

// years is how many years the neighbourhoods' bars cover, ending with
// this one.
const years = 6

// mapData is the map of the open copy, with each neighbourhood's nearest
// books I haven't read that the library can lend now.
type mapData struct {
	m    *atlas.Map
	next [][]atlas.Near // by neighbourhood
}

// mapOf returns the map of the open copy st, building it the first time a
// request needs it and keeping it until a newer copy is published. The
// caller holds s.mu for reading.
func (s *Server) mapOf(ctx context.Context, st *store.Store) (*mapData, error) {
	s.atlasMu.Lock()
	defer s.atlasMu.Unlock()
	if s.atlas != nil && s.atlasStamp.Equal(s.stamp) {
		return s.atlas, nil
	}
	m, err := atlas.Load(ctx, st, vectors.DefaultModel)
	if err != nil {
		return nil, err
	}
	d := &mapData{m: m, next: make([][]atlas.Near, len(m.Hoods))}
	for h, hood := range m.Hoods {
		if d.next[h], err = atlas.Nearest(ctx, st, hood.Centroid, atlas.NearOptions{
			Model: vectors.DefaultModel, Borrowable: true, AvailableNow: true, Languages: s.languages, Limit: 5,
		}); err != nil {
			return nil, err
		}
	}
	s.atlas, s.atlasStamp = d, s.stamp
	return d, nil
}

// exploreView is the Explore page: a question, its answer as the title,
// and either the map (all neighbourhoods, or one picked out) or one
// book's nearest books, with a panel beside it.
type exploreView struct {
	Question string
	Title    string
	Sub      string
	W, H     float64

	Dots   []dot
	Labels []label
	Web    *webView

	Hoods []hoodRow   // the panel, when no neighbourhood or book is picked
	Hood  *hoodDetail // the panel, for a neighbourhood
	Book  *bookView   // the panel, for a book
	Empty string      // why there's no map
	Years [years]int  // the years the bars cover
}

// dot is a book on the map.
type dot struct {
	X, Y, R float64
	Class   string // finished, free (backlog I can borrow now), waiting (backlog with a wait); plus picked, faded
	Href    string
	Title   string
}

// label is a neighbourhood's name on the map, a line or two above its disc.
type label struct {
	X, Y   float64
	Lines  []string
	Href   string
	Picked bool
}

// hoodRow is one neighbourhood in the map's panel.
type hoodRow struct {
	Name     string
	Href     string
	Finished int
	Free     int
	Bars     []bar
	Next     *atlas.Near
}

// bar is one year's finishes in a neighbourhood, drawn in a box 100 wide
// and 24 tall (small) or 60 tall (large).
type bar struct {
	X, Y, W, H float64
	Year, N    int
	Current    bool
}

// hoodDetail is the panel for one neighbourhood.
type hoodDetail struct {
	Name    string
	Counts  string
	Bars    []bar
	Authors string
	Latest  []mapBook
	Free    []mapBook // backlog books here the library can lend now
	Next    []atlas.Near
}

// mapBook is a book in a panel's list.
type mapBook struct {
	Href, Title, Author, Note string
}

// webView is one book and its nearest books, drawn round it: the nearer a
// book, the closer to the middle.
type webView struct {
	X, Y  float64
	Title string
	Nodes []node
}

// node is one of the nearest books in a web.
type node struct {
	X, Y, LX, LY float64
	Anchor       string
	Class        string
	Href         string
	Title        string
	Label        string
	Width        float64 // the line's width, by similarity
}

// webSize is how many nearest books a book's web shows.
const webSize = 15

func (s *Server) explorePage(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	ctx := r.Context()
	d, err := s.mapOf(ctx, st)
	if err != nil {
		s.fail(w, err)
		return
	}
	m := d.m
	q := r.URL.Query()
	now := time.Now().Year()
	view := exploreView{W: mapW, H: mapH,
		Question: "Where has my reading gone, and what near it haven't I read?"}
	for i := range view.Years {
		view.Years[i] = now - years + 1 + i
	}
	if m.Finished() == 0 {
		view.Title = "No finished books to map yet"
		view.Empty = "The map needs books I've finished with descriptions; recbook build and recbook embed make them."
		s.render(w, r, "explore", page{Nav: "explore", Extra: view})
		return
	}

	picked := -1
	if n, err := strconv.Atoi(q.Get("n")); err == nil && n >= 0 && n < len(m.Hoods) {
		picked = n
	}

	if id, err := strconv.ParseInt(q.Get("book"), 10, 64); err == nil {
		book, err := s.book(ctx, st, id, q.Get("from"))
		if err != nil {
			s.fail(w, err)
			return
		}
		web, free, err := s.web(ctx, st, id, book)
		if err != nil {
			s.fail(w, err)
			return
		}
		book.Mode = "explore"
		view.Book, view.Web = book, web
		view.Title = fmt.Sprintf("%s: %d of its %d nearest are free now", book.Title, free, len(web.Nodes))
		if len(web.Nodes) == 0 {
			view.Title = book.Title + " has no description to compare"
		}
		view.Question = "What reads most like it?"
		s.render(w, r, "explore", page{Nav: "explore", Extra: view})
		return
	}

	// The map.
	for _, b := range m.Books {
		dt := dot{X: b.X * mapW, Y: b.Y * mapH, R: 7, Href: "/explore?book=" + strconv.FormatInt(b.WorkID, 10),
			Title: b.Title + " · " + b.Author}
		switch {
		case b.Finished:
			dt.Class = "finished"
		case b.Available:
			dt.Class, dt.R = "free", 8
		default:
			dt.Class = "waiting"
		}
		if picked >= 0 {
			if b.Hood == picked {
				dt.Class += " picked"
			} else {
				dt.Class += " faded"
			}
		}
		view.Dots = append(view.Dots, dt)
	}
	// Finished books first, so the backlog's green sits on top.
	slices.SortStableFunc(view.Dots, func(a, b dot) int {
		return boolInt(strings.HasPrefix(a.Class, "finished")) - boolInt(strings.HasPrefix(b.Class, "finished"))
	})
	view.Labels = hoodLabels(m.Hoods, picked)

	if picked >= 0 {
		view.Hood = hoodPanel(d, picked, view.Years)
		hood := m.Hoods[picked]
		view.Question = "What have I read here, and what's next?"
		view.Title = fmt.Sprintf("%s: %s finished, %d free now", hood.Name,
			plural(int64(len(hood.Finished)), "book"), countFree(m, hood))
		s.render(w, r, "explore", page{Nav: "explore", Extra: view})
		return
	}

	view.Title, view.Sub = findings(m, now)
	for h, hood := range m.Hoods {
		row := hoodRow{Name: hood.Name, Href: "/explore?n=" + strconv.Itoa(h), Finished: len(hood.Finished),
			Free: countFree(m, hood), Bars: bars(m.Years(h, view.Years[0], now), view.Years, 100, 24)}
		if len(d.next[h]) > 0 {
			row.Next = &d.next[h][0]
		}
		view.Hoods = append(view.Hoods, row)
	}
	s.render(w, r, "explore", page{Nav: "explore", Extra: view})
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// findings answers the map's question: where my reading has gone this
// year, and what went quiet.
func findings(m *atlas.Map, now int) (title, sub string) {
	title = fmt.Sprintf("%d finished books in %d neighbourhoods", m.Finished(), len(m.Hoods))
	type count struct {
		h, this, last int
	}
	var counts []count
	for h := range m.Hoods {
		ys := m.Years(h, now-1, now)
		counts = append(counts, count{h, ys[1], ys[0]})
	}
	slices.SortStableFunc(counts, func(a, b count) int { return b.this - a.this })
	var top []string
	for _, c := range counts[:min(2, len(counts))] {
		if c.this > 0 {
			top = append(top, inSentence(m.Hoods[c.h].Name))
		}
	}
	if len(top) > 0 {
		title += "; this year went to " + strings.Join(top, " and ")
	}
	// Quiet: the neighbourhood with the most finishes last year and none
	// this year.
	quiet := -1
	for _, c := range counts {
		if c.this == 0 && c.last >= 3 && (quiet < 0 || c.last > counts[slices.IndexFunc(counts, func(x count) bool { return x.h == quiet })].last) {
			quiet = c.h
		}
	}
	if quiet >= 0 {
		last := m.Years(quiet, now-1, now)[0]
		sub = fmt.Sprintf("%s went quiet: %d finished in %d, none in %d.", m.Hoods[quiet].Name, last, now-1, now)
	}
	if m.Between > 0 {
		sub = strings.TrimSpace(sub + fmt.Sprintf(" %s between neighbourhoods.", plural(int64(m.Between), "book sits")))
	}
	return title, sub
}

// inSentence lowercases a neighbourhood's name for the middle of a
// sentence, unless it starts with a proper noun or an acronym.
func inSentence(name string) string {
	first, _, _ := strings.Cut(name, " ")
	if len(first) < 2 || strings.ToLower(first[1:]) != first[1:] || slices.Contains(properStarts, first) {
		return name
	}
	return strings.ToLower(name[:1]) + name[1:]
}

// properStarts are words a neighbourhood's name can start with that keep
// their capital.
var properStarts = []string{"World", "Latin", "Europe", "Asia", "Africa", "American", "Russia", "China", "Japan", "Shakespeare", "Christian"}

func countFree(m *atlas.Map, hood atlas.Hood) int {
	n := 0
	for _, i := range hood.Backlog {
		if m.Books[i].Available {
			n++
		}
	}
	return n
}

// Label metrics, in the map's units: a line's height, and roughly half
// a character's width at the labels' size.
const (
	lineHeight = 26
	halfChar   = 6.8
)

// hoodLabels names each neighbourhood just above its disc, or just below
// it where above would run into another disc or name, in two lines if
// the name is long, and kept inside the map. The largest choose first.
func hoodLabels(hoods []atlas.Hood, picked int) []label {
	type box struct{ x0, y0, x1, y1 float64 }
	var placed []box
	hits := func(b box) int {
		n := 0
		for _, h := range hoods {
			// The distance from the disc's middle to the box.
			cx, cy, r := h.X*mapW, h.Y*mapH, h.R*mapH
			dx := math.Max(math.Max(b.x0-cx, 0), cx-b.x1)
			dy := math.Max(math.Max(b.y0-cy, 0), cy-b.y1)
			if math.Hypot(dx, dy) < r-2 {
				n++
			}
		}
		for _, p := range placed {
			if b.x0 < p.x1 && p.x0 < b.x1 && b.y0 < p.y1 && p.y0 < b.y1 {
				n++
			}
		}
		if b.y0 < 0 || b.y1 > mapH {
			n += 10
		}
		return n
	}
	var out []label
	for h, hood := range hoods {
		lines := split(hood.Name, 22)
		widest := 0
		for _, l := range lines {
			widest = max(widest, len(l))
		}
		half := float64(widest) * halfChar
		x := math.Max(half+8, math.Min(mapW-half-8, hood.X*mapW))
		tall := float64(len(lines)) * lineHeight
		// y is the first line's baseline.
		above := (hood.Y-hood.R)*mapH - 10 - float64(len(lines)-1)*lineHeight
		below := (hood.Y+hood.R)*mapH + 8 + lineHeight - 6
		boxAt := func(y float64) box { return box{x - half, y - lineHeight + 6, x + half, y - lineHeight + 6 + tall} }
		y := above
		if a, b := hits(boxAt(above)), hits(boxAt(below)); b < a {
			y = below
		}
		placed = append(placed, boxAt(y))
		out = append(out, label{X: x, Y: y, Lines: lines, Href: "/explore?n=" + strconv.Itoa(h), Picked: h == picked})
	}
	return out
}

// split breaks a name longer than n into two lines after an "&" or a
// comma, choosing the break that leaves the shorter longest line.
func split(name string, n int) []string {
	if len(name) <= n {
		return []string{name}
	}
	best := []string{name}
	for i := range name {
		for _, sep := range []string{" & ", ", "} {
			if strings.HasPrefix(name[i:], sep) {
				lines := []string{name[:i+len(sep)-1], name[i+len(sep):]}
				if len(best) == 1 || max(len(lines[0]), len(lines[1])) < max(len(best[0]), len(best[1])) {
					best = lines
				}
			}
		}
	}
	return best
}

// bars draws a neighbourhood's finishes per year in a box w wide and h
// tall, the tallest year reaching the top.
func bars(counts []int, ys [years]int, w, h float64) []bar {
	top := 1
	for _, c := range counts {
		top = max(top, c)
	}
	slot := w / float64(len(counts))
	var out []bar
	for i, c := range counts {
		bh := h * float64(c) / float64(top)
		if c > 0 {
			bh = math.Max(bh, 2)
		}
		out = append(out, bar{X: float64(i) * slot, Y: h - bh, W: slot * 0.7, H: bh, Year: ys[i], N: c, Current: i == len(counts)-1})
	}
	return out
}

// hoodPanel is the panel for neighbourhood h.
func hoodPanel(d *mapData, h int, ys [years]int) *hoodDetail {
	m := d.m
	hood := m.Hoods[h]
	free := countFree(m, hood)
	det := &hoodDetail{
		Name: hood.Name,
		Counts: fmt.Sprintf("%s finished · %s in Libby, %d free now", plural(int64(len(hood.Finished)), "book"),
			plural(int64(len(hood.Backlog)), "backlog book"), free),
		Bars:    bars(m.Years(h, ys[0], ys[len(ys)-1]), ys, 300, 60),
		Authors: strings.Join(hood.Authors, ", "),
		Next:    d.next[h],
	}
	latest := slices.Clone(hood.Finished)
	slices.SortStableFunc(latest, func(a, b int) int { return m.Books[b].FinishedOn.Compare(m.Books[a].FinishedOn) })
	for _, i := range latest[:min(4, len(latest))] {
		b := m.Books[i]
		note := ""
		if !b.FinishedOn.IsZero() {
			note = b.FinishedOn.Format(dayFormat)
		}
		det.Latest = append(det.Latest, mapBook{Href: "/explore?book=" + strconv.FormatInt(b.WorkID, 10), Title: b.Title, Author: b.Author, Note: note})
	}
	for _, i := range hood.Backlog {
		if b := m.Books[i]; b.Available {
			det.Free = append(det.Free, mapBook{Href: "/explore?book=" + strconv.FormatInt(b.WorkID, 10), Title: b.Title, Author: b.Author})
		}
	}
	return det
}

// web draws a book's nearest books round it: the books I've finished and
// the unfinished ones the library has. The nearest sit closest to the
// middle; neighbours in rank sit apart round the circle, so their names
// don't collide. It also counts how many of them are free now.
func (s *Server) web(ctx context.Context, st *store.Store, id int64, book *bookView) (*webView, int, error) {
	cx, cy := mapW/2.0, mapH/2.0
	web := &webView{X: cx, Y: cy, Title: book.Title}
	vector, err := atlas.Vector(ctx, st, vectors.DefaultModel, id)
	if err != nil || vector == nil {
		return web, 0, err
	}
	near, err := atlas.Nearest(ctx, st, vector, atlas.NearOptions{
		Model: vectors.DefaultModel, Finished: true, Borrowable: true, Languages: s.languages,
		Exclude: []int64{id}, Limit: webSize})
	if err != nil || len(near) == 0 {
		return web, 0, err
	}
	lo, hi := near[len(near)-1].Similarity, near[0].Similarity
	n := len(near)
	step := 1
	for _, c := range []int{3, 2, 4, 5} { // a step coprime with n spreads neighbours in rank apart
		if gcd(c, n) == 1 && n > c {
			step = c
			break
		}
	}
	free := 0
	type box struct{ x0, y0, x1, y1 float64 }
	var boxes []box
	overlaps := func(b box) bool {
		for _, o := range boxes {
			if b.x0 < o.x1 && o.x0 < b.x1 && b.y0 < o.y1 && o.y0 < b.y1 {
				return true
			}
		}
		return false
	}
	for k, b := range near {
		closeness := 1.0
		if hi > lo {
			closeness = (b.Similarity - lo) / (hi - lo)
		}
		angle := 2*math.Pi*float64((k*step)%n)/float64(n) - math.Pi/2 + 0.1
		nd := node{Title: fmt.Sprintf("%s · %s (%.2f)", b.Title, b.Author, b.Similarity),
			Label: shorten(b.Title, 30), Width: 1 + 3*closeness,
			Href: "/explore?book=" + strconv.FormatInt(b.WorkID, 10) + "&from=" + book.From}
		switch {
		case b.Finished:
			nd.Class = "finished"
		case b.Available:
			nd.Class = "free"
			free++
		default:
			nd.Class = "waiting"
		}
		// Nearer books sit nearer the middle. A name that would run into
		// one already placed moves its book a little further out.
		r := 160 + (1-closeness)*230
		var lb box
		for try := 0; try < 6; try++ {
			x, y := cx+r*math.Cos(angle)*1.6, cy+r*math.Sin(angle)
			c := math.Cos(angle)
			w := float64(len([]rune(nd.Label))) * 11.5
			// Keep the name inside the drawing.
			if c > 0.25 {
				x = math.Min(x, mapW-w-24)
			} else if c < -0.25 {
				x = math.Max(x, w+24)
			}
			nd.X, nd.Y = x, y
			switch {
			case c > 0.25:
				nd.Anchor, nd.LX, nd.LY = "start", x+16, y+8
				lb = box{x + 16, y - 14, x + 16 + w, y + 10}
			case c < -0.25:
				nd.Anchor, nd.LX, nd.LY = "end", x-16, y+8
				lb = box{x - 16 - w, y - 14, x - 16, y + 10}
			default:
				nd.Anchor, nd.LX = "middle", x
				if math.Sin(angle) < 0 {
					nd.LY = y - 18
				} else {
					nd.LY = y + 34
				}
				lb = box{x - w/2, nd.LY - 22, x + w/2, nd.LY + 2}
			}
			if !overlaps(lb) {
				break
			}
			r += 34
		}
		boxes = append(boxes, lb)
		web.Nodes = append(web.Nodes, nd)
	}
	return web, free, nil
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// shorten cuts a title to at most n characters at a word, adding "…".
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndex(cut, " "); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,:;-") + "…"
}
