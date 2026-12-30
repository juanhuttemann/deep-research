package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

const (
	// modelAccountRest rests a provider for the rest of a run when its daily
	// cap, credentials, billing, or model name fail.
	modelAccountRest = 24 * time.Hour
	// modelMediumRest rests a provider after connectivity failures, repetition
	// loops, stream ceilings, or output-limit cut-offs.
	modelMediumRest = 15 * time.Minute
	// modelShortRest rests a provider briefly after transient rate limits,
	// server errors, timeouts, or mid-stream failures.
	modelShortRest = 2 * time.Minute
)

// ModelFallback is one backup OpenAI-compatible provider and model tried when
// the primary provider fails (model_fallback).
type ModelFallback struct {
	Provider string
	BaseURL  string
	APIKey   string
	Model    string
	Pricing  Pricing
}

type modelTarget struct {
	provider string
	baseURL  string
	apiKey   string
	model    string
	pricing  Pricing
	primary  bool
	// phase is the phase whose own model this is (models.<phase>), "" for
	// the main model and the model_fallback entries; local is set for one on
	// a local server.
	phase     string
	local     *localModel
	freePool  *freePool
	restUntil time.Time
}

func (t modelTarget) label() string {
	if t.provider != "" {
		return t.provider
	}
	return cmp.Or(hostname(t.baseURL), "primary")
}

// modelFallbackChain tracks the primary OpenAI-compatible provider and its
// configured fallbacks, resting failed targets so later calls go straight to
// a working provider.
type modelFallbackChain struct {
	mu      sync.Mutex
	now     func() time.Time
	targets []modelTarget
	// unpriced is unpricedBackups of the targets, read before every attempt
	// while other calls rest theirs: prices do not change during a run.
	unpriced string
}

type modelAttemptKey struct{}

// customProvider is catalog.Custom, which this package does not import.
const customProvider = "custom"

// modelAttempt records which target handled an attempt so middleware routes
// the HTTP request there and callWith rests the right target on failure.
type modelAttempt struct {
	index  int
	target modelTarget
}

func withModelAttempt(ctx context.Context, ma *modelAttempt) context.Context {
	return context.WithValue(ctx, modelAttemptKey{}, ma)
}

func modelAttemptOf(ctx context.Context) *modelAttempt {
	ma, _ := ctx.Value(modelAttemptKey{}).(*modelAttempt)
	return ma
}

func onFallbackTarget(ctx context.Context) bool {
	ma := modelAttemptOf(ctx)
	return ma != nil && !ma.target.primary
}

func newModelFallbackChain(primary modelTarget, fallbacks []ModelFallback, client *http.Client) *modelFallbackChain {
	targets := make([]modelTarget, 0, 1+len(fallbacks))
	primary.baseURL = strings.TrimRight(strings.TrimSpace(primary.baseURL), "/")
	primary.primary = true
	targets = append(targets, primary)
	targets = append(targets, fallbackTargets(fallbacks, client, primary)...)
	if len(targets) < 2 {
		return nil
	}
	return newTargetChain(targets)
}

func newTargetChain(targets []modelTarget) *modelFallbackChain {
	return &modelFallbackChain{now: time.Now, targets: targets, unpriced: unpricedBackups(targets[1:])}
}

// fallbackTargets are the backups behind first, without first itself.
func fallbackTargets(fallbacks []ModelFallback, client *http.Client, first modelTarget) []modelTarget {
	var out []modelTarget
	for _, fb := range fallbacks {
		if t, ok := newFallbackTarget(fb, client); ok && (first.primary || !t.same(first)) {
			out = append(out, t)
		}
	}
	return out
}

func newFallbackTarget(fb ModelFallback, client *http.Client) (modelTarget, bool) {
	t := modelTarget{
		provider: strings.TrimSpace(fb.Provider),
		baseURL:  strings.TrimRight(strings.TrimSpace(fb.BaseURL), "/"),
		apiKey:   strings.TrimSpace(fb.APIKey),
		model:    strings.TrimSpace(fb.Model),
		pricing:  fb.Pricing,
	}
	if t.baseURL == "" || t.apiKey == "" || t.model == "" {
		return modelTarget{}, false
	}
	if isOpenRouterFree(t.model, t.baseURL) {
		t.freePool = newFreePool(t.baseURL, t.apiKey, client)
	}
	return t, true
}

// same reports whether t and o are one model on one endpoint.
func (t modelTarget) same(o modelTarget) bool {
	return t.baseURL == o.baseURL && strings.EqualFold(t.model, o.model)
}

func (c *modelFallbackChain) target(index int) modelTarget {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.targets[index]
}

// restSame rests c's own entry for t's model as long as t rests.
func (c *modelFallbackChain) restSame(t modelTarget) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.targets {
		if c.targets[i].same(t) && t.restUntil.After(c.targets[i].restUntil) {
			c.targets[i].restUntil = t.restUntil
		}
	}
}

// pick returns the highest-priority target not in tried whose rest has
// expired. If every untried target is resting, ok is false.
func (c *modelFallbackChain) pick(tried map[int]bool) (int, modelTarget, bool) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, t := range c.targets {
		if tried[i] || now.Before(t.restUntil) {
			continue
		}
		return i, t, true
	}
	return 0, modelTarget{}, false
}

// pickForAttempt chooses the target for the next attempt of a call: an untried
// non-resting target first, else the untried target whose rest expires soonest;
// once every target has been tried for this call, it stays on lastIndex so
// ordinary retries do not bounce back to a daily-capped primary.
func (c *modelFallbackChain) pickForAttempt(tried map[int]bool, lastIndex int) (int, modelTarget) {
	if i, t, ok := c.pick(tried); ok {
		return i, t
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	best := -1
	for i, t := range c.targets {
		if tried[i] {
			continue
		}
		if best < 0 || t.restUntil.Before(c.targets[best].restUntil) {
			best = i
		}
	}
	if best >= 0 {
		return best, c.targets[best]
	}
	if lastIndex >= 0 && lastIndex < len(c.targets) {
		return lastIndex, c.targets[lastIndex]
	}
	return 0, c.targets[0]
}

// hasOtherReady reports whether another target besides exclude is not resting.
func (c *modelFallbackChain) hasOtherReady(exclude int) bool {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, t := range c.targets {
		if i != exclude && !now.Before(t.restUntil) {
			return true
		}
	}
	return false
}

// rest extends index's rest until at least now+d without shortening a longer
// existing rest (e.g. a concurrent 2m failure cannot shorten a 24h daily cap).
func (c *modelFallbackChain) rest(index int, d time.Duration) {
	if d <= 0 {
		return
	}
	until := c.now().Add(d)
	c.mu.Lock()
	if index >= 0 && index < len(c.targets) && until.After(c.targets[index].restUntil) {
		c.targets[index].restUntil = until
	}
	c.mu.Unlock()
}

// unpricedBackups names, each once and joined by ", ", the providers of the
// backups whose calls have no known price. OpenCode Go reports its own
// charges. A backup is named by provider, never by model, which can be an
// address pasted with a password in it.
func unpricedBackups(backups []modelTarget) string {
	var names []string
	for _, t := range backups {
		if t.pricing.Known() || openCodeGo(t.baseURL) || slices.Contains(names, t.label()) {
			continue
		}
		names = append(names, t.label())
	}
	return strings.Join(names, ", ")
}

func (c *modelFallbackChain) hasReportedFallback() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.targets[1:] {
		if openCodeGo(t.baseURL) {
			return true
		}
	}
	return false
}

func (a *impl) singleModel() bool {
	return a.freePool == nil && a.modelChain == nil && a.phaseChains == nil
}

func (a *impl) activeFreePool(ctx context.Context) *freePool {
	if ma := modelAttemptOf(ctx); ma != nil {
		return ma.target.freePool
	}
	return a.freePool
}

func (a *impl) activeBaseURL(ctx context.Context) string {
	if ma := modelAttemptOf(ctx); ma != nil && ma.target.baseURL != "" {
		return ma.target.baseURL
	}
	return a.baseURL
}

func (a *impl) activeEndpointModel(ctx context.Context) (baseURL, model string) {
	if ma := modelAttemptOf(ctx); ma != nil {
		return cmp.Or(ma.target.baseURL, a.baseURL), cmp.Or(ma.target.model, a.model)
	}
	return a.baseURL, a.model
}

// onPrimary is whether ctx's attempt goes to the configured model, not to a
// model_fallback one.
func onPrimary(ctx context.Context) bool {
	ma := modelAttemptOf(ctx)
	return ma == nil || ma.target.primary
}

func (a *impl) activePricing(ctx context.Context, viaAPI bool) Pricing {
	if !onPrimary(ctx) {
		return modelAttemptOf(ctx).target.pricing
	}
	return a.pricingFor(viaAPI)
}

// role is what an error calls a target other than the main model.
func (t modelTarget) role() string {
	if t.phase != "" {
		return "models." + t.phase + " provider"
	}
	return "fallback provider"
}

func rejectedFallbackKey(t modelTarget, reason string) error {
	reason = strings.TrimSuffix(strings.TrimSpace(reason), ".")
	if reason != "" && t.apiKey != "" && strings.Contains(reason, t.apiKey) {
		reason = ""
	}
	if reason != "" {
		reason = " (" + reason + ")"
	}
	return keyRejected(fmt.Sprintf("%s %s rejected the API key%s — %s", t.role(), t.provider, reason, newFallbackKey(t.provider, t.baseURL, t.model)))
}

// newFallbackKey is how to replace a fallback provider's key. The key goes in
// on stdin: login --provider asks for none and ignores --new-key, so without
// it the rejected key would be used again. A custom endpoint's address is the
// user's own, and login takes none without it.
func newFallbackKey(provider, baseURL, model string) string {
	if provider == customProvider {
		provider += " --base-url " + tools.SafeAddress(baseURL)
	}
	return fmt.Sprintf(`replace it with: echo "$KEY" | drsh login --provider %s --model %s --key-stdin --keep-model`,
		provider, tools.SafeModel(model))
}

// modelFallbackMiddleware rewrites the model field of chat completion requests
// bound to a non-primary fallback target; fallbackTransport swaps the target
// URL and credentials after openai-go's requestconfig origin check.
func (a *impl) modelFallbackMiddleware(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	ma := modelAttemptOf(req.Context())
	if ma == nil || ma.target.primary || req.Body == nil || req.Method != http.MethodPost ||
		!strings.HasSuffix(req.URL.Path, "/chat/completions") {
		return next(req)
	}
	orig, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	return next(withBody(req, replaceModelField(orig, ma.target.model)))
}

// fallbackTransport routes chat completion requests bound to a non-primary
// fallback target to that target's endpoint with its own API key and a strict
// header allowlist, so primary custom headers, cookies, org/project headers,
// and query parameters never cross providers.
type fallbackTransport struct {
	base http.RoundTripper
}

var fallbackAllowedHeaders = []string{"Content-Type", "Accept", "User-Agent"}

func (t *fallbackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ma := modelAttemptOf(req.Context())
	if ma == nil || ma.target.primary || req.Method != http.MethodPost ||
		!strings.HasSuffix(req.URL.Path, "/chat/completions") {
		return t.base.RoundTrip(req)
	}
	u, err := url.Parse(ma.target.baseURL + "/chat/completions")
	if err != nil {
		return nil, err
	}
	r := req.Clone(req.Context())
	r.URL = u
	r.Host = u.Host
	r.Header = make(http.Header, len(fallbackAllowedHeaders)+1)
	for _, k := range fallbackAllowedHeaders {
		if vals := req.Header.Values(k); len(vals) > 0 {
			r.Header[k] = append([]string(nil), vals...)
		}
	}
	r.Header.Set("Authorization", "Bearer "+ma.target.apiKey)
	resp, err := t.base.RoundTrip(r)
	if err == nil {
		redactModel(resp, ma.target.model)
	}
	return resp, err
}

func replaceModelField(orig []byte, model string) []byte {
	var payload map[string]json.RawMessage
	if json.Unmarshal(orig, &payload) != nil {
		return orig
	}
	if mb, err := json.Marshal(model); err == nil {
		payload["model"] = mb
	}
	return remarshal(payload, orig)
}

// modelFailoverRest reports how long to rest a provider target after err, or 0
// when err should not trigger a fallback switch (user cancel, budget cap, or
// content-filter decline).
func modelFailoverRest(ctx context.Context, err error) time.Duration {
	if ctx.Err() != nil || err == nil || errors.Is(err, ErrBudgetExceeded) || errors.Is(err, errDeclined) {
		return 0
	}
	if strings.Contains(err.Error(), dailyLimitMarker) {
		return modelAccountRest
	}
	if status, _ := apiResponse(err); status > 0 {
		return modelStatusRest(status)
	}
	return modelTransportRest(err)
}

func modelStatusRest(status int) time.Duration {
	switch status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusNotFound:
		return modelAccountRest
	case http.StatusTooManyRequests, http.StatusRequestTimeout,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return modelShortRest
	}
	return 0
}

func modelTransportRest(err error) time.Duration {
	if unreachable(err) || errors.Is(err, errLooping) || errors.Is(err, errStillStreaming) || errors.Is(err, errCutOff) {
		return modelMediumRest
	}
	if errors.Is(err, errSilent) || errors.Is(err, context.DeadlineExceeded) {
		return modelShortRest
	}
	if _, ok := errors.AsType[*unanswered](err); ok {
		return modelShortRest
	}
	if _, ok := errors.AsType[*ssestream.StreamError](err); ok {
		return modelShortRest
	}
	return 0
}

// safeFailoverReason describes err for progress logs without including raw
// HTTP response bodies that might echo credentials.
func safeFailoverReason(err error) string {
	switch {
	case strings.Contains(err.Error(), dailyLimitMarker):
		return "daily request limit"
	case unreachable(err):
		return "unreachable"
	case errors.Is(err, errLooping):
		return "repetition loop"
	case errors.Is(err, errStillStreaming):
		return "stream ceiling"
	case errors.Is(err, errCutOff):
		return "output cut off"
	case errors.Is(err, errSilent), errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	}
	if status, _ := apiResponse(err); status > 0 {
		return fmt.Sprintf("HTTP %d", status)
	}
	if _, ok := errors.AsType[*unanswered](err); ok {
		return "no response"
	}
	if _, ok := errors.AsType[*ssestream.StreamError](err); ok {
		return "stream error"
	}
	return "provider error"
}

func (a *impl) switchModelFallback(ctx context.Context, call string, ma *modelAttempt, tried map[int]bool,
	err error, budget *time.Duration, t *tries) bool {
	chain := a.chainFor(ctx)
	if chain == nil || ma == nil {
		return false
	}
	restDur := modelFailoverRest(ctx, err)
	if restDur == 0 {
		return false
	}
	tried[ma.index] = true
	chain.rest(ma.index, restDur)
	a.restTarget(chain, ma.index)
	_, next, ok := chain.pick(tried)
	if !ok {
		return false
	}
	// Reset per-target retry and local-server state so the fallback gets a fresh attempt.
	*budget = a.timeout
	t.failed, t.limited, t.limitedLast, t.looped = 0, 0, false, false
	t.silent, t.cause = 0, nil
	t.switchedFallback = true
	a.log(fmt.Sprintf("%s on %s (%s) failed (%s); switching to fallback %s (%s)",
		call, tools.SafeModel(ma.target.model), ma.target.label(), safeFailoverReason(err), tools.SafeModel(next.model), next.label()))
	a.callState(ctx, CallState{State: CallRetrying, Attempt: t.n + 1})
	return true
}

func (a *impl) skipModelRateLimit(ctx context.Context) bool {
	chain, ma := a.chainFor(ctx), modelAttemptOf(ctx)
	return chain != nil && ma != nil && chain.hasOtherReady(ma.index)
}
