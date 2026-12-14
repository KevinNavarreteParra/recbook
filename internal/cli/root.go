// Package cli defines recbook's commands. Each command is a thin wrapper:
// it parses flags, opens the store, and calls into the package that does the
// work, so the logic stays testable without a terminal.
package cli

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/KevinNavarreteParra/recbook/internal/store"
)

// Execute runs the command named on the command line. Ctrl-C or a SIGTERM
// (which is how systemd stops a job) cancels the command's context, so
// long-running commands save their current batch and exit cleanly.
func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return newRootCmd().ExecuteContext(ctx)
}

// globals are the flags every command shares.
type globals struct {
	dbPath string
	lang   string // --lang, as given; see languages
}

func newRootCmd() *cobra.Command {
	g := &globals{}
	root := &cobra.Command{
		Use:           "recbook",
		Short:         "Find borrowable library audiobooks similar to books you already liked",
		SilenceUsage:  true, // print usage for flag mistakes, not for runtime errors
		SilenceErrors: false,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().StringVar(&g.dbPath, "db", envOr("RECBOOK_DB", "data/recbook.duckdb"),
		"DuckDB database file (env RECBOOK_DB)")
	root.PersistentFlags().StringVar(&g.lang, "lang", envOr("RECBOOK_LANGUAGES", "en"),
		"languages I listen in, best first: ISO 639-1 codes like \"en,es\", or \"any\" (env RECBOOK_LANGUAGES)")

	root.AddCommand(
		newIngestCmd(g),
		newCrawlCmd(g),
		newRefreshCmd(g),
		newBuildCmd(g),
		newEnrichCmd(g),
		newWikiCmd(g),
		newBacklogCmd(g),
		newSearchCmd(g),
		newSimilarCmd(g),
		newForYouCmd(g),
		newAuthorCmd(g),
		newMapCmd(g),
		newEvalCmd(g),
		newSuiteCmd(g),
		newServeCmd(g),
		newEmbedCmd(g),
		newToneCmd(g),
		newNeighboursCmd(g),
		newNightlyCmd(g),
		newStatusCmd(g),
		newDemoCmd(g),
	)
	return root
}

// openStore opens the database named by --db.
func (g *globals) openStore(ctx context.Context) (*store.Store, error) {
	return store.Open(ctx, g.dbPath)
}

// languages are the --lang codes, lowercased, or nil for "any". Building
// uses them to choose the recording to offer and the description to embed
// for each work; search, similar and author keep only recordings in them.
func (g *globals) languages() []string {
	if strings.EqualFold(strings.TrimSpace(g.lang), "any") {
		return nil
	}
	var codes []string
	for _, code := range strings.Split(g.lang, ",") {
		if code = strings.ToLower(strings.TrimSpace(code)); code != "" {
			codes = append(codes, code)
		}
	}
	return codes
}

// dataDir is the folder holding the database. Hand-kept files (match
// overrides) and generated ones (the review file) live beside it.
func (g *globals) dataDir() string {
	return filepath.Dir(g.dbPath)
}

// servePath is where the read-only copy for the web app is published:
// data/recbook.duckdb → data/recbook.serve.duckdb.
func (g *globals) servePath() string {
	return strings.TrimSuffix(g.dbPath, ".duckdb") + ".serve.duckdb"
}

// trackerPath is the web app's tracker file, a shelf in JSONL.
func (g *globals) trackerPath() string {
	return filepath.Join(g.dataDir(), "tracker.jsonl")
}

// inboxDir is where the web app saves uploaded exports for the next build
// to load.
func (g *globals) inboxDir() string {
	return filepath.Join(g.dataDir(), "inbox")
}

// envOr returns the environment variable key, or fallback when it is unset.
func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}
