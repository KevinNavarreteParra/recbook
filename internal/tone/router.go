package tone

import (
	"context"

	"github.com/KevinNavarreteParra/recbook/internal/hf"
)

// A Tagger asks a model about one book. Router is the real one.
type Tagger interface {
	Tag(ctx context.Context, b Book) (Tags, error)
}

// DefaultModel and DefaultProvider are the model that tags books and who
// runs it, through Hugging Face's router.
//
// Of the hosted models tried on 60 books (December 2026) whose
// probabilities could be read for every book, Qwen4-35B-A3B gave the most
// graded scores (28% of them pinned at 0 or ±1, against 34-45%), agreed
// with the others about as well as any (Spearman 0.91), and alone called
// two comic novels light. It costs about $7 to tag the whole catalog. A
// local qwen3.5:4b, the largest that fits the RTX 2060, would be free but
// would take about 30 hours, and its labels called 55 of the 60 books
// "steady".
const (
	DefaultModel    = "Qwen/Qwen4-35B-A3B"
	DefaultProvider = "modal"
)

// Router tags books with a model on Hugging Face's inference router.
type Router struct {
	Client   *hf.Client
	Model    string // the router's name for it, "org/name"
	Provider string // who runs it; "" lets the router choose
}

// Tag asks the model about b, for an answer that fits Schema, with the
// five likeliest alternatives to each token.
func (r Router) Tag(ctx context.Context, b Book) (Tags, error) {
	model := r.Model
	if r.Provider != "" {
		model += ":" + r.Provider
	}
	resp, err := r.Client.Chat(ctx, hf.ChatRequest{
		Model: model,
		Messages: []hf.Message{
			{Role: "system", Content: System},
			{Role: "user", Content: b.Prompt()},
		},
		Schema:      Schema,
		MaxTokens:   300,
		TopLogprobs: 5,
		NoReasoning: true,
	})
	if err != nil {
		return Tags{}, err
	}
	t, err := readAnswer(resp.Content, resp.Tokens)
	if err != nil {
		return Tags{}, err
	}
	t.InTokens, t.OutTokens = resp.PromptTokens, resp.CompletionTokens
	return t, nil
}
