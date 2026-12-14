package web

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/atlas"
	"github.com/KevinNavarreteParra/recbook/internal/blurb"
	vectors "github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/library"
	"github.com/KevinNavarreteParra/recbook/internal/recommend"
	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/tone"
)

var (
	//go:embed book.sql
	bookSQL string
	//go:embed author_count.sql
	authorCountSQL string
)

// trailLength is how many books back the trail remembers.
const trailLength = 5

// bookView is one book's panel: what it is, whether I can borrow it, why
// it might suit me, and the books nearest it.
type bookView struct {
	WorkID       int64
	Title        string
	Author       string
	Narrator     string
	Length       string
	Available    bool
	Availability string // "Free now", "~21 days, 4 holds", "Not in Libby"
	AsOf         string
	URL          string
	TitleID      string // the recording, for the tracker; "" if the library hasn't one
	Mark         *Status
	Tone         string
	Why          []string // short sentences from the book's own facts
	Blurb        string   // its blurb's first sentences
	BlurbRest    string   // ...and the rest, behind "more"
	Near         []row
	Trail        []crumb // the books I came through, oldest first
	From         string  // the trail with this book on the end, for its links
	OnMap        bool    // it has a vector, so Explore can show its nearest
	Similar      string  // the link to the whole list like it
	Mode         string  // where its links lead: "" its aside, "page", "explore" (see bookHref)
}

// crumb is a book on the trail, and the trail before it.
type crumb struct {
	WorkID int64
	Title  string
	From   string
}

// bookPage answers /book/{id}: for htmx the panel alone, to swap into the
// page's aside, and otherwise a whole page holding it. ?from= is the
// trail of books I followed to get here.
func (s *Server) bookPage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad book id", http.StatusBadRequest)
		return
	}
	st, done := s.store()
	defer done()
	view, err := s.book(r.Context(), st, id, r.URL.Query().Get("from"))
	if err == sql.ErrNoRows {
		http.Error(w, "No such book.", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		s.renderPartial(w, "book-panel", view)
		return
	}
	view.Mode = "page"
	s.render(w, r, "book", page{Nav: "book", Extra: view})
}

// book gathers a book's panel. trail is the comma-separated ids of the
// books before it.
func (s *Server) book(ctx context.Context, st *store.Store, id int64, trail string) (*bookView, error) {
	v := &bookView{WorkID: id}
	var titleID, narrator, url, tier, description sql.NullString
	var minutes, wait, holds sql.NullInt64
	var abridged bool
	var asOf, finishedOn sql.NullTime
	var terms, moods any
	err := st.DB().QueryRowContext(ctx, bookSQL, sql.Named("work_id", id)).Scan(&v.Title, &v.Author, &titleID, &narrator,
		&minutes, &abridged, &v.Available, &wait, &holds, &asOf, &url, &tier, &terms, &moods, &description, &finishedOn)
	if err != nil {
		return nil, err
	}
	v.TitleID, v.Narrator, v.URL = titleID.String, narrator.String, url.String
	v.Length = hoursMinutes(minutes, abridged)
	v.Tone = tone.Of(terms, moods).String()
	v.Blurb, v.BlurbRest = excerpt(blurb.Clean(description.String), 280)
	switch {
	case !titleID.Valid:
		v.Availability = "Not in Libby"
	case v.Available:
		v.Availability = "Free now"
	case wait.Valid:
		v.Availability = fmt.Sprintf("~%d days, %s", wait.Int64, plural(holds.Int64, "hold"))
	default:
		v.Availability = "Availability unknown"
	}
	if titleID.Valid {
		v.AsOf = library.AsOf(asOf, time.Now())
		if m, ok := s.tracker.Statuses()[v.TitleID]; ok {
			v.Mark = &m
		}
	}

	// Why it might suit me, from its own facts.
	switch tier.String {
	case "T2", "T3":
		if finishedOn.Valid {
			v.Why = append(v.Why, "I finished it "+finishedOn.Time.Format(dayFormat)+".")
		} else {
			v.Why = append(v.Why, "I've finished it.")
		}
	case "T4":
		v.Why = append(v.Why, "I own it.")
	case "T5":
		v.Why = append(v.Why, "It's on my want list.")
	case "N":
		v.Why = append(v.Why, "I gave up on it.")
	}
	var author string
	var others int
	err = st.DB().QueryRowContext(ctx, authorCountSQL, sql.Named("work_id", id)).Scan(&author, &others)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if others > 0 {
		v.Why = append(v.Why, fmt.Sprintf("I've finished %s by %s.", plural(int64(others), "other"), author))
	}
	vector, err := atlas.Vector(ctx, st, vectors.DefaultModel, id)
	if err != nil {
		return nil, err
	}
	if vector != nil {
		v.OnMap = true
		near, err := atlas.Nearest(ctx, st, vector, atlas.NearOptions{
			Model: vectors.DefaultModel, Finished: true, Exclude: []int64{id}, Limit: 2})
		if err != nil {
			return nil, err
		}
		if len(near) > 0 {
			var titles []string
			for _, n := range near {
				titles = append(titles, shortTitle(n.Title))
			}
			v.Why = append(v.Why, "Of the books I've finished, it reads most like "+strings.Join(titles, " and ")+".")
		}
	}

	// The trail, and the books nearest this one.
	ids := trailIDs(trail)
	for i, t := range ids {
		chip, err := workChip(ctx, st, t)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		v.Trail = append(v.Trail, crumb{WorkID: t, Title: chip.Title, From: joinIDs(ids[:i])})
	}
	v.From = joinIDs(append(ids, id))
	g, err := s.graphOf(ctx, st)
	if err != nil {
		return nil, err
	}
	recs, seeds, err := recommend.Similar(ctx, st, recommend.Options{
		Seeds: []int64{id}, MaxWaitDays: -1, PerAuthor: 3, Diversity: recommend.DefaultDiversity,
		Limit: 6, Languages: s.languages, Graph: g,
	})
	if err != nil {
		return nil, err
	}
	if len(seeds) == 0 || !seeds[0].Skipped {
		v.Near = s.recommendRows(recs)
		for i := range v.Near {
			v.Near[i].Why = ""
		}
		v.Similar = "/similar?seed=" + strconv.FormatInt(id, 10)
	}
	return v, nil
}

// excerpt splits text after the first sentence end at or past n
// characters, if there's much after it.
func excerpt(text string, n int) (string, string) {
	if len(text) < n+120 {
		return text, ""
	}
	for i := n; i < len(text)-1; i++ {
		if strings.ContainsRune(".!?", rune(text[i])) && text[i+1] == ' ' {
			if len(text)-i < 120 {
				break
			}
			return text[:i+1], strings.TrimSpace(text[i+1:])
		}
	}
	return text, ""
}

// shortTitle is a title without its subtitle or a bracketed note:
// "Prosperity & Violence: The Political Economy of Development (Norton
// Series in World Politics)" is "Prosperity & Violence".
func shortTitle(title string) string {
	for _, sep := range []string{": ", " (", " - "} {
		if i := strings.Index(title, sep); i > 0 {
			title = title[:i]
		}
	}
	return title
}

// trailIDs reads a trail, "12,34,56", keeping its last trailLength-1
// books, so that with the current one it holds trailLength.
func trailIDs(trail string) []int64 {
	var ids []int64
	for _, part := range strings.Split(trail, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	return ids[max(0, len(ids)-(trailLength-1)):]
}

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}
