package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
)

// ModelFallbackDraft is a model_fallback setting that was checked and is ready
// to be saved.
type ModelFallbackDraft struct {
	File PendingFile
	// Primary is the model runs use now, and Names the backups after it, as
	// provider:model. No Names is no backup.
	Primary string
	Names   []string
	// Overrides is the variable that hides the setting from a run, if any.
	Overrides []Override
}

// DraftModelFallback checks raw, a comma-separated list or "off", as the
// model_fallback of config.yaml. It reads which keys are stored without running
// a key's command, and asks nothing of the network. The setting it replaces
// may be one no run accepts.
func DraftModelFallback(raw string) (ModelFallbackDraft, error) {
	d, err := draftModelFallback(raw, NewPrimary{})
	if err == nil && len(d.Names) == 0 && !isFallbackOff(raw) {
		return ModelFallbackDraft{}, fmt.Errorf("--fallback names no model besides %s, which runs use now (off for none)", d.Primary)
	}
	return d, err
}

// draftModelFallback is DraftModelFallback behind p. Names is empty too when
// raw names p alone.
func draftModelFallback(raw string, p NewPrimary) (ModelFallbackDraft, error) {
	dir, err := AuthDir()
	if err != nil {
		return ModelFallbackDraft{}, err
	}
	off := isFallbackOff(raw)
	cfg, err := load(noFallbacks)
	// Turning backups off asks nothing of the other settings.
	if err != nil && !off {
		return ModelFallbackDraft{}, fmt.Errorf("the configuration does not load: %w", err)
	}
	cfg = p.on(cfg)
	value := "off"
	if !off {
		value = parseModelFallbackRaw(raw)
		if err := cfg.checkModelFallback(value, p); err != nil {
			return ModelFallbackDraft{}, err
		}
	}
	d := ModelFallbackDraft{Primary: safeText(cfg.OpenAIModel), Overrides: cfg.modelFallbackOverrides(value)}
	if !off {
		d.Names = safeFallbackNames(resolvedFallbackNames(cfg, value))
	}
	d.File, err = settingsFile(dir, [][2]string{{"model_fallback", value}}, true)
	return d, err
}

// checkModelFallback refuses a list a run on c would refuse, or one with a
// backup that has no key, naming the --fallback flag it came from.
// The keys are the ones there will be once primary is saved.
func (c Config) checkModelFallback(list string, primary NewPrimary) error {
	const name = "name a provider whose key is stored; drsh login --keep-model stores one"
	if list == "" {
		return errors.New("--fallback names no provider (off for none): " + name)
	}
	if c.Provider != "openai" {
		return fmt.Errorf("--fallback: runs use provider: %s, and model_fallback backs up OpenAI-compatible providers only", c.Provider)
	}
	store, _, err := loadLogin()
	if err != nil {
		return err
	}
	store = primary.keys(store)
	ps := c.backupProviders()
	n := 0 // the entries before g
	for _, g := range groupFallbacks(ps, list) {
		p, _, bad := readFallbackEntry(ps, g[0], n+1, g.hidesFirst())
		if bad == nil {
			bad = g.refuseRest(ps, n+1)
		}
		if bad != nil {
			return fmt.Errorf("--fallback %s: %s; %s", bad.shown, bad.why, name)
		}
		if g.address() {
			return fmt.Errorf("--fallback: the model given for %s is an address, not a model ID (want %s:<model>)", p.ID, p.ID)
		}
		if err := c.fallbackKeyStored(store, p, g[0]); err != nil {
			return err
		}
		n += len(g)
	}
	return nil
}

// fallbackKeyStored refuses entry, a backup on p, when fallbackAPIKey would
// find no key for it.
func (c Config) fallbackKeyStored(store *auth.Store, p catalog.Provider, entry string) error {
	if p.ID == catalog.Ollama || c.keyOriginAt(store, p.BaseURL, p.ID, "openai", "openai_api_key").Source != KeyNone {
		return nil
	}
	arg := ""
	if _, model, ok := strings.Cut(entry, ":"); ok {
		arg = " --model " + strings.TrimSpace(model)
	}
	arg += customBaseFlag(p)
	return fmt.Errorf("--fallback %s has no stored API key; store one first: echo \"$KEY\" | drsh login --provider %s%s --key-stdin --keep-model", p.ID, p.ID, arg)
}

// modelFallbackOverrides is the variable that will hide value once it is saved
// as model_fallback, unless a run on c does the same with either.
func (c Config) modelFallbackOverrides(value string) []Override {
	name, v, ok := takenVariable(os.Getenv, false, "model_fallback")
	if !ok || sameModelFallbacks(c, v, value) {
		return nil
	}
	return []Override{{Setting: "model_fallback", Var: name, Value: safeModelFallback(v), Source: envSource(name)}}
}
