package atlas

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"

	"github.com/KevinNavarreteParra/recbook/internal/store"
)

//go:embed near.sql
var nearSQL string

// Near is a book near a point in the content view.
type Near struct {
	WorkID     int64
	Title      string
	Author     string
	Finished   bool
	Backlog    bool // owned or wanted, unfinished
	Borrowable bool // the library has it
	Available  bool // ...and can lend it now
	WaitDays   sql.NullInt64
	Similarity float64
}

// NearOptions says which books Nearest looks among.
type NearOptions struct {
	Model        string
	Finished     bool     // the books I've finished
	Borrowable   bool     // the unfinished books the library has
	AvailableNow bool     // ...only those it can lend now
	Languages    []string // ...only recordings in these; nil for any
	Exclude      []int64  // never these works
	Limit        int      // at most this many; 0 means 15
}

// Nearest returns the books nearest a unit vector in the content view,
// nearest first.
func Nearest(ctx context.Context, st *store.Store, vector []float32, opts NearOptions) ([]Near, error) {
	if opts.Limit == 0 {
		opts.Limit = 15
	}
	exclude, languages := opts.Exclude, opts.Languages
	if exclude == nil {
		exclude = []int64{} // a NULL list would exclude everything
	}
	if languages == nil {
		languages = []string{}
	}
	rows, err := st.DB().QueryContext(ctx, nearSQL,
		sql.Named("vector", vector), sql.Named("model", opts.Model), sql.Named("exclude", exclude),
		sql.Named("finished", opts.Finished), sql.Named("borrowable", opts.Borrowable),
		sql.Named("available_now", opts.AvailableNow), sql.Named("languages", languages), sql.Named("k", opts.Limit))
	if err != nil {
		return nil, fmt.Errorf("nearest books: %w", err)
	}
	defer rows.Close()
	var out []Near
	for rows.Next() {
		var n Near
		if err := rows.Scan(&n.WorkID, &n.Title, &n.Author, &n.Finished, &n.Backlog, &n.Borrowable,
			&n.Available, &n.WaitDays, &n.Similarity); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Vector returns a work's content vector in model, or nil if it has none.
func Vector(ctx context.Context, st *store.Store, model string, workID int64) ([]float32, error) {
	var v any
	err := st.DB().QueryRowContext(ctx, `SELECT vector FROM work_vector WHERE model = ? AND work_id = ?`, model, workID).Scan(&v)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toFloats(v), nil
}
