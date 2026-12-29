package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

const (
	openRouterFreeModel = "openrouter/free"
	freeDiscoverTimeout = 10 * time.Second
	freeDiscoverRetry   = time.Minute
	freeMinContext      = 65536
	freeMinOutput       = 16384
	freeShortRest       = 2 * time.Minute
	freeLongRest        = 15 * time.Minute
	// freeStreamCeiling bounds one streamed attempt on openrouter/free (2 ×
	// model_call_timeout = 4m at default) so a slow free model does not burn
	// 10 minutes before failing over to a faster one.
	freeStreamCeiling = 2
	// maxFreePreStreamTries caps how many candidates one attempt tries on
	// pre-stream refusals so upstream outages do not silently burn through
	// OpenRouter's daily free quota.
	maxFreePreStreamTries  = 4
	maxFreeStreamFailovers = 2
)

// freePool manages live :free models discovered from OpenRouter's /models
// endpoint so openrouter/free runs stay on fast, large-context, working free
// models and fail over past upstream-429, broken, looping or slow ones. Only
// zero-priced :free models (plus openrouter/free as final fallback) ever enter
// the pool.
type freePool struct {
	baseURL string
	key     string
	client  *http.Client
	now     func() time.Time

	discoverMu sync.Mutex
	mu         sync.Mutex
	discovered bool
	retryAfter time.Time
	models     []freeModel
}

type freeModel struct {
	id            string
	contextLength int
	maxOut        int
	structured    bool
	tools         bool
	restUntil     time.Time
}

type freeAttemptKey struct{}

// freeAttempt records which :free candidate handled an attempt so callWith can
// promote models that complete cleanly and rest ones that loop, stall, or hit
// output limits.
type freeAttempt struct {
	mu    sync.Mutex
	model string
}

func (f *freeAttempt) set(m string) {
	f.mu.Lock()
	f.model = m
	f.mu.Unlock()
}

func (f *freeAttempt) get() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.model
}

func withFreeAttempt(ctx context.Context, att *freeAttempt) context.Context {
	return context.WithValue(ctx, freeAttemptKey{}, att)
}

func freeAttemptOf(ctx context.Context) *freeAttempt {
	att, _ := ctx.Value(freeAttemptKey{}).(*freeAttempt)
	return att
}

// isOpenRouterFree reports whether cfg targets OpenRouter's free router.
func isOpenRouterFree(model, baseURL string) bool {
	return strings.EqualFold(strings.TrimSpace(model), openRouterFreeModel) &&
		strings.EqualFold(tools.DomainOf(baseURL), "openrouter.ai")
}

func newFreePool(baseURL, key string, client *http.Client) *freePool {
	return &freePool{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		key:     key,
		client:  client,
		now:     time.Now,
	}
}

func (p *freePool) needDiscover() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.discovered && !p.now().Before(p.retryAfter)
}

func (p *freePool) discover(ctx context.Context) {
	if !p.needDiscover() {
		return
	}
	p.discoverMu.Lock()
	defer p.discoverMu.Unlock()
	if !p.needDiscover() {
		return
	}
	dctx, cancel := context.WithTimeout(ctx, freeDiscoverTimeout)
	defer cancel()
	models, err := fetchFreeModels(dctx, p.client, p.baseURL+"/models", p.key)
	p.mu.Lock()
	if err == nil {
		p.models = models
		p.discovered = true
		p.retryAfter = time.Time{}
	} else if ctx.Err() == nil {
		p.retryAfter = p.now().Add(freeDiscoverRetry)
	}
	p.mu.Unlock()
}

func fetchFreeModels(ctx context.Context, client *http.Client, url, key string) ([]freeModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("models list: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	return parseFreeModels(body)
}

type freePricing struct {
	Prompt            string `json:"prompt"`
	Completion        string `json:"completion"`
	Request           string `json:"request"`
	InternalReasoning string `json:"internal_reasoning"`
}

func parseFreeModels(body []byte) ([]freeModel, error) {
	var raw struct {
		Data []struct {
			ID            string      `json:"id"`
			ContextLength int         `json:"context_length"`
			Pricing       freePricing `json:"pricing"`
			TopProvider   struct {
				MaxCompletionTokens int `json:"max_completion_tokens"`
			} `json:"top_provider"`
			SupportedParameters []string `json:"supported_parameters"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	var out []freeModel
	for _, m := range raw.Data {
		if !eligibleFreeModel(m.ID, m.Pricing, m.ContextLength, m.TopProvider.MaxCompletionTokens, m.SupportedParameters) {
			continue
		}
		out = append(out, freeModel{
			id:            m.ID,
			contextLength: m.ContextLength,
			maxOut:        m.TopProvider.MaxCompletionTokens,
			structured:    hasStructuredParam(m.SupportedParameters),
			tools:         slices.Contains(m.SupportedParameters, "tools"),
		})
	}
	slices.SortFunc(out, compareFreeModels)
	return out, nil
}

func eligibleFreeModel(id string, pr freePricing, ctxLen, maxOut int, params []string) bool {
	if !strings.HasSuffix(id, ":free") || strings.HasPrefix(id, "~") {
		return false
	}
	if !isFreePricing(pr) || ctxLen < freeMinContext || (maxOut > 0 && maxOut < freeMinOutput) {
		return false
	}
	return slices.Contains(params, "reasoning") || hasStructuredParam(params)
}

func isFreePricing(pr freePricing) bool {
	return isZeroPrice(pr.Prompt) && isZeroPrice(pr.Completion) &&
		isZeroOrEmptyPrice(pr.Request) && isZeroOrEmptyPrice(pr.InternalReasoning)
}

func hasStructuredParam(params []string) bool {
	return slices.Contains(params, "structured_outputs") || slices.Contains(params, "response_format")
}

func isZeroPrice(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	v, err := strconv.ParseFloat(s, 64)
	return err == nil && v == 0
}

func isZeroOrEmptyPrice(s string) bool {
	return strings.TrimSpace(s) == "" || isZeroPrice(s)
}

func compareFreeModels(a, b freeModel) int {
	if c := cmp.Compare(b.contextLength, a.contextLength); c != 0 {
		return c
	}
	if a.structured != b.structured {
		if a.structured {
			return -1
		}
		return 1
	}
	if c := cmp.Compare(b.maxOut, a.maxOut); c != 0 {
		return c
	}
	return strings.Compare(a.id, b.id)
}

func (p *freePool) nextCandidate(ctx context.Context, tried map[string]bool, needTools bool) string {
	p.discover(ctx)
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.models {
		if tried[m.id] || now.Before(m.restUntil) || (needTools && !m.tools) {
			continue
		}
		return m.id
	}
	if !tried[openRouterFreeModel] {
		return openRouterFreeModel
	}
	return ""
}

func (p *freePool) succeed(id string) {
	if id == "" || id == openRouterFreeModel {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	i := slices.IndexFunc(p.models, func(m freeModel) bool { return m.id == id })
	if i < 0 {
		return
	}
	m := p.models[i]
	m.restUntil = time.Time{}
	if i > 0 {
		copy(p.models[1:i+1], p.models[:i])
	}
	p.models[0] = m
}

func (p *freePool) rest(id string, d time.Duration) {
	if id == "" || id == openRouterFreeModel {
		return
	}
	until := p.now().Add(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.models {
		if p.models[i].id == id {
			p.models[i].restUntil = until
			return
		}
	}
}

// freeReasoningMaxTokens maps a request's reasoning_effort to an OpenRouter
// reasoning.max_tokens cap so free reasoning models finish within timeout
// rather than thinking for 10+ minutes. Explicit high/none levels are left
// untouched.
func freeReasoningMaxTokens(effort string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "minimal":
		return 1024, true
	case "low":
		return 1536, true
	case "", "default", "medium":
		return 4096, true
	default:
		return 0, false
	}
}

// rewriteFreeRequest swaps the target model in an OpenRouter chat completion
// payload and replaces reasoning_effort with OpenRouter's reasoning.max_tokens
// cap where appropriate (several :free models ignore reasoning_effort but obey
// reasoning.max_tokens).
func rewriteFreeRequest(orig []byte, model string) []byte {
	var req map[string]json.RawMessage
	if json.Unmarshal(orig, &req) != nil {
		return orig
	}
	if mb, err := json.Marshal(model); err == nil {
		req["model"] = mb
	}
	effort := ""
	if raw, ok := req["reasoning_effort"]; ok {
		effort = unquote(raw)
	}
	if capTokens, ok := freeReasoningMaxTokens(effort); ok {
		delete(req, "reasoning_effort")
		req["reasoning"] = json.RawMessage(fmt.Sprintf(`{"max_tokens":%d}`, capTokens))
	}
	return remarshal(req, orig)
}

func requestHasTools(body []byte) bool {
	if !bytes.Contains(body, []byte(`"tools"`)) {
		return false
	}
	var req struct {
		Tools []json.RawMessage `json:"tools"`
	}
	return json.Unmarshal(body, &req) == nil && len(req.Tools) > 0
}

// freePreStreamRest reports whether resp is a per-model upstream refusal that
// warrants resting this :free candidate and trying the next one. Account-level
// limits (daily or per-minute quota) and auth/billing errors return 0 so the
// run handles them directly instead of cycling models.
func freePreStreamRest(resp *http.Response, err error) time.Duration {
	if err != nil || resp == nil {
		return 0
	}
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusForbidden:
		return freeLongRest
	case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return freeShortRest
	case http.StatusTooManyRequests:
		if isAccountRateLimit(peekBody(resp)) {
			return 0
		}
		return freeShortRest
	case http.StatusBadRequest:
		if isModelSpecific400(peekBody(resp)) {
			return freeLongRest
		}
	}
	return 0
}

func peekBody(resp *http.Response) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	head, _ := io.ReadAll(io.LimitReader(resp.Body, maxRefusal))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	return head
}

func isAccountRateLimit(body []byte) bool {
	msg := strings.ToLower(string(body))
	if strings.Contains(msg, dailyLimitMarker) || strings.Contains(msg, "free-models-per-min") {
		return true
	}
	if strings.Contains(msg, "upstream") {
		return false
	}
	return strings.Contains(msg, "rate limit exceeded")
}

func isModelSpecific400(body []byte) bool {
	msg := strings.ToLower(string(body))
	for _, m := range []string{"provider returned error", "no endpoints found", "not a valid model"} {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

func (a *impl) shouldRouteFree(req *http.Request) bool {
	return a.activeFreePool(req.Context()) != nil && req.Body != nil && req.Method == http.MethodPost &&
		strings.HasSuffix(req.URL.Path, "/chat/completions") &&
		req.Context().Value(visionInputKey{}) == nil
}

// freePoolMiddleware routes openrouter/free chat completions across discovered
// :free models with bounded reasoning tokens, failing over past upstream
// refusals without wasting retry budgets or tripping the account rate limiter.
func (a *impl) freePoolMiddleware(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	if !a.shouldRouteFree(req) {
		return next(req)
	}
	orig, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	return a.routeFreeRequest(req, orig, next)
}

func (a *impl) routeFreeRequest(req *http.Request, orig []byte, next option.MiddlewareNext) (*http.Response, error) {
	fp := a.activeFreePool(req.Context())
	tried := map[string]bool{}
	needTools := requestHasTools(orig)
	att := freeAttemptOf(req.Context())
	var lastResp *http.Response
	var lastErr error
	for range maxFreePreStreamTries {
		cand := fp.nextCandidate(req.Context(), tried, needTools)
		if cand == "" {
			break
		}
		tried[cand] = true
		if att != nil {
			att.set(cand)
		}
		resp, callErr := next(withBody(req, rewriteFreeRequest(orig, cand)))
		if freeSuccess(resp, callErr) {
			closeRespBody(lastResp)
			return resp, nil
		}
		restDur := freePreStreamRest(resp, callErr)
		if restDur == 0 || cand == openRouterFreeModel {
			closeRespBody(lastResp)
			return resp, callErr
		}
		closeRespBody(lastResp)
		fp.rest(cand, restDur)
		a.log(fmt.Sprintf("openrouter/free: %s returned HTTP %d; trying another free model", cand, resp.StatusCode))
		lastResp, lastErr = resp, callErr
	}
	if lastResp != nil || lastErr != nil {
		return lastResp, lastErr
	}
	return next(withBody(req, orig))
}

func freeSuccess(resp *http.Response, err error) bool {
	return err == nil && resp != nil && resp.StatusCode < http.StatusMultipleChoices
}

func closeRespBody(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

// freeFailoverRest reports how long to rest a :free candidate after err, or 0
// when err is not a model-specific failure to fail over from.
func freeFailoverRest(ctx context.Context, err error) time.Duration {
	if ctx.Err() != nil {
		return 0
	}
	if errors.Is(err, errLooping) || errors.Is(err, errStillStreaming) || errors.Is(err, errCutOff) {
		return freeLongRest
	}
	if errors.Is(err, errSilent) || errors.Is(err, context.DeadlineExceeded) {
		return freeShortRest
	}
	if _, ok := errors.AsType[*unanswered](err); ok {
		return freeShortRest
	}
	if se, ok := errors.AsType[*ssestream.StreamError](err); ok && !isAccountRateLimit(se.Event.Data) {
		return freeShortRest
	}
	return 0
}

// isFreeUpstreamStream429 reports a mid-stream 429 from a specific :free
// candidate rather than an account-wide rate limit, so the model limiter does
// not lower concurrency over one busy upstream model.
func isFreeUpstreamStream429(err error) bool {
	se, ok := errors.AsType[*ssestream.StreamError](err)
	return ok && midStream429(err) && !isAccountRateLimit(se.Event.Data)
}
