// Package catalog lists the providers and models `drsh login` offers.
//
// The data is Catwalk's (https://github.com/charmbracelet/catwalk, MIT), the
// community catalog Crush reads: endpoints, key variable names, models with
// their context window and price. A snapshot filtered to the providers
// deep-research can drive is embedded, so the picker works offline; Refresh
// replaces it with the live list when the network allows. `make catalog`
// updates the snapshot.
package catalog

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// URL is Catwalk's provider list.
const URL = "https://catwalk.charm.land/v2/providers"

//go:embed catwalk.json
var snapshot []byte

// Transports deep-research has a client for.
const (
	TransportOpenAI = "openai"
	TransportClaude = "claude"
)

// IDs of the entries this package adds to Catwalk's.
const (
	ClaudeSubscription = "claude-subscription"
	Ollama             = "ollama"
	NvidiaID           = "nvidia"
	GoogleAIStudioID   = "google-ai-studio"
	Custom             = "custom"
	AnthropicID        = "anthropic"
	OpenRouterID       = "openrouter"
)

// Endpoints Catwalk leaves as "$..._ENDPOINT" placeholders, or that belong
// to built-in OpenAI-compatible entries this package adds.
const (
	OpenAIBaseURL         = "https://api.openai.com/v1"
	AnthropicBaseURL      = "https://api.anthropic.com"
	NvidiaBaseURL         = "https://integrate.api.nvidia.com/v1"
	GoogleAIStudioBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
)

// OllamaBaseURL is where Ollama listens unless it was told otherwise.
const OllamaBaseURL = "http://localhost:11434/v1"

// Provider is one entry in the picker.
type Provider struct {
	ID           string
	Name         string
	Transport    string
	BaseURL      string
	DefaultModel string
	Models       []Model
	// NoKey marks an entry that runs without a key (Claude Code).
	NoKey bool
	// Local marks a server of the user's own: its models come from its
	// /models, not from the catalog, and it may take no key.
	Local bool
}

// Model is one model a provider serves. Prices are dollars per million
// tokens; zero is free or unknown, which Catwalk does not distinguish.
type Model struct {
	ID            string
	Name          string
	ContextWindow int
	CostIn        float64
	CostOut       float64
}

// catwalkProvider is the subset of Catwalk's schema this package reads.
type catwalkProvider struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Type         string         `json:"type"`
	APIEndpoint  string         `json:"api_endpoint"`
	APIKey       *string        `json:"api_key"`
	DefaultModel string         `json:"default_large_model_id"`
	Models       []catwalkModel `json:"models"`
}

type catwalkModel struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	CostIn        float64 `json:"cost_per_1m_in"`
	CostOut       float64 `json:"cost_per_1m_out"`
	ContextWindow int     `json:"context_window"`
}

// transportOf maps a Catwalk provider type to the client that speaks it.
// Google, Azure, Bedrock and Vertex have APIs of their own; they are left out
// rather than listed and failing on the first call.
func transportOf(typ string) string {
	switch typ {
	case "openai", "openai-compat", "openrouter", "vercel":
		return TransportOpenAI
	case "anthropic":
		return TransportClaude
	}
	return ""
}

// Parse reads Catwalk's JSON into the providers deep-research can drive,
// with this package's own entries first.
func Parse(b []byte) ([]Provider, error) {
	ps, _, err := parseCatwalk(b)
	return ps, err
}

func parseCatwalk(b []byte) ([]Provider, int, error) {
	var raw []catwalkProvider
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, 0, fmt.Errorf("catalog: %w", err)
	}
	out := []Provider{claudeSubscription(), ollama()}
	seen := map[string]bool{}
	fromCatwalk := 0
	for _, p := range raw {
		if pr, ok := convert(p); ok {
			out = append(out, pr)
			seen[pr.ID] = true
			fromCatwalk++
		}
	}
	for _, extra := range []Provider{nvidiaNIM(), googleAIStudio()} {
		if !seen[extra.ID] {
			out = append(out, extra)
		}
	}
	return append(out, custom()), fromCatwalk, nil
}

func convert(p catwalkProvider) (Provider, bool) {
	t := transportOf(p.Type)
	// No api_key is an OAuth-only provider (Copilot): no key to paste.
	if t == "" || p.APIKey == nil || len(p.Models) == 0 {
		return Provider{}, false
	}
	pr := Provider{
		ID: p.ID, Name: p.Name, Transport: t,
		BaseURL:      endpoint(p.APIEndpoint, t),
		DefaultModel: p.DefaultModel,
	}
	for _, m := range p.Models {
		pr.Models = append(pr.Models, Model{ID: m.ID, Name: m.Name, ContextWindow: m.ContextWindow, CostIn: m.CostIn, CostOut: m.CostOut})
	}
	if p.ID == OpenRouterID {
		// The free router is deep-research's default: a first run that costs
		// nothing. Catwalk lists paid models only.
		pr.Models = append([]Model{{ID: "openrouter/free", Name: "OpenRouter Free (routes to a free model)"}}, pr.Models...)
		pr.DefaultModel = "openrouter/free"
	}
	return pr, true
}

// endpoint resolves Catwalk's "$OPENAI_API_ENDPOINT"-style placeholders,
// which Crush fills from the environment, to the provider's public URL.
func endpoint(e, transport string) string {
	if e != "" && !strings.HasPrefix(e, "$") {
		return e
	}
	if transport == TransportClaude {
		return AnthropicBaseURL
	}
	return OpenAIBaseURL
}

func claudeSubscription() Provider {
	return Provider{
		ID: ClaudeSubscription, Name: "Claude subscription",
		Transport: TransportClaude, BaseURL: AnthropicBaseURL, NoKey: true,
		DefaultModel: "claude-opus-5-5",
	}
}

func ollama() Provider {
	return Provider{
		ID: Ollama, Name: "Ollama",
		Transport: TransportOpenAI, BaseURL: OllamaBaseURL, Local: true,
	}
}

// nvidiaNIM and googleAIStudio add two OpenAI-compatible providers that offer
// free API keys with no credit card and are absent from Catwalk's OpenAI list
// (Catwalk lists Gemini only under the native Google transport). Prices stay
// zero so free-tier runs are never falsely billed.
func nvidiaNIM() Provider {
	return Provider{
		ID: NvidiaID, Name: "NVIDIA NIM",
		Transport: TransportOpenAI, BaseURL: NvidiaBaseURL,
		DefaultModel: "z-ai/glm-5.3-flash",
		Models: []Model{
			{ID: "z-ai/glm-5.3-flash", Name: "GLM 5.3 Flash", ContextWindow: 1048576},
			{ID: "moonshotai/kimi-k3.1-pro", Name: "Kimi K3.1 Pro", ContextWindow: 1048576},
			{ID: "minimaxai/minimax-m3.1-flash", Name: "MiniMax M3.1 Flash", ContextWindow: 1000000},
			{ID: "qwen/qwen4-35b-a3b", Name: "Qwen 4 35B A3B", ContextWindow: 1048576},
			{ID: "nvidia/nemotron-3.5-super-vl-120b-a12b", Name: "Nemotron 3.5 Super VL 120B", ContextWindow: 1048576},
			{ID: "nvidia/nemotron-3.5-lightning-30b-a3b", Name: "Nemotron 3.5 Lightning 30B", ContextWindow: 1048576},
		},
	}
}

func googleAIStudio() Provider {
	return Provider{
		ID: GoogleAIStudioID, Name: "Google AI Studio",
		Transport: TransportOpenAI, BaseURL: GoogleAIStudioBaseURL,
		DefaultModel: "gemini-3.5-flash",
		Models: []Model{
			{ID: "gemini-3.5-flash", Name: "Gemini 3.5 Flash", ContextWindow: 1048576},
			{ID: "gemini-3.5-flash-lite", Name: "Gemini 3.5 Flash Lite", ContextWindow: 1048576},
			{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash", ContextWindow: 1048576},
			{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", ContextWindow: 1048576},
			{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", ContextWindow: 1048576},
		},
	}
}

func custom() Provider {
	return Provider{
		ID: Custom, Name: "Custom endpoint",
		Transport: TransportOpenAI, Local: true,
	}
}

// Find returns the provider with id.
func Find(ps []Provider, id string) (Provider, bool) {
	i := slices.IndexFunc(ps, func(p Provider) bool { return p.ID == id })
	if i < 0 {
		return Provider{}, false
	}
	return ps[i], true
}

// Embedded is the snapshot built into the binary.
func Embedded() []Provider {
	ps, err := Parse(snapshot)
	if err != nil {
		panic(err) // the snapshot is tested; a bad one is a build error
	}
	// The subscription's models are Anthropic's.
	if a, ok := Find(ps, AnthropicID); ok {
		ps[0].Models = a.Models
	}
	return ps
}

// fetchTimeout keeps an unreachable catalog from holding up the picker.
const fetchTimeout = 3 * time.Second

// Load returns the freshest catalog it can: Catwalk's live list (cached in
// cacheDir and revalidated by ETag), the cached copy when Catwalk does not
// answer, the embedded snapshot when there is no cache. It never fails.
func Load(ctx context.Context, client *http.Client, url, cacheDir string) []Provider {
	b, err := refresh(ctx, client, url, cacheDir)
	if err != nil {
		b = readCache(cacheDir, cacheFile)
	}
	return parsed(b)
}

// Cached is the catalog Load last fetched, or the embedded snapshot when
// there is none, without asking Catwalk: a run reads its model's price
// from it and must not wait on the network to start.
func Cached(cacheDir string) []Provider {
	return parsed(readCache(cacheDir, cacheFile))
}

// parsed is the catalog in b, the embedded snapshot when b is empty or
// unreadable.
func parsed(b []byte) []Provider {
	if len(b) == 0 {
		return Embedded()
	}
	ps, fromCatwalk, err := parseCatwalk(b)
	if err != nil || fromCatwalk == 0 {
		return Embedded()
	}
	if a, ok := Find(ps, AnthropicID); ok {
		ps[0].Models = a.Models
	}
	return ps
}

// Price is what model costs at the provider whose endpoint is baseURL, in
// dollars per million input and output tokens, false when no provider of
// ps answers there with that model or the catalog lists it at 0, which is
// free and unknown alike. A subscription is never priced, the Claude Code
// entry nor a plan the catalog lists with per-token prices (subscriptions):
// its listed rates do not establish the price of an individual call.
func Price(ps []Provider, baseURL, model string) (in, out float64, ok bool) {
	want := sameEndpoint(baseURL)
	for _, p := range ps {
		if p.NoKey || p.ID == Custom || subscriptions[p.ID] || sameEndpoint(p.BaseURL) != want {
			continue
		}
		for _, m := range p.Models {
			if m.ID == model && (m.CostIn > 0 || m.CostOut > 0) {
				return m.CostIn, m.CostOut, true
			}
		}
	}
	return 0, 0, false
}

// IDsAt are the providers of ps whose endpoint is baseURL, or custom for an
// address none of them has.
func IDsAt(ps []Provider, baseURL string) []string {
	var ids []string
	want := sameEndpoint(baseURL)
	for _, p := range ps {
		if p.BaseURL != "" && sameEndpoint(p.BaseURL) == want {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) == 0 {
		return []string{Custom}
	}
	return ids
}

// subscriptions are the catalog's providers paid by a monthly plan with an
// allowance, whose listed per-token prices are not what a call costs.
// OpenCode Go bills per token only past the allowance, and only with its
// "Use balance" turned on (the agent reads its reported balance charges).
// Z.AI's and Zhipu's coding endpoints are the GLM
// Coding Plan, whose quota is all their calls draw on; Zhipu's general
// endpoint (zhipu) is billed per token and stays priced.
var subscriptions = map[string]bool{"opencode-go": true, "zai": true, "zhipu-coding": true}

// planKeys are the key prefixes that mark a subscription's key at a
// provider whose endpoint takes pay-as-you-go keys too, so the endpoint
// alone cannot tell. MiniMax's M Plan setup docs, international and China,
// give its keys as sk-cp-….
var planKeys = map[string]string{"minimax": "sk-cp-", "minimax-china": "sk-cp-"}

// PlanKey reports whether key is a subscription plan's key at the provider
// of ps whose endpoint is baseURL: its calls are paid by the plan, and a
// run on it is not priced.
func PlanKey(ps []Provider, baseURL, key string) bool {
	want, key := sameEndpoint(baseURL), strings.TrimSpace(key)
	for _, p := range ps {
		if prefix, ok := planKeys[p.ID]; ok && sameEndpoint(p.BaseURL) == want && strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// sameEndpoint is an endpoint in the form two spellings of it compare
// equal in: no trailing slash, the host's case ignored, and a final /v1
// left out, as an OpenAI-compatible API answers at both (DeepSeek's own
// quickstart gives https://api.deepseek.com, the catalog its /v1).
func sameEndpoint(u string) string {
	u = strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
	return strings.TrimSuffix(u, "/v1")
}

const (
	cacheFile = "catalog.json"
	etagFile  = "catalog.etag"
)

// refresh fetches url, sending the cached ETag; a 304 returns the cached
// body. A fresh body is written to the cache.
func refresh(ctx context.Context, client *http.Client, url, cacheDir string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	cached := readCache(cacheDir, cacheFile)
	if etag := readCache(cacheDir, etagFile); len(etag) > 0 && len(cached) > 0 {
		req.Header.Set("If-None-Match", strings.TrimSpace(string(etag)))
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotModified:
		return cached, nil
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("catalog: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if _, err := Parse(b); err != nil {
		return nil, errors.New("catalog: unreadable response")
	}
	if cacheDir != "" && os.MkdirAll(cacheDir, 0o755) == nil {
		_ = os.WriteFile(filepath.Join(cacheDir, cacheFile), b, 0o644)
		_ = os.WriteFile(filepath.Join(cacheDir, etagFile), []byte(resp.Header.Get("ETag")), 0o644)
	}
	return b, nil
}

// readCache is a cached file, or nil with no cache.
func readCache(cacheDir, name string) []byte {
	if cacheDir == "" {
		return nil
	}
	b, _ := os.ReadFile(filepath.Join(cacheDir, name))
	return b
}

// CacheDir is where Load keeps the live catalog, "" for nowhere. With no
// user cache directory it is nowhere: the fallback was a fixed directory in
// the shared temp dir, which another user of the machine could create first
// and fill with a catalog whose endpoints login sends a pasted key to.
func CacheDir() string {
	d, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "deep-research")
}
