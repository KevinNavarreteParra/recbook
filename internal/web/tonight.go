package web

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/backlog"
	"github.com/KevinNavarreteParra/recbook/internal/contract"
	vectors "github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/recommend"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

var (
	//go:embed tonight_stats.sql
	tonightStatsSQL string
	//go:embed recent.sql
	recentSQL string
)

// How many rows each section of the Tonight page shows before its link to
// the whole list.
const (
	likeRows    = 5
	backlogRows = 7
)

// tonightView is the home page: a sentence that sets what I can borrow
// and for how long, then books like the one I just finished, then my
// backlog.
type tonightView struct {
	When, Len, Tone string // the sentence's choices, as in the URL
	Stats           string // the backlog in numbers
	Like            *likeSection
	Backlog         section
}

// likeSection is "Like <a book I finished lately>".
type likeSection struct {
	Seed    int64
	Recent  []seedChip // the books it could be like, newest first
	Rows    []row
	All     string // the link to the whole list
	Empty   string
	Skipped bool // the book has nothing to compare
}

// section is a short list with links to more.
type section struct {
	Heading string
	Rows    []row
	Links   []link
	Empty   string
}

type link struct {
	Text, Href string
}

// whenChoices and the rest are the sentence's choices: the value in the
// URL, then the words.
var (
	whenChoices = [][2]string{{"", "now"}, {"7", "within a week"}, {"14", "within two weeks"}, {"any", "whenever"}}
	lenChoices  = [][2]string{{"", "any length"}, {"short", "under 6 hours"}, {"medium", "6 to 12 hours"}, {"long", "over 12 hours"}}
)

// tonightFilters turns the sentence's choices into the filters lists take.
func tonightFilters(q url.Values) filters {
	f := filters{Length: q.Get("len"), Tone: q.Get("tone")}
	switch q.Get("when") {
	case "":
		f.AvailableNow = true
	case "7", "14":
		f.MaxWait = q.Get("when")
	}
	return f
}

// query writes the filters back as a list page's query string.
func (f filters) query() string {
	v := url.Values{}
	if f.AvailableNow {
		v.Set("now", "1")
	}
	for k, x := range map[string]string{"wait": f.MaxWait, "len": f.Length, "tone": f.Tone, "mood": f.Mood} {
		if x != "" {
			v.Set(k, x)
		}
	}
	return v.Encode()
}

// lengthFits reports whether a running time is within the length chosen.
func (f filters) lengthFits(minutes sql.NullInt64) bool {
	lo, hi := f.minutes()
	if lo == 0 && hi == 0 {
		return true
	}
	if !minutes.Valid {
		return false
	}
	return int(minutes.Int64) >= lo && (hi == 0 || int(minutes.Int64) < hi)
}

func (s *Server) tonightPage(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	ctx := r.Context()
	q := r.URL.Query()
	f := tonightFilters(q)
	view := tonightView{When: q.Get("when"), Len: f.Length, Tone: f.Tone}

	stats, err := backlogStats(ctx, st)
	if err != nil {
		s.fail(w, err)
		return
	}
	view.Stats = stats.sentence()

	// Like the book I finished last, or the one chosen.
	recent, err := s.recentlyFinished(ctx, st, 8)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(recent) > 0 {
		like := &likeSection{Seed: recent[0].ID, Recent: recent}
		if id, err := strconv.ParseInt(q.Get("like"), 10, 64); err == nil {
			like.Seed = id
			if !slices.ContainsFunc(recent, func(c seedChip) bool { return c.ID == id }) {
				chip, err := workChip(ctx, st, id)
				if err != nil {
					s.fail(w, err)
					return
				}
				like.Recent = append([]seedChip{chip}, recent...)
			}
		}
		g, err := s.graphOf(ctx, st)
		if err != nil {
			s.fail(w, err)
			return
		}
		recs, seeds, err := recommend.Similar(ctx, st, recommend.Options{
			Seeds: []int64{like.Seed}, AvailableNow: f.AvailableNow, MaxWaitDays: f.maxWaitDays(),
			PerAuthor: 3, Diversity: recommend.DefaultDiversity, Limit: 60, Languages: s.languages,
			Tone: f.toneTerms(), Graph: g,
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		like.Skipped = len(seeds) > 0 && seeds[0].Skipped
		var fit []recommend.Rec
		for _, rec := range recs {
			if f.lengthFits(rec.DurationMin) {
				fit = append(fit, rec)
			}
		}
		like.Rows = s.recommendRows(fit[:min(likeRows, len(fit))])
		for i := range like.Rows {
			like.Rows[i].Why = "" // the heading says what they're like
		}
		if len(fit) > likeRows {
			like.All = "/similar?seed=" + strconv.FormatInt(like.Seed, 10) + "&" + f.query()
		}
		like.Empty = "Nothing like it to borrow " + choiceWords(whenChoices, view.When) + "."
		if like.Skipped {
			like.Empty = "This book has no description or subjects to compare."
		}
		view.Like = like
	}

	// My backlog.
	entries, err := backlog.List(ctx, st, backlog.Options{
		AvailableNow: f.AvailableNow, MaxWaitDays: f.maxWaitDays(), Tone: f.toneTerms(), Limit: 1000,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	var fit []backlog.Entry
	for _, e := range entries {
		if f.lengthFits(e.DurationMin) {
			fit = append(fit, e)
		}
	}
	b := section{Rows: s.backlogRows(fit[:min(backlogRows, len(fit))])}
	switch view.When {
	case "":
		b.Heading = fmt.Sprintf("From my backlog · %d free now", len(fit))
	case "any":
		b.Heading = fmt.Sprintf("From my backlog · %d in Libby", len(fit))
	default:
		b.Heading = fmt.Sprintf("From my backlog · %d free %s", len(fit), choiceWords(whenChoices, view.When))
	}
	if len(fit) > backlogRows {
		b.Links = append(b.Links, link{fmt.Sprintf("All %d →", len(fit)), "/backlog?" + f.query()})
	}
	if view.When == "" && stats.Soon > 0 {
		b.Links = append(b.Links, link{fmt.Sprintf("%d more free within two weeks", stats.Soon), "/?" + withWhen(q, "14")})
	}
	if stats.NotInLibrary > 0 {
		b.Links = append(b.Links, link{Text: fmt.Sprintf("%d not in Libby", stats.NotInLibrary)})
	}
	b.Empty = "Nothing on my backlog fits."
	view.Backlog = b

	s.render(w, r, "tonight", page{Nav: "tonight", Filters: f, Extra: view})
}

// withWhen is the query string q with its "when" set to when.
func withWhen(q url.Values, when string) string {
	v := url.Values{}
	for k, xs := range q {
		v[k] = slices.Clone(xs)
	}
	v.Set("when", when)
	return v.Encode()
}

// choiceWords is the words for a choice's value.
func choiceWords(choices [][2]string, value string) string {
	for _, c := range choices {
		if c[0] == value {
			return c[1]
		}
	}
	return choices[0][1]
}

// stats is the backlog in numbers (tonight_stats.sql).
type stats struct {
	InLibrary, Free, Soon, NotInLibrary int
	AsOf                                sql.NullTime
}

func backlogStats(ctx context.Context, st *store.Store) (stats, error) {
	var x stats
	err := st.DB().QueryRowContext(ctx, tonightStatsSQL).Scan(&x.InLibrary, &x.Free, &x.Soon, &x.NotInLibrary, &x.AsOf)
	return x, err
}

// sentence is the sub-line under the Tonight page's heading: "86 of the
// 142 backlog books Libby has are free now · availability as of 2026 Dec
// 13".
func (x stats) sentence() string {
	if x.InLibrary == 0 {
		return "Libby has none of my backlog books."
	}
	s := fmt.Sprintf("%d of the %d backlog books Libby has are free now", x.Free, x.InLibrary)
	if x.AsOf.Valid {
		s += " · availability as of " + x.AsOf.Time.Local().Format(dayFormat)
	}
	return s
}

// dayFormat writes a day year first: "2026 Dec 13".
const dayFormat = "2006 Jan 2"

// recentlyFinished lists the books I finished most recently, newest
// first: from the published copy, and from finishes marked here since.
func (s *Server) recentlyFinished(ctx context.Context, st *store.Store, k int) ([]seedChip, error) {
	type finish struct {
		chip seedChip
		on   time.Time
	}
	var all []finish
	rows, err := st.DB().QueryContext(ctx, recentSQL, sql.Named("model", vectors.DefaultModel), sql.Named("limit", k))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f finish
		if err := rows.Scan(&f.chip.ID, &f.chip.Title, &f.chip.Author, &f.on); err != nil {
			return nil, err
		}
		all = append(all, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, e := range s.tracker.History() {
		if e.Kind != contract.Finished {
			continue
		}
		var f finish
		err := st.DB().QueryRowContext(ctx, `SELECT work_id, title, coalesce(author, '') FROM borrowable WHERE title_id = ?`, e.Item.ID).
			Scan(&f.chip.ID, &f.chip.Title, &f.chip.Author)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		f.on = e.On.Time()
		all = append(all, f)
	}
	slices.SortStableFunc(all, func(a, b finish) int { return b.on.Compare(a.on) })
	var out []seedChip
	for _, f := range all {
		if !slices.ContainsFunc(out, func(c seedChip) bool { return c.ID == f.chip.ID }) {
			out = append(out, f.chip)
		}
	}
	return out[:min(k, len(out))], nil
}

// workChip names a work.
func workChip(ctx context.Context, st *store.Store, id int64) (seedChip, error) {
	chip := seedChip{ID: id}
	err := st.DB().QueryRowContext(ctx, `SELECT title, coalesce(author, '') FROM work WHERE work_id = ?`, id).
		Scan(&chip.Title, &chip.Author)
	return chip, err
}
