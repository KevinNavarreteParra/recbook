// Package library answers "can I borrow it?" for each work: which of the
// library's recordings to offer, and how available it is. Backlog, search
// and recommendations all read the borrowable table it builds.
package library

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/store"
)

//go:embed borrowable.sql
var borrowableSQL string

// Build rebuilds the borrowable table, offering each work in the first of
// languages (ISO 639-1 codes, "en") that the library has it in; with no
// languages, any. It needs resolve to have run.
func Build(ctx context.Context, st *store.Store, languages []string) error {
	if err := st.RunScript(ctx, borrowableSQL, store.Vars{"languages": languages}); err != nil {
		return fmt.Errorf("library: %w", err)
	}
	return nil
}

// StaleAfter is how old availability may be before it's shown with its
// date. The backlog's is refreshed every night; the rest of the catalog's
// only by the weekly crawl, so it can be days old.
const StaleAfter = 24 * time.Hour

// AsOf is the day availability given at fetched was true, for showing
// beside it ("Nov 24"), or "" when it's no more than StaleAfter old at now
// or its time isn't known.
func AsOf(fetched sql.NullTime, now time.Time) string {
	if !fetched.Valid || now.Sub(fetched.Time) <= StaleAfter {
		return ""
	}
	return fetched.Time.In(now.Location()).Format("Jan 2")
}
