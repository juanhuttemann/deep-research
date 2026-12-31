package config

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/viper"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
)

// The bounds of fact_check_max_calls. The least keeps one call for the
// claims, the contradiction sweep and one for the conclusions; the most is
// what the check makes with none set (ui.MaxCheckCalls).
const (
	MinFactCheckCalls = 3
	MaxFactCheckCalls = 8
)

const wantFactCheckCalls = "want 0 for the default, or 3 to 8"

func factCheckMaxCalls(v *viper.Viper) (int, error) {
	raw := strings.TrimSpace(v.GetString("fact_check_max_calls"))
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n != 0 && (n < MinFactCheckCalls || n > MaxFactCheckCalls) {
		return 0, rejectedKey("fact_check_max_calls", strconv.Quote(raw), wantFactCheckCalls)
	}
	return n, nil
}

// phaseVar is a phase model's documented variable. The one every key has,
// DEEP_RESEARCH_MODELS_<PHASE>, is read after it.
func phaseVar(phase string) string { return EnvPrefix + "_MODEL_" + strings.ToUpper(phase) }

// phaseSetting is models.<phase> as written.
type phaseSetting struct{ phase, raw string }

// loadPhaseModels reads models.<phase>. A phase it does not know is refused,
// in config.yaml and the environment alike: a misspelt fact_check would leave
// the main model checking its own claims, and nothing would say so.
func loadPhaseModels(v *viper.Viper) ([]phaseSetting, error) {
	const want = "want a model per phase (models.fact_check: <provider>:<model>, or DEEP_RESEARCH_MODEL_FACT_CHECK)"
	switch root := v.Get("models").(type) {
	case nil, map[string]any:
	case string:
		if root != "" {
			return nil, rejectedValue{fmt.Errorf("models %q: %s", safeText(root), want), "models: " + want}
		}
	default:
		return nil, rejectedValue{fmt.Errorf("models: %s", want), "models: " + want}
	}
	noPhase := "no such phase (want " + strings.Join(agent.ModelPhases, ", ") + ")"
	for k := range v.GetStringMap("models") {
		if !slices.Contains(agent.ModelPhases, k) {
			return nil, rejectedValue{fmt.Errorf("models.%s: %s", safeText(k), noPhase), "models: " + noPhase}
		}
	}
	if name := strayPhaseVar(os.Environ()); name != "" {
		return nil, fmt.Errorf("%s: %s", name, noPhase)
	}
	var out []phaseSetting
	for _, phase := range agent.ModelPhases {
		raw := strings.TrimSpace(os.Getenv(phaseVar(phase)))
		if raw == "" {
			switch val := v.Get("models." + phase).(type) {
			case nil:
			case string:
				raw = strings.TrimSpace(val)
			default:
				return nil, rejectedPhase(phase, "", wantOneModel)
			}
		}
		if raw != "" {
			out = append(out, phaseSetting{phase, raw})
		}
	}
	return out, nil
}

// strayPhaseVar is a variable set for a phase there is none of.
func strayPhaseVar(env []string) string {
	others := []string{"FALLBACK", "PRICING", "CALL_TIMEOUT", "CALL_RETRIES"}
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		phase, ok := strings.CutPrefix(name, EnvPrefix+"_MODELS_")
		if !ok {
			phase, ok = strings.CutPrefix(name, EnvPrefix+"_MODEL_")
			ok = ok && !slices.Contains(others, phase)
		}
		if ok && strings.TrimSpace(value) != "" && !slices.Contains(agent.ModelPhases, strings.ToLower(phase)) {
			return name
		}
	}
	return ""
}

const wantOneModel = "want one model, as <provider> or <provider>:<model>"

// rejectedPhase refuses phase's model, shown as given, "" for not at all.
func rejectedPhase(phase, shown, why string) error {
	why = fmt.Sprintf("%s (models.%s in config.yaml, or %s)", why, phase, phaseVar(phase))
	key := "config: models." + phase
	if shown != "" {
		return rejectedValue{fmt.Errorf("%s %s: %s", key, shown, why), key + ": " + why}
	}
	return rejectedValue{fmt.Errorf("%s: %s", key, why), key + ": " + why}
}

// applyPhaseModels resolves the models.<phase> settings as model_fallback's
// entries are: each to a catalog provider's address and the key stored for it.
func applyPhaseModels(cfg *Config, store *auth.Store, keys storedKeys) error {
	cfg.PhaseModels = nil
	if len(cfg.phaseSettings) == 0 {
		return nil
	}
	if cfg.Provider != "openai" {
		return rejectedPhase(cfg.phaseSettings[0].phase, "",
			"models.<phase> supports OpenAI-compatible providers only; unset it when using provider: claude")
	}
	ps := cfg.backupProviders()
	for _, s := range cfg.phaseSettings {
		p, model, err := parsePhaseModel(ps, s)
		if err != nil {
			return err
		}
		pm := agent.PhaseModel{Phase: s.phase, Main: cfg.isPrimary(p, model),
			ModelFallback: agent.ModelFallback{Provider: p.ID, BaseURL: p.BaseURL, Model: model}}
		if !pm.Main && (keys == modelKey || keys == allKeys) {
			if pm.APIKey, err = storedFallbackKey(cfg, store, p); err != nil {
				return err
			}
			if pm.APIKey == "" {
				return missingPhaseKey(s.phase, p, model)
			}
			pm.Pricing = PriceOf(cfg.ModelPricing, ps, p.BaseURL, model, pm.APIKey)
		}
		cfg.PhaseModels = append(cfg.PhaseModels, pm)
	}
	return nil
}

func parsePhaseModel(ps []catalog.Provider, s phaseSetting) (catalog.Provider, string, error) {
	g := fallbackGroup{s.raw}
	switch {
	case g.address():
		return catalog.Provider{}, "", rejectedPhase(s.phase, "", "an address is no model; "+wantOneModel)
	case strings.Contains(s.raw, ","):
		return catalog.Provider{}, "", rejectedPhase(s.phase, "", "it takes no list; "+wantOneModel)
	}
	p, model, bad := readFallbackEntry(ps, s.raw, 1, g.hidesFirst())
	if bad == nil {
		return p, model, nil
	}
	why := bad.why
	if p, ok := catalog.Find(ps, bad.provider); ok && p.Transport != catalog.TransportOpenAI {
		why = "it is no OpenAI-compatible provider, and models.<phase> supports no other"
	}
	return catalog.Provider{}, "", rejectedPhase(s.phase, bad.shown, why+"; "+wantOneModel)
}

func missingPhaseKey(phase string, p catalog.Provider, model string) error {
	return fmt.Errorf("config: models.%s: %s has no stored API key — store one with: echo \"$KEY\" | drsh login --provider %s --model %s%s --key-stdin --keep-model — or unset models.%s",
		phase, p.ID, p.ID, model, customBaseFlag(p), phase)
}

// phaseModelName is phase's model as provider:model, "" for the main model.
func (c Config) phaseModelName(phase string) string {
	i := slices.IndexFunc(c.PhaseModels, func(pm agent.PhaseModel) bool { return pm.Phase == phase })
	if i < 0 {
		return ""
	}
	return safeFallbackNames([]string{c.PhaseModels[i].Provider + ":" + c.PhaseModels[i].Model})[0]
}

// samePhaseModel reports whether a and b name one model for phase.
func samePhaseModel(phase string) func(Config, string, string) bool {
	return func(c Config, a, b string) bool {
		name := func(raw string) string {
			p, model, err := parsePhaseModel(c.backupProviders(), phaseSetting{phase, raw})
			if err != nil {
				return raw
			}
			return p.ID + ":" + strings.ToLower(model)
		}
		return name(strings.TrimSpace(a)) == name(strings.TrimSpace(b))
	}
}

// PhaseModelKey is the key of a phase's model.
type PhaseModelKey struct {
	Phase string `json:"phase"`
	Model string `json:"model"`
	KeyOrigin
}

func (c Config) phaseModelKeys(store *auth.Store, main KeyOrigin) []PhaseModelKey {
	var out []PhaseModelKey
	for _, pm := range c.PhaseModels {
		origin := main
		if !pm.Main {
			origin = c.keyOriginAt(store, pm.BaseURL, pm.Provider, "openai", "openai_api_key")
		}
		out = append(out, PhaseModelKey{Phase: pm.Phase, Model: c.phaseModelName(pm.Phase), KeyOrigin: origin})
	}
	return out
}
