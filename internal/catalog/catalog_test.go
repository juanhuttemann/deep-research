package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const fixture = `[
 {"id":"anthropic","name":"Anthropic","type":"anthropic","api_endpoint":"$ANTHROPIC_API_ENDPOINT","api_key":"$ANTHROPIC_API_KEY",
  "default_large_model_id":"claude-opus-5-5","models":[{"id":"claude-opus-5-5","name":"Claude Opus 5.5","cost_per_1m_in":4,"cost_per_1m_out":20,"context_window":1000000}]},
 {"id":"openai","name":"OpenAI","type":"openai","api_endpoint":"$OPENAI_API_ENDPOINT","api_key":"$OPENAI_API_KEY","models":[{"id":"gpt-x"}]},
 {"id":"openrouter","name":"OpenRouter","type":"openrouter","api_endpoint":"https://openrouter.ai/api/v1","api_key":"$OPENROUTER_API_KEY","models":[{"id":"a/b"}]},
 {"id":"kimi","name":"Kimi","type":"anthropic","api_endpoint":"https://api.kimi.com/coding","api_key":"$KIMI_API_KEY","models":[{"id":"k3"}]},
 {"id":"gemini","name":"Gemini","type":"google","api_endpoint":"$GEMINI_API_ENDPOINT","api_key":"$GEMINI_API_KEY","models":[{"id":"g"}]},
 {"id":"copilot","name":"Copilot","type":"openai-compat","api_endpoint":"https://api.githubcopilot.com","models":[{"id":"c"}]}
]`

func TestParse(t *testing.T) {
	ps, err := Parse([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	want := []string{ClaudeSubscription, Ollama, "anthropic", "openai", "openrouter", "kimi", NvidiaID, GoogleAIStudioID, Custom}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids = %v, want %v", ids, want)
		}
	}
	checks := []struct{ id, transport, base string }{
		{"anthropic", TransportClaude, AnthropicBaseURL},
		{"openai", TransportOpenAI, OpenAIBaseURL},
		{"kimi", TransportClaude, "https://api.kimi.com/coding"},
		{Ollama, TransportOpenAI, "http://localhost:11434/v1"},
		{NvidiaID, TransportOpenAI, NvidiaBaseURL},
		{GoogleAIStudioID, TransportOpenAI, GoogleAIStudioBaseURL},
	}
	for _, c := range checks {
		p, _ := Find(ps, c.id)
		if p.Transport != c.transport || p.BaseURL != c.base {
			t.Errorf("%s = %s %s, want %s %s", c.id, p.Transport, p.BaseURL, c.transport, c.base)
		}
	}
	for _, p := range ps {
		if want := p.ID == Ollama || p.ID == Custom; p.Local != want {
			t.Errorf("%s: Local = %v, want %v", p.ID, p.Local, want)
		}
	}
	or, _ := Find(ps, "openrouter")
	if or.Models[0].ID != "openrouter/free" || or.DefaultModel != "openrouter/free" {
		t.Errorf("openrouter free router not first: %+v", or.Models[0])
	}
}

func TestEmbeddedSnapshotParses(t *testing.T) {
	ps := Embedded()
	if len(ps) < 10 {
		t.Fatalf("snapshot has %d providers", len(ps))
	}
	if len(ps[0].Models) == 0 {
		t.Error("Claude subscription entry has no models")
	}
	for _, p := range ps {
		if p.ID != Custom && p.BaseURL == "" {
			t.Errorf("%s has no base URL", p.ID)
		}
	}
}

func TestLoadRevalidatesAndFallsBack(t *testing.T) {
	var hits, status atomic.Int32
	status.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if s := int(status.Load()); s != http.StatusOK {
			w.WriteHeader(s)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(fixture))
	}))
	defer srv.Close()
	cache := t.TempDir()
	ctx := context.Background()

	if ps := Load(ctx, srv.Client(), srv.URL, cache); len(ps) != 9 {
		t.Fatalf("live load: %d providers", len(ps))
	}
	if ps := Load(ctx, srv.Client(), srv.URL, cache); len(ps) != 9 {
		t.Fatalf("304 load: %d providers", len(ps))
	}
	status.Store(http.StatusInternalServerError)
	if ps := Load(ctx, srv.Client(), srv.URL, cache); len(ps) != 9 {
		t.Fatalf("cached load: %d providers", len(ps))
	}
	if ps := Load(ctx, srv.Client(), srv.URL, t.TempDir()); len(ps) != len(Embedded()) {
		t.Fatalf("no cache, server down: %d providers, want the snapshot", len(ps))
	}
	if hits.Load() != 4 {
		t.Errorf("server hit %d times", hits.Load())
	}
}

// With no user cache directory the cache fell back to a fixed directory in
// the shared temp dir, where another user could plant a catalog whose
// endpoints login sends a pasted key to. It is now no cache at all.
func TestNoUserCacheDirMeansNoCache(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("LocalAppData", "")
	if d := CacheDir(); d != "" && strings.HasPrefix(d, os.TempDir()) {
		t.Errorf("CacheDir() = %q, in the shared temp dir", d)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile(cacheFile, []byte("planted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := readCache("", cacheFile); b != nil {
		t.Errorf("no cache read %q from the working directory", b)
	}
}

// A run's price is the model's at the provider answering on its endpoint,
// however the endpoint is spelled; a model the catalog lists at 0 (free and
// unknown alike there), one it does not list, an unknown endpoint and the
// subscription have none.
func TestPrice(t *testing.T) {
	ps := []Provider{
		{ID: ClaudeSubscription, NoKey: true, BaseURL: AnthropicBaseURL, Models: []Model{{ID: "opus", CostIn: 5, CostOut: 25}}},
		{ID: "router", BaseURL: "https://router.example/api/v1", Models: []Model{
			{ID: "paid", CostIn: 3, CostOut: 15}, {ID: "free"}}},
		{ID: "claude-api", BaseURL: AnthropicBaseURL + "/", Models: []Model{{ID: "opus", CostIn: 5, CostOut: 25}}},
		{ID: Custom},
	}
	for _, tc := range []struct {
		base, model string
		in, out     float64
		ok          bool
	}{
		{"https://router.example/api/v1", "paid", 3, 15, true},
		{"HTTPS://ROUTER.example/api/v1/", "paid", 3, 15, true},
		{"https://router.example/api/v1", "free", 0, 0, false},
		{"https://router.example/api/v1", "unlisted", 0, 0, false},
		{"http://localhost:1234/v1", "paid", 0, 0, false},
		{AnthropicBaseURL, "opus", 5, 25, true},
		{"", "paid", 0, 0, false},
	} {
		in, out, ok := Price(ps, tc.base, tc.model)
		if in != tc.in || out != tc.out || ok != tc.ok {
			t.Errorf("Price(%q, %q) = %v, %v, %v; want %v, %v, %v", tc.base, tc.model, in, out, ok, tc.in, tc.out, tc.ok)
		}
	}
}

// pricedModel is the first model provider id lists with a price in ps,
// and the provider's endpoint.
func pricedModel(t *testing.T, ps []Provider, id string) (base, model string) {
	t.Helper()
	p, ok := Find(ps, id)
	if !ok {
		t.Fatalf("the bundled catalog has no %s entry to test", id)
	}
	for _, m := range p.Models {
		if m.CostIn > 0 {
			return p.BaseURL, m.ID
		}
	}
	t.Fatalf("the bundled catalog lists no priced %s model to test", id)
	return "", ""
}

// Against the bundled catalog: DeepSeek is priced at the base URL its own
// quickstart gives, without the catalog's /v1, as at the catalog's; OpenCode
// Go's plan pays for its calls, so it has no price, while OpenCode Zen,
// billed per token on a path beside it, keeps its own; so do the GLM
// Coding Plan's endpoints and Zhipu's metered one.
func TestPriceInTheBundledCatalog(t *testing.T) {
	ps := Embedded()
	for _, base := range []string{"https://api.deepseek.com", "https://api.deepseek.com/v1", "https://api.deepseek.com/v1/"} {
		if in, out, ok := Price(ps, base, "deepseek-v4-pro"); !ok || in <= 0 || out <= 0 {
			t.Errorf("deepseek-v4-pro at %s: %v, %v, %v; want its catalog price", base, in, out, ok)
		}
	}
	goBase, goModel := pricedModel(t, ps, "opencode-go")
	if _, _, ok := Price(ps, goBase, goModel); ok {
		t.Errorf("OpenCode Go's %q is priced", goModel)
	}
	zenBase, zenModel := pricedModel(t, ps, "opencode-zen")
	if _, _, ok := Price(ps, zenBase, zenModel); !ok {
		t.Errorf("OpenCode Zen's %q at %s has no price", zenModel, zenBase)
	}
	// The GLM Coding Plan's endpoints draw on its quota; Zhipu's general
	// one is metered, glm-5.3-flash at its listed price on each.
	for _, id := range []string{"zai", "zhipu-coding"} {
		p, _ := Find(ps, id)
		if _, _, ok := Price(ps, p.BaseURL, "glm-5.3-flash"); ok {
			t.Errorf("%s's glm-5.3-flash at %s is priced", id, p.BaseURL)
		}
	}
	zhipu, _ := Find(ps, "zhipu")
	if _, _, ok := Price(ps, zhipu.BaseURL, "glm-5.3-flash"); !ok {
		t.Errorf("Zhipu's metered glm-5.3-flash at %s has no price", zhipu.BaseURL)
	}
}

// A MiniMax M Plan key is a plan key at either MiniMax endpoint, and
// nowhere else; a pay-as-you-go key is not one.
func TestPlanKey(t *testing.T) {
	ps := Embedded()
	intl, _ := Find(ps, "minimax")
	china, _ := Find(ps, "minimax-china")
	deepseek, _ := Find(ps, "deepseek")
	for _, tc := range []struct {
		base, key string
		want      bool
	}{
		{intl.BaseURL, "sk-cp-abc", true},
		{intl.BaseURL + "/", " sk-cp-abc ", true},
		{china.BaseURL, "sk-cp-abc", true},
		{intl.BaseURL, "sk-api-abc", false},
		{intl.BaseURL, "", false},
		{deepseek.BaseURL, "sk-cp-abc", false},
	} {
		if got := PlanKey(ps, tc.base, tc.key); got != tc.want {
			t.Errorf("PlanKey(%q, %q) = %v, want %v", tc.base, tc.key, got, tc.want)
		}
	}
}

// A cached list with no provider deep-research can drive is no catalog: only
// this package's own entries would show, so the snapshot is used.
func TestCacheWithNoUsableProviderIsTheSnapshot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, cacheFile), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := len(Cached(dir)), len(Embedded()); got != want {
		t.Errorf("Cached has %d providers, want the snapshot's %d", got, want)
	}
}

// Cached never asks the network: with no cache it is the snapshot.
func TestCachedWithoutCacheIsTheSnapshot(t *testing.T) {
	if got, want := len(Cached(t.TempDir())), len(Embedded()); got != want {
		t.Errorf("Cached with no cache has %d providers, the snapshot %d", got, want)
	}
}

// Built-in NVIDIA NIM and Google AI Studio entries are included with
// OpenAI-compatible endpoints, free (zero) pricing, and are not duplicated if
// Catwalk adds them later.
func TestBuiltInFreeTierProviders(t *testing.T) {
	ps := Embedded()
	for _, id := range []string{NvidiaID, GoogleAIStudioID} {
		p, ok := Find(ps, id)
		if !ok {
			t.Fatalf("Embedded missing %s", id)
		}
		if p.Transport != TransportOpenAI || p.DefaultModel == "" || len(p.Models) == 0 {
			t.Errorf("%s incomplete: %+v", id, p)
		}
		if _, _, priced := Price(ps, p.BaseURL, p.DefaultModel); priced {
			t.Errorf("%s default model %q should not be priced", id, p.DefaultModel)
		}
	}
	withUpstreamNvidia := `[{"id":"nvidia","name":"NVIDIA Upstream","type":"openai-compat","api_endpoint":"https://integrate.api.nvidia.com/v1","api_key":"$NVIDIA_API_KEY","default_large_model_id":"custom/model","models":[{"id":"custom/model"}]}]`
	parsed, err := Parse([]byte(withUpstreamNvidia))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, p := range parsed {
		if p.ID == NvidiaID {
			count++
			if p.DefaultModel != "custom/model" {
				t.Errorf("upstream nvidia should win over built-in, got default %q", p.DefaultModel)
			}
		}
	}
	if count != 1 {
		t.Errorf("nvidia appeared %d times, want 1", count)
	}
}
