package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/tools"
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
	n := 0 // the entries before g
	for _, g := range groupFallbacks(ps, cfg.ModelFallback) {
		fb, skip, err := resolveModelFallback(cfg, store, ps, g, n+1, needKeys)
		if err != nil {
			return err
		}
		if len(g) > 1 {
			_, _, err := parseFallbackEntry(ps, g[1], n+2, g.address())
			return err
		}
		n += len(g)
		if !skip && !containsFallback(out, fb) {
			out = append(out, fb)
		}
	}
	cfg.ModelFallbacks = out
	return nil
}

// fallbackGroup is a model_fallback entry and those after it that name no
// known provider. Each of these is a mistyped provider, or the rest of an
// address pasted as the first one's model and cut at a comma in its password.
type fallbackGroup []string

func groupFallbacks(ps []catalog.Provider, setting string) []fallbackGroup {
	var out []fallbackGroup
	for _, entry := range splitList(setting, ",") {
		id, _, _ := strings.Cut(entry, ":")
		if _, known := catalog.Find(ps, strings.ToLower(strings.TrimSpace(id))); known || len(out) == 0 {
			out = append(out, fallbackGroup{entry})
			continue
		}
		out[len(out)-1] = append(out[len(out)-1], entry)
	}
	return out
}

// cloudflareID is a provider's colon before a Cloudflare model, whose @ ends
// no password.
var cloudflareID = strings.NewReplacer(":@cf/", ":", ":@hf/", ":")

// address reports whether g can hold an address.
func (g fallbackGroup) address() bool {
	_, model, _ := strings.Cut(cloudflareID.Replace(strings.Join(g, ",")), ":")
	rest := cloudflareID.Replace(strings.Join(g[1:], ","))
	return tools.AddressLike(model) || strings.ContainsAny(rest, "@?#")
}

// hidesFirst reports whether an error must not show g's first entry. Before
// the first colon is a provider or, with none, at worst the user of an
// address: only an entry that has no provider can show a password.
func (g fallbackGroup) hidesFirst() bool {
	id, _, _ := strings.Cut(strings.Join(g, ","), ":")
	return strings.ContainsAny(id, "@?#") || strings.TrimSpace(id) == "" && g.address()
}

// safeModelFallback is a model_fallback setting as written, valid or not,
// without the credentials of an address in it.
func safeModelFallback(raw string) string {
	ps := catalog.Cached(catalog.CacheDir())
	var out []string
	for _, g := range groupFallbacks(ps, raw) {
		whole := strings.Join(g, ",")
		id, model, _ := strings.Cut(whole, ":")
		_, known := catalog.Find(ps, strings.ToLower(strings.TrimSpace(id)))
		switch {
		case known && g.address():
			whole = id + ":" + tools.SafeAddress(model)
		case !known && (g.address() || tools.AddressLike(cloudflareID.Replace(whole)) || strings.Contains(id, "@")):
			whole = tools.SafeAddress(whole)
		}
		out = append(out, whole)
	}
	return strings.Join(out, ",")
}

// resolveModelFallback resolves g's first entry, the nth of the setting.
func resolveModelFallback(cfg *Config, store *auth.Store, ps []catalog.Provider, g fallbackGroup, n int, needKeys bool) (agent.ModelFallback, bool, error) {
	p, model, err := parseFallbackEntry(ps, g[0], n, g.hidesFirst())
	if err != nil {
		return agent.ModelFallback{}, false, err
	}
	if auth.SameEndpoint(p.BaseURL, cfg.OpenAIBaseURL) && strings.EqualFold(model, cfg.OpenAIModel) {
		return agent.ModelFallback{}, true, nil
	}
	fb := agent.ModelFallback{Provider: p.ID, BaseURL: p.BaseURL, Model: model}
	if needKeys {
		key, err := fallbackAPIKey(cfg, store, p, model, g.address())
		if err != nil {
			return agent.ModelFallback{}, false, err
		}
		fb.APIKey = key
		fb.Pricing = fallbackPricing(ps, p.BaseURL, model, key)
	}
	return fb, false, nil
}

// parseFallbackEntry reads the nth entry. With hide, an error calls it by its
// position: it can be part of an address, with a password in it.
func parseFallbackEntry(ps []catalog.Provider, rawEntry string, n int, hide bool) (catalog.Provider, string, error) {
	p, model, bad := readFallbackEntry(ps, rawEntry, n, hide)
	if bad != nil {
		return catalog.Provider{}, "", rejectedKey("model_fallback", bad.shown, bad.why)
	}
	return p, model, nil
}

// badFallback is why an entry is refused, and the entry as an error shows it.
type badFallback struct{ shown, why string }

// readFallbackEntry is parseFallbackEntry before the refusal says where the
// entry was written: in the settings, or in setup's --fallback.
func readFallbackEntry(ps []catalog.Provider, rawEntry string, n int, hide bool) (catalog.Provider, string, *badFallback) {
	provID, model, hasModel := strings.Cut(rawEntry, ":")
	provID = strings.ToLower(strings.TrimSpace(provID))
	model = strings.TrimSpace(model)
	shown := func(v string) string {
		if hide {
			return fmt.Sprintf("entry %d (not shown: it looks like part of an address)", n)
		}
		return strconv.Quote(v)
	}
	if provID == "" || (hasModel && model == "") {
		return catalog.Provider{}, "", &badFallback{shown(rawEntry), "want <provider> or <provider>:<model>"}
	}
	p, ok := catalog.Find(ps, provID)
	if !ok {
		return catalog.Provider{}, "", &badFallback{shown(provID), `unknown provider (run "drsh login" to list providers)`}
	}
	if p.Transport != catalog.TransportOpenAI {
		return catalog.Provider{}, "", &badFallback{strconv.Quote(provID),
			fmt.Sprintf("uses the %s transport; model_fallback supports OpenAI-compatible providers only", p.Transport)}
	}
	if p.ID == catalog.Custom {
		return catalog.Provider{}, "", &badFallback{strconv.Quote(provID), `"custom" has no fixed endpoint; name a catalog provider`}
	}
	if model == "" {
		model = p.DefaultModel
	}
	if model == "" {
		return catalog.Provider{}, "", &badFallback{strconv.Quote(provID),
			fmt.Sprintf("has no default model; specify one as %s:<model>", provID)}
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

func fallbackAPIKey(cfg *Config, store *auth.Store, p catalog.Provider, model string, address bool) (string, error) {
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
		return "", missingFallbackKey(p, model, address)
	}
	return key, nil
}

// missingFallbackKey says how to store p's key. address says that the
// model is an address or the start of one: it can hold a password or a token,
// so none of it is shown, not even redacted, as it is no model to log in with.
func missingFallbackKey(p catalog.Provider, model string, address bool) error {
	arg, instead := " --model "+model, fmt.Sprintf("or remove %s from model_fallback", p.ID)
	if address {
		// login --keep-model takes the provider's default model without --model.
		arg = ""
		if p.DefaultModel == "" {
			arg = " --model <id>"
		}
		instead = fmt.Sprintf("and correct its model in model_fallback, which is an address, not a model ID (want %s:<model>)", p.ID)
	}
	return fmt.Errorf("config: model_fallback: %s has no stored API key — store one with: echo \"$KEY\" | drsh login --provider %s%s --key-stdin --keep-model — %s",
		p.ID, p.ID, arg, instead)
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
