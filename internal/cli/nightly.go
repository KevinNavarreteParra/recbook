package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/graph"
	"github.com/KevinNavarreteParra/recbook/internal/nightly"
	"github.com/KevinNavarreteParra/recbook/internal/recommend"
	"github.com/KevinNavarreteParra/recbook/internal/sources/overdrive"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

func newNightlyCmd(g *globals) *cobra.Command {
	var (
		window     string
		library    string
		crawlEvery time.Duration
		fullEvery  time.Duration
		emb        embedOptions
	)
	cmd := &cobra.Command{
		Use:   "nightly",
		Short: "The scheduled job: refresh the catalog, rebuild, fetch plots, embed, tag, within a night window",
		Long: "Run the nightly upkeep, but only inside --window, stopping when it closes:\n\n" +
			"  1. crawl the catalog again, if the last crawl started --crawl-every ago,\n" +
			"     fetching every record in full if no crawl has in --full-every (`crawl\n" +
			"     --full`); otherwise refresh availability for the backlog alone\n" +
			"     (`recbook refresh`)\n" +
			"  2. look up descriptions for books I've finished, own or want that have none\n" +
			"     (`recbook enrich`)\n" +
			"  3. rebuild the derived tables, folding in the web app's tracker marks\n" +
			"  4. fetch Wikipedia plots for books that have an article but no text yet,\n" +
			"     and every few months the list of such books (`recbook wiki`)\n" +
			"  5. embed whatever isn't embedded yet, plots too, on the GPU, if it's free\n" +
			"  6. if it embedded anything, find each book's nearest books again for the\n" +
			"     graph view (`recbook neighbours`, on the CPU)\n" +
			"  7. tag the tone of whatever isn't tagged yet, if $" + toneTokenEnv + " is set\n" +
			"     (`recbook tone`)\n" +
			"  8. publish the result for the web app\n\n" +
			"A failed refresh, enrich, wiki or tone is reported and the night goes on.\n" +
			"Every step saves as it goes, so whatever a night doesn't finish, the next\n" +
			"night continues. Outside the window it does nothing. A systemd timer runs\n" +
			"it (deploy/systemd).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			w, err := nightly.ParseWindow(window)
			if err != nil {
				return err
			}
			end, inside := w.End(time.Now())
			if !inside {
				fmt.Fprintf(out, "nightly: outside the %s window; nothing to do\n", w)
				return nil
			}
			ctx, cancel := context.WithDeadline(cmd.Context(), end)
			defer cancel()
			fmt.Fprintf(out, "nightly: running until %s\n", end.Format("15:04"))

			st, err := g.openStore(ctx)
			if err != nil {
				return err
			}
			defer st.Close()

			// A service being down shouldn't cost the night its build and embed.
			goOn := func(name string, err error) error {
				if err != nil && ctx.Err() == nil {
					fmt.Fprintf(out, "nightly: %s failed, going on: %v\n", name, err)
				}
				return nil
			}
			crawled, embedded := false, 0
			steps := []struct {
				name string
				run  func() error
			}{
				{"crawl", func() (err error) {
					crawled, err = crawlIfDue(ctx, st, library, crawlEvery, fullEvery, out)
					return err
				}},
				{"refresh", func() error {
					if crawled {
						return nil // the crawl just read every title's availability
					}
					return goOn("refresh", refreshWatched(ctx, st, library, out))
				}},
				{"enrich", func() error { return goOn("enrich", enrichSeeds(ctx, st, out)) }},
				{"build", func() error { return build(ctx, st, g, io.Discard) }},
				{"wiki", func() error { return goOn("wiki", fetchWiki(ctx, st, wikiOptions{}, out)) }},
				{"embed", func() error {
					rep, err := embedWorks(ctx, st, g.languages(), emb, out)
					embedded = rep.Embedded
					return err
				}},
				{"neighbours", func() error { return neighboursIfDue(ctx, st, g, embedded, out) }},
				// Last: it needs only the network, and whatever the night
				// leaves, the next continues.
				{"tone", func() error {
					if os.Getenv(toneTokenEnv) == "" {
						fmt.Fprintf(out, "nightly: no %s, so no tone tags\n", toneTokenEnv)
						return nil
					}
					_, err := toneWorks(ctx, st, toneOptions{}, out)
					return goOn("tone", err)
				}},
			}
			// Whatever happens, publish what was done for the web app. The
			// window may have closed, so this gets a little time of its own.
			defer func() {
				publish, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				if err := st.Snapshot(publish, g.servePath()); err != nil {
					fmt.Fprintln(out, "nightly: publishing for the web app:", err)
				}
			}()
			for _, step := range steps {
				err := step.run()
				if ctx.Err() != nil {
					fmt.Fprintf(out, "nightly: window closed during %s; the next night continues\n", step.name)
					return nil
				}
				if err != nil {
					return fmt.Errorf("nightly %s: %w", step.name, err)
				}
			}
			fmt.Fprintln(out, "nightly: done")
			return nil
		},
	}
	cmd.Flags().StringVar(&window, "window", "02:00-06:00", "hours the job may run, HH:MM-HH:MM in local time")
	cmd.Flags().StringVar(&library, "library", envOr("RECBOOK_LIBRARY", ""), "library key (env RECBOOK_LIBRARY)")
	cmd.Flags().DurationVar(&crawlEvery, "crawl-every", 7*24*time.Hour, "how old the last crawl may get")
	cmd.Flags().DurationVar(&fullEvery, "full-every", 90*24*time.Hour,
		"how old the last crawl that fetched every record in full may get; a crawl due after that is one")
	addEmbedFlags(cmd, &emb)
	return cmd
}

// neighboursIfDue rebuilds the graph's nearest-text edges, and the for-you
// list that may use them, when the night embedded anything, or when they
// were never built.
func neighboursIfDue(ctx context.Context, st *store.Store, g *globals, embedded int, out io.Writer) error {
	var built bool
	err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) > 0 FROM duckdb_tables() WHERE table_name = 'text_neighbour'`).Scan(&built)
	if err != nil {
		return err
	}
	if built && embedded == 0 {
		return nil
	}
	fmt.Fprintln(out, "nightly: finding each book's nearest books")
	if err := graph.BuildNeighbours(ctx, st, embed.DefaultModel); err != nil {
		return err
	}
	return recommend.BuildForYou(ctx, st, g.languages())
}

// crawlIfDue runs a crawl when the last finished one started more than
// every ago (or there is none), fetching every record in full when the
// last full one started more than fullEvery ago, and reports whether it
// crawled.
func crawlIfDue(ctx context.Context, st *store.Store, library string, every, fullEvery time.Duration, out io.Writer) (bool, error) {
	if library == "" {
		return false, errors.New("--library is required")
	}
	var last, lastFull sql.NullTime
	err := st.DB().QueryRowContext(ctx,
		`SELECT max(started_at), max(started_at) FILTER (fetched_all)
		 FROM crawl WHERE library = ? AND finished_at IS NOT NULL`, library).Scan(&last, &lastFull)
	if err != nil {
		return false, err
	}
	now := time.Now()
	due, full := crawlPlan(last, lastFull, every, fullEvery, now)
	if !due {
		fmt.Fprintf(out, "nightly: catalog crawled %s ago; not due\n", now.Sub(last.Time).Truncate(time.Minute))
		return false, nil
	}
	if full {
		fmt.Fprintln(out, "nightly: crawling the catalog, every record in full")
	} else {
		fmt.Fprintln(out, "nightly: crawling the catalog")
	}
	progress := func(p overdrive.Progress) {
		if p.Page == p.Pages {
			fmt.Fprintf(out, "nightly: crawled partition %d/%d, %d titles so far\n", p.Partition, p.Partitions, p.Saved)
		}
	}
	return true, crawl(ctx, st, crawlOptions{library: library, full: full}, progress, out)
}

// crawlPlan says whether a night crawls, given when the last finished crawl
// and the last finished full one started (invalid for none), and whether
// that crawl fetches every record in full. A full crawl waits for a night
// that crawls anyway, so it never adds a crawl, only makes one longer.
//
// Ages are measured from the crawls' starts, less crawlSlack. Measured
// from the end, a crawl that ended at 02:18 wasn't yet a week old when the
// job started at 02:00 a week later, so "weekly" crawls came every eight
// days; and the job's start varies by seconds from night to night.
func crawlPlan(last, lastFull sql.NullTime, every, fullEvery time.Duration, now time.Time) (due, full bool) {
	due = !last.Valid || now.Sub(last.Time) >= every-crawlSlack
	full = due && (!lastFull.Valid || now.Sub(lastFull.Time) >= fullEvery-crawlSlack)
	return due, full
}

// crawlSlack is how much younger than --crawl-every (or --full-every) a
// crawl can be and still count as old enough: less than the day between
// two nights, more than any night's start varies.
const crawlSlack = 12 * time.Hour
