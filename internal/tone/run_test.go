package tone

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/demo"
	"github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/library"
	"github.com/KevinNavarreteParra/recbook/internal/resolve"
	"github.com/KevinNavarreteParra/recbook/internal/signals"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

// fakeTagger calls submarine books fast and heavy, spy novels slow, and
// the rest middling, and records what it was asked.
type fakeTagger struct {
	mu    sync.Mutex
	books []Book
	fail  func(Book) error
}

func (f *fakeTagger) Tag(_ context.Context, b Book) (Tags, error) {
	f.mu.Lock()
	f.books = append(f.books, b)
	f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(b); err != nil {
			return Tags{}, err
		}
	}
	mid := [3]float64{0.2, 0.6, 0.2}
	t := Tags{Probs: [][3]float64{mid, mid, mid, mid, mid, mid}, Moods: []string{"reflective"}, Answer: "{}", InTokens: 600, OutTokens: 80}
	text := strings.ToLower(b.Text)
	switch {
	case strings.Contains(text, "submarine"):
		t.Probs[0] = [3]float64{0, 0.1, 0.9}   // fast
		t.Probs[1] = [3]float64{0.1, 0.2, 0.7} // heavy, just
		t.Moods = []string{"tense", "adventurous"}
	case strings.Contains(text, "spy"):
		t.Probs[0] = [3]float64{0.8, 0.2, 0} // slow
		t.Guessed = []string{"humor"}
	}
	return t, nil
}

// setup loads the demo with descriptions and subjects and builds what
// tagging needs: works, the library's recordings and the texts.
func setup(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := demo.Load(ctx, st); err != nil {
		t.Fatal(err)
	}
	titles, avail := demo.Catalog()
	for i := range titles {
		titles[i].Description = demo.Blurbs[titles[i].ID]
		titles[i].Subjects = demo.Subjects[titles[i].ID]
	}
	if err := st.SaveCatalog(ctx, demo.Library, titles, avail, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve.Run(ctx, st, resolve.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := signals.Run(ctx, st, signals.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := library.Build(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := embed.WriteTexts(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	return st
}

func count(t *testing.T, st *store.Store, query string) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRunTagsOnceAndResumes(t *testing.T) {
	ctx := context.Background()
	st := setup(t)
	texts := count(t, st, "SELECT count(DISTINCT text_hash) FROM work_text")
	if texts != len(demo.Blurbs) {
		t.Fatalf("%d texts, want %d", texts, len(demo.Blurbs))
	}

	// A run with a limit tags that many, shelf works first.
	f := &fakeTagger{}
	rep, err := Run(ctx, st, f, Options{Limit: 2, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pending != texts || rep.Tagged != 2 || rep.Left != texts-2 || rep.InTokens != 1200 {
		t.Fatalf("limited run: %+v", rep)
	}

	// The next carries on with the rest, and what the model is told about
	// a book includes its subjects and length.
	rep, err = Run(ctx, st, f, Options{Provider: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pending != texts-2 || rep.Tagged != texts-2 || rep.Left != 0 || rep.Failed != 0 {
		t.Fatalf("second run: %+v", rep)
	}
	if len(f.books) != texts {
		t.Errorf("asked %d times for %d texts", len(f.books), texts)
	}
	i := slices.IndexFunc(f.books, func(b Book) bool { return strings.HasPrefix(b.Title, "The Hunt for Red October") })
	if i < 0 {
		t.Fatalf("never asked about Red October: %+v", f.books)
	}
	if b := f.books[i]; b.Author != "Tom Clancy" || len(b.Subjects) == 0 || b.DurationMin == 0 || !strings.Contains(b.Text, "submarine") {
		t.Errorf("Red October: %+v", b)
	}

	// A third has nothing to do.
	if rep, err = Run(ctx, st, f, Options{}); err != nil || rep.Pending != 0 || rep.Tagged != 0 {
		t.Errorf("third run: %+v, %v", rep, err)
	}
	if n := count(t, st, "SELECT count(*) FROM tone_tag WHERE prompt = '"+PromptVersion+"'"); n != texts {
		t.Errorf("%d tags saved, want %d", n, texts)
	}
	if n := count(t, st, "SELECT count(*) FROM tone_tag WHERE list_contains(guessed, 'humor')"); n != 3 {
		t.Errorf("guessed axes: %d spy novels with humor guessed, want 3", n)
	}

	// Every work with a text has a tone, and its terms.
	if n, want := count(t, st, "SELECT count(*) FROM work_tone"), count(t, st, "SELECT count(*) FROM work_text"); n != want {
		t.Errorf("%d works have a tone, want %d", n, want)
	}
	var ids []int64
	rows, err := st.DB().Query("SELECT w.work_id FROM work w JOIN work_text USING (work_id) WHERE w.title LIKE 'The Hunt for Red October%' OR w.title LIKE 'Smiley%'")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	tones, err := Load(ctx, st.DB(), ids)
	if err != nil || len(tones) != 2 {
		t.Fatalf("Load(%v) = %v, %v", ids, tones, err)
	}
	var shown []string
	for _, tone := range tones {
		shown = append(shown, tone.String())
	}
	slices.Sort(shown)
	if !slices.Equal(shown, []string{"fast · heavy · tense, adventurous", "slow · reflective"}) {
		t.Errorf("shown: %q", shown)
	}
}

func TestRunStopsOnFailures(t *testing.T) {
	ctx := context.Background()
	st := setup(t)

	// One bad answer is skipped, and asked again next time.
	f := &fakeTagger{fail: func(b Book) error {
		if strings.Contains(b.Text, "Karamazov") || strings.Contains(b.Text, "brothers") {
			return errors.New("not JSON")
		}
		return nil
	}}
	rep, err := Run(ctx, st, f, Options{})
	if err != nil || rep.Failed != 1 || rep.Left != 1 {
		t.Fatalf("one failure: %+v, %v", rep, err)
	}

	// A service that keeps failing stops the run, with what it saved kept.
	st = setup(t)
	f = &fakeTagger{fail: func(Book) error { return errors.New("503") }}
	rep, err = Run(ctx, st, f, Options{Workers: 1})
	if err == nil || rep.Tagged != 0 {
		t.Fatalf("failing service: %+v, %v", rep, err)
	}
}

// TestTermsMatchAxes checks work_tone.sql's terms against Axes: each
// axis's score just past the threshold either way earns its terms.
func TestTermsMatchAxes(t *testing.T) {
	ctx := context.Background()
	st := setup(t)
	var hash string
	if err := st.DB().QueryRow("SELECT min(text_hash) FROM work_text").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	for i, a := range Axes {
		for _, high := range []bool{false, true} {
			if _, err := st.DB().Exec("DELETE FROM tone_tag"); err != nil {
				t.Fatal(err)
			}
			probs := make([][]float32, len(Axes))
			for k := range probs {
				probs[k] = []float32{0, 1, 0}
			}
			if high {
				probs[i] = []float32{0, 1 - Threshold - 0.01, Threshold + 0.01}
			} else {
				probs[i] = []float32{Threshold + 0.01, 1 - Threshold - 0.01, 0}
			}
			err := st.AppendRows(ctx, "tone_tag", func(add func(...any) error) error {
				row := []any{DefaultModel, "", PromptVersion, hash}
				for _, p := range probs {
					row = append(row, p)
				}
				return add(append(row, []string{"cozy"}, []string{}, "{}", time.Now())...)
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := Build(ctx, st); err != nil {
				t.Fatal(err)
			}
			var terms any
			if err := st.DB().QueryRow("SELECT any_value(terms) FROM work_tone").Scan(&terms); err != nil {
				t.Fatal(err)
			}
			want := a.Low
			if high {
				want = a.High
			}
			got := stringList(terms)
			if (want == "" && len(got) != 0) || (want != "" && !slices.Equal(got, []string{want})) {
				t.Errorf("%s high=%v: terms %v, want %q", a.Name, high, got, want)
			}
		}
	}
}
