package tone

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"sync"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/store"
)

var (
	//go:embed pending.sql
	pendingSQL string
	//go:embed work_tone.sql
	workToneSQL string
	//go:embed load.sql
	loadSQL string
)

// Options tunes a run.
type Options struct {
	// Model and Provider are recorded with the tags: the model, which
	// tags are kept under, and who ran it. Model defaults to DefaultModel,
	// and should be the model the Tagger asks.
	Model, Provider string

	// Limit stops the run after this many texts; 0 means no limit.
	Limit int

	// Workers is how many requests are in flight at once. Default 8.
	Workers int

	// Progress, if set, is called as answers come in with how many texts
	// this run has finished, tagged or failed, and how many it set out to.
	Progress func(done, total int)
}

// Report summarizes a run.
type Report struct {
	Pending int // texts with no tags when the run started
	Tagged  int // texts this run tagged
	Left    int // texts still without tags
	Failed  int // texts whose request or answer failed; the next run asks again

	// Guessed counts the axes tagged without probabilities: the model
	// reported none, so the level it chose got them all.
	Guessed int

	InTokens, OutTokens int   // what the model read and wrote, for its bill
	Stopped             error // why the run ended early, if it did
}

// batchSize is how many tags are saved at a time, so a run cut short
// loses at most this many answers.
const batchSize = 50

// maxFailures in a row stop a run: the service is down, or refuses the
// token, rather than one answer being bad.
const maxFailures = 10

// Run tags each text in work_text that Options.Model hasn't tagged under
// this prompt, shelf works first, saving as it goes, and rebuilds
// work_tone if it tagged any. A run cut short (the context is cancelled)
// keeps what it saved, and the next run carries on from there.
func Run(ctx context.Context, st *store.Store, t Tagger, opts Options) (Report, error) {
	if opts.Model == "" {
		opts.Model = DefaultModel
	}
	if opts.Workers == 0 {
		opts.Workers = 8
	}
	todo, err := pendingBooks(ctx, st.DB(), opts.Model)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Pending: len(todo)}
	if opts.Limit > 0 && len(todo) > opts.Limit {
		todo = todo[:opts.Limit]
	}

	type result struct {
		hash string
		tags Tags
		err  error
	}
	work, stop := context.WithCancel(ctx)
	defer stop()
	jobs := make(chan pending)
	results := make(chan result)
	go func() {
		defer close(jobs)
		for _, p := range todo {
			select {
			case jobs <- p:
			case <-work.Done():
				return
			}
		}
	}()
	var wg sync.WaitGroup
	for range opts.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				tags, err := t.Tag(work, p.book)
				results <- result{p.hash, tags, err}
			}
		}()
	}
	go func() { wg.Wait(); close(results) }()

	var batch []result
	save := func() error {
		if len(batch) == 0 {
			return nil
		}
		now := time.Now().UTC()
		err := st.AppendRows(context.WithoutCancel(ctx), "tone_tag", func(add func(...any) error) error {
			for _, r := range batch {
				row := []any{opts.Model, opts.Provider, PromptVersion, r.hash}
				for _, p := range r.tags.Probs {
					row = append(row, []float32{float32(p[0]), float32(p[1]), float32(p[2])})
				}
				guessed := append([]string{}, r.tags.Guessed...) // not nil: the column is NOT NULL
				row = append(row, r.tags.Moods, guessed, r.tags.Answer, now)
				if err := add(row...); err != nil {
					return err
				}
			}
			return nil
		})
		batch = batch[:0]
		if err != nil {
			return fmt.Errorf("saving tone tags: %w", err)
		}
		return nil
	}

	var failure error // what stops the run, if it isn't the caller
	var lastErr error
	inARow := 0
	for r := range results {
		switch {
		case r.err != nil && work.Err() != nil:
			// Cancelled mid-request: not this book's fault.
		case r.err != nil:
			rep.Failed++
			lastErr = r.err
			if inARow++; inARow >= maxFailures && failure == nil {
				failure = fmt.Errorf("%d requests in a row failed, the last: %w", inARow, r.err)
				stop()
			}
		default:
			inARow = 0
			batch = append(batch, r)
			rep.Tagged++
			rep.Guessed += len(r.tags.Guessed)
			rep.InTokens += r.tags.InTokens
			rep.OutTokens += r.tags.OutTokens
			if len(batch) >= batchSize && failure == nil {
				if failure = save(); failure != nil {
					stop()
				}
			}
		}
		if opts.Progress != nil {
			opts.Progress(rep.Tagged+rep.Failed, len(todo))
		}
	}
	if err := save(); err != nil && failure == nil {
		failure = err
	}
	if failure == nil && rep.Tagged == 0 && rep.Failed > 0 && ctx.Err() == nil {
		// Nothing worked: the token, say, rather than one book.
		failure = fmt.Errorf("all %d requests failed, the last: %w", rep.Failed, lastErr)
	}
	rep.Left = rep.Pending - rep.Tagged
	if rep.Tagged > 0 {
		// Even when the run was cut short, so the tags it saved show.
		if err := Build(context.WithoutCancel(ctx), st); err != nil {
			return rep, err
		}
	}
	if failure != nil {
		return rep, failure
	}
	if err := ctx.Err(); err != nil {
		rep.Stopped = err
	}
	return rep, nil
}

// Build rebuilds work_tone, each work's tone from its text's tags by the
// default model under this prompt (work_tone.sql). Tags by any other model
// stay in the cache, for comparing. `recbook build` runs it, since works
// are renumbered.
func Build(ctx context.Context, st *store.Store) error {
	err := st.RunScript(ctx, workToneSQL, store.Vars{
		"model": DefaultModel, "prompt": PromptVersion, "threshold": Threshold,
	})
	if err != nil {
		return fmt.Errorf("work tone: %w", err)
	}
	return nil
}

// Load returns the tone of each of the works in ids that has one.
func Load(ctx context.Context, db *sql.DB, ids []int64) (map[int64]Tone, error) {
	out := map[int64]Tone{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, loadSQL, sql.Named("ids", ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var scores, terms, moods any
		if err := rows.Scan(&id, &scores, &terms, &moods); err != nil {
			return nil, err
		}
		t := Tone{Terms: stringList(terms), Moods: stringList(moods)}
		if list, ok := scores.([]any); ok {
			for _, v := range list {
				f, _ := v.(float64)
				t.Scores = append(t.Scores, f)
			}
		}
		out[id] = t
	}
	return out, rows.Err()
}

// pending is a text to tag, and what the model is told about it.
type pending struct {
	hash string
	book Book
}

func pendingBooks(ctx context.Context, db *sql.DB, model string) ([]pending, error) {
	rows, err := db.QueryContext(ctx, pendingSQL, sql.Named("model", model), sql.Named("prompt", PromptVersion))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pending
	for rows.Next() {
		var p pending
		var author sql.NullString
		var subjects any
		var duration sql.NullInt64
		if err := rows.Scan(&p.hash, &p.book.Text, &p.book.Title, &author, &subjects, &duration); err != nil {
			return nil, err
		}
		p.book.Author = author.String
		p.book.Subjects = stringList(subjects)
		p.book.DurationMin = int(duration.Int64)
		out = append(out, p)
	}
	return out, rows.Err()
}

// stringList reads a list of strings that DuckDB returned as []any.
func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, s := range list {
		if str, ok := s.(string); ok {
			out = append(out, str)
		}
	}
	return out
}
