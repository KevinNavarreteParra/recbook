package web

import (
	"bytes"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/backlog"
	"github.com/KevinNavarreteParra/recbook/internal/contract"
	"github.com/KevinNavarreteParra/recbook/internal/library"
	"github.com/KevinNavarreteParra/recbook/internal/recommend"
	"github.com/KevinNavarreteParra/recbook/internal/search"
	"github.com/KevinNavarreteParra/recbook/internal/tone"
)

// filters are the options every list shares, read from the query string.
type filters struct {
	AvailableNow bool   // "now=1"
	MaxWait      string // "wait": "", "7", "14", "30"
	Length       string // "len": "", "short", "medium", "long"
	IncludeRead  bool   // "read=1"
	Tone         string // "tone": "", or one of tone.AxisTerms ("fast")
	Mood         string // "mood": "", or one of tone.Moods ("cozy")
	Classics     bool   // "classics=1": classics mode, on the recommend page
	Before       string // "before": with classics, "" or a year ("1900")
}

func readFilters(q url.Values) filters {
	return filters{
		AvailableNow: q.Get("now") == "1",
		MaxWait:      q.Get("wait"),
		Length:       q.Get("len"),
		IncludeRead:  q.Get("read") == "1",
		Tone:         q.Get("tone"),
		Mood:         q.Get("mood"),
		Classics:     q.Get("classics") == "1",
		Before:       q.Get("before"),
	}
}

// view is the blend recommendations use: classics mode's, or the default.
func (f filters) view() recommend.Blend {
	if f.Classics {
		return recommend.ClassicsBlend
	}
	return recommend.DefaultBlend
}

// beforeYear is the year classics mode's books must be older than, or 0.
func (f filters) beforeYear() int {
	if year, err := strconv.Atoi(f.Before); err == nil && f.Classics {
		return year
	}
	return 0
}

// toneTerms are the terms a result's tone must have: the tone and mood
// chosen, or nil for neither. Anything else in the URL is ignored.
func (f filters) toneTerms() []string {
	terms, err := tone.ParseTerms(f.Tone + "," + f.Mood)
	if err != nil || len(terms) == 0 {
		return nil
	}
	return terms
}

func (f filters) maxWaitDays() int {
	if days, err := strconv.Atoi(f.MaxWait); err == nil {
		return days
	}
	return -1
}

// minutes turns the length choice into a range; 0 means no bound.
func (f filters) minutes() (min, max int) {
	switch f.Length {
	case "short":
		return 0, 6 * 60
	case "medium":
		return 6 * 60, 12 * 60
	case "long":
		return 12 * 60, 0
	}
	return 0, 0
}

// row is one book in any results table.
type row struct {
	WorkID       int64
	TitleID      string
	Title        string
	Subtitle     string
	Author       string
	Narrator     string
	Length       string
	Available    bool
	Availability string // "now", or "~21 days, 4 holds"
	When         string // the same, short: "now", "~21 days"
	AsOf         string // the day the availability is from, when it's over a day old
	Mine         string // my relation to it: "read", "own", "want", ...
	Why          string // for recommendations: the closest seed
	Tone         string // its tone, if tagged: "fast · funny · adventurous"
	URL          string
	Mark         *Status // my latest mark in the tracker, if any
}

// rowsView is a results table and what produced it.
type rowsView struct {
	Rows     []row
	Empty    string // shown when there are no rows
	Caption  string
	Classics bool // "More like this" stays in classics mode
}

// page is what every page template gets.
type page struct {
	Nav     string // which tab is active
	Search  string // the words in the header's search box
	Query   string
	Filters filters
	Results *rowsView
	Seeds   []seedChip
	Extra   any // page-specific data
}

type seedChip struct {
	ID     int64
	Title  string
	Author string
}

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	f := readFilters(r.URL.Query())
	p := page{Nav: "search", Search: q, Query: q, Filters: f}

	if q == "" {
		p.Results = &rowsView{Empty: "Type a title, author, narrator or subject in the box above."}
	} else {
		min, max := f.minutes()
		results, err := search.Search(r.Context(), st, search.Query{
			Text: q, AvailableNow: f.AvailableNow, MaxWaitDays: f.maxWaitDays(),
			MinMinutes: min, MaxMinutes: max, IncludeRead: f.IncludeRead, Limit: 30, Languages: s.languages,
			Tone: f.toneTerms(),
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		p.Results = &rowsView{Rows: s.searchRows(results), Empty: "No matches. Try fewer words, or include books you've read."}
	}
	s.render(w, r, "search", p)
}

func (s *Server) recommendPage(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	f := readFilters(r.URL.Query())
	p := page{Nav: "recommend", Filters: f}

	var ids []int64
	for _, v := range r.URL.Query()["seed"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		g, err := s.graphOf(r.Context(), st)
		if err != nil {
			s.fail(w, err)
			return
		}
		recs, seeds, err := recommend.Similar(r.Context(), st, recommend.Options{
			Seeds: ids, AvailableNow: f.AvailableNow, MaxWaitDays: f.maxWaitDays(),
			IncludeRead: f.IncludeRead, PerAuthor: 3, Diversity: recommend.DefaultDiversity, Limit: 30,
			Languages: s.languages, Tone: f.toneTerms(), Graph: g,
			Views: f.view(), Classics: f.Classics, Before: f.beforeYear(),
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		var skipped []string
		for _, sd := range seeds {
			p.Seeds = append(p.Seeds, seedChip{sd.WorkID, sd.Title, sd.Author})
			if sd.Skipped {
				skipped = append(skipped, sd.Title)
			}
		}
		view := &rowsView{Rows: s.recommendRows(recs), Empty: "No recommendations with these filters.", Classics: f.Classics}
		if f.Classics && len(recs) == 0 {
			view.Empty = "No recommendations with these filters. Classics mode needs the Wikipedia texts that recbook wiki fetches."
		}
		if len(skipped) > 0 {
			view.Caption = "Skipped (nothing to compare): " + strings.Join(skipped, ", ")
		}
		p.Results = view
	}
	s.render(w, r, "recommend", p)
}

// forYouPage shows the "for you" list that build made from my whole
// history, filtered.
func (s *Server) forYouPage(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	f := readFilters(r.URL.Query())
	min, max := f.minutes()
	recs, walked, err := recommend.ListForYou(r.Context(), st, recommend.ListOptions{
		AvailableNow: f.AvailableNow, MaxWaitDays: f.maxWaitDays(), MinMinutes: min, MaxMinutes: max,
		Languages: s.languages, Tone: f.toneTerms(), Limit: 30,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	caption := ""
	if walked.Finished > 0 {
		caption = fmt.Sprintf("From the %s you've finished.", plural(int64(walked.Finished), "book"))
	}
	view := &rowsView{Rows: s.recommendRows(recs), Caption: caption,
		Empty: "Nothing matches these filters, or the list hasn't been made yet (recbook build makes it)."}
	s.render(w, r, "foryou", page{Nav: "foryou", Filters: f, Results: view})
}

// seedOptions suggests seeds as I type, books on my shelf first.
func (s *Server) seedOptions(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var works []search.Work
	if q != "" {
		var err error
		if works, err = search.Find(r.Context(), st, q, s.languages); err != nil {
			s.fail(w, err)
			return
		}
	}
	s.renderPartial(w, "seed-options", works)
}

// seedChip renders one chosen seed, to add to the seed list.
func (s *Server) seedChip(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	chip := seedChip{ID: id}
	err = st.DB().QueryRowContext(r.Context(), `SELECT title, coalesce(author, '') FROM work WHERE work_id = ?`, id).
		Scan(&chip.Title, &chip.Author)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.renderPartial(w, "seed-chip", chip)
}

func (s *Server) backlogPage(w http.ResponseWriter, r *http.Request) {
	st, done := s.store()
	defer done()
	f := readFilters(r.URL.Query())
	entries, err := backlog.List(r.Context(), st, backlog.Options{
		AvailableNow: f.AvailableNow, MaxWaitDays: f.maxWaitDays(), Tone: f.toneTerms(), Limit: 300,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, "backlog", page{Nav: "backlog", Filters: f, Results: &rowsView{
		Rows: s.backlogRows(entries), Empty: "Nothing on your backlog matches."}})
}

// mark records a mark for a catalog recording and returns its new actions.
func (s *Server) mark(w http.ResponseWriter, r *http.Request) {
	titleID, kind := r.FormValue("title_id"), contract.EventKind(r.FormValue("kind"))
	if !isMark(kind) {
		http.Error(w, "unknown mark", http.StatusBadRequest)
		return
	}
	st, done := s.store()
	item, err := catalogItem(r, st.DB(), titleID)
	done()
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.tracker.Mark(item, kind); err != nil {
		s.fail(w, err)
		return
	}
	s.renderActions(w, titleID)
}

func (s *Server) undo(w http.ResponseWriter, r *http.Request) {
	titleID := r.FormValue("title_id")
	if err := s.tracker.Undo(titleID); err != nil {
		s.fail(w, err)
		return
	}
	if r.FormValue("from") == "history" {
		w.Header().Set("HX-Refresh", "true") // the history page is simplest to redraw whole
		return
	}
	s.renderActions(w, titleID)
}

func (s *Server) renderActions(w http.ResponseWriter, titleID string) {
	rw := row{TitleID: titleID}
	if st, ok := s.tracker.Statuses()[titleID]; ok {
		rw.Mark = &st
	}
	s.renderPartial(w, "actions", rw)
}

// catalogItem describes a catalog recording as a shelf item, for the
// tracker. Its OverDrive ref ties it to the catalog record exactly.
func catalogItem(r *http.Request, db *sql.DB, titleID string) (contract.ShelfItem, error) {
	item := contract.ShelfItem{ID: titleID, Format: contract.Audiobook, Refs: map[string]string{contract.RefOverDrive: titleID}}
	var subtitle sql.NullString
	var authors, isbns []any
	err := db.QueryRowContext(r.Context(), `
		SELECT title, subtitle,
		       list_transform(list_filter(creators, lambda c: c.role = 'author'), lambda c: c.name),
		       isbns
		FROM catalog_title WHERE title_id = ? LIMIT 1`, titleID).Scan(&item.Title, &subtitle, &authors, &isbns)
	if err != nil {
		return item, fmt.Errorf("catalog title %s: %w", titleID, err)
	}
	item.Subtitle = subtitle.String
	for _, a := range authors {
		item.Authors = append(item.Authors, a.(string))
	}
	if len(item.Authors) == 0 {
		item.Authors = []string{"Unknown"}
	}
	for _, i := range isbns {
		item.ISBNs = append(item.ISBNs, i.(string))
	}
	return item, nil
}

// Rows from each kind of result.

func (s *Server) searchRows(results []search.Result) []row {
	marks := s.tracker.Statuses()
	var out []row
	for _, r := range results {
		out = append(out, s.withMark(marks, row{
			WorkID: r.WorkID, TitleID: r.TitleID, Title: r.Title, Subtitle: r.Subtitle, Author: r.Author,
			Narrator: r.Narrator, Length: hoursMinutes(r.DurationMin, r.Abridged), Available: r.Available,
			When: when(r.Available, r.WaitDays), Availability: availability(r.Available, r.WaitDays, r.Holds), AsOf: library.AsOf(r.AsOf, time.Now()),
			Mine: tierLabel(r.Tier), Tone: r.Tone.String(), URL: r.URL,
		}))
	}
	return out
}

func (s *Server) recommendRows(recs []recommend.Rec) []row {
	marks := s.tracker.Statuses()
	var out []row
	for _, r := range recs {
		out = append(out, s.withMark(marks, row{
			WorkID: r.WorkID, TitleID: r.TitleID, Title: r.Title, Author: r.Author, Narrator: r.Narrator,
			Length: hoursMinutes(r.DurationMin, r.Abridged), Available: r.Available,
			When: when(r.Available, r.WaitDays), Availability: availability(r.Available, r.WaitDays, r.Holds), AsOf: library.AsOf(r.AsOf, time.Now()),
			Mine: tierLabel(r.Tier), Why: why(r), Tone: r.Tone.String(), URL: r.URL,
		}))
	}
	return out
}

// why says which seed a recommendation is most like, if any.
func why(r recommend.Rec) string {
	if r.Like == "" {
		return ""
	}
	return fmt.Sprintf("like %s (%s)", r.Like, r.SimilarityText())
}

func (s *Server) backlogRows(entries []backlog.Entry) []row {
	marks := s.tracker.Statuses()
	var out []row
	for _, e := range entries {
		out = append(out, s.withMark(marks, row{
			WorkID: e.WorkID, TitleID: e.TitleID, Title: e.Title, Author: e.Author, Narrator: e.Narrator,
			Length: hoursMinutes(e.DurationMin, e.Abridged), Available: e.Available,
			When: when(e.Available, e.WaitDays), Availability: availability(e.Available, e.WaitDays, e.Holds), AsOf: library.AsOf(e.AsOf, time.Now()),
			Mine: tierLabel(e.Tier), Tone: e.Tone.String(), URL: e.URL,
		}))
	}
	return out
}

func (s *Server) withMark(marks map[string]Status, r row) row {
	if m, ok := marks[r.TitleID]; ok {
		r.Mark = &m
	}
	return r
}

// Rendering.

// render writes a whole page, or for an htmx request only the results.
func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, p page) {
	t := s.tmpl[name]
	target := "layout"
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "results" {
		target = "results"
	}
	var buf bytes.Buffer
	data := any(p)
	if target == "results" {
		data = p.Results
	}
	if err := t.ExecuteTemplate(&buf, target, data); err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

// renderPartial writes one fragment for htmx to swap in.
func (s *Server) renderPartial(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := s.tmpl["search"].ExecuteTemplate(&buf, name, data); err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Something went wrong: "+err.Error(), http.StatusInternalServerError)
}

// Labels.

func isMark(k contract.EventKind) bool {
	for _, m := range marks {
		if m == k {
			return true
		}
	}
	return false
}

func markLabel(k contract.EventKind) string {
	switch k {
	case contract.Started:
		return "listening"
	case contract.Finished:
		return "finished"
	case contract.Abandoned:
		return "gave up"
	case contract.Wanted:
		return "want"
	}
	return string(k)
}

func tierLabel(tier string) string {
	switch tier {
	case "T2":
		return "read, own"
	case "T3":
		return "read"
	case "T4":
		return "own"
	case "T5":
		return "want"
	case "N":
		return "gave up"
	}
	return ""
}

func hoursMinutes(minutes sql.NullInt64, abridged bool) string {
	if !minutes.Valid {
		return ""
	}
	s := fmt.Sprintf("%dh%02d", minutes.Int64/60, minutes.Int64%60)
	if abridged {
		s += " (abridged)"
	}
	return s
}

func availability(available bool, waitDays, holds sql.NullInt64) string {
	switch {
	case available:
		return "now"
	case waitDays.Valid:
		return fmt.Sprintf("~%d days, %s", waitDays.Int64, plural(holds.Int64, "hold"))
	default:
		return "unknown"
	}
}

// when says briefly when a book can be borrowed: "now", "~21 days", or
// "—" if the library hasn't said.
func when(available bool, waitDays sql.NullInt64) string {
	switch {
	case available:
		return "now"
	case waitDays.Valid:
		return fmt.Sprintf("~%d days", waitDays.Int64)
	}
	return "—"
}

// bookHref is where a link to a book leads: its panel ("" or "page"), or
// its web on Explore ("explore"), carrying the trail of books before it.
func bookHref(mode string, id int64, from string) string {
	var u string
	if mode == "explore" {
		u = "/explore?book=" + strconv.FormatInt(id, 10)
		if from != "" {
			u += "&from=" + from
		}
		return u
	}
	u = "/book/" + strconv.FormatInt(id, 10)
	if from != "" {
		u += "?from=" + from
	}
	return u
}

// plural writes a count and a noun, adding an "s" unless the count is 1.
func plural(n int64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
