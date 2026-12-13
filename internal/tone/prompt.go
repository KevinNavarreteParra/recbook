package tone

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Book is what the model is told about one text.
type Book struct {
	Title, Author string
	Subjects      []string // the library's subjects, or my shelf's for a book it lacks
	DurationMin   int      // 0 when unknown
	Text          string   // the description embed chose: the title, then the cleaned blurb
}

// userTemplate lays out a Book for the model.
const userTemplate = "Title: %s\nAuthor: %s\nSubjects: %s\nLength: %s\nDescription: %s"

// Prompt is the user message that asks about b.
func (b Book) Prompt() string {
	author := b.Author
	if author == "" {
		author = "unknown"
	}
	length := "unknown"
	switch {
	case b.DurationMin >= 90:
		length = fmt.Sprintf("%.0f hours", float64(b.DurationMin)/60)
	case b.DurationMin > 0:
		length = fmt.Sprintf("%d minutes", b.DurationMin)
	}
	return fmt.Sprintf(userTemplate, b.Title, author, strings.Join(b.Subjects, "; "), length, b.Text)
}

// System is the system prompt: what to judge and how. Judging the book
// rather than its blurb matters most for books a model knows: publisher
// copy calls every thriller pulse-pounding.
var System = func() string {
	var axes strings.Builder
	for _, a := range Axes {
		fmt.Fprintf(&axes, "- %s: %s\n", a.Name, a.Help)
	}
	return "You tag audiobooks by tone for a personal recommender. You get a book's\n" +
		"title, author, library subjects, length and publisher description. Judge the\n" +
		"book itself, not the marketing: publisher copy calls every book gripping and\n" +
		"unforgettable. If you recognise the book or its author, use what you know.\n\n" +
		"Answer every field:\n" + axes.String() +
		"- moods: the one to three that fit best, from: " + strings.Join(Moods, ", ") + ".\n\n" +
		"Answer with JSON only."
}()

// Schema is the JSON schema answers must fit: each axis one of its
// levels, and one to three moods. Keeping it flat helps: small models
// handle nested schemas worse.
var Schema = func() map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, a := range Axes {
		props[a.Name] = map[string]any{"type": "string", "enum": a.Levels[:]}
		required = append(required, a.Name)
	}
	props["moods"] = map[string]any{
		"type": "array", "items": map[string]any{"type": "string", "enum": Moods},
		"minItems": 1, "maxItems": 3,
	}
	required = append(required, "moods")
	return map[string]any{
		"type": "object", "properties": props, "required": required, "additionalProperties": false,
	}
}()

// PromptVersion identifies the prompt, the way a book is laid out for it,
// and the schema, so that changing any of them tags every book afresh
// instead of mixing answers to two questions. Tags are kept under it. Mind
// that a change, even to an axis's Help, costs a new run over the whole
// catalog (about $7).
var PromptVersion = func() string {
	schema, err := json.Marshal(Schema) // map keys come out sorted, so this is stable
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256([]byte(System + "\x00" + userTemplate + "\x00" + string(schema)))
	return hex.EncodeToString(sum[:6])
}()
