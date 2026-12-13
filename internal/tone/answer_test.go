package tone

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/KevinNavarreteParra/recbook/internal/hf"
)

const answer = `{"pace": "fast", "weight": "light", "demand": "easy", "style": "commercial", "humor": "central", "violence": "some", "moods": ["funny", "adventurous"]}`

// alts are the alternatives a model might report at the start of each
// value in answer, as log probabilities.
var alts = map[string][]hf.Alternative{
	"pace":     {alt("fast", 0.6), alt("steady", 0.3), alt("slow", 0.1)},
	"weight":   {alt("light", 0.9), alt("mixed", 0.1)},
	"demand":   {alt("easy", 0.5), alt("moderate", 0.25), alt("other", 0.25)},
	"style":    {alt("commercial", 0.7), alt("up", 0.2), alt("literary", 0.1)},
	"humor":    {alt("central", 0.8), alt("some", 0.2)},
	"violence": {alt(" \"some", 0.5), alt(" \"none", 0.5)},
}

// spelled splits answer into tokens that spell it out, one beginning each
// value, as a provider that reports every token would.
func spelled(t *testing.T, content string) []hf.Token {
	t.Helper()
	var cuts []int
	for _, a := range Axes {
		cuts = append(cuts, keyPattern(a.Name).FindStringIndex(content)[1])
	}
	slices.Sort(cuts)
	var toks []hf.Token
	last := 0
	for _, c := range cuts {
		toks = append(toks, hf.Token{Text: content[last:c]})
		last = c
	}
	toks = append(toks, hf.Token{Text: content[last:]})
	// Each token after the first begins a value: give it that axis's
	// alternatives.
	for i := 1; i < len(toks); i++ {
		for _, a := range Axes {
			if cuts[i-1] == keyPattern(a.Name).FindStringIndex(content)[1] {
				toks[i].Top = alts[a.Name]
			}
		}
	}
	return toks
}

// chosenOnly are the tokens a provider that skips the schema's forced
// tokens reports: only those beginning a value or a mood, in order.
func chosenOnly() []hf.Token {
	var toks []hf.Token
	for _, a := range Axes {
		toks = append(toks, hf.Token{Text: `"` + alts[a.Name][0].Text, Top: alts[a.Name]})
	}
	return append(toks, hf.Token{Text: "funny"}, hf.Token{Text: "advent"})
}

// alt is an alternative token with probability p.
func alt(text string, p float64) hf.Alternative {
	return hf.Alternative{Text: text, Logprob: math.Log(p)}
}

func near(a, b [3]float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-9 {
			return false
		}
	}
	return true
}

func TestReadAnswer(t *testing.T) {
	// What each axis's alternatives above come to: only those naming a
	// level count, scaled to sum to 1.
	want := [][3]float64{
		{0.1, 0.3, 0.6},
		{0.9, 0.1, 0},
		{0.5 / 0.75, 0.25 / 0.75, 0},
		{0.7, 0.2, 0.1},
		{0, 0.2, 0.8},
		{0.5, 0.5, 0},
	}
	for name, toks := range map[string][]hf.Token{
		"tokens spell out the answer": spelled(t, answer),
		"only chosen tokens":          chosenOnly(),
	} {
		got, err := readAnswer(answer, toks)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i, a := range Axes {
			if !near(got.Probs[i], want[i]) {
				t.Errorf("%s: %s = %v, want %v", name, a.Name, got.Probs[i], want[i])
			}
		}
		if len(got.Guessed) != 0 {
			t.Errorf("%s: guessed %v", name, got.Guessed)
		}
		if !slices.Equal(got.Moods, []string{"funny", "adventurous"}) {
			t.Errorf("%s: moods %v", name, got.Moods)
		}
		if got.Answer != answer {
			t.Errorf("%s: kept %q", name, got.Answer)
		}
	}
}

func TestReadAnswerKeyIsNotValue(t *testing.T) {
	// "demand" begins "demanding": the key mustn't be taken for the value.
	content := strings.Replace(answer, `"demand": "easy"`, `"demand": "demanding"`, 1)
	toks := spelled(t, content)
	for i := range toks {
		if slices.Equal(toks[i].Top, alts["demand"]) {
			toks[i].Top = []hf.Alternative{alt("demanding", 0.6), alt("moderate", 0.4)}
		}
	}
	got, err := readAnswer(content, toks)
	if err != nil {
		t.Fatal(err)
	}
	if !near(got.Probs[2], [3]float64{0, 0.4, 0.6}) {
		t.Errorf("demand = %v", got.Probs[2])
	}
}

func TestReadAnswerWithoutProbabilities(t *testing.T) {
	// A provider that reports no logprobs: each axis's chosen level gets
	// all of its probability, and is noted as guessed.
	got, err := readAnswer(answer, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !near(got.Probs[0], [3]float64{0, 0, 1}) || !near(got.Probs[5], [3]float64{0, 1, 0}) {
		t.Errorf("probs = %v", got.Probs)
	}
	if len(got.Guessed) != len(Axes) {
		t.Errorf("guessed = %v", got.Guessed)
	}
}

func TestReadAnswerRefuses(t *testing.T) {
	for _, content := range []string{
		`not json`,
		strings.Replace(answer, `"fast"`, `"brisk"`, 1),
		strings.Replace(answer, `"pace": "fast", `, ``, 1),
		strings.Replace(answer, `["funny", "adventurous"]`, `[]`, 1),
		strings.Replace(answer, `"funny"`, `"zany"`, 1),
	} {
		if _, err := readAnswer(content, nil); err == nil {
			t.Errorf("accepted %s", content)
		}
	}
}

func TestLevelProbs(t *testing.T) {
	levels := [3]string{"slow", "steady", "fast"}
	// "s" begins both slow and steady, so it says nothing.
	p, ok := levelProbs(levels, hf.Token{Top: []hf.Alternative{alt("s", 0.5), alt("fast", 0.25), alt("slow", 0.25)}})
	if !ok || !near(p, [3]float64{0.5, 0, 0.5}) {
		t.Errorf("got %v %v", p, ok)
	}
	if _, ok := levelProbs(levels, hf.Token{Top: []hf.Alternative{alt("{", 1)}}); ok {
		t.Error("no level among the alternatives should report false")
	}
	// No alternatives: the token itself.
	p, ok = levelProbs(levels, hf.Token{Text: "fast", Logprob: -0.1})
	if !ok || !near(p, [3]float64{0, 0, 1}) {
		t.Errorf("got %v %v", p, ok)
	}
}
