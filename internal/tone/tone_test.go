package tone

import (
	"slices"
	"strings"
	"testing"
)

func TestParseTerms(t *testing.T) {
	got, err := ParseTerms("Light, fast cozy light")
	if err != nil || !slices.Equal(got, []string{"light", "fast", "cozy"}) {
		t.Errorf("got %v, %v", got, err)
	}
	if got, err := ParseTerms(""); err != nil || len(got) != 0 {
		t.Errorf("empty: %v, %v", got, err)
	}
	for _, bad := range []string{"zany", "slow,fast", "nonviolent violent"} {
		if _, err := ParseTerms(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestTerms(t *testing.T) {
	got := Terms()
	// funny is both humor's term and a mood, and listed once.
	if strings.Count(strings.Join(got, " "), "funny") != 1 {
		t.Errorf("terms: %v", got)
	}
	for _, want := range []string{"slow", "fast", "light", "heavy", "easy", "demanding", "commercial", "literary", "nonviolent", "violent", "cozy"} {
		if !slices.Contains(got, want) {
			t.Errorf("terms lack %q: %v", want, got)
		}
	}
}

func TestShown(t *testing.T) {
	tone := Tone{Terms: []string{"fast", "commercial", "funny", "nonviolent"}, Moods: []string{"adventurous", "funny", "whimsical"}}
	if got := tone.String(); got != "fast · funny · adventurous, whimsical" {
		t.Errorf("got %q", got)
	}
	if got := Of(nil, nil).String(); got != "" {
		t.Errorf("untagged: %q", got)
	}
}

func TestPrompt(t *testing.T) {
	if len(PromptVersion) != 12 {
		t.Errorf("prompt version %q", PromptVersion)
	}
	for _, a := range Axes {
		if !strings.Contains(System, "- "+a.Name+": ") {
			t.Errorf("the prompt doesn't explain %s", a.Name)
		}
	}
	b := Book{Title: "Dune", Subjects: []string{"Fiction", "Science Fiction"}, DurationMin: 1263, Text: "Dune. A desert planet."}
	want := "Title: Dune\nAuthor: unknown\nSubjects: Fiction; Science Fiction\nLength: 21 hours\nDescription: Dune. A desert planet."
	if got := b.Prompt(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	b.DurationMin = 45
	if !strings.Contains(b.Prompt(), "Length: 45 minutes") {
		t.Errorf("short: %s", b.Prompt())
	}
}
