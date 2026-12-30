package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go"
	aoption "github.com/anthropics/anthropic-sdk-go/option"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Check is one line of `drsh doctor`.
type Check struct {
	Name   string
	OK     bool
	Detail string
	// Warn marks a check that passed on a setup that costs the run quality,
	// such as no scraper: nothing to fail on, but worth fixing.
	Warn bool
	// Fix is the next step when the check failed or warned: the setting to
	// change or the command to run. Before it, a failed search printed what
	// broke and left the reader to work out the way out.
	Fix string
	// NeedsKey is set when a degoog refused the search for want of its key,
	// or a wrong one: setup then asks for it, and only then.
	NeedsKey bool
	// Unreachable is set when nothing answered at the SearXNG searched, as
	// opposed to one that refused or failed the search: setup expects it of a
	// local one it has yet to say how to start.
	Unreachable bool
	// Missing is set when a local server's model list does not have the model:
	// no run could use it, so setup does not offer to save it anyway.
	Missing bool
	// Unverified is what a passed model check could not prove about the key,
	// "" when it did: login says it after saving.
	Unverified string
	// Down is a fallback engine that did not answer while an engine before or
	// after it does: a warning for a run, which goes on without it, and a
	// failure for setup, which was asked to add it. A model_fallback entry
	// that failed while the primary model passed is Down too.
	Down bool
}

// ServicesDoc is where running SearXNG and Firecrawl is explained.
const ServicesDoc = tools.ServicesDoc

// The hosted services' addresses, for callers that do not import tools: a
// stored key is bound to one of them.
const (
	ExaURL       = tools.ExaURL
	TavilyURL    = tools.TavilyURL
	BraveURL     = tools.BraveURL
	FirecrawlURL = "https://api.firecrawl.dev"
)

// diagnoseTimeout bounds each check: doctor is for finding out quickly.
const diagnoseTimeout = 20 * time.Second

// Diagnose makes one cheap request per dependency a run has — the model
// endpoint, the search backend, the scraper — and says what each answered. A
// run that produced nothing useful otherwise gave no way to tell which one was
// the cause. It spends no model tokens. A model server on this machine or its
// network is also asked for its context, which can mean loading the model. When progress is non-nil, it is called
// with the active step before each probe so interactive callers can show live
// progress during slow checks.
func Diagnose(ctx context.Context, cfg Config, progress func(step string)) []Check {
	report := func(step string) {
		if progress != nil {
			progress(step)
		}
	}
	checks := DiagnoseModel(ctx, cfg, report)
	report("checking search")
	checks = append(checks, CheckSearch(ctx, cfg)...)
	return append(checks, DiagnoseScraper(ctx, cfg, report)...)
}

// DiagnoseScraper is the part of Diagnose about reading pages: the scraper,
// what reads PDFs, and the browser when one is set. progress is called with
// each step.
func DiagnoseScraper(ctx context.Context, cfg Config, progress func(step string)) []Check {
	progress("checking scraper")
	checks := []Check{checkScraper(ctx, cfg)}
	progress("checking pdf")
	checks = append(checks, checkPDF(ctx, cfg))
	if browser := tools.NewBrowser(cfg.SearchOptions()); browser != nil {
		progress("checking browser")
		checks = append(checks, checkBrowser(ctx, cfg, browser))
	}
	return checks
}

// DiagnoseModel is the part of Diagnose about the model: its endpoint and
// key, then the context when a local server has the model and says it, then
// each model_fallback entry and each phase model. progress is called with each step.
func DiagnoseModel(ctx context.Context, cfg Config, progress func(step string)) []Check {
	progress("checking model")
	checks := []Check{checkModel(ctx, cfg)}
	if checks[0].OK && asksContext(cfg) {
		progress("checking context")
		if c, ok := checkContext(ctx, cfg); ok {
			checks = append(checks, c)
		}
	}
	if len(cfg.ModelFallbacks) > 0 {
		progress("checking fallback models")
		checks = append(checks, checkModelFallbacks(ctx, cfg, &checks[0])...)
	}
	checks[0].Detail += cfg.mainPhases()
	if len(cfg.PhaseModels) > 0 {
		progress("checking phase models")
		checks = append(checks, checkPhaseModels(ctx, cfg, checks)...)
	}
	return checks
}

func checkBrowser(ctx context.Context, cfg Config, browser *tools.Browser) Check {
	ctx, cancel := context.WithTimeout(ctx, diagnoseTimeout)
	defer cancel()
	c := Check{Name: "browser"}
	version, err := browser.Version(ctx)
	if err != nil {
		c.Detail = err.Error()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			c.Detail = "browser check timed out: " + c.Detail
		}
		c.Fix = "check browser_path and that the browser can run headless with its sandbox (" + ServicesDoc + ")"
		return c
	}
	c.OK, c.Detail = true, version+" starts headless"
	s, err := tools.NewScraper(cfg.SearchOptions(), diagnoseTimeout)
	if err != nil || (s != nil && s.Name() == tools.ScraperDirect) {
		return c
	}
	name := tools.ScraperNone
	if s != nil {
		name = s.Name()
	}
	c.Warn = true
	c.Detail = version + " is installed but unused by the search scraper (" + name + ")"
	c.Fix = "to render search results with the browser, choose the built-in reader in drsh setup scraper, or set scraper: direct"
	return c
}

// checkPDF names what reads PDFs. With liteparse_path set it runs that
// command: a wrong path is otherwise found only as one line in a run's log,
// while another reader takes the PDFs. Unset, LiteParse is an option and never a warning, even when the
// scraper cannot be set up: that failure is the scraper line's.
func checkPDF(ctx context.Context, cfg Config) Check {
	c := Check{Name: "pdf"}
	scraper, scraperErr := tools.NewScraper(cfg.SearchOptions(), diagnoseTimeout)
	external := scraperErr == nil && scraper != nil && scraper.Name() != tools.ScraperDirect
	note := ""
	if scraperErr == nil {
		note = unreadPDFs(cfg, scraper)
	}
	if lp := tools.NewLiteParse(cfg.SearchOptions()); lp != nil {
		version, err := lp.Version(ctx)
		if err != nil {
			c.Detail = fmt.Sprintf("liteparse %s: %v", lp.Path, err)
			c.Fix = "install it with npm install -g @llamaindex/liteparse, or set liteparse_path to its full path (" + ServicesDoc + ")"
			return c
		}
		c.OK, c.Detail = true, "liteparse "+version+" reads PDFs"
		switch {
		case external:
			// The two share the work: say which reads what.
			c.Detail += "; " + scraper.Name() + " reads other pages"
		case note != "":
			c.Detail += " at URLs the model names; " + note
		}
		return c
	}
	c.OK = true
	switch {
	case scraperErr != nil:
		c.Detail = "PDFs cannot be read until the scraper is fixed (see the scraper line)"
	case external:
		c.Detail = scraper.Name() + " reads PDFs"
	case note != "":
		c.Detail = "the built-in reader reads text PDFs at URLs the model names; " + note
	default:
		c.Detail = "the built-in reader reads text PDFs; for better tables, LiteParse (optional): " + pdfDoc
	}
	return c
}

// pdfDoc is where setting up LiteParse is explained.
const pdfDoc = ServicesDoc + "#reading-pdfs-with-liteparse-optional"

// unreadPDFs says what a run makes of the PDFs a search returns when it has
// no scraper to read them, or "" when it has one or searches nothing.
func unreadPDFs(cfg Config, scraper tools.Scraper) string {
	if scraper != nil || !cfg.SearchEnabled() {
		return ""
	}
	if tools.AllInlineText(cfg.SearchOptions()) {
		return "PDFs in search results are not read, only the text " + strings.ToLower(strings.TrimSpace(cfg.SearchEngine)) + " returns with them"
	}
	return "PDFs in search results are not read, only their search snippets"
}

// CheckPDF reads the PDF at url as a run would (`drsh doctor --pdf`) and
// returns what came of it and the text read. It makes no model request and
// no search, so neither has to work.
func CheckPDF(ctx context.Context, cfg Config, url string) (Check, string) {
	c := Check{Name: "pdf"}
	st, err := tools.NewReader(cfg.SearchOptions())
	if err != nil {
		c.Detail = err.Error()
		return c, ""
	}
	start := time.Now()
	read, err := st.CheckPDF(ctx, url)
	took := time.Since(start).Seconds()
	skipped := ""
	if read.LiteParse != nil {
		skipped = "; LiteParse, asked first, did not: " + read.LiteParse.Error()
	}
	if err != nil {
		if st.Scraper != nil && st.Scraper.Name() != tools.ScraperDirect {
			err = fmt.Errorf("%s could not read it: %w", st.Scraper.Name(), err)
		}
		c.Detail = err.Error() + skipped
		return c, ""
	}
	c.OK, c.Warn = true, read.LiteParse != nil
	c.Detail = fmt.Sprintf("%s read it: %d characters in %.1fs%s",
		pdfReader(read.Page.Reader, st.Scraper), utf8.RuneCountInString(read.Page.Content), took, skipped)
	if note := unreadPDFs(cfg, st.Scraper); note != "" {
		c.Detail += "; " + note
	}
	return c, read.Page.Content
}

// pdfReader names what read a PDF: the built-in reader and LiteParse as a
// run's .json does, an external scraper by the name it is configured under.
func pdfReader(reader string, scraper tools.Scraper) string {
	switch {
	case reader == tools.ReaderLiteParse:
		return reader
	case reader == tools.ReaderDirectPDF:
		return "the built-in reader (" + reader + ")"
	case scraper != nil:
		return scraper.Name()
	}
	return reader
}

// DiagnoseDomains runs a run's source-list preflight on its own: one line per
// domain, saying whether a run could search and read it. It spends no model
// tokens, so a list can be proved before any run is started on it.
func DiagnoseDomains(ctx context.Context, cfg Config, domains []string) []Check {
	if !cfg.SearchEnabled() {
		return []Check{{Name: "domains", Detail: ErrNoScopedSearch.Error() + ", and search is off"}}
	}
	st, err := tools.NewSearchToolsFrom(cfg.SearchOptions(), cfg.ModelCallTimeout)
	if err != nil {
		return []Check{{Name: "domains", Detail: err.Error()}}
	}
	var out []Check
	for _, c := range st.CheckDomains(ctx, domains) {
		out = append(out, Check{Name: "domain", OK: c.Usable(), Detail: c.Domain + "  " + c.Line()})
	}
	return out
}

// checkModel lists the provider's models with the key: it proves the host
// answers and, on providers that check keys there, that the key is accepted.
// OpenRouter lists models for anyone, so there the key endpoint is asked too;
// other hosts may as well, which checkKey finds out.
// The list also says whether a local server has the model (modelListed): a
// server that only answered passed for a model it had never heard of.
func checkModel(ctx context.Context, cfg Config) Check {
	if cfg.Provider == "claude" {
		return checkClaude(ctx, cfg)
	}
	c, _ := checkOpenAIModel(ctx, cfg)
	return c
}

// checkOpenAIModel is checkModel on an OpenAI-compatible endpoint. err is the
// request that failed, nil for a check that failed without one.
func checkOpenAIModel(ctx context.Context, cfg Config) (Check, error) {
	c := Check{Name: "model"}
	if strings.TrimSpace(cfg.OpenAIAPIKey) == "" {
		c.Detail = "no API key — run `drsh setup`, or get a free one (no card): https://openrouter.ai/keys"
		return c, nil
	}
	base := strings.TrimRight(cfg.OpenAIBaseURL, "/")
	host := ""
	if u, err := url.Parse(base); err == nil {
		host = u.Hostname()
	}
	paths := []string{"/models"}
	if host == "openrouter.ai" {
		paths = append(paths, "/key")
	}
	var tier string
	var models []listedModel
	for _, p := range paths {
		body, err := getJSON(ctx, cfg.Env, base+p, cfg.OpenAIAPIKey)
		if err != nil {
			c.Detail = fmt.Sprintf("%s via %s: %v", cfg.OpenAIModel, host, err)
			return c, err
		}
		if p == "/key" {
			tier = keyTier(body, cfg.OpenAIModel)
		} else {
			models = parseModels(body)
		}
	}
	listed, missing := modelListed(ctx, cfg, models)
	if missing {
		c.Missing = true
		c.Detail, c.Fix = notListed(cfg.OpenAIModel, host, models), unlistedFix
		return c, nil
	}
	if host != "openrouter.ai" && cfg.harness() == "" {
		unverified, err := checkKey(ctx, cfg, base, host)
		if err != nil {
			c.Detail = err.Error()
			return c, err
		}
		c.Unverified = unverified
	}
	c.OK, c.Detail = true, modelAnswer(cfg.OpenAIModel, host, c.Unverified, listed)+tier+keyFrom(cfg)
	return c, nil
}

// modelAnswer is the line of a check that passed: no more than it proved.
func modelAnswer(model, host, unverified string, listed bool) string {
	switch {
	case listed && unverified == "":
		return fmt.Sprintf("%s via %s answers", model, host)
	case listed:
		return fmt.Sprintf("%s lists %s; %s", host, model, unverified)
	case unverified == "":
		return fmt.Sprintf("%s answers, but does not list %s; only the endpoint and key were checked", host, model)
	}
	return fmt.Sprintf("%s answers, but does not list %s; only the endpoint was checked; %s", host, model, unverified)
}

// checkClaude reports the transport a run on provider claude would use: the
// Claude Code subscription when signed in, else the key, which it checks by
// looking the model up. That proves the key and the model name together, and
// is free.
func checkClaude(ctx context.Context, cfg Config) Check {
	c := Check{Name: "model"}
	var readErr error
	if !useClaudeCode(cfg) {
		// Chosen over the subscription, or not Anthropic at all: the key is
		// what a run would use, so the key is what to check.
	} else if _, plan, err := claudeCodeLogin(ctx, claudeCodeEnv(cfg)); plan != "" {
		c.OK, c.Detail = true, fmt.Sprintf("%s via Claude Code (%s subscription)", cfg.ClaudeModel, plan)
		return c
	} else if err != nil {
		readErr = err
	}
	key := strings.TrimSpace(cfg.AnthropicAPIKey)
	if key == "" {
		c.Detail = "no API key — run `drsh setup`, or set ANTHROPIC_API_KEY"
		if useClaudeCode(cfg) {
			c.Detail = "Claude Code is not signed in to a subscription (run `claude auth login`)," +
				" and there is no API key (`drsh setup`, or ANTHROPIC_API_KEY)"
		}
		if readErr != nil {
			c.Detail = fmt.Sprintf("Claude Code's sign-in could not be read (%v), and there is no API key"+
				" (`drsh setup`, or ANTHROPIC_API_KEY)", readErr)
		}
		return c
	}
	host := cfg.AnthropicBaseURL
	if u, err := url.Parse(host); err == nil {
		host = u.Hostname()
	}
	ctx, cancel := context.WithTimeout(ctx, diagnoseTimeout)
	defer cancel()
	client := anthropic.NewClient(append(anthropicEnvOptions(cfg.Env), aoption.WithAPIKey(key), aoption.WithBaseURL(cfg.AnthropicBaseURL),
		aoption.WithHTTPClient(providerHTTPClient(cfg.Env)), aoption.WithMaxRetries(0))...)
	if err := lookUpClaudeModel(ctx, client, cfg.ClaudeModel, host); err != nil {
		// The SDK's error text is the URL and the raw body; the status says it.
		if status, _ := apiResponse(err); status != 0 {
			err = fmt.Errorf("%d %s", status, http.StatusText(status))
		}
		c.Detail = fmt.Sprintf("%s via %s: %v", cfg.ClaudeModel, host, endpointError(cfg.AnthropicBaseURL, err))
		return c
	}
	c.OK, c.Detail = true, fmt.Sprintf("%s via %s answers%s", cfg.ClaudeModel, host, keyFrom(cfg))
	if readErr != nil {
		c.Detail += fmt.Sprintf("; Claude Code's sign-in could not be read (%v), so a run bills the key", readErr)
	}
	return c
}

// lookUpClaudeModel asks for the model by ID. Anthropic-compatible providers
// need not serve that route — Kimi answers 404 there, while its model list
// and its Messages endpoint work — so a 404 falls back to the list, which
// still proves the endpoint and the key. Anthropic's own API serves the
// route, and its 404 is the answer: falling back there passed a misspelt
// model, and login saved it.
func lookUpClaudeModel(ctx context.Context, client anthropic.Client, model, host string) error {
	_, err := client.Models.Get(ctx, model, anthropic.ModelGetParams{})
	if status, _ := apiResponse(err); status != http.StatusNotFound || strings.EqualFold(host, "api.anthropic.com") {
		return err
	}
	_, err = client.Models.List(ctx, anthropic.ModelListParams{})
	return err
}

// keyFrom names where the key came from, for doctor's line.
func keyFrom(cfg Config) string {
	if cfg.KeySource == "" {
		return ""
	}
	return " (key from " + cfg.KeySource + ")"
}

// CheckSearch is doctor's search check alone: one real query to the search
// engine, and one to each it falls back to, which a hosted engine charges
// for. The engine's own check comes first.
func CheckSearch(ctx context.Context, cfg Config) []Check {
	if !cfg.SearchEnabled() {
		return []Check{{Name: "search", OK: true, Detail: "off — the model suggests URLs and each is fetched; one that cannot be fetched is unverified"}}
	}
	o := cfg.SearchOptions()
	autoFallback := tools.PublicSearchFallback(o)
	names := append([]string{""}, tools.FallbackNames(o.Fallback, o.Engine)...)
	if autoFallback {
		names = append(names, tools.EngineDegoog)
	}
	engines, checks, errs := make([]tools.Searcher, len(names)), make([]Check, len(names)), make([]error, len(names))
	starts := true // no run does with an engine that cannot be asked as set up
	for i, name := range names {
		switch {
		case i == 0:
			engines[i], errs[i] = tools.NewEngine(o, cfg.ModelCallTimeout)
		case autoFallback:
			c := tools.NewPublicDegoogClient(cfg.ModelCallTimeout)
			c.HTTPClient.Transport = tools.Transport(o.Env)
			engines[i] = c
		default:
			engines[i], errs[i] = tools.NewFallback(o, name, cfg.ModelCallTimeout)
		}
		if errs[i] != nil {
			starts, checks[i] = false, Check{Name: "search", Detail: errs[i].Error()}
		}
	}
	took := queryEngines(ctx, cfg, engines, checks, errs)
	for i := 1; i < len(checks); i++ {
		checks[i].Name = "fallback"
	}
	if starts {
		excuseFallbacks(checks, errs, engines)
		notePlanning(checks, errs, engines, took)
	}
	return checks
}

// queryEngines checks each engine that errs has no error for, all at once,
// since each may take most of a minute to fail, and returns how long each took.
func queryEngines(ctx context.Context, cfg Config, engines []tools.Searcher, checks []Check, errs []error) []time.Duration {
	took := make([]time.Duration, len(engines))
	var wg sync.WaitGroup
	for i, e := range engines {
		if errs[i] != nil {
			continue
		}
		wg.Go(func() {
			began := time.Now()
			checks[i], errs[i] = checkEngine(ctx, cfg, e, i < len(engines)-1)
			took[i] = time.Since(began)
			if i > 0 && errs[i] != nil {
				checks[i].Detail = e.Name() + " " + checks[i].Detail
			}
		})
	}
	wg.Wait()
	return took
}

// notePlanning says, on the line of the engine a run would use, when it
// answered too late for the planner, whose searches share leadsWait among the
// engines (tools.SearchTools.Leads): one that took 12 seconds passed here,
// and the plan was made with the next.
func notePlanning(checks []Check, errs []error, engines []tools.Searcher, took []time.Duration) {
	uses := slices.Index(errs, nil)
	if len(engines) < 2 || uses < 0 || slices.ContainsFunc(errs[:uses], tools.SettingFailure) {
		return
	}
	left, waits, then := leadsWait, time.Duration(0), "goes on without search results"
	for i, e := range engines {
		share := left / time.Duration(len(engines)-i)
		if i == uses {
			waits = share
		}
		if tools.SettingFailure(errs[i]) {
			then = "stops at " + e.Name() + "'s setting"
			break
		}
		if errs[i] == nil && took[i] <= share {
			if i == uses {
				return
			}
			then = "searches with " + e.Name()
			break
		}
		left -= min(took[i], share)
	}
	checks[uses].Detail += fmt.Sprintf("; it took %s, and planning waits %s for it, then %s", tenths(took[uses]), tenths(waits), then)
}

func tenths(d time.Duration) time.Duration { return d.Round(100 * time.Millisecond) }

// excuseFallbacks makes warnings of the engines that failed where a run would
// still search, and has the search line name the engine it would use: the
// first that answered. When one before it failed on a setting, a run stops
// there: the failures stand, and the search line says so (noteSettingStop).
func excuseFallbacks(checks []Check, errs []error, engines []tools.Searcher) {
	uses := slices.Index(errs, nil)
	if uses < 0 {
		return
	}
	if stop := slices.IndexFunc(errs[:uses], tools.SettingFailure); stop >= 0 {
		noteSettingStop(&checks[0], stop, engines[stop].Name(), engines[uses].Name())
		return
	}
	for i, err := range errs {
		if err != nil {
			checks[i].OK, checks[i].Warn, checks[i].Down = true, true, i > 0
		}
	}
	if uses > 0 {
		checks[0].Detail += "; a run searches with " + engines[uses].Name() + " instead"
	}
}

// noteSettingStop says on the search line that a run stops at the setting of
// the engine at index stop, though answers did answer: its ✓ alone read as a
// fallback the run would use.
func noteSettingStop(c *Check, stop int, engine, answers string) {
	at := "this setting"
	if stop > 0 {
		at = engine + "'s setting"
	}
	c.Detail += "; a run stops at " + at + " instead of searching with " + answers
}

// CheckScraper is doctor's scraper check alone: one page read through it.
func CheckScraper(ctx context.Context, cfg Config) Check { return checkScraper(ctx, cfg) }

// CheckModel is doctor's model check alone: free requests that prove the
// endpoint answers, does not refuse the key and, on a local server, has the
// model. `drsh login` runs it on a pasted key before saving it.
func CheckModel(ctx context.Context, cfg Config) Check { return checkModel(ctx, cfg) }

// ListModels returns the model IDs an OpenAI-compatible endpoint serves, from
// its /models list: the choices for a custom endpoint, which no catalog knows.
func ListModels(ctx context.Context, baseURL, key string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, diagnoseTimeout)
	defer cancel()
	body, err := getJSON(ctx, nil, strings.TrimRight(baseURL, "/")+"/models", key)
	if err != nil {
		return nil, err
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("unreadable model list: %w", err)
	}
	ids := make([]string, 0, len(list.Data))
	for _, m := range list.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// isFreeOpenRouterModel reports whether model is OpenRouter's free router or a
// pinned ":free" variant. OpenRouter returns free-model daily request quotas on
// the key record regardless of model, which only apply to these models.
func isFreeOpenRouterModel(model string) bool {
	m := strings.TrimSpace(model)
	return strings.EqualFold(m, "openrouter/free") || strings.HasSuffix(strings.ToLower(m), ":free")
}

// keyTier summarises OpenRouter's key record. Free-model caps and daily
// request quotas are shown only when a free model is configured.
func keyTier(body []byte, model string) string {
	var k struct {
		Data struct {
			FreeTier bool     `json:"is_free_tier"`
			Usage    float64  `json:"usage"`
			Limit    *float64 `json:"limit"`
			// FreeDaily is the free-model cap, counted in requests. It is
			// absent from records that do not carry it.
			FreeDaily *struct {
				Limit     int `json:"limit"`
				Remaining int `json:"remaining"`
				Used      int `json:"used"`
			} `json:"free_model_daily_requests"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &k) != nil {
		return ""
	}
	free := isFreeOpenRouterModel(model)
	s := fmt.Sprintf("; key accepted, usage $%.2f", k.Data.Usage)
	if k.Data.Limit != nil {
		s += fmt.Sprintf(" of $%.2f", *k.Data.Limit)
	}
	if k.Data.FreeTier {
		if free {
			s += ", free tier (free models are capped per minute and per UTC day)"
		} else {
			s += ", free tier"
		}
	}
	if f := k.Data.FreeDaily; f != nil && free {
		s += fmt.Sprintf("; free-model requests today: %d of %d used, %d left", f.Used, f.Limit, f.Remaining)
	}
	return s
}

// statusError is an endpoint's answer other than a 200, its status kept for a
// caller whose advice depends on it.
type statusError struct {
	status int
	detail string
}

func (e *statusError) Error() string { return e.detail }

func getJSON(ctx context.Context, env *tools.Env, u, key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, diagnoseTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, endpointError(u, err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := providerHTTPClient(env).Do(req)
	if err != nil {
		return nil, endpointError(u, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{resp.StatusCode, fmt.Sprintf("GET %s: %d %s", SafeEndpoint(u), resp.StatusCode, http.StatusText(resp.StatusCode))}
	}
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("GET %s: %w", SafeEndpoint(u), endpointError(u, err))
	}
	return raw, nil
}

// checkEngine runs one real query on engine, and returns its error too:
// searx.space's checker is whitelisted by most limiters, so only a query from
// here proves an instance answers this client, and only a query proves a
// hosted engine takes the key. An OpenSERP has its client's
// limit on each request and none here on them all, as in a run: it asks the
// next search engine when one is refused or finds nothing, and a limit on the
// whole search cut that short after a slow first one.
//
// With fallbacks the query is made as a run makes it (tools.ProbeEngine), more
// being whether another engine comes after this one. Asked past a 429 that a
// run moves on from, an engine passed here that the run would not search with.
func checkEngine(ctx context.Context, cfg Config, engine tools.Searcher, more bool) (Check, error) {
	c := Check{Name: "search"}
	if engine.Name() != tools.EngineOpenSERP {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*diagnoseTimeout)
		defer cancel()
	}
	const query = "open source metasearch engine"
	search := engine.Search
	if len(cfg.Fallbacks()) > 0 || tools.PublicSearchFallback(cfg.SearchOptions()) {
		search = func(ctx context.Context, q string) ([]tools.SearchResult, error) {
			return tools.ProbeEngine(ctx, engine, q, more)
		}
	}
	res, err := search(ctx, query)
	if err != nil {
		c.Detail = fmt.Sprintf("%s: %v", tools.SearchStatus(err), err)
		c.Fix = searchFix(err)
		c.NeedsKey = tools.DegoogNeedsKey(err)
		c.Unreachable = tools.UnreachableService(err) == "SearXNG"
		return c, err
	}
	c.OK = true
	c.Detail = fmt.Sprintf("%s answered (%d %s)", searchEndpoint(engine), len(res), pick(len(res), "result", "results"))
	if len(res) == 0 {
		// Nothing for a query every index has pages on is a backend that
		// answers and does not search; it passed as ✓ and the run then
		// found nothing.
		c.Warn = true
		c.Fix = "a search for a common subject came back empty, so a run may find nothing; " + tools.SearchFix
	}
	switch {
	case strings.EqualFold(cfg.SearXNGURL, "auto") && engine.Name() == tools.EngineSearXNG:
		c.Detail += " — a public instance: every query goes to a third party you did not pick"
		// Public instances answer doctor's one query and then refuse a
		// run's dozens, so a ✓ here promised what a run rarely gets.
		if c.Fix == "" {
			c.Warn = true
			c.Fix = "public instances often refuse a run's searches partway; for more reliable search, " + tools.SearchFix
		}
	case isPublicDegoog(engine):
		c.Detail += " — a public instance: every query goes to a third party you did not pick"
		if c.Fix == "" {
			c.Warn = true
			c.Fix = "public instances see your queries and may rate-limit long runs; for private, reliable search, " + tools.SearchFix
		}
	case tools.Hosted(engine.Name()):
		c.Detail += " — a hosted service: every query goes to it, and each answered one spends credit"
	}
	return c, nil
}

// searchFix is the next step after a failed search check, by how it failed.
// It matches the advice a run gives after the same failure.
func searchFix(err error) string {
	if fix := tools.EngineFix(err); fix != "" {
		return fix
	}
	switch status := tools.SearchStatus(err); {
	case tools.PublicSearchRefused(err):
		return "public instances refuse automated queries; retrying will not help. " + upperFirst(tools.SearchFix)
	case status == "unreachable" && tools.UnreachableService(err) != "SearXNG":
		return "check this machine's network: the hosted engine did not answer"
	case tools.PublicSearchUnreachable(err):
		return "public instances could not be reached: check this machine's network, or " + tools.SearchFix
	case status == "unreachable":
		// A lone instance's error names its address; of several, it may be
		// one among others that did answer.
		where := cmp.Or(tools.UnreachableInstances(err), "that address")
		return "check that SearXNG is running at " + where + " (a local one from drsh setup search:" +
			" docker compose -f <config dir>/docker-compose.yml up -d), or choose another: drsh setup search"
	case status == "unauthorized" || status == "quota":
		return "check the engine's key (enter it again with drsh setup search) and its remaining credit"
	}
	return ""
}

// searchEndpoint names who answered: the SearXNG, degoog or OpenSERP instance, or the hosted API.
func searchEndpoint(e tools.Searcher) string {
	switch e := e.(type) {
	case *tools.SearXNGClient:
		return e.Preferred()
	case *tools.DegoogClient:
		return "degoog at " + e.Address()
	case *tools.DegoogPool:
		return e.Preferred()
	case *tools.OpenSERPClient:
		return "OpenSERP at " + e.Address()
	case *tools.ExaClient:
		return e.BaseURL
	case *tools.TavilyClient:
		return e.BaseURL
	case *tools.BraveClient:
		return e.BaseURL
	}
	return "search"
}

func isPublicDegoog(e tools.Searcher) bool {
	p, ok := e.(*tools.DegoogPool)
	return ok && p.Public
}

// checkScraper reads one well-known page through the configured scraper.
func checkScraper(ctx context.Context, cfg Config) Check {
	c := Check{Name: "scraper"}
	scraper, err := tools.NewScraper(cfg.SearchOptions(), diagnoseTimeout)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	if scraper == nil && !cfg.SearchEnabled() {
		// The URLs the model suggests have no snippet: the built-in reader
		// fetches them (tools.SearchTools.Named).
		scraper = tools.NewDirectClient(diagnoseTimeout)
	}
	if scraper == nil {
		c.OK = true
		if tools.AllInlineText(cfg.SearchOptions()) {
			c.Detail = "none needed — " + strings.ToLower(cfg.SearchEngine) + " returns page text with each result"
			return c
		}
		// Not a failure, but every claim on a search result is then checked
		// against its snippet, never the page: the default setup said ✓ for
		// the weakest evidence a run can have.
		c.Warn = true
		c.Detail = "none — search results are snippets only, never the full page (URLs the model suggests after a failed search are still read)"
		c.Fix = "for full page text choose the built-in reader (or Firecrawl, Exa or Tavily for JS-rendered pages and complex PDFs): drsh setup scraper (" + ServicesDoc + ")"
		return c
	}
	where := scraperName(cfg, scraper)
	if _, err := scraper.ScrapeURL(ctx, "https://example.com"); err != nil {
		c.Detail = fmt.Sprintf("%s: %v", where, err)
		return c
	}
	c.OK, c.Detail = true, where+" scraped a page"
	return c
}

// scraperName is the scraper's name, or for Firecrawl, which runs anywhere,
// its address, without credentials or path.
func scraperName(cfg Config, s tools.Scraper) string {
	if s.Name() == tools.ScraperFirecrawl {
		return tools.ServiceAddress(cfg.FirecrawlURL)
	}
	return s.Name()
}
