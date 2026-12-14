// Package atlas is the map of my reading, the web app's Explore page.
// Books I've finished fall into neighbourhoods of books that read alike,
// and the backlog books the library has sit among them. The map is laid
// out in two dimensions for drawing.
//
// Everything comes from the content view's vectors (embedded
// descriptions). Each finished book is joined to its nearest finished
// books, and the neighbourhoods are the communities of that graph
// (louvain.go). A neighbourhood holding more than a quarter of the books
// is split again, because fiction otherwise collapses into one. A
// neighbourhood smaller than MinHood breaks up, and its books sit between
// neighbourhoods. A backlog book joins the neighbourhood most of its
// nearest finished books are in. The layout (layout.go) starts from the
// vectors' two principal components and lets the nearest-book links pull
// near books together. It is deterministic, so the same books always draw
// the same map.
//
// Distance on the map is only a guide. A 2D layout can't keep every
// distance (cluster sizes and the gaps between clusters mean little), so
// "very similar" comes from a book's real nearest books, never from where
// it sits.
//
// The map has a few hundred books, so it's computed when the web app
// first needs it, in well under a second, and kept until a newer database
// copy is published.
package atlas

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/textkey"
)

var (
	//go:embed books.sql
	booksSQL string
	//go:embed features.sql
	featuresSQL string
)

// Settings. Links is how many nearest books each book is joined to, for
// both the neighbourhoods and the layout. MinHood is the fewest finished
// books a neighbourhood keeps; MaxShare is the largest share of the
// finished books one may hold before it's split again.
const (
	Links    = 10
	MinHood  = 8
	MaxShare = 0.25
)

// resolution is the neighbourhoods' Louvain resolution: above 1 it finds
// more, smaller neighbourhoods.
var resolution = 2.0

// Book is one book on the map.
type Book struct {
	WorkID     int64
	Title      string
	Author     string   // as the work's credit reads
	People     []string // its authors, one name each, given names first
	X, Y       float64  // where it's drawn, each from 0 to 1, y downward
	Hood       int      // its neighbourhood, an index into Map.Hoods, or -1 if it's between them
	Finished   bool
	FinishedOn time.Time // its latest finish, if a date is known
	Backlog    bool      // owned or wanted, unfinished, and the library has it
	Available  bool      // the library can lend it now
}

// Hood is a neighbourhood: finished books that read alike.
type Hood struct {
	Name     string
	Subjects []string // the subjects that mark it out, best first
	Authors  []string // the authors I've finished most in it, most first
	Finished []int    // its finished books, indexes into Map.Books
	Backlog  []int    // the backlog books near them
	X, Y     float64  // the middle of its disc on the map, as Book.X and Book.Y
	R        float64  // its disc's radius, as a share of the map's height
	Centroid []float32
}

// Map is the map of my reading.
type Map struct {
	Books   []Book
	Hoods   []Hood // largest first
	Between int    // finished books in no neighbourhood
	byWork  map[int64]int
}

// Index returns the position of a work's book in Books.
func (m *Map) Index(workID int64) (int, bool) {
	i, ok := m.byWork[workID]
	return i, ok
}

// Finished counts the finished books on the map.
func (m *Map) Finished() int {
	n := 0
	for _, b := range m.Books {
		if b.Finished {
			n++
		}
	}
	return n
}

// Years counts a neighbourhood's finished books by the year of their
// latest finish, for each year from first to last.
func (m *Map) Years(h, first, last int) []int {
	out := make([]int, last-first+1)
	for _, i := range m.Hoods[h].Finished {
		if on := m.Books[i].FinishedOn; !on.IsZero() && on.Year() >= first && on.Year() <= last {
			out[on.Year()-first]++
		}
	}
	return out
}

// Load builds the map from the database: my books' vectors in the
// embedding model, and my finished books' subjects for naming.
func Load(ctx context.Context, st *store.Store, model string) (*Map, error) {
	rows, err := st.DB().QueryContext(ctx, booksSQL, sql.Named("model", model))
	if err != nil {
		return nil, fmt.Errorf("the map's books: %w", err)
	}
	defer rows.Close()
	var books []Book
	var vectors [][]float32
	for rows.Next() {
		var b Book
		var on sql.NullTime
		var vector any
		var people any
		if err := rows.Scan(&b.WorkID, &b.Title, &b.Author, &people, &b.Finished, &b.Backlog, &b.Available, &on, &vector); err != nil {
			return nil, err
		}
		if xs, ok := people.([]any); ok {
			for _, x := range xs {
				b.People = append(b.People, givenFirst(x.(string)))
			}
		}
		if on.Valid {
			b.FinishedOn = on.Time
		}
		v := toFloats(vector)
		if v == nil {
			continue
		}
		books = append(books, b)
		vectors = append(vectors, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	features := map[int64][]string{}
	frows, err := st.DB().QueryContext(ctx, featuresSQL)
	if err != nil {
		return nil, fmt.Errorf("the map's subjects: %w", err)
	}
	defer frows.Close()
	for frows.Next() {
		var id int64
		var f string
		if err := frows.Scan(&id, &f); err != nil {
			return nil, err
		}
		features[id] = append(features[id], f)
	}
	if err := frows.Err(); err != nil {
		return nil, err
	}
	return Build(books, vectors, features), nil
}

// Build makes the map from books, their content vectors (in the same
// order) and the subjects (genre features) of the finished ones.
func Build(books []Book, vectors [][]float32, features map[int64][]string) *Map {
	m := &Map{Books: books, byWork: map[int64]int{}}
	for i := range m.Books {
		m.byWork[m.Books[i].WorkID] = i
		m.Books[i].Hood = -1
	}
	if len(books) == 0 {
		return m
	}
	unit := make([][]float32, len(vectors))
	for i, v := range vectors {
		unit[i] = normalized(v)
	}

	var finished []int
	for i, b := range m.Books {
		if b.Finished {
			finished = append(finished, i)
		}
	}

	// Neighbourhoods: communities of the finished books' nearest-book graph.
	knn := nearest(unit, finished, finished, Links)
	g := newGraph(len(finished))
	for a, near := range knn {
		for _, n := range near {
			g.link(a, n.to, n.sim)
		}
	}
	groups := g.communities(resolution, MaxShare, MinHood)
	for _, members := range groups {
		h := Hood{}
		for _, a := range members {
			h.Finished = append(h.Finished, finished[a])
		}
		m.Hoods = append(m.Hoods, h)
	}
	slices.SortStableFunc(m.Hoods, func(a, b Hood) int { return cmp.Compare(len(b.Finished), len(a.Finished)) })
	for h := range m.Hoods {
		for _, i := range m.Hoods[h].Finished {
			m.Books[i].Hood = h
		}
		m.Hoods[h].Centroid = centroid(unit, m.Hoods[h].Finished)
	}
	for _, i := range finished {
		if m.Books[i].Hood < 0 {
			m.Between++
		}
	}

	// A backlog book joins the neighbourhood most of its nearest finished
	// books are in, if at least a third of them are.
	var others []int
	for i, b := range m.Books {
		if !b.Finished {
			others = append(others, i)
		}
	}
	for a, near := range nearest(unit, others, finished, Links) {
		votes := map[int]int{}
		for _, n := range near {
			if h := m.Books[finished[n.to]].Hood; h >= 0 {
				votes[h]++
			}
		}
		best, top := -1, 0
		for h, v := range votes {
			if v > top || (v == top && h < best) {
				best, top = h, v
			}
		}
		if top*3 >= len(near) && top > 0 {
			i := others[a]
			m.Books[i].Hood = best
			m.Hoods[best].Backlog = append(m.Hoods[best].Backlog, i)
		}
	}

	layout(m, unit)
	name(m, features)
	return m
}

// neighbour is one of a book's nearest books.
type neighbour struct {
	to  int // an index into the candidates
	sim float64
}

// nearest finds, for each book in from, its k nearest among candidates
// (indexes into unit, which holds unit vectors), leaving out itself.
func nearest(unit [][]float32, from, candidates []int, k int) [][]neighbour {
	out := make([][]neighbour, len(from))
	for a, i := range from {
		near := make([]neighbour, 0, len(candidates))
		for b, j := range candidates {
			if i == j {
				continue
			}
			near = append(near, neighbour{b, dot(unit[i], unit[j])})
		}
		slices.SortFunc(near, func(x, y neighbour) int {
			if c := cmp.Compare(y.sim, x.sim); c != 0 {
				return c
			}
			return cmp.Compare(x.to, y.to)
		})
		out[a] = near[:min(k, len(near))]
	}
	return out
}

func dot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

func normalized(v []float32) []float32 {
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	out := make([]float32, len(v))
	if n == 0 {
		return out
	}
	n = math.Sqrt(n)
	for i, x := range v {
		out[i] = float32(float64(x) / n)
	}
	return out
}

func centroid(unit [][]float32, members []int) []float32 {
	sum := make([]float32, len(unit[members[0]]))
	for _, i := range members {
		for d, x := range unit[i] {
			sum[d] += x
		}
	}
	return normalized(sum)
}

// name names each neighbourhood after the BISAC subjects that mark it
// out: those many of its books share that are much commoner among them
// than among all my finished books (share × lift). A subject gives way
// to a narrower one under it that still covers at least half as many of
// the books ("Science" to "Physics"), and a second subject from another
// branch joins the name when it marks the neighbourhood out nearly as
// well ("Drama & historical fiction"). Two neighbourhoods that would
// share a name each add their next subject. It also lists the authors
// I've finished most in each, which name it more surely than any subject.
func name(m *Map, features map[int64][]string) {
	all := map[string]int{}
	n := 0
	for _, b := range m.Books {
		if !b.Finished {
			continue
		}
		n++
		for _, f := range features[b.WorkID] {
			all[f]++
		}
	}
	names := map[string][]int{}
	for h := range m.Hoods {
		hood := &m.Hoods[h]
		var second bool
		hood.Subjects, second = subjects(m, *hood, features, all, n)
		hood.Name = fmt.Sprintf("Neighbourhood %d", h+1)
		if len(hood.Subjects) > 0 {
			hood.Name = hood.Subjects[0]
		}
		if second {
			hood.Name = join(hood.Name, hood.Subjects[1])
		}
		hood.Authors = authors(m, *hood, 3)
		names[hood.Name] = append(names[hood.Name], h)
	}
	for _, hs := range names {
		if len(hs) < 2 {
			continue
		}
		for _, h := range hs {
			for _, l := range m.Hoods[h].Subjects[1:] {
				if !strings.Contains(strings.ToLower(m.Hoods[h].Name), strings.ToLower(l)) {
					m.Hoods[h].Name = join(m.Hoods[h].Name, l)
					break
				}
			}
		}
	}
}

// join adds a second subject to a name: "Drama & historical fiction", or
// with a comma when either already has an "&" ("Wars & conflicts, Asia").
func join(a, b string) string {
	if strings.Contains(a, "&") || strings.Contains(b, "&") {
		return a + ", " + lower(b)
	}
	return a + " & " + lower(b)
}

// subjects ranks the labels of the BISAC subjects that mark a
// neighbourhood out, best first, and says whether the second is strong
// enough to join the name.
func subjects(m *Map, hood Hood, features map[int64][]string, all map[string]int, n int) ([]string, bool) {
	count := map[string]int{}
	for _, i := range hood.Finished {
		for _, f := range features[m.Books[i].WorkID] {
			if strings.HasPrefix(f, "bisac:") {
				count[f]++
			}
		}
	}
	size := float64(len(hood.Finished))
	type scored struct {
		feature string
		share   float64
		score   float64
	}
	var cands []scored
	for f, k := range count {
		share := float64(k) / size
		if k < 3 || share < 0.15 {
			continue
		}
		lift := share / (float64(all[f]) / float64(n))
		cands = append(cands, scored{f, share, share * lift})
	}
	slices.SortFunc(cands, func(a, b scored) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return cmp.Compare(a.feature, b.feature)
	})
	// narrowest steps a subject down to the narrowest one under it that
	// still covers half as many books, never into a part too vague to
	// name anything ("General", "Movements").
	narrowest := func(c scored) scored {
		for {
			var next scored
			for _, d := range cands {
				child, ok := strings.CutPrefix(d.feature, c.feature+" / ")
				if ok && !strings.Contains(child, " / ") && !vague[child] && d.share >= c.share/2 && d.share > next.share {
					next = d
				}
			}
			if next.feature == "" {
				return c
			}
			c = next
		}
	}
	related := func(a, b string) bool {
		return a == b || strings.HasPrefix(a, b+" / ") || strings.HasPrefix(b, a+" / ")
	}
	var out, chosen []string
	second := false
	seen := map[string]bool{}
	for _, c := range cands {
		if slices.ContainsFunc(chosen, func(f string) bool { return related(f, c.feature) }) {
			continue
		}
		c = narrowest(c)
		l := label(c.feature)
		if l == "" || seen[strings.ToLower(l)] {
			continue
		}
		seen[strings.ToLower(l)] = true
		if len(out) == 1 && c.score >= 0.6*cands[0].score {
			second = true
		}
		out = append(out, l)
		chosen = append(chosen, c.feature)
	}
	return out, second
}

// authors lists the authors with the most finished books in a
// neighbourhood, at most k, most first. Two spellings of one person
// ("Dostoevsky", "Dostoyevsky") count as one, under the commoner.
func authors(m *Map, hood Hood, k int) []string {
	count := map[string]int{}
	for _, i := range hood.Finished {
		for _, a := range m.Books[i].People {
			count[a]++
		}
	}
	byCount := func(c map[string]int) []string {
		names := make([]string, 0, len(c))
		for a := range c {
			names = append(names, a)
		}
		slices.SortFunc(names, func(a, b string) int {
			if d := cmp.Compare(c[b], c[a]); d != 0 {
				return d
			}
			return cmp.Compare(a, b)
		})
		return names
	}
	merged := map[string]int{}
	var keys []string // the person key of each name in merged
	var kept []string
	for _, a := range byCount(count) {
		key := textkey.Person(a)
		j := slices.IndexFunc(keys, func(k string) bool { return k == key || textkey.LikelySamePerson(k, key) })
		if j >= 0 && key != "" {
			merged[kept[j]] += count[a]
			continue
		}
		merged[a] = count[a]
		keys = append(keys, key)
		kept = append(kept, a)
	}
	names := byCount(merged)
	return names[:min(k, len(names))]
}

// lower lowercases a label's first letter, for the middle of a name,
// unless it's a proper noun ("Asia").
func lower(l string) string {
	first, _, _ := strings.Cut(l, " ")
	if l == "" || proper[strings.ToLower(first)] {
		return l
	}
	return strings.ToLower(l[:1]) + l[1:]
}

// sentence writes a lowercased subject in sentence case, capitalizing
// proper nouns and Roman numerals ("World War II", "Latin America").
func sentence(s string) string {
	words := strings.Split(s, " ")
	for i, w := range words {
		switch {
		case roman[w]:
			words[i] = strings.ToUpper(w)
		case proper[w] || i == 0:
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// proper lists words in BISAC subjects that keep their capital.
var proper = map[string]bool{"africa": true, "african": true, "america": true, "american": true, "americas": true,
	"asia": true, "asian": true, "europe": true, "european": true, "latin": true, "russia": true, "russian": true,
	"soviet": true, "union": false, "china": true, "chinese": true, "japan": true, "japanese": true, "world": true,
	"war": true, "united": true, "states": true, "kingdom": true, "middle": true, "east": true, "christian": true,
	"christianity": true, "islam": true, "judaism": true, "jewish": true, "holocaust": true, "shakespeare": true,
	"english": true, "british": true, "french": true, "german": true, "germany": true, "france": true,
	"italy": true, "greek": true, "roman": true, "civil": true, "revolutionary": true, "cold": true}

// suffix lists what can follow a name after a comma.
var suffix = map[string]bool{"jr": true, "sr": true, "phd": true, "md": true, "ii": true, "iii": true, "esq": true}

// roman lists Roman numerals that appear in subjects ("World War II").
var roman = map[string]bool{"i": true, "ii": true, "iii": true}

// givenFirst writes a name credited as "Last, First" given names first:
// a shelf's "Rousseau, Jean-Jacques" is "Jean-Jacques Rousseau".
func givenFirst(name string) string {
	last, first, ok := strings.Cut(name, ", ")
	if !ok || strings.ContainsAny(first, ",()") || strings.TrimSpace(first) == "" ||
		len(strings.Fields(last)) > 2 || suffix[strings.ToLower(strings.Trim(first, ". "))] {
		return name // not "Last, First": "Colonel Cole C. Kingseed USA, (Ret.)", "Martin Luther King, Jr."
	}
	return strings.TrimSpace(first) + " " + strings.TrimSpace(last)
}

// label is how a BISAC subject reads in a neighbourhood's name: by its
// narrowest part ("fiction / thrillers / espionage" is "Espionage"), in
// sentence case. A part too vague to stand alone ("general") gives way to
// the one above it, and an adjective ("literary", "political") takes the
// noun above it ("Literary fiction", "Political philosophy"). A note in
// brackets is dropped.
func label(feature string) string {
	_, rest, _ := strings.Cut(feature, ":")
	parts := strings.Split(rest, " / ")
	for len(parts) > 1 && vague[parts[len(parts)-1]] {
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if i := strings.Index(last, " ("); i > 0 {
		last = last[:i]
	}
	if last == "" {
		return ""
	}
	if len(parts) > 1 && adjective[last] {
		last += " " + parts[len(parts)-2]
	}
	return sentence(last)
}

// vague lists BISAC parts too vague to name a neighbourhood alone.
var vague = map[string]bool{"general": true, "movements": true, "history & surveys": true, "research": true,
	"essays": true, "reference": true, "criticism": true, "history & theory": true, "modern": true,
	"contemporary": true, "social": true, "special topics": true, "other": true, "personal memoirs": true,
	"memoirs": true, "rich & famous": true, "historical": false}

// adjective lists BISAC parts that need the noun above them.
var adjective = map[string]bool{"literary": true, "historical": true, "political": true, "psychological": true,
	"dystopian": true, "humorous": true, "absurdist": true, "epic": true, "applied": true, "comparative": true,
	"visionary & metaphysical": true, "technological": true, "legal": true, "medical": true, "military": true}

// toFloats converts a FLOAT[] as the DuckDB driver returns it, or nil if
// it isn't one (a NULL).
func toFloats(list any) []float32 {
	xs, ok := list.([]any)
	if !ok {
		return nil
	}
	out := make([]float32, len(xs))
	for i, x := range xs {
		out[i] = x.(float32)
	}
	return out
}
