package config

import (
	"fmt"
	"regexp"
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

// backupProviders is the catalog with the custom endpoint at the address its
// backups are on: the one the stored custom key was entered for, else the one
// the environment's or config.yaml's key goes to when that is no catalog
// provider's. The address is not part of the setting: one written there could
// send the key to another server.
func (c Config) backupProviders() []catalog.Provider {
	ps := slices.Clone(catalog.Cached(catalog.CacheDir()))
	base := c.customBase
	// A harness's own bridge is no server of the user's.
	if fb := c.fallback["openai"]; base == "" && fb.key != "" && c.Harness == "" &&
		!slices.ContainsFunc(ps, func(p catalog.Provider) bool { return auth.SameEndpoint(p.BaseURL, fb.baseURL) }) {
		base = fb.baseURL
	}
	if i := slices.IndexFunc(ps, func(p catalog.Provider) bool { return p.ID == catalog.Custom }); i >= 0 {
		ps[i].BaseURL = base
	}
	return ps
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
	ps := cfg.backupProviders()
	needKeys := keys == modelKey || keys == allKeys
	var out []agent.ModelFallback
	n := 0 // the entries before g
	for _, g := range groupFallbacks(ps, cfg.ModelFallback) {
		fb, skip, err := resolveModelFallback(cfg, store, ps, g, n+1, needKeys)
		if err != nil {
			return err
		}
		if bad := g.refuseRest(ps, n+1); bad != nil {
			return rejectedKey("model_fallback", bad.shown, bad.why)
		}
		n += len(g)
		if !skip && !containsFallback(out, fb) {
			out = append(out, fb)
		}
	}
	cfg.ModelFallbacks = out
	return nil
}

// fallbackGroup is a model_fallback entry and those after it that are no
// entries of their own: a mistyped provider, or the rest of an address pasted
// as a model and cut at a comma in its password or query. That rest can start
// with a known provider too.
type fallbackGroup []string

func groupFallbacks(ps []catalog.Provider, setting string) []fallbackGroup {
	entries := splitList(setting, ",")
	inAddress := addressRest(ps, entries)
	var out []fallbackGroup
	for i, entry := range entries {
		if len(out) == 0 || knownFallback(ps, entry) && !inAddress(i) {
			out = append(out, fallbackGroup{entry})
			continue
		}
		out[len(out)-1] = append(out[len(out)-1], entry)
	}
	return out
}

// knownFallback reports whether entry names a provider of ps.
func knownFallback(ps []catalog.Provider, entry string) bool {
	id, _, _ := strings.Cut(entry, ":")
	_, known := catalog.Find(ps, strings.ToLower(strings.TrimSpace(id)))
	return known
}

// addressRest tells which entries can continue an address begun in an earlier
// one: those up to the last @ that can end a password, from the first entry
// that can begin an address, and all after a query or a fragment. Which comma is part of
// the password cannot be told, so every one that can be is taken for it.
func addressRest(ps []catalog.Provider, entries []string) func(int) bool {
	first := slices.IndexFunc(entries, func(e string) bool { return beginsAddress(e, knownFallback(ps, e)) })
	query := slices.IndexFunc(entries, func(e string) bool { return strings.ContainsAny(e, "?#") })
	last := -1
	for i, e := range entries {
		if endsPassword(e, knownFallback(ps, e)) {
			last = i
		}
	}
	return func(i int) bool {
		return first >= 0 && i > first && i <= last || query >= 0 && i > query
	}
}

// beginsAddress reports whether entry can be an address up to a comma in its
// user or password. A model such as vendor/model:free is none: without a
// scheme, the slash before its colon ends the host.
func beginsAddress(entry string, known bool) bool {
	if !known {
		return true
	}
	_, model, _ := strings.Cut(entry, ":")
	user, _, _ := strings.Cut(model, ":")
	return strings.Contains(model, "://") || user != "" && !strings.Contains(user, "/")
}

// modelVersion is the end of a model ID with a version, as in
// claude-haiku-4-5@20251001, whose @ ends no password.
var modelVersion = regexp.MustCompile(`@(\d+|default|latest)$`)

// endsPassword reports whether entry has an @ that can come before a host.
func endsPassword(entry string, known bool) bool {
	entry = cloudflareID.Replace(entry)
	if known {
		entry = modelVersion.ReplaceAllString(entry, "")
	}
	return strings.Contains(entry, "@")
}

// refuseRest is why a run cannot use g, whose first entry is the nth of the
// setting: the entries after the first are none a run can take. The error
// names the first that has no known provider, else the last, which ends the
// address. It is nil for a group of one.
func (g fallbackGroup) refuseRest(ps []catalog.Provider, n int) *badFallback {
	if len(g) == 1 {
		return nil
	}
	for i, entry := range g[1:] {
		if !knownFallback(ps, entry) {
			_, _, bad := readFallbackEntry(ps, entry, n+1+i, g.address())
			return bad
		}
	}
	return &badFallback{shown: hiddenEntry(n + len(g) - 1), why: "an address is no model; " + wantFallback}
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
type badFallback struct{ shown, why, provider string }

const wantFallback = "want <provider> or <provider>:<model>"

// hiddenEntry is how an error calls the nth entry without showing it.
func hiddenEntry(n int) string {
	return fmt.Sprintf("entry %d (not shown: it looks like part of an address)", n)
}

// readFallbackEntry is parseFallbackEntry before the refusal says where the
// entry was written: in the settings, or in setup's --fallback.
func readFallbackEntry(ps []catalog.Provider, rawEntry string, n int, hide bool) (catalog.Provider, string, *badFallback) {
	provID, model, hasModel := strings.Cut(rawEntry, ":")
	provID = strings.ToLower(strings.TrimSpace(provID))
	model = strings.TrimSpace(model)
	shown := func(v string) string {
		if hide {
			return hiddenEntry(n)
		}
		return strconv.Quote(v)
	}
	if provID == "" || (hasModel && model == "") {
		return catalog.Provider{}, "", &badFallback{shown: shown(rawEntry), why: wantFallback}
	}
	p, ok := catalog.Find(ps, provID)
	if !ok {
		return catalog.Provider{}, "", &badFallback{shown: shown(provID), why: `unknown provider (run "drsh login" to list providers)`}
	}
	if p.Transport != catalog.TransportOpenAI {
		return catalog.Provider{}, "", &badFallback{strconv.Quote(provID),
			fmt.Sprintf("uses the %s transport; model_fallback supports OpenAI-compatible providers only", p.Transport), provID}
	}
	if p.ID == catalog.Custom && tools.AddressLike(model) {
		// The one provider whose address is the user's own, so the one where
		// it is likely to be written here.
		return catalog.Provider{}, "", &badFallback{shown: strconv.Quote(provID),
			why: "takes a model ID, not an address; its address is the one stored with: drsh login --provider custom --base-url <url> --keep-model"}
	}
	if model == "" {
		model = p.DefaultModel
	}
	if model == "" {
		return catalog.Provider{}, "", &badFallback{shown: strconv.Quote(provID),
			why: fmt.Sprintf("has no default model; specify one as %s:<model>", provID)}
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
	key, err := storedFallbackKey(cfg, store, p)
	if err == nil && key == "" {
		err = missingFallbackKey(p, model, address)
	}
	return key, err
}

// storedFallbackKey is the key for p's endpoint: a stored one, else the
// environment's or config.yaml's if that is where it goes. "" when neither is.
func storedFallbackKey(cfg *Config, store *auth.Store, p catalog.Provider) (string, error) {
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
	arg += customBaseFlag(p)
	return fmt.Errorf("config: model_fallback: %s has no stored API key — store one with: echo \"$KEY\" | drsh login --provider %s%s --key-stdin --keep-model — %s",
		p.ID, p.ID, arg, instead)
}

// customBaseFlag is what login needs besides the model for a custom endpoint.
func customBaseFlag(p catalog.Provider) string {
	if p.ID == catalog.Custom {
		return " --base-url <url>"
	}
	return ""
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
