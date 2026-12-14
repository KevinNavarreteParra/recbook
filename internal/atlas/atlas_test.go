package atlas

import (
	"fmt"
	"math"
	"reflect"
	"testing"
)

// shelf makes a reading history in two clear groups: spy novels near one
// direction and physics books near another, with a backlog book near
// each and one between them. Each vector leans a little its own way, as
// real ones do.
func shelf() ([]Book, [][]float32, map[int64][]string) {
	var books []Book
	var vectors [][]float32
	features := map[int64][]string{}
	add := func(id int64, title string, base []float32, finished bool, feats ...string) {
		v := make([]float32, 12)
		copy(v, base)
		v[2+int(id)%10] += 0.25 // its own lean
		books = append(books, Book{WorkID: id, Title: title, Author: "A. Writer", People: []string{fmt.Sprintf("Writer %d", id%3)},
			Finished: finished, Backlog: !finished, Available: id%2 == 0})
		vectors = append(vectors, v)
		if finished {
			features[id] = feats
		}
	}
	spy := []float32{1, 0}
	physics := []float32{0, 1}
	for i := int64(1); i <= 10; i++ {
		add(i, fmt.Sprintf("Spy %d", i), spy, true, "bisac:fiction / thrillers", "bisac:fiction / thrillers / espionage")
		add(100+i, fmt.Sprintf("Physics %d", i), physics, true, "bisac:science", "bisac:science / physics")
	}
	add(50, "Spy backlog", spy, false)
	add(150, "Physics backlog", physics, false)
	add(99, "Between", []float32{0.7, 0.7}, false)
	return books, vectors, features
}

func TestBuild(t *testing.T) {
	books, vectors, features := shelf()
	m := Build(books, vectors, features)

	if len(m.Hoods) != 2 || m.Between != 0 {
		t.Fatalf("want two neighbourhoods and none between, got %d and %d", len(m.Hoods), m.Between)
	}
	names := map[string]bool{}
	for _, h := range m.Hoods {
		names[h.Name] = true
		if len(h.Finished) != 10 {
			t.Errorf("%s: want 10 finished books, got %d", h.Name, len(h.Finished))
		}
	}
	if !names["Espionage"] || !names["Physics"] {
		t.Errorf("neighbourhoods should take their narrowest common subject: %v", names)
	}

	hoodOf := func(id int64) string {
		i, ok := m.Index(id)
		if !ok {
			t.Fatalf("work %d isn't on the map", id)
		}
		if h := m.Books[i].Hood; h >= 0 {
			return m.Hoods[h].Name
		}
		return ""
	}
	if hoodOf(50) != "Espionage" || hoodOf(150) != "Physics" {
		t.Errorf("backlog books should join the neighbourhood of their nearest books: %q, %q", hoodOf(50), hoodOf(150))
	}

	for _, b := range m.Books {
		if b.X < 0 || b.X > 1 || b.Y < 0 || b.Y > 1 {
			t.Errorf("%s is off the map at (%.2f, %.2f)", b.Title, b.X, b.Y)
		}
	}
	// Each neighbourhood's books sit inside its disc, and the discs don't
	// overlap.
	for _, h := range m.Hoods {
		for _, i := range append(append([]int{}, h.Finished...), h.Backlog...) {
			b := m.Books[i]
			if d := math.Hypot((b.X-h.X)*Aspect, b.Y-h.Y); d > h.R+1e-6 {
				t.Errorf("%s sits outside %s's disc", b.Title, h.Name)
			}
		}
	}
	a, b := m.Hoods[0], m.Hoods[1]
	if math.Hypot((a.X-b.X)*Aspect, a.Y-b.Y) < a.R+b.R {
		t.Error("the neighbourhoods' discs overlap")
	}

	// The same books always draw the same map.
	again := Build(shelf())
	for i := range m.Books {
		if m.Books[i].X != again.Books[i].X || m.Books[i].Y != again.Books[i].Y {
			t.Fatal("two builds of the same books placed them differently")
		}
	}
	if !reflect.DeepEqual(m.Hoods[0].Authors, again.Hoods[0].Authors) {
		t.Error("two builds listed different authors")
	}
}

func TestBuildEmpty(t *testing.T) {
	m := Build(nil, nil, nil)
	if len(m.Hoods) != 0 || m.Finished() != 0 {
		t.Errorf("an empty shelf should give an empty map: %+v", m)
	}
}

func TestLabel(t *testing.T) {
	for feature, want := range map[string]string{
		"bisac:fiction / thrillers / espionage":                  "Espionage",
		"bisac:fiction / literary":                               "Literary fiction",
		"bisac:philosophy / political":                           "Political philosophy",
		"bisac:history / wars & conflicts / world war ii":        "World War II",
		"bisac:history / latin america / general":                "Latin America",
		"bisac:fiction / short stories (single author)":          "Short stories",
		"bisac:science / physics / general":                      "Physics",
		"bisac:political science / international relations":      "International relations",
		"bisac:biography & autobiography / historical":           "Historical biography & autobiography",
		"bisac:history / europe / former soviet republics":       "Former Soviet republics",
		"bisac:body, mind & spirit / general":                    "Body, mind & spirit",
		"bisac:social science / research":                        "Social science",
		"bisac:mathematics / probability & statistics / general": "Probability & statistics",
	} {
		if got := label(feature); got != want {
			t.Errorf("label(%q) = %q, want %q", feature, got, want)
		}
	}
}

func TestGivenFirst(t *testing.T) {
	for in, want := range map[string]string{
		"Rousseau, Jean-Jacques":               "Jean-Jacques Rousseau",
		"John le Carré":                        "John le Carré",
		"Plato":                                "Plato",
		"Martin Luther King, Jr.":              "Martin Luther King, Jr.",
		"Colonel Cole C. Kingseed USA, (Ret.)": "Colonel Cole C. Kingseed USA, (Ret.)",
		"Fitzpatrick, Sheila":                  "Sheila Fitzpatrick",
		"Ulitskaya, Lyudmila":                  "Lyudmila Ulitskaya",
	} {
		if got := givenFirst(in); got != want {
			t.Errorf("givenFirst(%q) = %q, want %q", in, got, want)
		}
	}
}
