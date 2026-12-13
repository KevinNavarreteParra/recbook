// Package hf talks to Hugging Face's inference router, which serves
// open-weight language models from many providers through one
// OpenAI-compatible chat API, billed to a Hugging Face account at the
// providers' own prices. recbook uses it for tone tags (internal/tone): it
// asks for an answer that fits a JSON schema, and for the likeliest
// alternatives to each token of it, which is where the tags' probabilities
// come from.
package hf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/KevinNavarreteParra/recbook/internal/polite"
)

// DefaultURL is the router's OpenAI-compatible API.
const DefaultURL = "https://router.huggingface.co/v1"

// Client calls the router with one account's token.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client // see polite.NewClient
}

// NewClient returns a client for the router that sends token with every
// request. Requests are rate limited and retried by polite; how many run
// at once is the caller's choice.
func NewClient(token string) *Client {
	return &Client{
		BaseURL: DefaultURL,
		Token:   token,
		HTTP: polite.NewClient(polite.Config{
			UserAgent:         "recbook/0.1 (personal audiobook recommender; tone tags)",
			RequestsPerSecond: 20,
			Timeout:           3 * time.Minute,
		}),
	}
}

// Message is one turn of a chat.
type Message struct {
	Role    string `json:"role"` // "system" or "user"
	Content string `json:"content"`
}

// ChatRequest asks a model one question.
type ChatRequest struct {
	// Model is the router's name for it, "org/name", with ":provider" to
	// choose who runs it rather than leaving that to the router.
	Model    string
	Messages []Message

	// Schema is the JSON schema the answer must fit; the provider holds the
	// model to it as it writes.
	Schema any

	MaxTokens int

	// TopLogprobs, if more than 0, asks for that many likeliest
	// alternatives to each token of the answer, with their log
	// probabilities.
	TopLogprobs int

	// NoReasoning asks a model that reasons before it answers not to. Its
	// reasoning would be billed, and isn't needed to label a book.
	NoReasoning bool
}

// Token is one token of an answer and its likeliest alternatives, the
// token itself usually among them.
type Token struct {
	Text    string
	Logprob float64
	Top     []Alternative
}

// Alternative is a token the model could have written instead.
type Alternative struct {
	Text    string
	Logprob float64
}

// ChatResponse is a model's answer.
type ChatResponse struct {
	Content string

	// Tokens are the answer's tokens, when TopLogprobs asked for them.
	// Providers that hold a model to a schema often report only the tokens
	// the model chose, leaving out those the schema forced (braces, keys),
	// so they needn't spell out Content.
	Tokens []Token

	FinishReason                   string
	PromptTokens, CompletionTokens int
}

// Chat sends req and returns the model's answer.
func (c *Client) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	body := map[string]any{
		"model":       req.Model,
		"messages":    req.Messages,
		"temperature": 0,
	}
	if req.Schema != nil {
		body["response_format"] = map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "answer", "schema": req.Schema, "strict": true},
		}
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.TopLogprobs > 0 {
		body["logprobs"] = true
		body["top_logprobs"] = req.TopLogprobs
	}
	if req.NoReasoning {
		body["reasoning_effort"] = "none"
	}
	b, err := json.Marshal(body)
	if err != nil {
		return ChatResponse{}, err
	}
	// bytes.Reader gives the request a GetBody, so polite can resend it.
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return ChatResponse{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+c.Token)

	resp, err := c.HTTP.Do(hreq)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return ChatResponse{}, fmt.Errorf("the router refused the token (%s): %s", resp.Status, bytes.TrimSpace(msg))
		}
		return ChatResponse{}, fmt.Errorf("%s: %s: %s", req.Model, resp.Status, bytes.TrimSpace(msg))
	}

	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
			Logprobs     *struct {
				Content []struct {
					Token       string  `json:"token"`
					Logprob     float64 `json:"logprob"`
					TopLogprobs []struct {
						Token   string  `json:"token"`
						Logprob float64 `json:"logprob"`
					} `json:"top_logprobs"`
				} `json:"content"`
			} `json:"logprobs"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ChatResponse{}, fmt.Errorf("%s: reading the answer: %w", req.Model, err)
	}
	if len(out.Choices) == 0 {
		return ChatResponse{}, fmt.Errorf("%s: no answer", req.Model)
	}
	ch := out.Choices[0]
	r := ChatResponse{
		Content:          ch.Message.Content,
		FinishReason:     ch.FinishReason,
		PromptTokens:     out.Usage.PromptTokens,
		CompletionTokens: out.Usage.CompletionTokens,
	}
	if ch.Logprobs != nil {
		for _, t := range ch.Logprobs.Content {
			tok := Token{Text: t.Token, Logprob: t.Logprob}
			for _, a := range t.TopLogprobs {
				tok.Top = append(tok.Top, Alternative{Text: a.Token, Logprob: a.Logprob})
			}
			r.Tokens = append(r.Tokens, tok)
		}
	}
	return r, nil
}
