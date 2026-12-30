package agent

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// The phases that can have a model of their own (models.<phase>). Vision and
// chat are not among them: the image check certifies the main model alone,
// and a conversation about a finished run is no part of it.
const (
	PhasePlan      = "plan"
	PhaseClarify   = "clarify"
	PhaseSearch    = "search"
	PhaseFollowUp  = "follow_up"
	PhaseAnalyze   = "analyze"
	PhaseFactCheck = "fact_check"
	PhaseSummarize = "summarize"
	PhaseAnswer    = "answer"
	// PhaseRecheck is the second opinion on what the fact-check found
	// contradicted or disputed. A run makes that call only with a model set.
	PhaseRecheck = "recheck"
)

// ModelPhases are the phases above, in the order a run reaches them.
var ModelPhases = []string{PhasePlan, PhaseClarify, PhaseSearch, PhaseFollowUp, PhaseAnalyze,
	PhaseFactCheck, PhaseRecheck, PhaseSummarize, PhaseAnswer}

// PhaseModel is the model of one phase.
type PhaseModel struct {
	Phase string
	// Main is set when it names the main model: the phase is then called as
	// it is with none set, by the main model's key and backups.
	Main bool
	ModelFallback
}

// name is the model as the run's lines and record show it.
func (t modelTarget) name(main string) string {
	if t.primary || t.provider == "" {
		return main
	}
	return t.provider + ":" + tools.SafeModel(t.model)
}

type phaseKey struct{}

// withPhase marks ctx's calls as phase's. A phase set already stays: the
// Driver marks a recheck, which is a FactCheck call to the agent.
func withPhase(ctx context.Context, phase string) context.Context {
	if ctx.Value(phaseKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, phaseKey{}, phase)
}

// AsRecheck has a FactCheck call under ctx go to the recheck's model.
func AsRecheck(ctx context.Context) context.Context { return withPhase(ctx, PhaseRecheck) }

// localModel is what a run asks a phase model's own server, as impl.context
// and impl.onOff do the main model's.
type localModel struct {
	context contextCap
	onOff   onOffThinking
}

func newLocalModel(cfg Config) *localModel {
	if !asksContext(cfg) {
		return nil
	}
	m := &localModel{}
	m.context.ask = func(ctx context.Context) (int, bool) { return runningContext(ctx, cfg) }
	m.onOff.ask = func(ctx context.Context) (bool, bool) { return lmStudioOnOff(ctx, cfg) }
	return m
}

// connectPhases gives each phase with a model of its own a chain that starts
// at that model and goes on to the model_fallback entries. The main model is
// in none: a checker set to be independent of the writer would stop being so
// without a word.
func (a *impl) connectPhases(cfg Config, client *http.Client) {
	for _, pm := range cfg.PhaseModels {
		a.rechecks = a.rechecks || pm.Phase == PhaseRecheck
		a.recordModels = true
		if pm.Main {
			continue
		}
		first, ok := newFallbackTarget(pm.ModelFallback, client)
		if !ok {
			continue
		}
		first.phase, first.local = pm.Phase, newLocalModel(cfg.onFallback(pm.ModelFallback))
		chain := newTargetChain(append([]modelTarget{first}, fallbackTargets(cfg.ModelFallbacks, client, first)...))
		if a.phaseChains == nil {
			a.phaseChains = map[string]*modelFallbackChain{}
		}
		a.phaseChains[pm.Phase] = chain
	}
	a.phaseSpend = phaseSpendOf(cfg.PhaseModels)
}

// chainFor is the models a call of ctx tries, nil for the main model alone.
// Vision probes and image verdicts stay on the main model, so that no other
// one certifies its vision cache or answers unverified.
func (a *impl) chainFor(ctx context.Context) *modelFallbackChain {
	if ctx.Value(visionInputKey{}) != nil {
		return nil
	}
	if c := a.phaseChain(ctx); c != nil {
		return c
	}
	return a.modelChain
}

func (a *impl) phaseChain(ctx context.Context) *modelFallbackChain {
	phase, _ := ctx.Value(phaseKey{}).(string)
	return a.phaseChains[phase]
}

// phaseModel names the model a phase's call asks first: a backup while the
// phase's own rests after a failure, as no line then says the call moved. The
// main model's backups are named only on a run with phase models, whose stages
// record them.
func (a *impl) phaseModel(ctx context.Context) string {
	c := a.phaseChain(ctx)
	if c == nil && a.recordModels {
		c = a.modelChain
	}
	if c == nil {
		return a.model
	}
	_, t := c.pickForAttempt(nil, -1)
	return t.name(a.model)
}

// onOffOf is whether the model of ctx's phase only turns thinking on or off.
func (a *impl) onOffOf(ctx context.Context) bool {
	c := a.phaseChain(ctx)
	if c == nil {
		return a.onOff.is(ctx)
	}
	return c.targets[0].local != nil && c.targets[0].local.onOff.is(ctx)
}

// contextOf is how ctx's attempt asks its server for the model's context, nil
// for a model_fallback one, which is not asked.
func (a *impl) contextOf(ctx context.Context) *contextCap {
	ma := modelAttemptOf(ctx)
	switch {
	case ma == nil || ma.target.primary:
		return &a.context
	case ma.target.local != nil:
		return &ma.target.local.context
	}
	return nil
}

// restTarget rests t in every chain that has it: a backup that failed for one
// phase is not asked again by the next.
func (a *impl) restTarget(chain *modelFallbackChain, index int) {
	t := chain.target(index)
	for _, c := range a.allChains() {
		if c != chain {
			c.restSame(t)
		}
	}
}

func (a *impl) allChains() []*modelFallbackChain {
	var out []*modelFallbackChain
	if a.modelChain != nil {
		out = append(out, a.modelChain)
	}
	for _, c := range a.phaseChains {
		out = append(out, c)
	}
	return out
}

// Rechecks is whether models.recheck is set: the Driver then has the claims
// found contradicted or disputed judged again.
func (a *impl) Rechecks() bool { return a.rechecks }

// answeredBy is the model that answered ctx's attempt, for its stage's
// record: "" on a run with no phase models, whose record names one model.
func (a *impl) answeredBy(ctx context.Context) string {
	if !a.recordModels {
		return ""
	}
	if ma := modelAttemptOf(ctx); ma != nil {
		return ma.target.name(a.model)
	}
	return a.model
}

// phaseLimitKey names a phase model's limit, "" for a target without one.
func (t modelTarget) phaseLimitKey() string {
	if t.phase == "" {
		return ""
	}
	return limit.Key("model", limit.Endpoint(t.baseURL), t.model)
}

// throttlePhases opens a limiter for each phase model: another provider's 429
// says nothing of the main model's room, and counted by neither it had the
// call asked again at once, up to eight times.
func (a *impl) throttlePhases(t Throttling) {
	for _, phase := range ModelPhases {
		c := a.phaseChains[phase]
		if c == nil {
			continue
		}
		target := c.targets[0]
		key := target.phaseLimitKey()
		if key == a.modelKey() || a.limits.phases[key] != nil {
			continue
		}
		notify := func(ch limit.Change) {
			th := throttleOf(ch)
			th.Model = target.name(a.model)
			a.throttled(th)
		}
		if a.limits.phases == nil {
			a.limits.phases = map[string]*limit.Remembered{}
		}
		a.limits.phases[key] = limit.Open(t.Store, key, t.ModelTop,
			limit.Options{Name: "model", Ceiling: t.ModelCeiling, OnChange: notify}, notify)
	}
}

// limiterFor is the limit ctx's attempt waits for: its phase model's own, or
// the main model's.
func (a *impl) limiterFor(ctx context.Context) *limit.Remembered {
	if l := a.phaseLimiter(ctx); l != nil {
		return l
	}
	return a.limits.model
}

func (a *impl) phaseLimiter(ctx context.Context) *limit.Remembered {
	if ma := modelAttemptOf(ctx); ma != nil {
		return a.limits.phases[ma.target.phaseLimitKey()]
	}
	return nil
}

// phaseSpend is what a dollar cap can count of the phase models' calls.
type phaseSpend struct {
	// unpriced names the providers whose calls have no known price.
	unpriced string
	// priced is whether some phase model has a price, and reported whether
	// one's calls are priced by OpenCode Go's own billing fields.
	priced, reported bool
}

func phaseSpendOf(models []PhaseModel) phaseSpend {
	var s phaseSpend
	var targets []modelTarget
	for _, pm := range models {
		if pm.Main {
			continue
		}
		s.priced = s.priced || pm.Pricing.Known()
		s.reported = s.reported || openCodeGo(pm.BaseURL)
		targets = append(targets, modelTarget{provider: pm.Provider, baseURL: pm.BaseURL, pricing: pm.Pricing})
	}
	s.unpriced = unpricedBackups(targets)
	return s
}

// distinctPhaseModels are the phase models other than the main one, each once
// with the phases it answers.
func (c Config) distinctPhaseModels() (models []ModelFallback, phases []string) {
	for _, pm := range c.PhaseModels {
		if pm.Main {
			continue
		}
		i := slices.IndexFunc(models, func(m ModelFallback) bool { return m.sameModel(pm.ModelFallback) })
		if i < 0 {
			models, phases = append(models, pm.ModelFallback), append(phases, pm.Phase)
			continue
		}
		phases[i] += ", " + pm.Phase
	}
	return models, phases
}

// mainPhases ends doctor's line of the main model with the phases set to it:
// checked there already, they get no line of their own, and naming it is what
// turns the recheck on.
func (c Config) mainPhases() string {
	var phases []string
	for _, pm := range c.PhaseModels {
		if pm.Main {
			phases = append(phases, pm.Phase)
		}
	}
	if len(phases) == 0 {
		return ""
	}
	return "; also set for " + strings.Join(phases, ", ")
}

func (m ModelFallback) sameModel(o ModelFallback) bool {
	return strings.TrimRight(m.BaseURL, "/") == strings.TrimRight(o.BaseURL, "/") && strings.EqualFold(m.Model, o.Model)
}

// ownModel ends a line that names no model on a run with one for every phase:
// with phase models it says which is asked, the main one too.
func (a *impl) ownModel(ctx context.Context) string {
	if !a.recordModels {
		return ""
	}
	return " with " + a.phaseModel(ctx)
}
