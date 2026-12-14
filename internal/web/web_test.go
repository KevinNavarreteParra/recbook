package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/authors"
	"github.com/KevinNavarreteParra/recbook/internal/contract"
	"github.com/KevinNavarreteParra/recbook/internal/demo"
	"github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/library"
	"github.com/KevinNavarreteParra/recbook/internal/recommend"
	"github.com/KevinNavarreteParra/recbook/internal/resolve"
	"github.com/KevinNavarreteParra/recbook/internal/search"
	"github.com/KevinNavarreteParra/recbook/internal/signals"
	"github.com/KevinNavarreteParra/recbook/internal/sources/jsonl"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

// flatEmbedder gives every text the same vector, which is enough to
// exercise the recommendation page.
type flatEmbedder struct{}

func (flatEmbedder) Embed(_ context.Context, _ string, inputs []string) ([][]float32, error) {
	out := make([][]float32, len(inputs))
	for i := range out {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

// app builds the demo into a database, publishes it, and serves it.
func app(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "live.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := demo.Load(ctx, st); err != nil {
		t.Fatal(err)
	}
	titles, avail := demo.Catalog()
	for i := range titles {
		titles[i].Description = "A story about " + titles[i].Title + "."
	}
	// A hostile title, to check that everything is escaped, and a le Carré
	// in Spanish, which the app (set to English) never shows.
	titles = append(titles, contract.CatalogTitle{ID: "666", Title: `<script>alert(1)</script> Spy Story`, Language: "en",
		Format: contract.Audiobook, Creators: []contract.Creator{{Name: "Mallory", Role: contract.Author}}},
		contract.CatalogTitle{ID: "667", Title: "El topo", Language: "es", Description: "A story about El topo.",
			Format: contract.Audiobook, Creators: []contract.Creator{{Name: "John le Carré", Role: contract.Author}}})
	avail = append(avail, contract.Availability{TitleID: "666", Available: true, CopiesOwned: 1, CopiesAvailable: 1},
		contract.Availability{TitleID: "667", Available: true, CopiesOwned: 1, CopiesAvailable: 1})
	if err := st.SaveCatalog(ctx, demo.Library, titles, avail, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve.Run(ctx, st, resolve.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []func(context.Context, *store.Store) error{
		func(ctx context.Context, st *store.Store) error { return signals.Run(ctx, st, signals.Options{}) },
		func(ctx context.Context, st *store.Store) error { return library.Build(ctx, st, []string{"en"}) },
		recommend.BuildGenre, search.Build,
	} {
		if err := step(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := embed.Run(ctx, st, flatEmbedder{}, embed.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := authors.Build(ctx, st); err != nil {
		t.Fatal(err)
	}
	if err := recommend.BuildForYou(ctx, st, []string{"en"}); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(dir, "serve.duckdb")
	if err := st.Snapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}

	trackerPath := filepath.Join(dir, "tracker.jsonl")
	srv, err := New(ctx, snapshot, trackerPath, filepath.Join(dir, "inbox"), []string{"en"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, trackerPath
}

func get(t *testing.T, ts *httptest.Server, path string, headers ...string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s\n%s", path, resp.Status, body)
	}
	return string(body)
}

func post(t *testing.T, ts *httptest.Server, path string, form url.Values, fromApp bool) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if fromApp {
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("HX-Request", "true")
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestPages(t *testing.T) {
	ts, _ := app(t)

	home := get(t, ts, "/")
	if !strings.Contains(home, "From my backlog · ") || !strings.Contains(home, "The Brothers Karamazov") {
		t.Errorf("the landing page should show the backlog available now:\n%s", home)
	}

	page := get(t, ts, "/search?q=carre")
	if !strings.Contains(page, "<html") || !strings.Contains(page, "Smiley") {
		t.Errorf("a direct search should render the whole page with results")
	}
	if strings.Contains(page, "El topo") {
		t.Errorf("search should show only recordings in my languages:\n%s", page)
	}
	partial := get(t, ts, "/search?q=carre", "HX-Request", "true", "HX-Target", "results")
	if strings.Contains(partial, "<html") || !strings.Contains(partial, "Smiley") {
		t.Errorf("an htmx search should render only the results")
	}

	hostile := get(t, ts, "/search?q=spy+story")
	if strings.Contains(hostile, "<script>alert") || !strings.Contains(hostile, "&lt;script&gt;") {
		t.Error("catalog text must be HTML-escaped")
	}

	for _, path := range []string{"/recommend", "/backlog", "/history", "/listened", "/static/htmx.min.js", "/seeds?q=tinker",
		"/search", "/foryou", "/explore"} {
		get(t, ts, path)
	}
	if opts := get(t, ts, "/seeds?q=tinker"); !strings.Contains(opts, "on my shelf") {
		t.Errorf("seed suggestions should come from my shelf first:\n%s", opts)
	}

	// Every list can be filtered by tone and mood, keeping the choice. No
	// book here has been tagged, so a filter keeps nothing.
	for _, path := range []string{"/search?q=carre&", "/foryou?", "/backlog?", "/recommend?"} {
		filtered := get(t, ts, path+"tone=slow&mood=cozy")
		if !strings.Contains(filtered, `<option value="slow" selected>`) || !strings.Contains(filtered, `<option value="cozy" selected>`) {
			t.Errorf("%s should keep the tone and mood chosen:\n%s", path, filtered)
		}
		if strings.Contains(filtered, "Smiley") {
			t.Errorf("%s: untagged books should be filtered out", path)
		}
	}
}

func TestRecommendPage(t *testing.T) {
	ts, _ := app(t)
	opts := get(t, ts, "/seeds?q=tinker+tailor")
	i := strings.Index(opts, "/seed-chip?id=")
	if i < 0 {
		t.Fatalf("no seed option:\n%s", opts)
	}
	id := strings.TrimSpace(strings.Split(opts[i+len("/seed-chip?id="):], `"`)[0])
	page := get(t, ts, "/similar?seed="+id)
	if !strings.Contains(page, "like Tinker Tailor Soldier Spy") || !strings.Contains(page, `name="seed" value="`+id+`"`) {
		t.Errorf("recommendations should say why, and keep the seed chosen:\n%s", page)
	}
	// No book here has a Wikipedia text, so classics mode finds nothing,
	// and says why.
	page = get(t, ts, "/similar?seed="+id+"&classics=1&before=1900")
	if !strings.Contains(page, `name="classics" value="1" checked`) || !strings.Contains(page, `<option value="1900" selected>`) ||
		!strings.Contains(page, "recbook wiki") {
		t.Errorf("classics mode should stay chosen, and say why it found nothing:\n%s", page)
	}
}

func TestForYouPage(t *testing.T) {
	ts, _ := app(t)
	page := get(t, ts, "/foryou")
	if !strings.Contains(page, "From the ") || !strings.Contains(page, `<span class="why">like `) {
		t.Errorf("the for-you page should list recommendations, saying why, and what it's from:\n%s", page)
	}
	if strings.Contains(page, "El topo") || strings.Contains(page, ">Tinker Tailor Soldier Spy<") {
		t.Errorf("for you should show only unread recordings in my languages:\n%s", page)
	}
	partial := get(t, ts, "/foryou?now=1", "HX-Request", "true", "HX-Target", "results")
	if strings.Contains(partial, "<html") || strings.Contains(partial, "~") {
		t.Errorf("an htmx request should render only results, and now=1 only books available now:\n%s", partial)
	}
}

func TestAuthorPage(t *testing.T) {
	ts, _ := app(t)
	panel := get(t, ts, "/book/"+bookID(t, get(t, ts, "/search?q=smiley")))
	if !strings.Contains(panel, `href="/author?name=John%20le%20Carr%c3%a9"`) {
		t.Errorf("a book's panel should link its author:\n%s", panel)
	}
	page := get(t, ts, "/author?name=John+Le+Carre") // any spelling
	if !strings.Contains(page, "More by John le Carré") || !strings.Contains(page, "Smiley") ||
		strings.Contains(page, "Tinker Tailor") || !strings.Contains(page, "Similar authors") {
		t.Errorf("the author page should list his unfinished books:\n%s", page)
	}
	if strings.Contains(page, "El topo") {
		t.Errorf("the author page should show only recordings in my languages:\n%s", page)
	}

	resp, err := ts.Client().Get(ts.URL + "/author?name=nobody+at+all")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown author: %s", resp.Status)
	}
}

// bookID is the work id of the first book a page lists.
func bookID(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `href="/book/`)
	if i < 0 {
		t.Fatalf("the page lists no book:\n%s", page)
	}
	rest := page[i+len(`href="/book/`):]
	return rest[:strings.IndexAny(rest, `"?`)]
}

func TestTonight(t *testing.T) {
	ts, _ := app(t)
	page := get(t, ts, "/")
	// The demo's latest finish is Tinker Tailor Soldier Spy.
	if !strings.Contains(page, `selected>Tinker Tailor Soldier Spy</option>`) {
		t.Errorf("Tonight should start from the book I finished last:\n%s", page)
	}
	if !strings.Contains(page, "of the 7 backlog books Libby has are free now") {
		t.Errorf("Tonight should count the backlog Libby has:\n%s", page)
	}
	if strings.Contains(page, "~") {
		t.Errorf("by default Tonight lists only what I can borrow now:\n%s", page)
	}
	if !strings.Contains(page, `<option value="now" selected`) && !strings.Contains(page, `<option value="" selected>now</option>`) {
		t.Errorf("the sentence should show its choices:\n%s", page)
	}

	whenever := get(t, ts, "/?when=any&len=long")
	if !strings.Contains(whenever, `<option value="any" selected>whenever</option>`) ||
		!strings.Contains(whenever, `<option value="long" selected>over 12 hours</option>`) {
		t.Errorf("the sentence should keep the choices made:\n%s", whenever)
	}
	if strings.Contains(whenever, "The Da Vinci Code") { // it runs 10 hours
		t.Errorf("a length choice should filter both lists:\n%s", whenever)
	}

	// Like another book, picked from the list.
	id := bookID(t, get(t, ts, "/search?q=hunt+for+red+october&read=1"))
	other := get(t, ts, "/?like="+id)
	if !strings.Contains(other, `selected>The Hunt for Red October</option>`) {
		t.Errorf("Tonight should be like the book picked:\n%s", other)
	}
}

func TestBookPanel(t *testing.T) {
	ts, _ := app(t)
	id := bookID(t, get(t, ts, "/search?q=smiley"))
	from := bookID(t, get(t, ts, "/search?q=tinker+tailor&read=1"))

	page := get(t, ts, "/book/"+id+"?from="+from)
	for _, want := range []string{"<html", "Smiley", "Borrow in Libby", "Listening", "Nearest books", "Tinker Tailor Soldier Spy</a> ›"} {
		if !strings.Contains(page, want) {
			t.Errorf("a book's page should show %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, `class="close"`) {
		t.Error("a book's own page has nothing to close")
	}
	if !strings.Contains(page, "finished 1 other by John le Carré") || !strings.Contains(page, "reads most like") {
		t.Errorf("a book's panel should say why it might suit me:\n%s", page)
	}

	panel := get(t, ts, "/book/"+id, "HX-Request", "true")
	if strings.Contains(panel, "<html") || !strings.Contains(panel, `class="close"`) || !strings.Contains(panel, `hx-target="#book"`) {
		t.Errorf("an htmx request should get the panel alone, its links opening in the aside:\n%s", panel)
	}

	resp, err := ts.Client().Get(ts.URL + "/book/999999")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown book: %s", resp.Status)
	}
}

func TestExplore(t *testing.T) {
	ts, _ := app(t)
	page := get(t, ts, "/explore")
	if !strings.Contains(page, `<svg class="map"`) || !strings.Contains(page, "finished books in") {
		t.Errorf("Explore should draw the map and say what it shows:\n%s", page)
	}
	id := bookID(t, get(t, ts, "/search?q=smiley"))
	web := get(t, ts, "/explore?book="+id)
	if !strings.Contains(web, `<svg class="web"`) || !strings.Contains(web, "nearest are free now") ||
		!strings.Contains(web, `href="/explore?book=`) {
		t.Errorf("a book on Explore should draw its nearest books, each leading on:\n%s", web)
	}
	if strings.Contains(web, "El topo") {
		t.Errorf("Explore should show only recordings in my languages:\n%s", web)
	}
	get(t, ts, "/explore?n=0") // no neighbourhoods in so small a shelf: the whole map
}

func TestTracker(t *testing.T) {
	ts, trackerPath := app(t)
	form := url.Values{"title_id": {"9011"}, "kind": {"finished"}}

	if code, _ := post(t, ts, "/mark", form, false); code != http.StatusForbidden {
		t.Errorf("a POST not sent by the app should be refused, got %d", code)
	}

	code, body := post(t, ts, "/mark", form, true)
	if code != http.StatusOK || !strings.Contains(body, "finished") || !strings.Contains(body, "undo") {
		t.Fatalf("mark: %d\n%s", code, body)
	}
	if got := get(t, ts, "/history"); !strings.Contains(got, `name="from" value="history"`) {
		t.Error("the history page should list the mark, with undo")
	}

	// The tracker file is a valid shelf in the contract's format.
	f, err := os.Open(trackerPath)
	if err != nil {
		t.Fatal(err)
	}
	shelf, err := jsonl.Read(f)
	f.Close()
	if err != nil || shelf.Validate() != nil || len(shelf.Events) != 1 || shelf.Items[0].Refs[contract.RefOverDrive] != "9011" {
		t.Fatalf("tracker file: %+v, %v", shelf, err)
	}

	if code, body := post(t, ts, "/undo", url.Values{"title_id": {"9011"}}, true); code != http.StatusOK || !strings.Contains(body, "want") {
		t.Errorf("undo should bring the buttons back: %d\n%s", code, body)
	}
	if code, _ := post(t, ts, "/mark", url.Values{"title_id": {"9011"}, "kind": {"loved"}}, true); code != http.StatusBadRequest {
		t.Errorf("an unknown mark should be refused, got %d", code)
	}
}

func TestHistory(t *testing.T) {
	ts, _ := app(t)
	got := get(t, ts, "/history")
	// The demo's reading app finished it on 2022-03-10; it's titled as the
	// catalog titles its work.
	if !strings.Contains(got, "2022-03-10") || !strings.Contains(got, "Tinker Tailor Soldier Spy") {
		t.Errorf("the history page should list the reading app's finishes:\n%s", got)
	}
	if !strings.Contains(got, "From reading_app (loaded ") {
		t.Errorf("the history page should say where its rows come from:\n%s", got)
	}
	if strings.Contains(got, `value="history"`) {
		t.Error("only marks made here can be undone")
	}
}

func TestUpload(t *testing.T) {
	ts, trackerPath := app(t)
	saved := filepath.Join(filepath.Dir(trackerPath), "inbox", "readinglist")
	export := "Reading List ID,Google Books ID,ISBN-13,Title,Subtitle,Authors,Page Count," +
		"Publication Date,Description,Subjects,Language Code,Started Reading,Finished Reading,Did Not Finish\n" +
		"B1,,,Smiley's People,,\"le Carré, John\",,,,,en,2026-11-01,2026-11-20,\n"
	upload := func(path, body string, marked bool) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		if marked {
			req.Header.Set(uploadHeader, "test")
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		reply, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(reply)
	}

	if code, _ := upload("/inbox/readinglist", export, false); code != http.StatusForbidden {
		t.Errorf("an upload without its header should be refused, got %d", code)
	}
	if code, reply := upload("/inbox/readinglist", export, true); code != http.StatusOK || !strings.Contains(reply, "1 items, 2 events") {
		t.Fatalf("upload: %d %s", code, reply)
	}
	if got, err := os.ReadFile(saved); err != nil || string(got) != export {
		t.Fatalf("the export should be saved to the inbox as sent: %q, %v", got, err)
	}

	// Anything that isn't an export is refused, and the last one stays.
	if code, reply := upload("/inbox/readinglist", "title,author\nDune,Frank Herbert\n", true); code != http.StatusBadRequest ||
		!strings.Contains(reply, "missing columns") {
		t.Errorf("a file that isn't an export should be refused: %d %s", code, reply)
	}
	if got, _ := os.ReadFile(saved); string(got) != export {
		t.Error("a refused upload shouldn't replace the last export")
	}
	if code, _ := upload("/inbox/tracker", export, true); code != http.StatusNotFound {
		t.Errorf("only shelf sources take uploads, got %d", code)
	}
}
