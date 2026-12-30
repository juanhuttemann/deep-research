package agent

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// checkModelFallbacks checks each model_fallback entry as doctor checks the
// primary model, one line per entry. A backup was otherwise first asked
// halfway through a run, when the primary had already failed. primary is the
// model line: while it passes, a broken backup is a warning, as a run starts
// without it, and when it fails, it names the first backup that passed.
func checkModelFallbacks(ctx context.Context, cfg Config, primary *Check) []Check {
	checks := CheckFallbacks(ctx, cfg)
	passed := ""
	for i, fb := range cfg.ModelFallbacks {
		c := &checks[i]
		switch {
		case c.OK:
			if passed == "" {
				passed = fb.Provider + ":" + tools.SafeModel(fb.Model)
			}
		case primary.OK:
			c.OK, c.Warn, c.Down = true, true, true
		}
	}
	if !primary.OK && passed != "" {
		primary.Detail += "; its fallback " + passed + " passed"
	}
	return checks
}

// CheckFallbacks is doctor's check of cfg.ModelFallbacks alone, one line per
// entry in their order: one that fails is not OK, whatever the model does.
// `drsh setup model` runs it on the backups it is about to save.
func CheckFallbacks(ctx context.Context, cfg Config) []Check {
	checks := make([]Check, len(cfg.ModelFallbacks))
	var wg sync.WaitGroup
	for i, fb := range cfg.ModelFallbacks {
		wg.Go(func() { checks[i] = checkModelFallback(ctx, cfg.onFallback(fb), fb, "model_fallback") })
	}
	wg.Wait()
	for i, fb := range cfg.ModelFallbacks {
		// One at a time: two backups on one Ollama would each make it
		// load a model, and could unload the other's before it is read.
		if checks[i].OK {
			addFallbackContext(ctx, cfg.onFallback(fb), &checks[i])
		}
	}
	return checks
}

// onFallback is c with fb as its model. What describes the primary goes: a
// harness's bridge is not where a fallback is called, and its key has another
// source.
func (c Config) onFallback(fb ModelFallback) Config {
	c.Provider, c.OpenAIBaseURL, c.OpenAIAPIKey, c.OpenAIModel = "openai", fb.BaseURL, fb.APIKey, fb.Model
	c.Harness, c.UpstreamEndpoint, c.UpstreamTransport, c.KeySource = "", "", "", ""
	c.ModelFallbacks, c.PhaseModels, c.HarnessCosts = nil, nil, false
	return c
}

// checkModelFallback is one backup's or phase model's line; setting is what
// names it, for the fix.
func checkModelFallback(ctx context.Context, cfg Config, fb ModelFallback, setting string) Check {
	c, err := checkOpenAIModel(ctx, cfg)
	if c.OK && emptyOllama(ctx, cfg) {
		c.OK, c.Missing = false, true
		c.Detail = fb.Model + " is not in Ollama at " + hostname(fb.BaseURL) + ", which has no models"
	}
	c.Name = "fallback"
	// A model can be given as an address, with a password in it.
	c.Detail = fb.Provider + ": " + strings.ReplaceAll(c.Detail, fb.Model, tools.SafeModel(fb.Model))
	if !c.OK {
		c.Fix = modelFallbackFix(c, err, fb, setting)
	}
	return c
}

// emptyOllama reports whether the backup's server is an Ollama with no models,
// as a new one is. Its /models list is then empty, which the model check takes
// for no answer, as other local servers that do run the model give that too;
// Ollama's own list settles it. A cloud model runs without being listed.
func emptyOllama(ctx context.Context, cfg Config) bool {
	if !asksContext(cfg) || ollamaCloud(cfg.OpenAIModel) {
		return false
	}
	installed, ok := ollamaModels(ctx, cfg, "/api/tags")
	return ok && installed != nil && len(installed) == 0
}

// addFallbackContext puts the context a local server runs the backup with on
// the backup's own line: a second context line would not say whose it is.
func addFallbackContext(ctx context.Context, cfg Config, c *Check) {
	if !asksContext(cfg) {
		return
	}
	if served, ok := checkContext(ctx, cfg); ok {
		c.Detail += "; context: " + served.Detail
		c.Warn, c.Fix = served.Warn, served.Fix
	}
}

// modelFallbackFix is the next step for a backup that failed its check.
func modelFallbackFix(c Check, err error, fb ModelFallback, setting string) string {
	if c.Missing {
		return "pull or load the model on that server, or name another in " + setting
	}
	if status, ok := errors.AsType[*statusError](err); ok {
		if status.status == http.StatusUnauthorized || status.status == http.StatusForbidden {
			return newFallbackKey(fb.Provider, fb.BaseURL, fb.Model)
		}
		return "try again later; if it keeps failing, replace " + fb.Provider + " in " + setting
	}
	return "check that " + hostname(fb.BaseURL) + " is running and can be reached from here, or replace " + fb.Provider + " in " + setting
}

// checkPhaseModels checks each model a phase has of its own, one line per
// model with the phases it answers. One that fails is an error, since those
// phases never go to the main model, unless a backup passed, which the run
// then goes on with. before are the lines of the main model and the backups.
func checkPhaseModels(ctx context.Context, cfg Config, before []Check) []Check {
	backup := slices.ContainsFunc(before, func(c Check) bool { return c.Name == "fallback" && c.OK && !c.Down })
	models, phases := cfg.distinctPhaseModels()
	checks := make([]Check, len(models))
	var wg sync.WaitGroup
	for i, m := range models {
		wg.Go(func() {
			checks[i] = checkModelFallback(ctx, cfg.onFallback(m), m, "models."+strings.ReplaceAll(phases[i], ", ", ", models."))
		})
	}
	wg.Wait()
	for i, m := range models {
		c := &checks[i]
		switch {
		case c.OK:
			// One at a time, as for the backups.
			addFallbackContext(ctx, cfg.onFallback(m), c)
		case backup:
			c.OK, c.Warn, c.Down = true, true, true
		}
		c.Name, c.Detail = "phase", phases[i]+": "+c.Detail
	}
	return checks
}
