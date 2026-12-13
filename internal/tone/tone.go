// Package tone tags books with their tone (spec §6): how fast they move,
// how heavy and how demanding they are, how they're written, whether
// they're funny or violent, and their moods. A language model reads each
// work's description, the one embed chose, with its author, subjects and
// length, and answers in JSON that a schema holds to three levels per axis
// and a fixed list of moods.
//
// Each axis gets a score from the model's own probabilities: the
// probability of its top level less that of its bottom one, from -1 to 1.
// Asked for a label, a model leans on the middle level (a local 4B model
// called 55 of 60 books "steady"), but where its probability leans still
// tells a slow book from a fast one. So the model must report the
// likeliest alternatives to each token it writes (logprobs), which rules
// out APIs that don't, Claude's among them. The probabilities of all
// three levels are kept, for analysis.
//
// Tags are a cache, like embeddings: kept per text, model and prompt
// version (the tone_tag table), never rebuilt and only added to. Run tags
// what isn't tagged yet; Build rebuilds work_tone, each work's scores and
// the terms they earn ("fast", "light", "funny"), which results show and
// filters match.
package tone

import (
	"fmt"
	"slices"
	"strings"
)

// An Axis is one dimension of tone, with three levels from low to high.
type Axis struct {
	Name   string
	Levels [3]string

	// Low and High are the terms a score at least Threshold below or above
	// 0 earns, or "" for none.
	Low, High string

	// Help is how the prompt explains the axis and its levels.
	Help string
}

// Axes are the dimensions of tone, in the order the prompt asks for them
// and work_tone stores them.
var Axes = []Axis{
	{"pace", [3]string{"slow", "steady", "fast"}, "slow", "fast",
		"how fast things happen. slow (contemplative, little plot), steady, fast (a page-turner: constant action or momentum)."},
	{"weight", [3]string{"light", "mixed", "heavy"}, "light", "heavy",
		"how heavy the subject matter and emotional load are. light (fun, comforting, low stakes), mixed, heavy (grief, atrocity, trauma, despair)."},
	{"demand", [3]string{"easy", "moderate", "demanding"}, "easy", "demanding",
		"how much attention it asks of a listener. easy (plain prose, one clear thread; fine to half-listen), moderate, demanding (dense prose or ideas, many characters or timelines; needs full attention)."},
	// Asked what's "literary" without the first sentence, models called
	// Robinson Crusoe literary for being a classic, and narrative
	// nonfiction commercial.
	{"style", [3]string{"commercial", "upmarket", "literary"}, "commercial", "literary",
		"how the book is written, not how old, famous or acclaimed it is. commercial (written to entertain or inform easily: plain prose, genre formulas, plot or advice first), upmarket (accessible but crafted: book-club fiction, narrative nonfiction), literary (the writing itself is a main point: ambitious prose, character or ideas over plot)."},
	{"humor", [3]string{"none", "some", "central"}, "", "funny",
		"none, some, central (comedy or satire is a main point of the book)."},
	{"violence", [3]string{"none", "some", "graphic"}, "nonviolent", "violent",
		"none, some, graphic (detailed violence, gore or torture on the page)."},
}

// Moods are the moods a model may give a book, one to three of them.
var Moods = []string{
	"adventurous", "cozy", "dark", "eerie", "emotional", "funny", "hopeful",
	"informative", "inspiring", "mysterious", "reflective", "romantic", "sad",
	"tense", "whimsical",
}

// Threshold is how far from 0 an axis's score must be to earn its term: a
// book is "fast" when the model thinks fast likelier than slow by at least
// this much.
const Threshold = 0.5

// hidden are terms that results don't show, since most books earn them
// and saying so adds nothing; filters still match them.
var hidden = []string{"commercial", "nonviolent"}

// Tone is one work's tone, as work_tone has it.
type Tone struct {
	Scores []float64 // one per axis, in Axes' order, from -1 to 1
	Terms  []string  // the terms the scores earn, in Axes' order
	Moods  []string
}

// Of is a tone from a query's terms and moods columns, as DuckDB returns
// lists; NULLs, for a work with no tags, make an empty tone.
func Of(terms, moods any) Tone {
	return Tone{Terms: stringList(terms), Moods: stringList(moods)}
}

// Shown are the terms worth showing with a result: those that set it
// apart, in Axes' order.
func (t Tone) Shown() []string {
	var out []string
	for _, term := range t.Terms {
		if !slices.Contains(hidden, term) {
			out = append(out, term)
		}
	}
	return out
}

// String is the shown terms, then the moods, for a line of text: "fast ·
// funny · adventurous, whimsical", or "" for a work with no tags.
func (t Tone) String() string {
	parts := t.Shown()
	var moods []string
	for _, m := range t.Moods {
		if !slices.Contains(parts, m) { // funny is a term and a mood
			moods = append(moods, m)
		}
	}
	if len(moods) > 0 {
		parts = append(parts, strings.Join(moods, ", "))
	}
	return strings.Join(parts, " · ")
}

// AxisTerms are the terms an axis's score can earn: each axis's low and
// high terms, in Axes' order.
func AxisTerms() []string {
	var out []string
	for _, a := range Axes {
		for _, term := range []string{a.Low, a.High} {
			if term != "" {
				out = append(out, term)
			}
		}
	}
	return out
}

// Terms are every term a filter can name: AxisTerms, then the moods.
func Terms() []string {
	out := AxisTerms()
	for _, m := range Moods {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// ParseTerms reads a filter: terms separated by commas or spaces ("light,
// fast"), each one an axis's term or a mood. A book matches when it has
// them all. It refuses an unknown term, and both ends of one axis.
func ParseTerms(s string) ([]string, error) {
	known := Terms()
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == ',' || r == ' ' }) {
		if !slices.Contains(known, f) {
			return nil, fmt.Errorf("unknown tone %q: want some of %s", f, strings.Join(known, ", "))
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	for _, a := range Axes {
		if a.Low != "" && slices.Contains(out, a.Low) && slices.Contains(out, a.High) {
			return nil, fmt.Errorf("a book can't be both %s and %s", a.Low, a.High)
		}
	}
	return out, nil
}
