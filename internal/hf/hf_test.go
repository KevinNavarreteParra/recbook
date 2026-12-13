package hf

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestChat(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The first attempt fails, so the client must send the body again
		// (after polite's one-second backoff).
		if calls.Add(1) == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("%s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("body %q: %v", raw, err)
		}
		format, _ := body["response_format"].(map[string]any)
		if body["model"] != "org/m:prov" || body["logprobs"] != true || body["top_logprobs"] != 5.0 ||
			body["reasoning_effort"] != "none" || format["type"] != "json_schema" {
			t.Errorf("request: %s", raw)
		}
		io.WriteString(w, `{"choices": [{"message": {"content": "{\"a\": \"x\"}"}, "finish_reason": "stop",
			"logprobs": {"content": [{"token": "x", "logprob": -0.1, "top_logprobs": [{"token": "x", "logprob": -0.1}, {"token": "y", "logprob": -2.4}]}]}}],
			"usage": {"prompt_tokens": 600, "completion_tokens": 80}}`)
	}))
	defer srv.Close()

	c := NewClient("secret")
	c.BaseURL = srv.URL
	resp, err := c.Chat(context.Background(), ChatRequest{
		Model:       "org/m:prov",
		Messages:    []Message{{Role: "user", Content: "hi"}},
		Schema:      map[string]any{"type": "object"},
		TopLogprobs: 5,
		NoReasoning: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("%d calls, want a retry", calls.Load())
	}
	if resp.Content != `{"a": "x"}` || resp.PromptTokens != 600 || resp.CompletionTokens != 80 || resp.FinishReason != "stop" {
		t.Errorf("response: %+v", resp)
	}
	if len(resp.Tokens) != 1 || len(resp.Tokens[0].Top) != 2 || resp.Tokens[0].Top[1].Text != "y" {
		t.Errorf("tokens: %+v", resp.Tokens)
	}
}

func TestChatRefusedToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid token", http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := NewClient("wrong")
	c.BaseURL = srv.URL
	if _, err := c.Chat(context.Background(), ChatRequest{Model: "m"}); err == nil {
		t.Error("a refused token should be an error")
	}
}
