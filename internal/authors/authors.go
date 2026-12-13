// Package authors is the author view and author queries (spec §6 and §8):
// who wrote what, each author's typical territory in the content and genre
// views, and for one author, more of their books and the authors nearest
// them.
//
// An author is a person, not a spelling. Sources write the same name
// several ways ("John le Carré", "John Le Carre", "le Carré, John"), so
// every credit is reduced to a textkey.Person key and the key is the
// author's id. Credits come from the catalog's creator roles where the
// library has the book, so narrators are never mistaken for authors.
//
// Build rebuilds these tables, in order:
//
//	author_credit  every credited author name of every work   (credits.sql)
//	author_name    the person each name stands for            (Go: textkey.Person)
//	author_work    each author's works                        (authors.sql)
//	author         one row per author, with a display name    (authors.sql)
//	author_genre   each author's subject profile              (subjects.sql)
//	author_vector  each author's mean content vector          (vectors.sql)
//
// author_genre is made from the genre view's vectors, so recommend's
// BuildGenre runs first. author_vector depends on the embeddings as well as
// the works, and the nightly job embeds after it builds, so embedding
// refreshes it too (BuildVectors).
package authors

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"slices"

	"github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/textkey"
)

var (
	//go:embed credits.sql
	creditsSQL string
	//go:embed authors.sql
	authorsSQL string
	//go:embed subjects.sql
	subjectsSQL string
	//go:embed vectors.sql
	vectorsSQL string
	//go:embed find.sql
	findSQL string
	//go:embed get.sql
	getSQL string
	//go:embed more.sql
	moreSQL string
	//go:embed similar.sql
	similarSQL string
)

// Build rebuilds the author tables. It needs resolve and signals to have
// run, the genre view's vectors to have been built (recommend.BuildGenre),
// and the work texts to have been written (embed.WriteTexts).
func Build(ctx context.Context, st *store.Store) error {
	if err := st.RunScript(ctx, creditsSQL, nil); err != nil {
		return fmt.Errorf("authors: credits: %w", err)
	}
	if err := writeNames(ctx, st); err != nil {
		return fmt.Errorf("authors: names: %w", err)
	}
	if err := st.RunScript(ctx, authorsSQL, nil); err != nil {
		return fmt.Errorf("authors: %w", err)
	}
	if err := st.RunScript(ctx, subjectsSQL, nil); err != nil {
		return fmt.Errorf("authors: subject profiles: %w", err)
	}
	return BuildVectors(ctx, st)
}

// BuildVectors rebuilds author_vector from the embeddings there are now.
// Embedding runs it after adding vectors, so authors don't wait a night for
// the next build to see their new books.
func BuildVectors(ctx context.Context, st *store.Store) error {
	if err := st.RunScript(ctx, vectorsSQL, nil); err != nil {
		return fmt.Errorf("authors: vectors: %w", err)
	}
	return nil
}

// writeNames keys every credited name in Go, where the rules are readable
// and unit-tested (textkey.Person), and loads the keys into author_name.
func writeNames(ctx context.Context, st *store.Store) error {
	rows, err := st.DB().QueryContext(ctx, `SELECT DISTINCT name FROM author_credit`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	return st.AppendRows(ctx, "author_name", func(add func(...any) error) error {
		for _, name := range names {
			if key := textkey.Person(name); key != "" {
				if err := add(name, key); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Author is one person and how much of theirs there is.
type Author struct {
	ID        string // their textkey.Person key, "john le carre"
	Name      string // for display, "John le Carré"
	Works     int    // works credited to them, on my shelf or in the catalog
	InCatalog int    // ...of which the library has
	OnShelf   int    // ...of which are on my shelf
	Finished  int    // ...of which I finished
	// FinishedNotInCatalog are the finished works the library doesn't
	// have, so Finished can be more than InCatalog.
	FinishedNotInCatalog int
}

// Counts says how many of the author's books the library has and how
// many I've finished, and since those count different books, how many of
// the finished ones the library doesn't have: "3 books in the catalog · 8
// finished (5 not in the catalog)".
func (a Author) Counts() string {
	s := fmt.Sprintf("%d book%s in the catalog", a.InCatalog, pluralS(a.InCatalog))
	if a.Finished > 0 {
		s += fmt.Sprintf(" · %d finished", a.Finished)
		if a.FinishedNotInCatalog > 0 {
			s += fmt.Sprintf(" (%d not in the catalog)", a.FinishedNotInCatalog)
		}
	}
	return s
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Find returns up to five authors whose name contains every word of name:
// the one with exactly that name first, if there is one, then those I've
// read.
func Find(ctx context.Context, st *store.Store, name string) ([]Author, error) {
	key := textkey.Person(name)
	if key == "" {
		return nil, nil
	}
	rows, err := st.DB().QueryContext(ctx, findSQL, sql.Named("q", key))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Author
	for rows.Next() {
		var a Author
		if err := rows.Scan(&a.ID, &a.Name, &a.Works, &a.InCatalog, &a.OnShelf, &a.Finished, &a.FinishedNotInCatalog); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DefaultMinWorks is how many embedded works a similar author needs. Six
// in ten authors in the real catalog have one, and with no minimum the
// nearest of them fill the list: for Plato, writers of a single book about
// Plato. From three on, the list is authors with a body of work like the
// queried author's.
const DefaultMinWorks = 3

// DefaultSubjectWeight is how much the subject profile counts in ranking
// similar authors, against content's 1 (similar.sql fuses the two by
// reciprocal rank). It was chosen by asking, for each author I've read with
// three or more embedded books, how many of their 10 nearest authors I've
// read too (by chance, 1.7%). Content alone gave 14.2%; subjects at 0.25,
// 0.5, 0.75 and 1 gave 16.1%, 17.8%, 17.3% and 17.1%, and subjects alone
// less than content. At 0.5 Kafka's nearest gain Calvino, Gogol and
// Conrad, Plato's gain Rousseau and Nietzsche over lecturers on Greece,
// and Robert Harris's lose the historians of Rome.
const DefaultSubjectWeight = 0.5

// rrfK is the usual constant for reciprocal-rank fusion, as in recommend.
const rrfK = 60

// Options are an author query.
type Options struct {
	Model        string // embedding model; default embed.DefaultModel
	AvailableNow bool   // only what can be borrowed right now
	MaxWaitDays  int    // only what's available within this many days; <0 for no limit
	IncludeRead  bool   // also show books I've finished
	MinWorks     int    // similar authors need this many embedded works; 0 means DefaultMinWorks
	Authors      int    // how many similar authors; 0 means 10
	PerAuthor    int    // books shown for each similar author; 0 means 3
	Limit        int    // books in "more by"; 0 means 50

	// SubjectWeight is how much subject profiles count in ranking similar
	// authors, against content's 1: 0 means DefaultSubjectWeight, and a
	// negative weight leaves them out.
	SubjectWeight float64

	// Languages keeps only recordings in these languages (ISO 639-1
	// codes, "en"); nil keeps every language. A similar author with no
	// books left drops out.
	Languages []string
}

// Book is one borrowable book, in the recording the library would lend.
type Book struct {
	WorkID      int64
	TitleID     string // the recording's catalog id
	Title       string
	Author      string // as the recording credits them
	Narrator    string
	DurationMin sql.NullInt64
	Abridged    bool
	Available   bool
	WaitDays    sql.NullInt64
	Holds       sql.NullInt64
	AsOf        sql.NullTime // when the library gave that availability
	URL         string
	Tier        string  // my relation to it, if any
	Similarity  float64 // for a similar author's book: its cosine with the queried author
}

// Neighbour is a similar author and their books nearest the queried one.
type Neighbour struct {
	Author
	Embedded          int     // works their vector averages
	Similarity        float64 // cosine of the two authors' content vectors
	SubjectSimilarity float64 // cosine of their subject profiles; 0 if they share no subject
	Score             float64 // the two views' rankings fused (similar.sql); nearest first
	Books             []Book
	// Spellings are other near authors whose name differs from this one's
	// by a letter or two in one word: most likely the same person, and so
	// noted here rather than listed again further down.
	Spellings []Author
}

// SimilarityText is how near the neighbour is, for showing: "0.62", the
// cosine of their content vectors, then "genre 0.48", that of their subject
// profiles, if they share a subject. The two run on different scales.
func (n Neighbour) SimilarityText() string {
	if n.SubjectSimilarity == 0 {
		return fmt.Sprintf("%.2f", n.Similarity)
	}
	return fmt.Sprintf("%.2f, genre %.2f", n.Similarity, n.SubjectSimilarity)
}

// Result is the answer to an author query: the two sections of spec §8.
type Result struct {
	Author   Author
	Embedded int         // works the author's vector averages; 0 means no similar authors
	More     []Book      // more by this author, most borrowable first
	Similar  []Neighbour // nearest authors first

	// Spellings are near authors whose name differs from this one's by a
	// letter or two in one word ("Fyodor Dostoyevsky", "Fyodor Dostoevsky"):
	// most likely the same person, credited differently. They're kept out
	// of Similar and listed here instead, since merging them for sure
	// would take more than a name.
	Spellings []Author
}

// Lookup answers an author query for the author with this id (see Find).
// It needs `recbook build` to have run.
func Lookup(ctx context.Context, st *store.Store, id string, opts Options) (*Result, error) {
	if opts.Model == "" {
		opts.Model = embed.DefaultModel
	}
	if opts.MinWorks == 0 {
		opts.MinWorks = DefaultMinWorks
	}
	switch {
	case opts.SubjectWeight == 0:
		opts.SubjectWeight = DefaultSubjectWeight
	case opts.SubjectWeight < 0:
		opts.SubjectWeight = 0
	}
	if opts.Authors == 0 {
		opts.Authors = 10
	}
	if opts.PerAuthor == 0 {
		opts.PerAuthor = 3
	}
	if opts.Limit == 0 {
		opts.Limit = 50
	}
	if opts.Languages == nil {
		opts.Languages = []string{} // nil would reach DuckDB as NULL and keep nothing
	}

	res := &Result{}
	a := &res.Author
	err := st.DB().QueryRowContext(ctx, getSQL, sql.Named("author", id), sql.Named("model", opts.Model)).
		Scan(&a.ID, &a.Name, &a.Works, &a.InCatalog, &a.OnShelf, &a.Finished, &a.FinishedNotInCatalog, &res.Embedded)
	if err != nil {
		return nil, fmt.Errorf("author %q: %w", id, err)
	}

	filters := []any{
		sql.Named("author", id),
		sql.Named("include_read", opts.IncludeRead),
		sql.Named("available_now", opts.AvailableNow),
		sql.Named("max_wait", opts.MaxWaitDays),
		sql.Named("languages", opts.Languages),
	}
	res.More, err = moreBy(ctx, st.DB(), slices.Concat(filters, []any{sql.Named("limit", opts.Limit)}))
	if err != nil {
		return nil, fmt.Errorf("more by %s: %w", a.Name, err)
	}
	if res.Embedded == 0 {
		return res, nil
	}

	// Ask for a few extra neighbours, in case some are other spellings.
	near, err := similar(ctx, st.DB(), slices.Concat(filters, []any{
		sql.Named("model", opts.Model),
		sql.Named("min_works", opts.MinWorks),
		sql.Named("subject_weight", opts.SubjectWeight),
		sql.Named("rrf_k", rrfK),
		sql.Named("per_author", opts.PerAuthor),
		sql.Named("authors", opts.Authors+extraNeighbours),
		sql.Named("pool", poolFactor*(opts.Authors+extraNeighbours)),
	}))
	if err != nil {
		return nil, fmt.Errorf("authors like %s: %w", a.Name, err)
	}
	for _, n := range near {
		if textkey.LikelySamePerson(id, n.ID) {
			res.Spellings = append(res.Spellings, n.Author)
			continue
		}
		// Nearest first, so a spelling of a neighbour already listed is
		// the farther of the two.
		if i := slices.IndexFunc(res.Similar, func(s Neighbour) bool { return textkey.LikelySamePerson(s.ID, n.ID) }); i >= 0 {
			res.Similar[i].Spellings = append(res.Similar[i].Spellings, n.Author)
			continue
		}
		if len(res.Similar) < opts.Authors {
			res.Similar = append(res.Similar, n)
		}
	}
	return res, nil
}

// extraNeighbours is how many more similar authors Lookup asks for than it
// shows, to make up for any that turn out to be other spellings.
const extraNeighbours = 3

// poolFactor is how many times more authors similar.sql looks at than it
// returns, to make up for those with no books that pass the filters.
const poolFactor = 5

func moreBy(ctx context.Context, db *sql.DB, args []any) ([]Book, error) {
	rows, err := db.QueryContext(ctx, moreSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Book
	for rows.Next() {
		var b Book
		if err := rows.Scan(b.fields()...); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// similar reads similar.sql's rows, one per book, into one Neighbour per
// author. The rows come grouped by author, nearest author first.
func similar(ctx context.Context, db *sql.DB, args []any) ([]Neighbour, error) {
	rows, err := db.QueryContext(ctx, similarSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Neighbour
	for rows.Next() {
		var n Neighbour
		var b Book
		dest := slices.Concat(
			[]any{&n.ID, &n.Name, &n.Works, &n.InCatalog, &n.OnShelf, &n.Finished, &n.FinishedNotInCatalog,
				&n.Embedded, &n.Similarity, &n.SubjectSimilarity, &n.Score},
			b.fields(),
			[]any{&b.Similarity})
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != n.ID {
			out = append(out, n)
		}
		last := &out[len(out)-1]
		last.Books = append(last.Books, b)
	}
	return out, rows.Err()
}

// fields are where a book's columns scan to, in the order more.sql and
// similar.sql select them.
func (b *Book) fields() []any {
	return []any{&b.WorkID, &b.TitleID, &b.Title, &b.Author, &b.Narrator, &b.DurationMin, &b.Abridged,
		&b.Available, &b.WaitDays, &b.Holds, &b.AsOf, &b.URL, &b.Tier}
}
