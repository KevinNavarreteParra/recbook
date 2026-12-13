package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/wiki"
)

func newWikiCmd(g *globals) *cobra.Command {
	var opts wikiOptions
	cmd := &cobra.Command{
		Use:   "wiki",
		Short: "Fetch Wikipedia plots and summaries of the books it has articles on",
		Long: "Fetch the text of the plot view and classics mode: for each book with an\n" +
			"English Wikipedia article, the article's plot, or its summary or overview,\n" +
			"or failing both its introduction.\n\n" +
			"It asks Wikidata (through QLever) for every book with an author and an\n" +
			"English article, unless the list was fetched in the last " + fmt.Sprint(wiki.BooksEvery.Hours()/24) + " days\n" +
			"(--books asks anyway; it takes a few minutes), matches the library's books\n" +
			"and mine to them by title and author, and fetches every matched article\n" +
			"it hasn't fetched yet, five a second. Every answer is cached. Run `recbook\n" +
			"build` first, and `recbook embed` after to embed the texts.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := g.openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer st.Close()
			if err := fetchWiki(cmd.Context(), st, opts, cmd.OutOrStdout()); err != nil {
				return err
			}
			return st.Snapshot(cmd.Context(), g.servePath())
		},
	}
	cmd.Flags().BoolVar(&opts.books, "books", false, "ask Wikidata for the list of books even if it isn't due")
	cmd.Flags().IntVar(&opts.limit, "limit", 0, "stop after fetching this many articles")
	return cmd
}

type wikiOptions struct {
	books bool // fetch the list of books even if it isn't due
	limit int
}

// fetchWiki fetches the list of books if it's due, matches works to it,
// and fetches the articles not cached yet, reporting as it goes.
func fetchWiki(ctx context.Context, st *store.Store, opts wikiOptions, out io.Writer) error {
	due, err := wiki.BooksDue(ctx, st, wiki.BooksEvery)
	if err != nil {
		return err
	}
	if due || opts.books {
		fmt.Fprintln(out, "wiki: asking Wikidata for every book with an English Wikipedia article")
		n, err := wiki.FetchBooks(ctx, st, wiki.NewWikidata())
		if err != nil {
			return fmt.Errorf("listing books: %w", err)
		}
		fmt.Fprintf(out, "wiki: %d books listed\n", n)
	}
	m, err := wiki.Match(ctx, st)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "wiki: %d works matched to one of %d books\n", m.Works, m.Books)

	lastReport := time.Now()
	progress := func(done, total int) {
		if time.Since(lastReport) >= 30*time.Second {
			lastReport = time.Now()
			fmt.Fprintf(out, "wiki: fetched %d of %d articles\n", done, total)
		}
	}
	rep, err := wiki.FetchArticles(ctx, st, wiki.NewWikipedia(), wiki.FetchOptions{Limit: opts.limit, Progress: progress})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "wiki: fetched %d of %d articles not fetched before (%d don't exist)\n", rep.Fetched, rep.Wanted, rep.Missing)
	fmt.Fprintf(out, "wiki: %d works have a text: %s\n", rep.Works, kindsText(rep.ByKind))
	return nil
}

// kindsText lists how many texts are of each kind: "8120 plot, 2010 overview, 900 lead".
func kindsText(byKind map[string]int) string {
	var parts []string
	for _, k := range []string{wiki.KindPlot, wiki.KindOverview, wiki.KindLead} {
		parts = append(parts, fmt.Sprintf("%d %s", byKind[k], k))
	}
	return strings.Join(parts, ", ")
}
