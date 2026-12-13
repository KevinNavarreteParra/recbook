package wiki

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/polite"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

//go:embed pending.sql
var pendingSQL string

// APIEndpoint is English Wikipedia's API.
const APIEndpoint = "https://en.wikipedia.org/w/api.php"

// Wikipedia fetches articles' text.
type Wikipedia struct {
	HTTP     *http.Client
	Endpoint string
}

// NewWikipedia returns a client for APIEndpoint that asks one question at
// a time, at most one a second. Each question asks for Batch articles.
func NewWikipedia() *Wikipedia {
	return &Wikipedia{
		HTTP:     polite.NewClient(polite.Config{UserAgent: agent, Timeout: 2 * time.Minute}),
		Endpoint: APIEndpoint,
	}
}

// Batch is how many articles one request asks for: the API's limit.
// Fetching them one at a time as plain text took Wikipedia over a second
// each; fifty at a time as wikitext takes about three seconds a batch.
const Batch = 50

// Article is an article's text, plain (PlainText), its headings written
// "== Plot ==".
type Article struct {
	Revision int64
	Text     string
}

// Articles fetches the articles named by titles (at most Batch of them),
// following redirects. It returns the text of each it found and the titles
// Wikipedia has no article for, by the title asked for. A title in
// neither wasn't answered, because the answer was cut short, and should
// be asked again.
func (w *Wikipedia) Articles(ctx context.Context, titles []string) (map[string]Article, []string, error) {
	q := url.Values{
		"action": {"query"}, "format": {"json"}, "formatversion": {"2"}, "redirects": {"1"},
		"prop": {"revisions"}, "rvprop": {"ids|content"}, "rvslots": {"main"},
		"titles": {strings.Join(titles, "|")},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.Endpoint, strings.NewReader(q.Encode()))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := w.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var body struct {
		Query struct {
			Normalized []struct{ From, To string } `json:"normalized"`
			Redirects  []struct{ From, To string } `json:"redirects"`
			Pages      []struct {
				Title     string `json:"title"`
				Missing   bool   `json:"missing"`
				Invalid   bool   `json:"invalid"`
				Revisions []struct {
					RevID int64 `json:"revid"`
					Slots struct {
						Main struct {
							Content string `json:"content"`
						} `json:"main"`
					} `json:"slots"`
				} `json:"revisions"`
			} `json:"pages"`
		} `json:"query"`
		Error *struct {
			Info string `json:"info"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, nil, err
	}
	if body.Error != nil {
		return nil, nil, fmt.Errorf("wikipedia: %s", body.Error.Info)
	}

	// Follow each title asked for through normalization ("republic (plato)"
	// to "Republic (Plato)") and a redirect to the page it names.
	normalized, redirects := map[string]string{}, map[string]string{}
	for _, n := range body.Query.Normalized {
		normalized[n.From] = n.To
	}
	for _, r := range body.Query.Redirects {
		redirects[r.From] = r.To
	}
	byTitle := map[string]int{}
	for i, p := range body.Query.Pages {
		byTitle[p.Title] = i
	}
	found := map[string]Article{}
	var missing []string
	for _, asked := range titles {
		title := cmp.Or(normalized[asked], asked)
		title = cmp.Or(redirects[title], title)
		i, ok := byTitle[title]
		if !ok {
			continue
		}
		p := body.Query.Pages[i]
		switch {
		case p.Missing || p.Invalid:
			missing = append(missing, asked)
		case len(p.Revisions) > 0:
			found[asked] = Article{Revision: p.Revisions[0].RevID, Text: PlainText(p.Revisions[0].Slots.Main.Content)}
		}
	}
	return found, missing, nil
}

// FetchReport summarizes FetchArticles.
type FetchReport struct {
	Wanted  int // matched articles not cached yet
	Fetched int // ...fetched this run
	Missing int // ...of which Wikipedia had no article
	Texts       // what BuildTexts made of the cache afterwards
}

// FetchOptions tunes FetchArticles.
type FetchOptions struct {
	Limit    int                   // stop after this many articles; 0 for no limit
	Progress func(done, total int) // called after each article, if set
}

// FetchArticles fetches every matched article that isn't cached yet (the
// articles of books on my shelf first), Batch at a time, caching each batch
// as it comes, then rebuilds work_plot. Stopped partway, it keeps what it
// fetched.
func FetchArticles(ctx context.Context, st *store.Store, w *Wikipedia, opts FetchOptions) (FetchReport, error) {
	var rep FetchReport
	queue, err := pendingArticles(ctx, st)
	if err != nil {
		return rep, err
	}
	rep.Wanted = len(queue)
	if opts.Limit > 0 && len(queue) > opts.Limit {
		queue = queue[:opts.Limit]
	}
	total := len(queue)
	for len(queue) > 0 && ctx.Err() == nil {
		batch := queue[:min(Batch, len(queue))]
		queue = queue[len(batch):]
		found, missing, err := w.Articles(ctx, batch)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			return rep, err
		}
		if len(found)+len(missing) == 0 {
			return rep, fmt.Errorf("wikipedia answered nothing about %q and %d others", batch[0], len(batch)-1)
		}
		now := time.Now().UTC()
		err = st.AppendRows(ctx, "wiki_article", func(add func(...any) error) error {
			for _, title := range batch {
				if a, ok := found[title]; ok {
					if err := add(title, now, a.Revision, a.Text); err != nil {
						return err
					}
				} else if slices.Contains(missing, title) {
					if err := add(title, now, nil, nil); err != nil {
						return err
					}
				} else {
					queue = append(queue, title) // cut short: ask again
				}
			}
			return nil
		})
		if err != nil {
			return rep, fmt.Errorf("saving articles: %w", err)
		}
		rep.Fetched += len(found) + len(missing)
		rep.Missing += len(missing)
		if opts.Progress != nil {
			opts.Progress(rep.Fetched, total)
		}
	}
	// The context may have ended the run; the texts are rebuilt regardless.
	rep.Texts, err = BuildTexts(context.WithoutCancel(ctx), st)
	return rep, err
}

func pendingArticles(ctx context.Context, st *store.Store) ([]string, error) {
	rows, err := st.DB().QueryContext(ctx, pendingSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var titles []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		titles = append(titles, t)
	}
	return titles, rows.Err()
}

// Texts summarizes work_plot.
type Texts struct {
	Works  int            // works with a text
	ByKind map[string]int // ...by its kind
}

// BuildTexts rebuilds work_plot: for each matched work whose article is
// cached, the text Choose picks from it, after the book's title, hashed as
// internal/embed hashes the texts it embeds.
func BuildTexts(ctx context.Context, st *store.Store) (Texts, error) {
	rows, err := st.DB().QueryContext(ctx, `
		SELECT ww.work_id, ww.article, ww.first_year, b.titles[1], a.text
		FROM work_wiki ww
		JOIN wiki_book b USING (item)
		JOIN wiki_article a ON a.article = ww.article
		WHERE a.text IS NOT NULL
		ORDER BY ww.work_id`)
	if err != nil {
		return Texts{}, err
	}
	type row struct {
		workID              int64
		article, kind, text string
		year                sql.NullInt64
	}
	type chosen struct{ kind, text string }
	byArticle := map[string]chosen{} // many works share one article
	var out []row
	for rows.Next() {
		var r row
		var title, article string
		if err := rows.Scan(&r.workID, &r.article, &r.year, &title, &article); err != nil {
			rows.Close()
			return Texts{}, err
		}
		c, ok := byArticle[r.article]
		if !ok {
			kind, text := Choose(article)
			if kind != "" {
				text = title + ". " + text
			}
			c = chosen{kind, text}
			byArticle[r.article] = c
		}
		if c.kind == "" {
			continue
		}
		r.kind, r.text = c.kind, c.text
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Texts{}, err
	}

	if err := st.RunScript(ctx, `CREATE OR REPLACE TABLE work_plot (
		work_id BIGINT NOT NULL, article VARCHAR NOT NULL, kind VARCHAR NOT NULL,
		text VARCHAR NOT NULL, text_hash VARCHAR NOT NULL, first_year INTEGER)`, nil); err != nil {
		return Texts{}, err
	}
	t := Texts{ByKind: map[string]int{}}
	err = st.AppendRows(ctx, "work_plot", func(add func(...any) error) error {
		for _, r := range out {
			var year any
			if r.year.Valid {
				year = int32(r.year.Int64)
			}
			if err := add(r.workID, r.article, r.kind, r.text, embed.Hash(r.text), year); err != nil {
				return err
			}
			t.Works++
			t.ByKind[r.kind]++
		}
		return nil
	})
	return t, err
}
