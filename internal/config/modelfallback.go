package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
)

// parseModelFallbackRaw normalizes a raw model_fallback setting (comma-
// separated provider or provider:model entries). "off" and "none" disable
// model fallback explicitly.
func parseModelFallbackRaw(raw string) string {
	if isFallbackOff(raw) {
		return ""
	}
	return strings.Join(splitList(raw, ","), ",")
}

// ModelFallbackNames returns the resolved fallback entries as "provider:model"
// strings, in the order they will be tried.
func (c Config) ModelFallbackNames() []string {
	out := make([]string, 0, len(c.ModelFallbacks))
	for _, fb := range c.ModelFallbacks {
		out = append(out, fb.Provider+":"+fb.Model)
	}
	return out
}

// applyModelFallbacks validates cfg.ModelFallback against the cached catalog
// and, when keys are being loaded, resolves each fallback provider's
// endpoint-bound API key from auth.json or the environment.
func applyModelFallbacks(cfg *Config, store *auth.Store, keys storedKeys) error {
	cfg.ModelFallbacks = nil
	if cfg.ModelFallback == "" {
		return nil
	}
	if cfg.Provider != "openai" {
		const want = "model_fallback supports OpenAI-compatible providers only; set DEEP_RESEARCH_MODEL_FALLBACK=off when using provider: claude"
		return rejectedValue{fmt.Errorf("config: %s", want), "config: " + want}
	}
	ps := catalog.Cached(catalog.CacheDir())
	needKeys := keys == modelKey || keys == allKeys
	var out []agent.ModelFallback
	for _, rawEntry := range splitList(cfg.ModelFallback, ",") {
		fb, skip, err := resolveModelFallback(cfg, store, ps, rawEntry, needKeys)
		if err != nil {
			return err
		}
		if skip || containsFallback(out, fb) {
			continue
		}
		out = append(out, fb)
	}
	cfg.ModelFallbacks = out
	return nil
}

func resolveModelFallback(cfg *Config, store *auth.Store, ps []catalog.Provider, rawEntry string, needKeys bool) (agent.ModelFallback, bool, error) {
	p, model, err := parseFallbackEntry(ps, rawEntry)
	if err != nil {
		return agent.ModelFallback{}, false, err
	}
	if auth.SameEndpoint(p.BaseURL, cfg.OpenAIBaseURL) && strings.EqualFold(model, cfg.OpenAIModel) {
		return agent.ModelFallback{}, true, nil
	}
	fb := agent.ModelFallback{Provider: p.ID, BaseURL: p.BaseURL, Model: model}
	if needKeys {
		key, err := fallbackAPIKey(cfg, store, p, model)
		if err != nil {
			return agent.ModelFallback{}, false, err
		}
		fb.APIKey = key
		fb.Pricing = fallbackPricing(ps, p.BaseURL, model, key)
	}
	return fb, false, nil
}

func parseFallbackEntry(ps []catalog.Provider, rawEntry string) (catalog.Provider, string, error) {
	provID, model, hasModel := strings.Cut(rawEntry, ":")
	provID = strings.ToLower(strings.TrimSpace(provID))
	model = strings.TrimSpace(model)
	if provID == "" || (hasModel && model == "") {
		return catalog.Provider{}, "", rejectedKey("model_fallback", fmt.Sprintf("%q", rawEntry), "want <provider> or <provider>:<model>")
	}
	p, ok := catalog.Find(ps, provID)
	if !ok {
		return catalog.Provider{}, "", rejectedKey("model_fallback", fmt.Sprintf("%q", provID), `unknown provider (run "drsh login" to list providers)`)
	}
	if p.Transport != catalog.TransportOpenAI {
		return catalog.Provider{}, "", rejectedKey("model_fallback", fmt.Sprintf("%q", provID),
			fmt.Sprintf("uses the %s transport; model_fallback supports OpenAI-compatible providers only", p.Transport))
	}
	if p.ID == catalog.Custom {
		return catalog.Provider{}, "", rejectedKey("model_fallback", fmt.Sprintf("%q", provID), `"custom" has no fixed endpoint; name a catalog provider`)
	}
	if model == "" {
		model = p.DefaultModel
	}
	if model == "" {
		return catalog.Provider{}, "", rejectedKey("model_fallback", fmt.Sprintf("%q", provID),
			fmt.Sprintf("has no default model; specify one as %s:<model>", provID))
	}
	return p, model, nil
}

func fallbackPricing(ps []catalog.Provider, baseURL, model, key string) agent.Pricing {
	if catalog.PlanKey(ps, baseURL, key) {
		return agent.Pricing{}
	}
	if in, out, priced := catalog.Price(ps, baseURL, model); priced {
		return agent.Pricing{InPer1M: in, OutPer1M: out}
	}
	return agent.Pricing{}
}

func fallbackAPIKey(cfg *Config, store *auth.Store, p catalog.Provider, model string) (string, error) {
	key, from, err := store.KeyFor(p.BaseURL, p.ID)
	if err != nil {
		return "", fmt.Errorf("stored key for %s in %s: %w", from, store.Path(), err)
	}
	if key == "" {
		if fb := cfg.fallback["openai"]; fb.key != "" && auth.SameEndpoint(fb.baseURL, p.BaseURL) {
			key = fb.key
		}
	}
	if key == "" && p.ID == catalog.Ollama {
		key = auth.NoKey
	}
	if key == "" {
		return "", fmt.Errorf("config: model_fallback: %s has no stored API key — store one with \"drsh login --provider %s --model %s\" (then switch back with \"drsh model\"), or remove %s from model_fallback",
			p.ID, p.ID, model, p.ID)
	}
	return key, nil
}

func containsFallback(list []agent.ModelFallback, fb agent.ModelFallback) bool {
	return slices.ContainsFunc(list, func(x agent.ModelFallback) bool {
		return auth.SameEndpoint(x.BaseURL, fb.BaseURL) && strings.EqualFold(x.Model, fb.Model)
	})
}

// resolvedFallbackNames returns the normalized provider:model list that raw
// resolves to for c, excluding primary duplicates and repeated entries.
func resolvedFallbackNames(c Config, raw string) []string {
	c.ModelFallback = parseModelFallbackRaw(raw)
	if err := applyModelFallbacks(&c, auth.Empty(), noKeys); err != nil {
		return splitList(c.ModelFallback, ",")
	}
	return c.ModelFallbackNames()
}
