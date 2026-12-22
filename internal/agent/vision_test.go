package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestVisionProbeRequiresActualPixelsAndCachesSuccess(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		answer := probeAnswer(t, req.Messages)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "probe", "object": "chat.completion", "model": "test", "choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": answer}, "finish_reason": "stop"}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 8, "total_tokens": 18}})
	}))
	defer server.Close()
	cfg := Config{OpenAIAPIKey: "test", OpenAIModel: "test", OpenAIBaseURL: server.URL, VisionCacheDir: t.TempDir()}
	for range 2 {
		a, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyVision(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("probe calls = %d, want one", calls.Load())
	}
	cfg.OpenAIModel = "other"
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("different model reused cache")
	}
}

func TestVisionProbeRejectsTextOnlyResponse(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"probe","object":"chat.completion","model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"I support images."},"finish_reason":"stop"}]}`))
	}))
	defer s.Close()
	a, err := New(Config{OpenAIAPIKey: "test", OpenAIModel: "test", OpenAIBaseURL: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), a); err == nil {
		t.Fatal("text-only reply passed probe")
	}
}

func probeAnswer(t *testing.T, messages []struct{ Content json.RawMessage }) string {
	answer := ""
	for _, m := range messages {
		var parts []struct {
			Type     string
			ImageURL struct{ URL string } `json:"image_url"`
		}
		if json.Unmarshal(m.Content, &parts) != nil {
			continue
		}
		for _, part := range parts {
			if part.Type != "image_url" {
				continue
			}
			answer += decodeChallenge(t, part.ImageURL.URL)
		}
	}

	return answer
}

func decodeChallenge(t *testing.T, raw string) string {
	answer := ""
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "data:image/png;base64,"))
	if err != nil {
		t.Error(err)
		return ""
	}
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Error(err)
		return ""
	}
	for i := range 8 {
		r, g, b, _ := im.At(16+i*32, 16).RGBA()
		switch {
		case r > 0 && g > 0:
			answer += "Y"
		case r > 0:
			answer += "R"
		case g > 0:
			answer += "G"
		case b > 0:
			answer += "B"
		}
	}
	return answer
}

func TestVisionRefusesClaudeSubscriptionAndOpenCode(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected call", 500)
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "test", OpenAIModel: "test", OpenAIBaseURL: "https://opencode.ai/zen/go/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), a); err == nil {
		t.Fatal("opencode endpoint passed vision verification")
	}

	b, err := New(Config{OpenAIAPIKey: "test", OpenAIModel: "test", OpenAIBaseURL: srv.URL, Harness: "opencode"})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), b); err == nil {
		t.Fatal("opencode harness passed vision verification")
	}

	c := &impl{vision: a.(*impl).vision, subscription: &claudeCode{}, via: "claude-code"}
	if err := VerifyVision(context.Background(), c); err == nil {
		t.Fatal("Claude Code subscription passed vision verification")
	}
	if calls.Load() != 0 {
		t.Fatalf("calls = %d, want 0", calls.Load())
	}
}

func TestVisionCacheKeyBehindHarnessIgnoresEphemeralPortAndKey(t *testing.T) {
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "probe", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": probeAnswer(t, req.Messages)}, "finish_reason": "stop"}},
		})
	})
	s1 := httptest.NewServer(handler)
	defer s1.Close()
	s2 := httptest.NewServer(handler)
	defer s2.Close()

	dir := t.TempDir()
	a1, err := New(Config{
		OpenAIAPIKey: "tok-1", OpenAIModel: "vendor/m", OpenAIBaseURL: s1.URL,
		Harness: "Pi", UpstreamEndpoint: "https://api.example.com/v1", UpstreamTransport: "openai-completions", VisionCacheDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), a1); err != nil {
		t.Fatal(err)
	}
	a2, err := New(Config{
		OpenAIAPIKey: "tok-2", OpenAIModel: "vendor/m", OpenAIBaseURL: s2.URL,
		Harness: "Pi", UpstreamEndpoint: "https://api.example.com/v1", UpstreamTransport: "openai-completions", VisionCacheDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), a2); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("probe calls = %d, want 1 across harness ports", calls.Load())
	}

	// Changing the upstream endpoint or transport behind Pi must miss the cache.
	a3, err := New(Config{
		OpenAIAPIKey: "tok-3", OpenAIModel: "vendor/m", OpenAIBaseURL: s2.URL,
		Harness: "Pi", UpstreamEndpoint: "https://other.example.com/v1", UpstreamTransport: "openai-completions", VisionCacheDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), a3); err != nil {
		t.Fatal(err)
	}
	a4, err := New(Config{
		OpenAIAPIKey: "tok-4", OpenAIModel: "vendor/m", OpenAIBaseURL: s2.URL,
		Harness: "Pi", UpstreamEndpoint: "https://other.example.com/v1", UpstreamTransport: "anthropic-messages", VisionCacheDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyVision(context.Background(), a4); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("probe calls = %d, want 3 after upstream endpoint and transport changes", calls.Load())
	}
}
