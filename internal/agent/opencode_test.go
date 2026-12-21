package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

func TestOpenCodeGoEndpoint(t *testing.T) {
	for _, base := range []string{
		"https://opencode.ai/zen/go/v1",
		"https://opencode.ai/zen/go/v1/",
		"https://opencode.ai/inference/go",
		"https://opencode.ai/inference/go/v1",
		"https://opencode.ai/inference/go/openai/v1",
	} {
		if !openCodeGo(base) {
			t.Errorf("%s: Go not recognized", base)
		}
	}
	for _, base := range []string{
		"https://opencode.ai/zen/v1",
		"https://opencode.ai/inference/openai/v1",
		"https://opencode.ai.example/zen/go/v1",
		"https://opencode.ai/zen/go-other/v1",
	} {
		if openCodeGo(base) {
			t.Errorf("%s: incorrectly recognized as Go", base)
		}
	}
}

// The HTTP proxy lets the test exercise endpoint recognition and the real
// SDK's JSON and SSE decoding without contacting OpenCode.
func newGoBillingServer(t *testing.T, path string, usages []string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := calls.Add(1) - 1
		if r.URL.Host != "opencode.ai" || r.URL.Path != path+"/chat/completions" || i >= int64(len(usages)) {
			t.Errorf("unexpected request %d: %s", i+1, r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var body struct {
			Stream        bool `json:"stream"`
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		usage := usages[i]
		if body.Stream {
			if !body.StreamOptions.IncludeUsage {
				t.Error("stream did not request usage")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"answer\"}}]}\n\n")
			fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"test\",\"choices\":[],\"usage\":%s}\n\ndata: [DONE]\n\n", usage)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"1","object":"chat.completion","model":"test","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"answer"}}],"usage":%s}`, usage)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func testGoBilling(t *testing.T, path string, streamed bool, usages []string) {
	t.Helper()
	srv, calls := newGoBillingServer(t, path, usages)
	cfg := Config{Env: tools.NewEnv([]string{"HTTP_PROXY=" + srv.URL}),
		OpenAIAPIKey: "k", OpenAIBaseURL: "http://opencode.ai" + path, OpenAIModel: "test",
		Budget: Budget{MaxCostUSD: 0.375}}
	a, factory, err := connect(cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Describe().CostNote != OpenCodeCapNotice || a.Spending().CostNote() != OpenCodeCapNotice {
		t.Fatal("missing conditional cost-cap notice")
	}
	ag := factory("test", "", nil)
	stage := NewStage("test", time.Now())
	ctx := WithStage(context.Background(), stage)
	call := func() (string, error) {
		if streamed {
			return a.callStreaming(ctx, ag, "p", "", func() streamProgress {
				return func(string, string) {}
			})
		}
		return a.call(ctx, ag, "p", "")
	}
	for i, want := range []float64{0, 0, 0, 0, 0, 0.125, 0.375} {
		if got, err := call(); err != nil || got != "answer" {
			t.Fatalf("call %d: %q, %v", i+1, got, err)
		}
		s := a.Spending()
		if s.CostUSD != want || s.Tokens != int64(i+1)*125 || stage.Stats().CostUSD != want {
			t.Fatalf("call %d: spending %+v, stage %+v; want cost %v", i+1, s, stage.Stats(), want)
		}
	}
	if _, err := call(); !errors.Is(err, ErrBudgetExceeded) || !strings.Contains(err.Error(), "max_cost_usd") {
		t.Errorf("call after balance cap: %v", err)
	}
	if got := calls.Load(); got != int64(len(usages)) {
		t.Errorf("provider called %d times, want %d", got, len(usages))
	}
}
