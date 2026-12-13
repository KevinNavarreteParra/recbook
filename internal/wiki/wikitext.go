package wiki

import (
	"html"
	"regexp"
	"strings"
)

// PlainText turns an article's wikitext into the plain text Choose reads:
// one paragraph per line, with each heading kept on a line of its own,
// written "== Plot ==". It drops what isn't prose: templates (infoboxes,
// citations), references, tables, images, categories and comments, and
// keeps the text of links and of the few templates that wrap prose. It's a
// reading of wikitext good enough for comparing plots, not a renderer.
func PlainText(wikitext string) string {
	s := comment.ReplaceAllString(wikitext, "")
	s = refPair.ReplaceAllString(s, "")
	s = refSingle.ReplaceAllString(s, "")
	s = dropBlocks.ReplaceAllString(s, "")
	s = templates(s)
	s = tables(s)
	s = links(s)
	s = externalLink.ReplaceAllString(s, "$1")
	s = bareExternal.ReplaceAllString(s, "")
	s = emphasis.ReplaceAllString(s, "")
	s = tag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)

	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if m := heading.FindStringSubmatch(line); m != nil {
			out = append(out, m[1]+" "+strings.TrimSpace(spaces.ReplaceAllString(m[2], " "))+" "+m[1])
			continue
		}
		if line == "" || strings.HasPrefix(line, "|") || strings.HasPrefix(line, "!") ||
			strings.HasPrefix(line, "----") || magicWord.MatchString(line) {
			continue
		}
		line = strings.TrimLeft(line, "*#:; ")          // list and indent markers
		line = emptyBrackets.ReplaceAllString(line, "") // what a dropped template wrapped
		line = spaceBeforePunct.ReplaceAllString(line, "$1")
		line = strings.TrimSpace(spaces.ReplaceAllString(line, " "))
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

var (
	comment   = regexp.MustCompile(`(?s)<!--.*?-->`)
	refPair   = regexp.MustCompile(`(?is)<ref\b(?:[^>]*[^/>])?>.*?</ref\s*>`) // not <ref name="x"/>
	refSingle = regexp.MustCompile(`(?i)<ref\b[^>]*/>`)
	// Blocks whose content isn't prose: galleries, maths, scores, code.
	dropBlocks   = regexp.MustCompile(`(?is)<(gallery|math|score|timeline|syntaxhighlight|source|imagemap|chem)\b[^>]*>.*?</\s*(gallery|math|score|timeline|syntaxhighlight|source|imagemap|chem)\s*>`)
	externalLink = regexp.MustCompile(`\[(?:https?:)?//[^\s\]]+\s+([^\]]*)\]`)
	bareExternal = regexp.MustCompile(`\[(?:https?:)?//[^\s\]]+\]`)
	emphasis     = regexp.MustCompile(`'{2,5}`)
	tag          = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	magicWord    = regexp.MustCompile(`^__[A-Z]+__$`)
	// "Karamazov ({{lang-ru|...}})" leaves "Karamazov ()".
	emptyBrackets    = regexp.MustCompile(`\s*\(\s*[,;]?\s*\)`)
	spaceBeforePunct = regexp.MustCompile(`\s+([,.;:!?])`)
)

// keptTemplates wrap prose: they're replaced by the text they wrap (their
// last unnamed parameter) rather than dropped.
var keptTemplates = map[string]bool{
	"lang": true, "nowrap": true, "nobr": true, "em": true, "small": true, "smaller": true, "big": true,
	"sc": true, "smallcaps": true, "i": true, "strong": true, "abbr": true, "transl": true,
	"vr": true, "not a typo": true, "sic": true, "visible anchor": true, "linktext": true,
}

// symbolTemplates stand for a character.
var symbolTemplates = map[string]string{
	"'": "'", "snd": " – ", "spaced ndash": " – ", "ndash": "–", "mdash": "—", "spaced en dash": " – ",
	"nbsp": " ", "-": "", "=": "=", "!": "|",
}

// templates replaces each template, nested ones included, by the text it
// wraps (keptTemplates), the character it stands for (symbolTemplates), or
// nothing.
func templates(s string) string {
	var b strings.Builder
	for {
		start := strings.Index(s, "{{")
		if start < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:start])
		end := matching(s, start, "{{", "}}")
		if end < 0 { // unclosed: drop the rest of the line
			if nl := strings.IndexByte(s[start:], '\n'); nl >= 0 {
				s = s[start+nl:]
				continue
			}
			return b.String()
		}
		b.WriteString(expand(s[start+2 : end]))
		s = s[end+2:]
	}
}

// expand renders one template's inside (between its braces).
func expand(inner string) string {
	parts := splitTop(inner)
	name := strings.ToLower(strings.TrimSpace(parts[0]))
	if sym, ok := symbolTemplates[name]; ok {
		return sym
	}
	if !keptTemplates[name] {
		return ""
	}
	var unnamed []string
	for _, p := range parts[1:] {
		if eq := strings.IndexByte(p, '='); eq >= 0 && !strings.Contains(p[:eq], "[[") && !strings.Contains(p[:eq], "{{") {
			continue // a named parameter
		}
		unnamed = append(unnamed, p)
	}
	if len(unnamed) == 0 {
		return ""
	}
	if name == "abbr" { // {{abbr|short|long}} shows the short form
		return templates(unnamed[0])
	}
	return templates(unnamed[len(unnamed)-1])
}

// splitTop splits a template's inside at the pipes that aren't inside a
// nested template or link.
func splitTop(s string) []string {
	var parts []string
	depth, last := 0, 0
	for i := 0; i < len(s); i++ {
		switch {
		case strings.HasPrefix(s[i:], "{{") || strings.HasPrefix(s[i:], "[["):
			depth++
			i++
		case (strings.HasPrefix(s[i:], "}}") || strings.HasPrefix(s[i:], "]]")) && depth > 0:
			depth--
			i++
		case s[i] == '|' && depth == 0:
			parts = append(parts, s[last:i])
			last = i + 1
		}
	}
	return append(parts, s[last:])
}

// matching finds the closing delimiter that matches the opening one at
// start, counting nesting, or -1.
func matching(s string, start int, open, close string) int {
	depth := 0
	for i := start; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], open):
			depth++
			i += len(open)
		case strings.HasPrefix(s[i:], close):
			depth--
			if depth == 0 {
				return i
			}
			i += len(close)
		default:
			i++
		}
	}
	return -1
}

// tables drops every table, nested ones included: from a line starting
// "{|" to the line closing it with "|}".
func tables(s string) string {
	var out []string
	depth := 0
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimLeft(strings.TrimSpace(line), ":") // ":{|" is an indented table
		switch {
		case strings.HasPrefix(t, "{|"):
			depth++
		case strings.HasPrefix(t, "|}") && depth > 0:
			depth--
		case depth == 0:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// links replaces each internal link by its text ("[[Fyodor Dostoevsky|
// Dostoevsky]]" by "Dostoevsky") and drops links to files and categories,
// captions and all.
func links(s string) string {
	var b strings.Builder
	for {
		start := strings.Index(s, "[[")
		if start < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:start])
		end := matching(s, start, "[[", "]]")
		if end < 0 {
			b.WriteString(s[start:])
			return b.String()
		}
		inner := s[start+2 : end]
		s = s[end+2:]
		target, _, _ := strings.Cut(inner, "|")
		if ns, _, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(target, ":")), ":"); ok && droppedNamespaces[strings.ToLower(ns)] {
			continue
		}
		parts := splitTop(inner)
		b.WriteString(links(parts[len(parts)-1]))
	}
}

// droppedNamespaces are the link namespaces that aren't prose.
var droppedNamespaces = map[string]bool{"file": true, "image": true, "category": true, "media": true}
