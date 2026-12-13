package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/KevinNavarreteParra/recbook/internal/authors"
	"github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/library"
	"github.com/KevinNavarreteParra/recbook/internal/recommend"
	"github.com/KevinNavarreteParra/recbook/internal/resolve"
	"github.com/KevinNavarreteParra/recbook/internal/search"
	"github.com/KevinNavarreteParra/recbook/internal/signals"
	"github.com/KevinNavarreteParra/recbook/internal/sources"
	"github.com/KevinNavarreteParra/recbook/internal/sources/jsonl"
	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/tone"
	"github.com/KevinNavarreteParra/recbook/internal/wiki"
)

func newBuildCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Rebuild works, labels, tiers and the search index from everything ingested",
		Long: "Rebuild every derived table from the contract tables: match records into\n" +
			"works, derive dates, labels and tiers, pick the recording to offer for each\n" +
			"work, weigh each work's subjects for the genre view, match works to their\n" +
			"Wikipedia articles and choose their plots, and index everything for\n" +
			"search. Recordings and descriptions in the --lang languages are chosen\n" +
			"first. Safe to rerun.\n\n" +
			"First it loads the web app's tracker marks and any export uploaded to it\n" +
			"since that source's last ingest (<data dir>/inbox/<source>), each in\n" +
			"place of what the source had; otherwise it never changes ingested data.\n\n" +
			"Reads <data dir>/match_overrides.csv if present and writes the matches\n" +
			"worth checking to <data dir>/review/matches.csv, where <data dir> is the\n" +
			"folder holding the database.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := g.openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer st.Close()
			return build(cmd.Context(), st, g, cmd.OutOrStdout())
		},
	}
	return cmd
}

// build loads any uploaded exports, folds in the web app's tracker marks,
// runs every derived-table stage in order, publishes the copy the web app
// reads, and prints what it found.
func build(ctx context.Context, st *store.Store, g *globals, out io.Writer) error {
	dataDir := g.dataDir()
	uploaded, err := ingestInbox(ctx, st, g.inboxDir())
	if err != nil {
		return err
	}
	if err := ingestTracker(ctx, st, g.trackerPath()); err != nil {
		return err
	}
	reviewFile := filepath.Join(dataDir, "review", "matches.csv")
	rep, err := resolve.Run(ctx, st, resolve.Options{
		OverridesFile: filepath.Join(dataDir, "match_overrides.csv"),
		ReviewFile:    reviewFile,
	})
	if err != nil {
		return err
	}
	if err := signals.Run(ctx, st, signals.Options{}); err != nil {
		return err
	}
	if err := library.Build(ctx, st, g.languages()); err != nil {
		return err
	}
	if err := recommend.BuildGenre(ctx, st); err != nil {
		return err
	}
	if err := search.Build(ctx, st); err != nil {
		return err
	}
	// Works were renumbered, so their Wikipedia matches and the embedded
	// texts must follow them. Plots come first, since WriteTexts rebuilds
	// both kinds of vector.
	if _, err := wiki.Match(ctx, st); err != nil {
		return err
	}
	if _, err := wiki.BuildTexts(ctx, st); err != nil {
		return err
	}
	if _, err := embed.WriteTexts(ctx, st, g.languages()); err != nil {
		return err
	}
	if err := tone.Build(ctx, st); err != nil {
		return err
	}
	if err := authors.Build(ctx, st); err != nil {
		return err
	}
	// Last, since it ranks the catalog for every finished book (a minute).
	if err := recommend.BuildForYou(ctx, st, g.languages()); err != nil {
		return err
	}
	if err := st.Snapshot(ctx, g.servePath()); err != nil {
		return fmt.Errorf("publishing for the web app: %w", err)
	}

	methods := make([]string, 0, len(rep.EdgesByMethod))
	for m, n := range rep.EdgesByMethod {
		methods = append(methods, fmt.Sprintf("%s %d", m, n))
	}
	slices.Sort(methods)

	for _, line := range uploaded {
		fmt.Fprintf(out, "uploaded %s\n", line)
	}
	fmt.Fprintf(out, "records  %d shelf, %d catalog\n", rep.ShelfRecords, rep.CatalogRecords)
	fmt.Fprintf(out, "matches  %s\n", strings.Join(methods, ", "))
	if rep.OverridesApplied > 0 {
		fmt.Fprintf(out, "         plus %d overrides\n", rep.OverridesApplied)
	}
	fmt.Fprintf(out, "works    %d, of which %d are on my shelf and %d of those in the catalog\n",
		rep.Works, rep.ShelfWorks, rep.ShelfWorksInCatalog)
	if rep.ReviewRows > 0 {
		fmt.Fprintf(out, "review   %d matches to check in %s\n", rep.ReviewRows, reviewFile)
	}
	fmt.Fprintln(out)
	return printSignals(ctx, st, out)
}

func printSignals(ctx context.Context, st *store.Store, out io.Writer) error {
	tiers, err := signals.Tiers(ctx, st)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "tier\tworks\tweight\tmeaning")
	for _, t := range tiers {
		fmt.Fprintf(tw, "%s\t%d\t%.2f\t%s\n", t.Tier, t.Works, t.SeedWeight, t.Meaning)
	}
	tw.Flush()

	loans, err := signals.Loans(ctx, st)
	if err != nil || loans.Borrowed == 0 {
		return err
	}
	fmt.Fprintf(out, "\nlibrary loans: %d works borrowed, %d with a known outcome", loans.Borrowed, loans.Labeled)
	if loans.Labeled > 0 {
		fmt.Fprintf(out, ", %d finished (%.0f%%)", loans.Finished, 100*float64(loans.Finished)/float64(loans.Labeled))
	}
	fmt.Fprintln(out)
	return nil
}

// ingestTracker loads the web app's tracker file, if there is one, as the
// shelf source "tracker". It's the contract's JSONL, like any other source.
func ingestTracker(ctx context.Context, st *store.Store, path string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	shelf, err := jsonl.Read(f)
	if err != nil {
		return fmt.Errorf("tracker %s: %w", path, err)
	}
	return st.ReplaceShelf(ctx, "tracker", path, shelf)
}

// ingestInbox loads the exports waiting in the inbox, where the web app
// saves each one uploaded to it (a Shortcut on my phone sends Reading
// List's), under its source's name: <inbox>/readinglist. An export is
// loaded only if it's newer than the source's last ingest, so a manual
// `recbook ingest` since then wins. It returns a line for each one loaded.
func ingestInbox(ctx context.Context, st *store.Store, dir string) ([]string, error) {
	var loaded []string
	for _, src := range sources.ShelfSources {
		path := filepath.Join(dir, src.Name)
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		last, err := st.ImportedAt(ctx, src.Name)
		if err != nil {
			return nil, err
		}
		if !info.ModTime().After(last) {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		shelf, err := src.Read(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("uploaded %s: %w", path, err)
		}
		if err := st.ReplaceShelf(ctx, src.Name, path, shelf); err != nil {
			return nil, fmt.Errorf("uploaded %s: %w", path, err)
		}
		loaded = append(loaded, fmt.Sprintf("%s: %d items, %d events", src.Name, len(shelf.Items), len(shelf.Events)))
	}
	return loaded, nil
}
