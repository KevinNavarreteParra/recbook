// Package wiki builds the plot view's texts (spec §3.5, §6): for each book
// with an English Wikipedia article, the article's plot; for a book whose
// article has none (most nonfiction), its summary or overview; failing
// that, its introduction. A publisher's blurb says little about a classic,
// and classics are a large share of my seeds; their articles say a lot.
//
// It works in four steps, two online and two in the build:
//
//   - FetchBooks asks Wikidata for every item that has an author and an
//     English Wikipedia article (about 91,000: novels, plays, poems,
//     treatises) and keeps the list in wiki_book. It changes slowly, so
//     it's asked for again only every few months.
//   - Match, in the build, finds the item each work is, by its title and
//     author: work_wiki.
//   - FetchArticles fetches the text of every matched article not cached
//     yet into wiki_article, then runs BuildTexts.
//   - BuildTexts, in the build, chooses each matched work's text from its
//     article (Choose): work_plot, which internal/embed embeds like a
//     description.
//
// A plot isn't the same kind of text as a blurb, so plots are compared
// only with plots, in a view of their own (recommend.Plot). The works with
// a text here are also what classics mode recommends from
// (recommend.Options.Classics).
package wiki

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/polite"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

// agent names recbook to Wikidata and Wikipedia.
const agent = "recbook/0.1 (personal reading list; summaries of books I might read)"

// Endpoint is the SPARQL endpoint the list of books is asked of: QLever's
// copy of Wikidata, which answers each of the list's queries in seconds,
// where the Wikidata Query Service gives up after a minute.
const Endpoint = "https://qlever.dev/api/wikidata"

// BooksEvery is how old the list of books may get before FetchBooks asks
// for it again.
const BooksEvery = 90 * 24 * time.Hour

// Book is one Wikidata item: a book with an English Wikipedia article.
type Book struct {
	Item      string   // "Q183157"
	Article   string   // "The Brothers Karamazov"
	Titles    []string // its English label, then its aliases
	Authors   []string // its authors' English labels and aliases
	FirstYear sql.NullInt64
}

// Wikidata asks a SPARQL endpoint for the list of books.
type Wikidata struct {
	HTTP     *http.Client
	Endpoint string
	// Pause is how long to wait between the list's queries. QLever gives
	// each client 30 seconds of query time a minute and answers 429 once
	// it's spent; each query takes a few seconds, its download longer.
	Pause time.Duration
}

// NewWikidata returns a client for Endpoint.
func NewWikidata() *Wikidata {
	return &Wikidata{
		HTTP: polite.NewClient(polite.Config{
			UserAgent: agent, Timeout: 10 * time.Minute, RetryDelay: 20 * time.Second, MaxRetries: 3,
		}),
		Endpoint: Endpoint,
		Pause:    time.Minute,
	}
}

const prefixes = `PREFIX wdt: <http://www.wikidata.org/prop/direct/>
PREFIX schema: <http://schema.org/>
PREFIX rdfs: <http://www.w3.org/2000/01/rdf-schema#>
PREFIX skos: <http://www.w3.org/2004/02/skos/core#>
`

// booksQuery finds every item with an author (P50) and an English
// Wikipedia article, its English label, and the earliest year it was
// published (P577) or written (P571, which is all most ancient works have).
const booksQuery = prefixes + `SELECT ?item ?article (SAMPLE(?label) AS ?title) (MIN(YEAR(?date)) AS ?year) WHERE {
  ?item wdt:P50 ?author .
  ?article schema:about ?item ; schema:isPartOf <https://en.wikipedia.org/> .
  OPTIONAL { ?item rdfs:label ?label . FILTER(LANG(?label) = "en") }
  OPTIONAL { ?item wdt:P577|wdt:P571 ?date }
}
GROUP BY ?item ?article`

// aliasesQuery finds those items' English aliases: "1984" for "Nineteen
// Eighty-Four".
const aliasesQuery = prefixes + `SELECT DISTINCT ?item ?name WHERE {
  ?article schema:about ?item ; schema:isPartOf <https://en.wikipedia.org/> .
  ?item wdt:P50 ?author .
  ?item skos:altLabel ?name . FILTER(LANG(?name) = "en")
}`

// authorsQuery and authorAliasesQuery find their authors' English names:
// labels ("Fyodor Dostoyevsky") and aliases ("Fyodor Dostoevsky"). Asked
// together, with UNION, they run out of time.
const (
	authorsQuery = prefixes + `SELECT DISTINCT ?item ?name WHERE {
  ?article schema:about ?item ; schema:isPartOf <https://en.wikipedia.org/> .
  ?item wdt:P50 ?author .
  ?author rdfs:label ?name . FILTER(LANG(?name) = "en")
}`
	authorAliasesQuery = prefixes + `SELECT DISTINCT ?item ?name WHERE {
  ?article schema:about ?item ; schema:isPartOf <https://en.wikipedia.org/> .
  ?item wdt:P50 ?author .
  ?author skos:altLabel ?name . FILTER(LANG(?name) = "en")
}`
)

// Books asks for the list of books.
func (w *Wikidata) Books(ctx context.Context) ([]Book, error) {
	rows, err := w.query(ctx, booksQuery)
	if err != nil {
		return nil, fmt.Errorf("books: %w", err)
	}
	byItem := map[string]*Book{}
	var books []*Book
	for _, r := range rows {
		item, article := entity(r["item"]), articleTitle(r["article"])
		if item == "" || article == "" {
			continue
		}
		b := byItem[item]
		if b == nil { // an item with two English articles keeps the first
			b = &Book{Item: item, Article: article}
			byItem[item] = b
			books = append(books, b)
		}
		if t := r["title"]; t != "" && !slices.Contains(b.Titles, t) {
			b.Titles = append(b.Titles, t)
		}
		if y, err := strconv.ParseInt(r["year"], 10, 64); err == nil && (!b.FirstYear.Valid || y < b.FirstYear.Int64) {
			b.FirstYear = sql.NullInt64{Int64: y, Valid: true}
		}
	}

	for _, part := range []struct {
		query string
		add   func(*Book, string)
	}{
		{aliasesQuery, func(b *Book, name string) { b.Titles = appendNew(b.Titles, name) }},
		{authorsQuery, func(b *Book, name string) { b.Authors = appendNew(b.Authors, name) }},
		{authorAliasesQuery, func(b *Book, name string) { b.Authors = appendNew(b.Authors, name) }},
	} {
		if err := w.pause(ctx); err != nil {
			return nil, err
		}
		rows, err := w.query(ctx, part.query)
		if err != nil {
			return nil, fmt.Errorf("names: %w", err)
		}
		for _, r := range rows {
			if b := byItem[entity(r["item"])]; b != nil && r["name"] != "" {
				part.add(b, r["name"])
			}
		}
	}

	out := make([]Book, 0, len(books))
	for _, b := range books {
		if len(b.Titles) == 0 {
			// No English label: the article's title, less any "(novel)", stands in.
			b.Titles = []string{strings.TrimSpace(disambiguation.ReplaceAllString(b.Article, ""))}
		}
		out = append(out, *b)
	}
	return out, nil
}

func (w *Wikidata) pause(ctx context.Context) error {
	select {
	case <-time.After(w.Pause):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// query runs a SELECT query and returns its rows, each variable's value as
// a string ("" when unbound).
func (w *Wikidata) query(ctx context.Context, q string) ([]map[string]string, error) {
	u := w.Endpoint + "?" + url.Values{"query": {q}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := w.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var body struct {
		Results struct {
			Bindings []map[string]struct {
				Value string `json:"value"`
			} `json:"bindings"`
		} `json:"results"`
		Exception string `json:"exception"` // QLever's way of failing with 200
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	if body.Exception != "" {
		return nil, fmt.Errorf("query failed: %s", body.Exception)
	}
	rows := make([]map[string]string, len(body.Results.Bindings))
	for i, b := range body.Results.Bindings {
		rows[i] = make(map[string]string, len(b))
		for k, v := range b {
			rows[i][k] = v.Value
		}
	}
	return rows, nil
}

// entity is the id at the end of a Wikidata entity URI: "Q183157".
func entity(uri string) string {
	_, id, ok := strings.Cut(uri, "/entity/")
	if !ok {
		return ""
	}
	return id
}

// articleTitle is the title of the article at an English Wikipedia URL:
// "https://en.wikipedia.org/wiki/Republic_(Plato)" is "Republic (Plato)".
func articleTitle(u string) string {
	_, path, ok := strings.Cut(u, "en.wikipedia.org/wiki/")
	if !ok {
		return ""
	}
	title, err := url.PathUnescape(path)
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(title, "_", " ")
}

func appendNew(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// FetchBooks asks w for the list of books and replaces wiki_book with it.
// It returns how many books the list has.
func FetchBooks(ctx context.Context, st *store.Store, w *Wikidata) (int, error) {
	books, err := w.Books(ctx)
	if err != nil {
		return 0, err
	}
	if len(books) == 0 {
		return 0, fmt.Errorf("Wikidata listed no books; keeping the last list")
	}
	now := time.Now().UTC()
	err = st.ReplaceTable(ctx, "wiki_book", func(add func(...any) error) error {
		for _, b := range books {
			var year any
			if b.FirstYear.Valid {
				year = int32(b.FirstYear.Int64)
			}
			authors := b.Authors
			if authors == nil {
				authors = []string{}
			}
			if err := add(b.Item, b.Article, b.Titles, authors, year, now); err != nil {
				return err
			}
		}
		return nil
	})
	return len(books), err
}

// BooksDue reports whether the list of books is missing or more than every
// old, and so worth fetching again.
func BooksDue(ctx context.Context, st *store.Store, every time.Duration) (bool, error) {
	var fetched sql.NullTime
	if err := st.DB().QueryRowContext(ctx, `SELECT max(fetched_at) FROM wiki_book`).Scan(&fetched); err != nil {
		return false, err
	}
	return !fetched.Valid || time.Since(fetched.Time) > every, nil
}
