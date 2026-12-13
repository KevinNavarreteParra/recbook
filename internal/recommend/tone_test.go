package recommend

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/store"
	"github.com/KevinNavarreteParra/recbook/internal/tone"
)

// tagTones gives every described work a tone, as `recbook tone` would:
// spy novels slow, submarine books fast, the rest middling.
func tagTones(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	rows, err := st.DB().Query("SELECT DISTINCT text_hash, text FROM work_text")
	if err != nil {
		t.Fatal(err)
	}
	type text struct{ hash, text string }
	var texts []text
	for rows.Next() {
		var x text
		if err := rows.Scan(&x.hash, &x.text); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, x)
	}
	rows.Close()
	err = st.AppendRows(ctx, "tone_tag", func(add func(...any) error) error {
		for _, x := range texts {
			pace := []float32{0.1, 0.8, 0.1}
			switch lower := strings.ToLower(x.text); {
			case strings.Contains(lower, "spy"):
				pace = []float32{0.9, 0.1, 0}
			case strings.Contains(lower, "submarine"):
				pace = []float32{0, 0.1, 0.9}
			}
			mid := []float32{0.1, 0.8, 0.1}
			err := add(tone.DefaultModel, "", tone.PromptVersion, x.hash, pace, mid, mid, mid, mid, mid,
				[]string{"tense"}, []string{}, "{}", time.Now())
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tone.Build(ctx, st); err != nil {
		t.Fatal(err)
	}
}

func TestTone(t *testing.T) {
	ctx := context.Background()
	st, find := setup(t)
	tinker := find("tinker tailor")

	// Before tagging, a tone filter keeps nothing, and results have no tone.
	recs, _, err := Similar(ctx, st, Options{Seeds: []int64{tinker}, MaxWaitDays: -1})
	if err != nil || len(recs) == 0 {
		t.Fatalf("untagged: %v, %v", recs, err)
	}
	if recs[0].Tone.String() != "" {
		t.Errorf("untagged tone: %q", recs[0].Tone)
	}
	if recs, _, err = Similar(ctx, st, Options{Seeds: []int64{tinker}, MaxWaitDays: -1, Tone: []string{"slow"}}); err != nil || len(recs) != 0 {
		t.Errorf("untagged, filtered: %q, %v", titles(recs), err)
	}

	tagTones(t, st)

	// Each result says its tone.
	recs, _, err = Similar(ctx, st, Options{Seeds: []int64{tinker}, MaxWaitDays: -1})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(recs, func(r Rec) bool { return r.Title == "Smiley's People" })
	if i < 0 || recs[i].Tone.String() != "slow · tense" {
		t.Errorf("Smiley's People's tone: %+v", recs)
	}

	// A filter keeps only works with every term asked for.
	recs, _, err = Similar(ctx, st, Options{Seeds: []int64{tinker}, MaxWaitDays: -1, Tone: []string{"slow", "tense"}})
	if err != nil {
		t.Fatal(err)
	}
	got := titles(recs)
	slices.Sort(got)
	if !slices.Equal(got, []string{"Smiley's People", "The Spy Who Came in from the Cold"}) {
		t.Errorf("slow and tense, like Tinker Tailor: %q", got)
	}

	// The tone view ranks the works whose tone is nearest first: the other
	// two slow spy novels, alike in every score.
	recs, seeds, err := Similar(ctx, st, Options{Seeds: []int64{tinker}, Views: Blend{Tone: 1}, MaxWaitDays: -1})
	if err != nil {
		t.Fatal(err)
	}
	if !seeds[0].Toned {
		t.Errorf("Tinker Tailor has a tone: %+v", seeds[0])
	}
	got = titles(recs)
	if len(got) < 3 || !slices.Contains(got[:2], "Smiley's People") || !slices.Contains(got[:2], "The Spy Who Came in from the Cold") {
		t.Errorf("tone view: %q", got)
	}
	if recs[0].View != Tone || recs[0].SimilarityText() != "tone 1.00" {
		t.Errorf("tone view's why: %v %q", recs[0].View, recs[0].SimilarityText())
	}
}
