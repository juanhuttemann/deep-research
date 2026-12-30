package agent

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/microsoft/agent-framework-go/tool"
	"github.com/microsoft/agent-framework-go/tool/functool"
)

// loopingChat is a conversation with a model that calls its tool on each of
// its first rounds requests, and then answers. Every request uses 100 input
// and 10 output tokens, and reports a cost of $0.01.
func loopingChat(t *testing.T, cfg Config, rounds int64) (*Chat, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		msg, reason := map[string]any{"role": "assistant", "content": "the answer"}, "stop"
		if calls.Add(1) <= rounds {
			reason = "tool_calls"
			msg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": "c", "type": "function",
				"function": map[string]any{"name": "look", "arguments": `{}`}}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": reason, "message": msg}},
			"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110, "cost": 0.01}})
	}))
	t.Cleanup(srv.Close)
	look := functool.MustNew(functool.Config{Name: "look", Description: "look"},
		func(context.Context, struct{}) (string, error) { return "seen", nil })
	cfg.OpenAIAPIKey, cfg.OpenAIBaseURL, cfg.OpenAIModel, cfg.ModelCallTimeout = "k", srv.URL, "test", 5*time.Second
	c, err := NewChat(cfg, "overview", []tool.Tool{look})
	if err != nil {
		t.Fatal(err)
	}
	return c, &calls
}

// The cap was checked before an attempt, and one attempt is a request for
// each round of tools: a question went on for forty of them past its cap.
func TestChatBudgetStopsInsideTheToolLoop(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cfg    Config
		budget Budget
	}{
		{"tokens", Config{ModelCallRetries: 2}, Budget{MaxTokens: 300}},
		{"catalog price", Config{Pricing: Pricing{InPer1M: 100}}, Budget{MaxCostUSD: 0.03}},
		{"harness cost", Config{Harness: "pi", HarnessCosts: true}, Budget{MaxCostUSD: 0.03}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := loopingChat(t, tc.cfg, 20)
			c.SetBudget(tc.budget)
			_, err := c.Ask(context.Background(), "q")
			if !errors.Is(err, ErrBudgetExceeded) {
				t.Fatalf("err = %v, want the cap", err)
			}
			if n := calls.Load(); n != 3 {
				t.Errorf("%d requests were made, want the third to be the last", n)
			}
			if s := c.Spending(); s.Tokens != 330 {
				t.Errorf("spending = %+v, want the three requests' 330 tokens", s)
			}
			if len(c.Turns) != 0 {
				t.Errorf("turns = %+v, want none for a question with no answer", c.Turns)
			}
		})
	}
}

// The request that crosses the cap finishes, and an answer it gives is given;
// a conversation with no cap, drsh ask's, is not stopped.
func TestChatBudgetLeavesAnAnswerAlone(t *testing.T) {
	for _, budget := range []Budget{{}, {MaxTokens: 330}} {
		c, _ := loopingChat(t, Config{Harness: "pi", HarnessCosts: true}, 2)
		c.SetBudget(budget)
		got, err := c.Ask(context.Background(), "q")
		if err != nil || got != "the answer" {
			t.Fatalf("budget %+v: %q, %v", budget, got, err)
		}
		// Only the last request's cost was counted.
		if s := c.Spending(); s.Tokens != 330 || math.Abs(s.CostUSD-0.03) > 1e-9 {
			t.Errorf("budget %+v: spending = %+v, want 330 tokens and $0.03", budget, s)
		}
	}
}

// A round that fails after others were billed keeps what they used.
func TestChatBudgetCountsTheRoundsBeforeAFailure(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) > 1 {
			http.Error(w, `{"error":{"message":"no"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","model":"test","choices":[{"index":0,"finish_reason":"tool_calls",` +
			`"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c","type":"function","function":{"name":"look","arguments":"{}"}}]}}],` +
			`"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`))
	}))
	defer srv.Close()
	look := functool.MustNew(functool.Config{Name: "look", Description: "look"},
		func(context.Context, struct{}) (string, error) { return "seen", nil })
	c, err := NewChat(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test", ModelCallTimeout: 5 * time.Second}, "o", []tool.Tool{look})
	if err != nil {
		t.Fatal(err)
	}
	c.SetBudget(Budget{MaxTokens: 1000})
	if _, err := c.Ask(context.Background(), "q"); err == nil {
		t.Fatal("the failed round was no error")
	}
	if s := c.Spending(); s.Tokens != 110 {
		t.Errorf("spending = %+v, want the first round's 110 tokens", s)
	}
}
