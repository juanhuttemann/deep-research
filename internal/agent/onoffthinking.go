package agent

import (
	"context"
	"slices"
	"sync"

	"github.com/microsoft/agent-framework-go/message"
)

// onOffThinking is whether the run's model is one an LM Studio can only turn
// thinking on or off for. LM Studio does not refuse such a model a level: it
// takes low as on, so the calls meant to be quick thought in full, and
// effortFallback had no refusal to go by.
type onOffThinking struct {
	// ask is lmStudioOnOff on the run's configuration, nil for an endpoint
	// that is not a local server.
	ask func(context.Context) (onOff, settled bool)

	mu             sync.Mutex
	settled, onOff bool
}

// is asks the server until it has said, or turned out not to be one that
// says: the settings are the model's own, whatever it is loaded with.
func (o *onOffThinking) is(ctx context.Context) bool {
	if o.ask == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.settled {
		return o.onOff
	}
	asking, cancel := context.WithTimeout(ctx, contextAskTimeout)
	defer cancel()
	onOff, settled := o.ask(asking)
	if ctx.Err() == nil {
		o.onOff, o.settled = onOff, settled
	}
	return onOff
}

// lmStudioOnOff reads the model's reasoning settings, which LM Studio lists
// from 0.4.0 on. settled is false only when it does not list the model, which
// can be loaded under that name later.
func lmStudioOnOff(ctx context.Context, cfg Config) (onOff, settled bool) {
	models, ok := lmStudioModels(ctx, cfg)
	if !ok {
		return false, true
	}
	m, ok := lmStudioNamed(models, cfg.OpenAIModel)
	if !ok {
		return false, false
	}
	return m.onOffOnly(), true
}

// lmStudioNamed is the model a request for name goes to: the one loaded under
// that identifier, else the one with that key, loaded or not.
func lmStudioNamed(models []lmStudioModel, name string) (lmStudioModel, bool) {
	i := slices.IndexFunc(models, func(m lmStudioModel) bool {
		return slices.ContainsFunc(m.Instances, func(in lmStudioInstance) bool { return in.ID == name })
	})
	if i < 0 {
		i = slices.IndexFunc(models, func(m lmStudioModel) bool { return m.Key == name })
	}
	if i < 0 {
		return lmStudioModel{}, false
	}
	return models[i], true
}

// onOffOnly reports whether on and off are all the settings the model has.
// One that lists on alone cannot be turned off.
func (m lmStudioModel) onOffOnly() bool {
	options := m.Capabilities.Reasoning.Options
	return slices.Contains(options, "on") && slices.Contains(options, "off") &&
		!slices.ContainsFunc(options, func(o string) bool { return o != "on" && o != "off" })
}

// sentEffort is the level a call at effort is sent. For a model that can only
// turn thinking on or off, the levels below medium are none, the API's word
// for off. The rest go as they are: LM Studio takes them as on.
//
// A call that shows the model an image keeps its level: with thinking off
// some models misread the image check, and the run stops.
func (a *impl) sentEffort(ctx context.Context, effort string) string {
	if effort != "low" && effort != "minimal" {
		return effort
	}
	if _, image := ctx.Value(visionInputKey{}).(*message.DataContent); image || !a.onOffOf(ctx) {
		return effort
	}
	return "none"
}

// phaseEffort is effortLabel for a phase's call, which sentEffort may send at
// another level.
func (a *impl) phaseEffort(ctx context.Context, effort string) string {
	sent := a.sentEffort(ctx, effort)
	if c := a.phaseChain(ctx); c != nil && sent == effort {
		return effortText(c.targets[0].freePool != nil, effort)
	}
	if sent == effort || a.refused.has(sent) {
		return a.effortLabel(sent)
	}
	return "effort " + effort + ", sent as " + sent + ": this model's thinking is only on or off"
}
