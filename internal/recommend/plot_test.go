package recommend

import (
	"context"
	"slices"
	"testing"

	"github.com/KevinNavarreteParra/recbook/internal/demo"
	"github.com/KevinNavarreteParra/recbook/internal/embed"
	"github.com/KevinNavarreteParra/recbook/internal/store"
)

// withPlots gives some of the demo's works a Wikipedia text, as
// internal/wiki would, with the year each was first published, and embeds
// them.
func withPlots(t *testing.T, st *store.Store, find func(string) int64, plots map[string]struct {
	text string
	year int
}) {
	t.Helper()
	ctx := context.Background()
	for name, p := range plots {
		_, err := st.DB().Exec(`INSERT INTO work_plot VALUES (?, ?, 'plot', ?, ?, ?)`,
			find(name), name, p.text, embed.Hash(p.text), p.year)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := embed.Run(ctx, st, demo.ThemeEmbedder{}, embed.Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestPlotViewAndClassics(t *testing.T) {
	st, find := setup(t)
	withPlots(t, st, find, map[string]struct {
		text string
		year int
	}{
		"tinker tailor":    {"Smiley hunts a mole in the Circus among his old agents.", 1974},
		"smiley's people":  {"Smiley's old agents in Berlin bring him one last spy case.", 1979},
		"spy who came in":  {"A spy is sent into Berlin for the Circus one last time.", 1963},
		"red storm rising": {"The navy and its submarines fight a war in the Atlantic.", 1986},
	})
	ctx := context.Background()
	inUniverse := []string{"Smiley's People", "The Spy Who Came in from the Cold", "Red Storm Rising", "Tinker Tailor Soldier Spy"}

	seeds, err := LoadSeeds(ctx, st, embed.DefaultModel, []int64{find("tinker tailor"), find("dune messiah")})
	if err != nil {
		t.Fatal(err)
	}
	if !seeds[0].Plotted || seeds[1].Plotted {
		t.Errorf("only a work with a plot should have one to compare: %+v", seeds)
	}

	// The plot view finds only works with plots, the nearest first.
	recs, _, err := Similar(ctx, st, Options{Seeds: []int64{find("tinker tailor")}, Views: Blend{Plot: 1},
		IncludeRead: true, MaxWaitDays: -1})
	if err != nil {
		t.Fatal(err)
	}
	got := titles(recs)
	if len(got) != 3 || got[2] != "Red Storm Rising" {
		t.Errorf("the plot view should rank the spy plots above the navy one, and find nothing else: %q", got)
	}
	if recs[0].View != Plot || recs[0].SimilarityText()[:5] != "plot " {
		t.Errorf("a plot match should say so: %v %q", recs[0].View, recs[0].SimilarityText())
	}

	// Classics mode keeps to works with a plot in every view, and a seed
	// with no plot of its own still finds them.
	for _, seed := range []string{"tinker tailor", "dune messiah"} {
		recs, _, err := Similar(ctx, st, Options{Seeds: []int64{find(seed)}, Views: ClassicsBlend, Classics: true,
			IncludeRead: true, MaxWaitDays: -1})
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) == 0 {
			t.Errorf("classics mode from %q found nothing", seed)
		}
		for _, title := range titles(recs) {
			if !slices.Contains(inUniverse, title) {
				t.Errorf("classics mode from %q recommended %q, which has no plot", seed, title)
			}
		}
	}

	// Before keeps only works first published before the year.
	recs, _, err = Similar(ctx, st, Options{Seeds: []int64{find("tinker tailor")}, Views: ClassicsBlend, Classics: true,
		Before: 1970, IncludeRead: true, MaxWaitDays: -1})
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(recs); !slices.Equal(got, []string{"The Spy Who Came in from the Cold"}) {
		t.Errorf("before 1970: %q", got)
	}

	// Without classics mode, a plot changes nothing for the default blend.
	recs, _, err = Similar(ctx, st, Options{Seeds: []int64{find("tinker tailor")}, IncludeRead: true, MaxWaitDays: -1})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(recs, func(r Rec) bool { return r.View == Plot }) {
		t.Errorf("the default blend shouldn't use the plot view")
	}
}
