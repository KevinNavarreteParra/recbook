package tone

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/KevinNavarreteParra/recbook/internal/hf"
)

// Tags are what a model said about one text.
type Tags struct {
	// Probs are each axis's probabilities of its three levels, low to
	// high, summing to 1, in Axes' order.
	Probs [][3]float64
	Moods []string

	// Answer is the model's JSON as it wrote it.
	Answer string

	// Guessed are the axes the model reported no probabilities for, which
	// put all of theirs on the level it chose.
	Guessed []string

	InTokens, OutTokens int
}

// Score is an axis's score from its probabilities: the top level's less
// the bottom one's.
func Score(p [3]float64) float64 { return p[2] - p[0] }

// readAnswer checks a model's answer against the schema and works out each
// axis's probabilities from the tokens it was written with.
func readAnswer(content string, tokens []hf.Token) (Tags, error) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		return Tags{}, fmt.Errorf("the answer isn't JSON: %w", err)
	}
	chosen := map[string]string{}
	for _, a := range Axes {
		v, _ := raw[a.Name].(string)
		if !slices.Contains(a.Levels[:], v) {
			return Tags{}, fmt.Errorf("the answer's %s is %q, not one of %v", a.Name, v, a.Levels)
		}
		chosen[a.Name] = v
	}
	t := Tags{Answer: content}
	moods, _ := raw["moods"].([]any)
	for _, m := range moods {
		s, _ := m.(string)
		if !slices.Contains(Moods, s) {
			return Tags{}, fmt.Errorf("the answer's mood %q isn't one of the moods", s)
		}
		if !slices.Contains(t.Moods, s) {
			t.Moods = append(t.Moods, s)
		}
	}
	if len(t.Moods) == 0 {
		return Tags{}, fmt.Errorf("the answer has no moods")
	}

	at := locate(content, tokens, chosen)
	for _, a := range Axes {
		var p [3]float64
		ok := false
		if i, found := at[a.Name]; found {
			p, ok = levelProbs(a.Levels, tokens[i])
		}
		if !ok {
			p[slices.Index(a.Levels[:], chosen[a.Name])] = 1
			t.Guessed = append(t.Guessed, a.Name)
		}
		t.Probs = append(t.Probs, p)
	}
	return t, nil
}

// locate finds, for each axis, the token its value begins with.
//
// When the tokens spell out the answer, that's the token covering the
// value's first character. Most providers report only the tokens the model
// chose, though, leaving out those the schema forced (braces, keys, the
// quotes around a value), so otherwise the tokens are walked in the order
// the axes come in the answer, taking for each the first token that begins
// its chosen value. With the keys left out, none of them can pass for a
// value ("demand" begins "demanding").
func locate(content string, tokens []hf.Token, chosen map[string]string) map[string]int {
	found := map[string]int{}
	var b strings.Builder
	starts := make([]int, len(tokens))
	for i, t := range tokens {
		starts[i] = b.Len()
		b.WriteString(t.Text)
	}
	text := b.String()
	if strings.TrimSpace(text) == strings.TrimSpace(content) {
		for _, a := range Axes {
			loc := keyPattern(a.Name).FindStringIndex(text)
			if loc == nil {
				continue
			}
			// The last token starting at or before the value's first
			// character covers it.
			found[a.Name] = sort.Search(len(starts), func(k int) bool { return starts[k] > loc[1] }) - 1
		}
		return found
	}

	type place struct {
		at   int
		axis string
	}
	var order []place
	for _, a := range Axes {
		if loc := keyPattern(a.Name).FindStringIndex(content); loc != nil {
			order = append(order, place{loc[1], a.Name})
		}
	}
	sort.Slice(order, func(i, j int) bool { return order[i].at < order[j].at })
	i := 0
	for _, p := range order {
		value := chosen[p.axis]
		for i < len(tokens) && !begins(value, tokens[i].Text) {
			i++
		}
		if i == len(tokens) {
			break
		}
		found[p.axis] = i
		i++
	}
	return found
}

// keyPatterns match an axis's key and the opening quote of its value; the
// match ends where the value begins.
var keyPatterns = map[string]*regexp.Regexp{}

func init() {
	for _, a := range Axes {
		keyPatterns[a.Name] = regexp.MustCompile(`"` + a.Name + `"\s*:\s*"`)
	}
}

func keyPattern(axis string) *regexp.Regexp { return keyPatterns[axis] }

// bare is a token without the spaces, colon and quote that can lead it.
func bare(token string) string {
	return strings.ToLower(strings.TrimLeft(token, " :\"\t\n"))
}

// begins reports whether token, bared, is the start of value.
func begins(value, token string) bool {
	b := bare(token)
	return b != "" && strings.HasPrefix(value, b)
}

// levelProbs are an axis's probabilities from the alternatives at the
// token its value begins with: each alternative that begins exactly one
// level ("mod" for moderate, "s" for neither slow nor steady alone) counts
// for that level, and the three are scaled to sum to 1. It reports false
// when no alternative names a level.
func levelProbs(levels [3]string, t hf.Token) ([3]float64, bool) {
	alts := t.Top
	if len(alts) == 0 {
		alts = []hf.Alternative{{Text: t.Text, Logprob: t.Logprob}}
	}
	var p [3]float64
	var mass float64
	for _, a := range alts {
		b := bare(a.Text)
		if b == "" {
			continue
		}
		level := -1
		for k, l := range levels {
			if strings.HasPrefix(l, b) || strings.HasPrefix(b, l) {
				if level >= 0 {
					level = -2 // it begins two levels: it says nothing
					break
				}
				level = k
			}
		}
		if level < 0 {
			continue
		}
		pr := math.Exp(a.Logprob)
		p[level] += pr
		mass += pr
	}
	if mass == 0 {
		return p, false
	}
	for k := range p {
		p[k] /= mass
	}
	return p, true
}
