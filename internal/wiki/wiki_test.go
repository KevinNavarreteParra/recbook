package wiki

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/contract"
	"github.com/KevinNavarreteParra/recbook/internal/library"
	"github.com/KevinNavarreteParra/recbook/internal/resolve"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

var karamazov = `The Brothers Karamazov is the last novel by Russian author Fyodor Dostoevsky. ` + filler + `

== Background ==
Dostoevsky spent nearly two years writing it.

== Plot ==
Fyodor Pavlovich Karamazov, a wealthy and dissolute landowner, has neglected all three of his sons. ` + filler + `

=== Book One ===
Dmitri returns to press a claim on his late mother's inheritance. ` + filler + `

== Themes ==
Faith and doubt.
`

var ethics = `Ethics is a philosophical treatise by Baruch Spinoza. ` + filler + `

== Summary ==
The work opens with definitions and axioms about God, from which propositions follow. ` + filler + `

=== Part I: Of God ===
God is the one substance. ` + filler + `

== Reception ==
Widely read.
`

// filler pads a paragraph past MinChars.
var filler = strings.Repeat("It goes on at some length about what happens next and why it matters. ", 5)

func TestChoose(t *testing.T) {
	kind, text := Choose(karamazov)
	if kind != KindPlot {
		t.Fatalf("kind %q, want plot", kind)
	}
	if !strings.HasPrefix(text, "Fyodor Pavlovich Karamazov") || !strings.Contains(text, "Dmitri returns") {
		t.Errorf("the plot section, with its subsections, should be chosen: %q", text[:80])
	}
	if strings.Contains(text, "==") || strings.Contains(text, "Faith and doubt") || strings.Contains(text, "two years") {
		t.Errorf("headings and other sections should be left out: %q", text)
	}

	if kind, text := Choose(ethics); kind != KindOverview || !strings.HasPrefix(text, "The work opens") {
		t.Errorf("an article with no plot should give its summary: %q %q", kind, text[:40])
	}

	lead := "A Book is a book by someone. " + filler + "\n\n== Reception ==\nWidely read.\n"
	if kind, text := Choose(lead); kind != KindLead || !strings.HasPrefix(text, "A Book is") {
		t.Errorf("an article with neither should give its introduction: %q %q", kind, text)
	}

	stub := "A Book is a book.\n\n== Plot ==\nSee the film.\n"
	if kind, _ := Choose(stub); kind != "" {
		t.Errorf("an article with nothing long enough should give nothing, got %q", kind)
	}

	short := "Intro. " + filler + "\n\n== Plot ==\nToo short to say much.\n\n== Synopsis ==\n" + filler + "\n"
	if kind, text := Choose(short); kind != KindPlot || !strings.HasPrefix(text, "It goes on") {
		t.Errorf("a plot section too short should give way to the next: %q %q", kind, text[:20])
	}
}

func TestCut(t *testing.T) {
	long := strings.Repeat("A sentence that ends here. ", MaxChars/10)
	got := cut(long)
	if len(got) > MaxChars || !strings.HasSuffix(got, "ends here.") {
		t.Errorf("a long text should be cut at a sentence's end within MaxChars: %d chars ending %q", len(got), got[len(got)-20:])
	}
	if s := "Short."; cut(s) != s {
		t.Errorf("a short text should be kept whole")
	}
}

func TestPlainText(t *testing.T) {
	wikitext := "{{Short description|1880 novel by Fyodor Dostoevsky}}\n" +
		"{{Infobox book\n| name = The Brothers Karamazov\n| author = [[Fyodor Dostoevsky]]\n}}\n" +
		"'''The Brothers Karamazov''' ({{lang-ru|Братья Карамазовы}}) is the last novel by [[Russia]]n author " +
		"[[Fyodor Dostoevsky|Dostoevsky]].<ref name=\"a/b\">{{cite book|title=X}}</ref> It was published in " +
		"''[[The Russian Messenger]]''.<ref>Smith 2001.</ref><ref name=\"c\" />\n" +
		"[[File:Karamazov.jpg|thumb|A [[cover]] of the first edition]]\n" +
		"<!-- a comment -->\n\n" +
		"== Plot ==\n" +
		"{| class=\"wikitable\"\n| a cell\n|}\n" +
		":{| class=\"wikitable\"\n| an indented table's cell\n|}\n" +
		"* Fyodor Pavlovich, a {{nowrap|landowner}}, has three sons{{sfn|Frank|2010|p=5}}.\n" +
		"See [https://example.org the site].\n\n" +
		"== References ==\n{{reflist}}\n[[Category:1880 novels]]"
	got := PlainText(wikitext)
	want := "The Brothers Karamazov is the last novel by Russian author Dostoevsky. It was published in The Russian Messenger.\n" +
		"== Plot ==\n" +
		"Fyodor Pavlovich, a landowner, has three sons.\n" +
		"See the site.\n" +
		"== References =="
	if got != want {
		t.Errorf("PlainText:\n%s\nwant:\n%s", got, want)
	}
}

func TestTitleKeys(t *testing.T) {
	for _, c := range []struct{ title, whole, main string }{
		{"The Brothers Karamazov", "brothers karamazov", ""},
		{"Ethics (Spinoza book)", "ethics", ""},
		{"Ethics: Demonstrated in Geometrical Order", "ethics demonstrated in geometrical order", "ethics"},
		{"The Hobbit, or There and Back Again", "hobbit or there and back again", "hobbit"},
	} {
		whole, main := titleKeys(c.title)
		if whole != c.whole || main != c.main {
			t.Errorf("titleKeys(%q) = %q, %q; want %q, %q", c.title, whole, main, c.whole, c.main)
		}
	}
}

func TestIndexMatch(t *testing.T) {
	idx := newIndex([]Book{
		{Item: "Q183157", Article: "The Brothers Karamazov", Titles: []string{"The Brothers Karamazov", "The Karamazov Brothers"},
			Authors: []string{"Fyodor Dostoyevsky"}},
		{Item: "Q208460", Article: "Nineteen Eighty-Four", Titles: []string{"Nineteen Eighty-Four", "1984"},
			Authors: []string{"George Orwell", "Eric Arthur Blair"}},
		{Item: "Q856734", Article: "Ethics (Spinoza book)", Titles: []string{"Ethics"}, Authors: []string{"Baruch Spinoza"}},
		{Item: "Q48731", Article: "Beowulf", Titles: []string{"Beowulf"}, Authors: []string{"anonymous"}},
		{Item: "Q1", Article: "Chip War", Titles: []string{"Chip War: The Fight for the World's Most Critical Technology"},
			Authors: []string{"Chris Miller"}},
		{Item: "Q2", Article: "Star Wars: Thrawn", Titles: []string{"Star Wars: Thrawn"}, Authors: []string{"Timothy Zahn"}},
	})
	for _, c := range []struct {
		title, author string
		item          string
		strength      int
	}{
		{"The Brothers Karamazov", "Fyodor Dostoevsky", "Q183157", byTitle},                     // a spelling apart
		{"The Karamazov Brothers (Unabridged)", "Dostoevsky, Fyodor", "Q183157", byTitle},       // an alias
		{"1984", "George Orwell", "Q208460", byTitle},                                           // an alias
		{"Ethics: Demonstrated in Geometrical Order", "Aristotle", "", 0},                       // another author
		{"Ethics: Demonstrated in Geometrical Order", "Baruch Spinoza", "Q856734", byMainTitle}, // the book has no subtitle
		{"Beowulf", "Seamus Heaney", "Q48731", byTitle},                                         // anonymous: the translator is credited
		{"Chip War", "Chris Miller", "Q1", byMainTitle},                                         // the record has no subtitle
		{"Star Wars: Thrawn: Alliances", "Timothy Zahn", "", 0},                                 // main titles alone don't match
		{"The Brothers Karamazov", "Someone Else", "", 0},                                       // another author
	} {
		b, strength := idx.match(c.title, c.author)
		item := ""
		if b != nil {
			item = b.Item
		}
		if item != c.item || strength != c.strength {
			t.Errorf("match(%q, %q) = %q, %d; want %q, %d", c.title, c.author, item, strength, c.item, c.strength)
		}
	}
}

// TestFetch runs the whole pipeline against fake services: list the
// books, match a work to one, fetch its article and choose its text.
func TestFetch(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	shelf := &contract.Shelf{Items: []contract.ShelfItem{{
		ID: "1", Title: "The Brothers Karamazov", Authors: []string{"Fyodor Dostoevsky"},
		Format: contract.Audiobook, Refs: map[string]string{}, Description: "A novel.",
	}}}
	if err := st.ReplaceShelf(ctx, "readinglist", "test", shelf); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve.Run(ctx, st, resolve.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := library.Build(ctx, st, nil); err != nil {
		t.Fatal(err)
	}

	sparql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		var rows []map[string]map[string]string
		lit := func(v string) map[string]string { return map[string]string{"type": "literal", "value": v} }
		uri := func(v string) map[string]string { return map[string]string{"type": "uri", "value": v} }
		switch {
		case strings.Contains(q, "MIN(YEAR"):
			rows = append(rows, map[string]map[string]string{
				"item":    uri("http://www.wikidata.org/entity/Q183157"),
				"article": uri("https://en.wikipedia.org/wiki/The_Brothers_Karamazov"),
				"title":   lit("The Brothers Karamazov"), "year": lit("1878"),
			})
		case strings.Contains(q, "?author rdfs:label"):
			rows = append(rows, map[string]map[string]string{
				"item": uri("http://www.wikidata.org/entity/Q183157"), "name": lit("Fyodor Dostoyevsky"),
			})
		}
		json.NewEncoder(w).Encode(map[string]any{"results": map[string]any{"bindings": rows}})
	}))
	defer sparql.Close()
	wikipedia := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("titles") != "The Brothers Karamazov" {
			t.Errorf("asked for %q", r.Form.Get("titles"))
		}
		json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": []any{
			map[string]any{"title": "The Brothers Karamazov", "revisions": []any{
				map[string]any{"revid": 42, "slots": map[string]any{"main": map[string]any{"content": karamazov}}},
			}},
		}}})
	}))
	defer wikipedia.Close()

	n, err := FetchBooks(ctx, st, &Wikidata{HTTP: sparql.Client(), Endpoint: sparql.URL})
	if err != nil || n != 1 {
		t.Fatalf("FetchBooks = %d, %v", n, err)
	}
	if due, err := BooksDue(ctx, st, time.Hour); err != nil || due {
		t.Errorf("a list just fetched shouldn't be due: %v, %v", due, err)
	}
	m, err := Match(ctx, st)
	if err != nil || m.Works != 1 {
		t.Fatalf("Match = %+v, %v", m, err)
	}
	rep, err := FetchArticles(ctx, st, &Wikipedia{HTTP: wikipedia.Client(), Endpoint: wikipedia.URL}, FetchOptions{})
	if err != nil || rep.Fetched != 1 || rep.Works != 1 || rep.ByKind[KindPlot] != 1 {
		t.Fatalf("FetchArticles = %+v, %v", rep, err)
	}
	var text string
	var year sql.NullInt64
	if err := st.DB().QueryRow(`SELECT text, first_year FROM work_plot`).Scan(&text, &year); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, "The Brothers Karamazov. Fyodor Pavlovich") || year.Int64 != 1878 {
		t.Errorf("work_plot has %q from %v", text[:50], year)
	}

	// Asked again, it has nothing to fetch.
	again, err := FetchArticles(ctx, st, &Wikipedia{HTTP: wikipedia.Client(), Endpoint: "http://127.0.0.1:1"}, FetchOptions{})
	if err != nil || again.Wanted != 0 || again.Works != 1 {
		t.Errorf("a second run should fetch nothing and keep the text: %+v, %v", again, err)
	}
}
