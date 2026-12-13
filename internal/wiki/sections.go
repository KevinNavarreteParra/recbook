package wiki

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// The kinds of text Choose picks, in the order it prefers them.
const (
	KindPlot     = "plot"     // what happens: a Plot or Synopsis section
	KindOverview = "overview" // what it says: a Summary, Overview or Contents section
	KindLead     = "lead"     // the article's introduction, when it has neither
)

// MinChars is the shortest text worth comparing: a section shorter than
// this ("Plot: see the film") is passed over for the next kind.
const MinChars = 300

// MaxChars is where a text is cut, at the end of a sentence. The embedding
// model reads 2048 tokens at most, and a plot's opening (its setting and
// premise) says the most about what kind of book it is.
const MaxChars = 6000

// plotHeading and overviewHeading are the section headings each kind
// comes from, lowercased. A heading counts if it starts with one: "Plot
// summary", "Summary of the argument".
var (
	plotHeading     = regexp.MustCompile(`^(plot|synopsis|story|storyline|narrative|premise)\b`)
	overviewHeading = regexp.MustCompile(`^(summary|overview|contents?|outline|argument|structure|description|subject)\b`)
	heading         = regexp.MustCompile(`^(={2,6})\s*(.*?)\s*={2,6}\s*$`)
	sentenceEnd     = regexp.MustCompile(`[.!?]["”’)]*(\s|$)`)
	spaces          = regexp.MustCompile(`\s+`)
)

// Choose picks the text that describes a book from its article, as
// FetchArticles stores it (plain text, headings written "== Plot =="): its
// first plot section; failing that, its first summary or overview section;
// failing that, its introduction. A section includes its subsections. It
// returns the kind it chose, and "" if the article has nothing long enough.
func Choose(article string) (kind, text string) {
	lead, sections := split(article)
	for _, want := range []struct {
		kind string
		re   *regexp.Regexp
	}{{KindPlot, plotHeading}, {KindOverview, overviewHeading}} {
		for _, s := range sections {
			if want.re.MatchString(s.heading) {
				if body := clean(s.body); len(body) >= MinChars {
					return want.kind, cut(body)
				}
			}
		}
	}
	if body := clean(lead); len(body) >= MinChars {
		return KindLead, cut(body)
	}
	return "", ""
}

type section struct {
	heading string // lowercased
	body    string // with its subsections, headings left out
}

// split divides an article into its introduction and its top-level
// sections.
func split(article string) (lead string, sections []section) {
	var b strings.Builder
	top := 0 // the level of top-level headings: 2, unless the article starts deeper
	var current *section
	flush := func() {
		if current == nil {
			lead = b.String()
		} else {
			current.body = b.String()
			sections = append(sections, *current)
		}
		b.Reset()
	}
	for _, line := range strings.Split(article, "\n") {
		m := heading.FindStringSubmatch(line)
		if m == nil {
			b.WriteString(line)
			b.WriteByte('\n')
			continue
		}
		level := len(m[1])
		if top == 0 {
			top = level
		}
		if level > top {
			continue // a subsection: its text joins its section's
		}
		flush()
		current = &section{heading: strings.ToLower(m[2])}
	}
	flush()
	return lead, sections
}

// clean joins a section's lines into one paragraph of plain text.
func clean(s string) string {
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// cut shortens text to at most MaxChars, at the end of a sentence if one
// ends in its second half.
func cut(text string) string {
	if len(text) <= MaxChars {
		return text
	}
	head := text[:MaxChars]
	for !utf8.ValidString(head) { // don't split a character
		head = head[:len(head)-1]
	}
	if ends := sentenceEnd.FindAllStringIndex(head, -1); len(ends) > 0 {
		if end := ends[len(ends)-1][1]; end > MaxChars/2 {
			return strings.TrimSpace(head[:end])
		}
	}
	return strings.TrimSpace(head)
}
