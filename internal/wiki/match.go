package wiki

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/textkey"
)

// How well a record's title matches a book's, best last. A record and a
// book whose whole titles match are surely the same book (by the same
// author); a title that matches only the other's main title (the part
// before a colon) may be: "Ethics" is "Ethics: Demonstrated in
// Geometrical Order", and "Chip War: The Fight for the World's Most
// Critical Technology" is "Chip War". Two main titles alone never match:
// "Star Wars: Thrawn" isn't "Star Wars: Bloodline".
const (
	byMainTitle = iota + 1
	byTitle
)

// MatchReport summarizes Match.
type MatchReport struct {
	Books int // books in the list (wiki_book)
	Works int // works matched to one
}

// Match rebuilds work_wiki: each work's Wikidata item, found by the title
// and author of any of its records. It needs resolve to have run, and the
// list of books (FetchBooks); without the list it matches nothing.
func Match(ctx context.Context, st *store.Store) (MatchReport, error) {
	books, err := loadBooks(ctx, st)
	if err != nil {
		return MatchReport{}, err
	}
	idx := newIndex(books)

	rows, err := st.DB().QueryContext(ctx, `
		SELECT wr.work_id, r.title || coalesce(': ' || r.subtitle, ''), coalesce(r.author, '')
		FROM work_record wr JOIN record r USING (ref)
		ORDER BY wr.work_id, r.ref`)
	if err != nil {
		return MatchReport{}, err
	}
	type vote struct {
		book     *indexed
		strength int
		records  int
	}
	votes := map[int64]map[string]*vote{}
	for rows.Next() {
		var workID int64
		var title, author string
		if err := rows.Scan(&workID, &title, &author); err != nil {
			rows.Close()
			return MatchReport{}, err
		}
		b, strength := idx.match(title, author)
		if b == nil {
			continue
		}
		if votes[workID] == nil {
			votes[workID] = map[string]*vote{}
		}
		v := votes[workID][b.Item]
		if v == nil {
			v = &vote{book: b}
			votes[workID][b.Item] = v
		}
		v.strength = max(v.strength, strength)
		v.records++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return MatchReport{}, err
	}

	// A work whose records name different books takes the best match, then
	// the one most of its records name, then the oldest item.
	type match struct {
		workID int64
		book   *indexed
		by     int
	}
	var matches []match
	for workID, vs := range votes {
		best := slices.MaxFunc(slices.Collect(maps.Values(vs)), func(a, b *vote) int {
			return cmp.Or(cmp.Compare(a.strength, b.strength), cmp.Compare(a.records, b.records),
				cmp.Compare(itemNumber(b.book.Item), itemNumber(a.book.Item)))
		})
		matches = append(matches, match{workID, best.book, best.strength})
	}
	slices.SortFunc(matches, func(a, b match) int { return cmp.Compare(a.workID, b.workID) })

	if err := st.RunScript(ctx, `CREATE OR REPLACE TABLE work_wiki (
		work_id BIGINT NOT NULL, item VARCHAR NOT NULL, article VARCHAR NOT NULL,
		first_year INTEGER, matched_by VARCHAR NOT NULL)`, nil); err != nil {
		return MatchReport{}, err
	}
	err = st.AppendRows(ctx, "work_wiki", func(add func(...any) error) error {
		for _, m := range matches {
			var year any
			if m.book.FirstYear.Valid {
				year = int32(m.book.FirstYear.Int64)
			}
			by := "title"
			if m.by == byMainTitle {
				by = "main_title"
			}
			if err := add(m.workID, m.book.Item, m.book.Article, year, by); err != nil {
				return err
			}
		}
		return nil
	})
	return MatchReport{Books: len(books), Works: len(matches)}, err
}

// indexed is a book with its authors' matching keys worked out.
type indexed struct {
	Book
	authorKeys []string // textkey.Author of each name
	persons    []string // textkey.Person of each name
	anonymous  bool     // every author is a placeholder ("anonymous"), as for Beowulf
}

// index finds books by title.
type index struct {
	byTitle map[string][]*indexed // whole-title key → books
	byMain  map[string][]*indexed // main-title key, where it isn't the whole title → books
}

func newIndex(books []Book) *index {
	idx := &index{byTitle: map[string][]*indexed{}, byMain: map[string][]*indexed{}}
	for _, b := range books {
		ib := &indexed{Book: b, anonymous: true}
		for _, name := range b.Authors {
			key := textkey.Author(name)
			if key == "" {
				continue
			}
			ib.authorKeys = appendNew(ib.authorKeys, key)
			if p := textkey.Person(name); p != "" {
				ib.persons = appendNew(ib.persons, p)
			}
			if !textkey.IsPlaceholderAuthor(key) {
				ib.anonymous = false
			}
		}
		for _, t := range b.Titles {
			whole, main := titleKeys(t)
			if whole != "" && !slices.Contains(idx.byTitle[whole], ib) {
				idx.byTitle[whole] = append(idx.byTitle[whole], ib)
			}
			if main != "" && !slices.Contains(idx.byMain[main], ib) {
				idx.byMain[main] = append(idx.byMain[main], ib)
			}
		}
	}
	return idx
}

// match finds the book a record with this title and author credit is, and
// how well it matched, or nil. Among books matching equally well, the
// oldest item wins: a book's own item is usually older than a later one
// sharing its title and author.
func (idx *index) match(title, author string) (*indexed, int) {
	whole, main := titleKeys(title)
	authorKey := textkey.Author(author)
	if textkey.IsPlaceholderAuthor(authorKey) {
		authorKey = ""
	}
	person := textkey.Person(author)

	var found []*indexed
	// Whole titles: the record's whole title is the book's, or the record's
	// main title is the book's whole title (the record adds a subtitle).
	for _, key := range []string{whole, main} {
		if key == "" {
			continue
		}
		for _, b := range idx.byTitle[key] {
			if b.by(authorKey, person, key == whole) {
				found = append(found, b)
			}
		}
		if len(found) > 0 {
			if key == whole {
				return oldest(found), byTitle
			}
			return oldest(found), byMainTitle
		}
	}
	// The record's whole title is the book's main title (the book's title
	// adds a subtitle).
	if whole != "" {
		for _, b := range idx.byMain[whole] {
			if b.by(authorKey, person, false) {
				found = append(found, b)
			}
		}
	}
	if len(found) > 0 {
		return oldest(found), byMainTitle
	}
	return nil, 0
}

// by reports whether a record credited to authorKey (textkey.Author; ""
// for nobody in particular) and person (textkey.Person) is by one of b's
// authors: the same key, or the same name spelt a letter or two apart
// ("Dostoevsky", "Dostoyevsky"). A book with only placeholder authors
// (Beowulf, The Epic of Gilgamesh) is anyone's, as long as the whole titles
// match, since its recordings credit the translator or no one.
func (b *indexed) by(authorKey, person string, wholeTitle bool) bool {
	if b.anonymous {
		return wholeTitle
	}
	if authorKey == "" {
		return false
	}
	if slices.Contains(b.authorKeys, authorKey) {
		return true
	}
	return person != "" && slices.ContainsFunc(b.persons, func(p string) bool {
		return textkey.LikelySamePerson(person, p)
	})
}

func oldest(books []*indexed) *indexed {
	return slices.MinFunc(books, func(a, b *indexed) int {
		return cmp.Compare(itemNumber(a.Item), itemNumber(b.Item))
	})
}

// titleKeys are a title's matching keys: the whole title's, and its main
// title's when that's different. A title's main title is what comes before
// a colon, or before ", or" ("The Hobbit, or There and Back Again"), less
// a trailing disambiguation ("Ethics (Spinoza book)").
func titleKeys(title string) (whole, main string) {
	title = strings.TrimSpace(disambiguation.ReplaceAllString(title, ""))
	whole = textkey.Title(title)
	main = textkey.MainTitle(title)
	if i := strings.Index(strings.ToLower(title), ", or "); i > 0 && !strings.Contains(title[:i], ":") {
		main = textkey.Title(title[:i])
	}
	if main == whole {
		main = ""
	}
	return whole, main
}

// disambiguation is the note Wikipedia adds to an article's title to tell
// it from others: "Ethics (Spinoza book)", "Solaris (novel)".
var disambiguation = regexp.MustCompile(`\s*\([^)]*\)\s*$`)

// itemNumber is a Wikidata id's number, for ordering items by age:
// "Q183157" is 183157.
func itemNumber(item string) int64 {
	n, err := strconv.ParseInt(strings.TrimPrefix(item, "Q"), 10, 64)
	if err != nil {
		return 1 << 62
	}
	return n
}

func loadBooks(ctx context.Context, st *store.Store) ([]Book, error) {
	rows, err := st.DB().QueryContext(ctx, `SELECT item, article, titles, authors, first_year FROM wiki_book`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var books []Book
	for rows.Next() {
		var b Book
		var titles, authors []any
		if err := rows.Scan(&b.Item, &b.Article, &titles, &authors, &b.FirstYear); err != nil {
			return nil, err
		}
		b.Titles, b.Authors = toStrings(titles), toStrings(authors)
		books = append(books, b)
	}
	return books, rows.Err()
}

// toStrings turns a scanned VARCHAR[] into strings.
func toStrings(list []any) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
