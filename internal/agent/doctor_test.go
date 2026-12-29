package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	aoption "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

func checkNamed(t *testing.T, checks []Check, name string) Check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %q check in %+v", name, checks)
	return Check{}
}

// A run that produced nothing useful gave no way to see which dependency was
// the cause. Diagnose answers that with one cheap check per dependency.
func TestDiagnoseReportsEachDependency(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer provider.Close()
	sx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"a","url":"https://a.example","content":"x"}]}`)
	}))
	defer sx.Close()

	checks := Diagnose(context.Background(), Config{
		OpenAIAPIKey: "k", OpenAIBaseURL: provider.URL, OpenAIModel: "m",
		SearXNGURL: sx.URL, ModelCallTimeout: time.Second, Scraper: "none",
	}, nil)
	if c := checkNamed(t, checks, "model"); !c.OK || !strings.Contains(c.Detail, "m") {
		t.Errorf("model check = %+v", c)
	}
	if c := checkNamed(t, checks, "search"); !c.OK || !strings.Contains(c.Detail, sx.URL) || !strings.Contains(c.Detail, "1 result") {
		t.Errorf("search check = %+v", c)
	}
	if c := checkNamed(t, checks, "scraper"); !c.OK || !strings.Contains(c.Detail, "snippet") {
		t.Errorf("scraper check = %+v", c)
	}
}

func TestDiagnoseFlagsWhatIsBroken(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer provider.Close()
	sx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer sx.Close()

	checks := Diagnose(context.Background(), Config{
		OpenAIAPIKey: "bad", OpenAIBaseURL: provider.URL, OpenAIModel: "m",
		SearXNGURL: sx.URL, ModelCallTimeout: time.Second, Scraper: "none",
	}, nil)
	if c := checkNamed(t, checks, "model"); c.OK || !strings.Contains(c.Detail, "401") {
		t.Errorf("a rejected key passed: %+v", c)
	}
	if c := checkNamed(t, checks, "search"); c.OK || !strings.Contains(c.Detail, "rate-limited") {
		t.Errorf("a rate-limited search passed: %+v", c)
	}
	if c := checkNamed(t, Diagnose(context.Background(), Config{}, nil), "model"); c.OK || !strings.Contains(c.Detail, "openrouter.ai/keys") {
		t.Errorf("a missing key passed: %+v", c)
	}
	if c := checkNamed(t, Diagnose(context.Background(), Config{OpenAIAPIKey: "k", OpenAIBaseURL: provider.URL}, nil), "search"); !c.OK || !strings.Contains(c.Detail, "unverified") {
		t.Errorf("search off should pass and say what it means: %+v", c)
	}
}

// A hosted engine chosen without its key fails doctor before any request, and
// one with its key needs no scraper: the pages come with the results.
func TestDiagnoseHostedSearch(t *testing.T) {
	cfg := Config{SearchEngine: "exa", ModelCallTimeout: time.Second}
	if c := CheckSearch(context.Background(), cfg)[0]; c.OK || !strings.Contains(c.Detail, "EXA_API_KEY") {
		t.Errorf("a missing Exa key passed: %+v", c)
	}
	cfg.ExaAPIKey = "k"
	if c := checkScraper(context.Background(), cfg); !c.OK || !strings.Contains(c.Detail, "exa returns page text") {
		t.Errorf("scraper check = %+v", c)
	}
	cfg.Scraper = "tavily"
	if c := checkScraper(context.Background(), cfg); c.OK || !strings.Contains(c.Detail, "TAVILY_API_KEY") {
		t.Errorf("a missing Tavily key passed: %+v", c)
	}
}

// Brave sends snippets only: with no scraper, doctor says so rather than
// that the engine brings the pages.
func TestDiagnoseBraveWithoutAScraper(t *testing.T) {
	cfg := Config{SearchEngine: "brave", ModelCallTimeout: time.Second}
	if c := CheckSearch(context.Background(), cfg)[0]; c.OK || !strings.Contains(c.Detail, "BRAVE_API_KEY") {
		t.Errorf("a missing Brave key passed: %+v", c)
	}
	cfg.BraveAPIKey, cfg.Scraper = "k", "none"
	if c := checkScraper(context.Background(), cfg); !c.Warn || !strings.Contains(c.Detail, "snippets only") {
		t.Errorf("scraper check = %+v", c)
	}
}

// The free-model daily cap is counted in requests, and the key endpoint
// reports it; doctor showed usage in dollars only, which says nothing about
// how many free-model runs are left today. Paid models must not show the
// free-model cap or daily request counter, which OpenRouter still returns on
// the key record regardless of model.
func TestKeyTierShowsFreeModelDailyRequests(t *testing.T) {
	freeTierBody := []byte(`{"data":{"usage":0,"limit":null,"is_free_tier":true,
		"free_model_daily_requests":{"limit":50,"remaining":38,"used":12}}}`)
	paidTierBody := []byte(`{"data":{"usage":2.5,"limit":20,"is_free_tier":false,
		"free_model_daily_requests":{"limit":1000,"remaining":988,"used":12}}}`)

	for _, freeModel := range []string{"openrouter/free", "OPENROUTER/FREE", "acme/model-a:free", "acme/model-b:FREE"} {
		got := keyTier(freeTierBody, freeModel)
		if !strings.Contains(got, ", free tier (free models are capped per minute and per UTC day)") {
			t.Errorf("%s: missing free-tier cap parenthetical in %q", freeModel, got)
		}
		if !strings.Contains(got, "free-model requests today: 12 of 50 used, 38 left") {
			t.Errorf("%s: missing free-model daily requests in %q", freeModel, got)
		}
	}

	gotPaidOnFreeTier := keyTier(freeTierBody, "acme/model-paid")
	if !strings.Contains(gotPaidOnFreeTier, ", free tier") {
		t.Errorf("paid model on free-tier key lost tier label: %q", gotPaidOnFreeTier)
	}
	if strings.Contains(gotPaidOnFreeTier, "capped per minute") || strings.Contains(gotPaidOnFreeTier, "free-model requests") {
		t.Errorf("paid model showed free-model cap or daily quota: %q", gotPaidOnFreeTier)
	}

	gotPaidOnPaidTier := keyTier(paidTierBody, "acme/model-paid")
	if !strings.Contains(gotPaidOnPaidTier, "usage $2.50 of $20.00") {
		t.Errorf("paid model on paid-tier key = %q", gotPaidOnPaidTier)
	}
	if strings.Contains(gotPaidOnPaidTier, "free tier") || strings.Contains(gotPaidOnPaidTier, "free-model requests") {
		t.Errorf("paid model on paid-tier key showed free-model info: %q", gotPaidOnPaidTier)
	}

	if got := keyTier([]byte(`{"data":{"usage":1.5}}`), "openrouter/free"); strings.Contains(got, "free-model requests") {
		t.Errorf("a key record without the counter invented one: %q", got)
	}
}

// Doctor says which way provider claude would reach the model, and checks the
// key only when the key is what a run would use.
func TestDoctorReportsTheClaudeTransport(t *testing.T) {
	fakeClaudeCode(t, subscribed, "")
	c := checkModel(context.Background(), Config{Provider: "claude", ClaudeModel: "claude-opus-5-5"})
	if !c.OK || !strings.Contains(c.Detail, "Claude Code (pro subscription)") {
		t.Errorf("subscribed: %+v", c)
	}

	noClaudeCode(t)
	api := newAnthropicServer(t, func(int) anthropicReply { return anthropicReply{} })
	c = checkModel(context.Background(), Config{Provider: "claude", ClaudeModel: "m",
		AnthropicAPIKey: "sk", AnthropicBaseURL: api.URL})
	if !c.OK || api.requests() != 1 {
		t.Errorf("key: %+v after %d requests", c, api.requests())
	}

	bad := newAnthropicServer(t, func(int) anthropicReply { return anthropicReply{status: http.StatusUnauthorized} })
	c = checkModel(context.Background(), Config{Provider: "claude", ClaudeModel: "m",
		AnthropicAPIKey: "sk", AnthropicBaseURL: bad.URL})
	if c.OK || !strings.Contains(c.Detail, "401") {
		t.Errorf("rejected key: %+v", c)
	}

	c = checkModel(context.Background(), Config{Provider: "claude", ClaudeModel: "m"})
	if c.OK || !strings.Contains(c.Detail, "claude auth login") {
		t.Errorf("neither: %+v", c)
	}
}

// TestCheckModelNamesTheKeySourceNotTheKey: doctor says where the key came
// from (a stale one in auth.json beats a fresh one in .env), never the key.
func TestCheckModelNamesTheKeySourceNotTheKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-stored-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"data":[{"id":"m1"},{"id":"m2"}]}`)
	}))
	defer srv.Close()
	c := CheckModel(context.Background(), Config{OpenAIBaseURL: srv.URL, OpenAIAPIKey: "sk-stored-secret",
		OpenAIModel: "m1", KeySource: KeyFromLogin})
	if !c.OK || !strings.Contains(c.Detail, "key from auth.json") || strings.Contains(c.Detail, "sk-stored") {
		t.Errorf("check = %+v", c)
	}
	ids, err := ListModels(context.Background(), srv.URL, "sk-stored-secret")
	if err != nil || strings.Join(ids, ",") != "m1,m2" {
		t.Errorf("ListModels = %v, %v", ids, err)
	}
	if _, err := ListModels(context.Background(), srv.URL, "wrong"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Errorf("rejected key: err = %v", err)
	}
}

// TestClaudeCheckFallsBackToTheModelList: Kimi's Anthropic-compatible API
// answers 404 for /v1/models/{id} but serves the list and the Messages
// endpoint a run uses; the check refused to save a working provider.
func TestClaudeCheckFallsBackToTheModelList(t *testing.T) {
	noClaudeCode(t)
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-Api-Key") != "sk" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"type":"error","error":{"type":"resource_not_found_error","message":"no route"}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"data":[],"has_more":false}`)
	}))
	defer srv.Close()
	cfg := Config{Provider: "claude", ClaudeModel: "k3", ClaudeAPIOnly: true, AnthropicAPIKey: "sk", AnthropicBaseURL: srv.URL}
	if c := CheckModel(context.Background(), cfg); !c.OK {
		t.Errorf("check = %+v after %v", c, paths)
	}
	cfg.AnthropicAPIKey = "wrong"
	if c := CheckModel(context.Background(), cfg); c.OK || !strings.Contains(c.Detail, "401") {
		t.Errorf("rejected key passed: %+v", c)
	}
}

// A failed search said what broke and nothing about the way out, so the
// reader stopped there. Each failure now carries the next step, matched to
// how it failed.
func TestDiagnoseSaysHowToFixSearch(t *testing.T) {
	challenge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><title>Making sure you're not a bot!</title></html>`)
	}))
	defer challenge.Close()
	pool := tools.NewSearXNGClient(challenge.URL+","+challenge.URL+"/x", 0)
	pool.Public = true
	_, err := pool.Search(context.Background(), "q")
	if fix := searchFix(err); !strings.Contains(fix, "retrying will not help") ||
		!strings.Contains(fix, "drsh setup search") || !strings.Contains(fix, "Exa") {
		t.Errorf("public refusal fix = %q", fix)
	}

	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	c := CheckSearch(context.Background(), Config{SearXNGURL: dead.URL, ModelCallTimeout: time.Second})[0]
	if c.OK || !strings.Contains(c.Fix, "drsh setup search") {
		t.Errorf("an unreachable SearXNG gave no fix: %+v", c)
	}
}

// Where several instances failed, the fix said to check "that address", and
// the message showed none.
func TestSearchFixNamesOnlyAnAddressThatIsShown(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[],"unresponsive_engines":[["engine a","too many requests"]]}`)
	}))
	defer refused.Close()
	c := CheckSearch(context.Background(), Config{SearXNGURL: refused.URL + "," + dead.URL, ModelCallTimeout: time.Second})[0]
	if c.OK || !strings.Contains(c.Detail, dead.URL+": unreachable") || !strings.Contains(c.Detail, "engine a (too many requests)") ||
		!strings.Contains(c.Fix, "running at "+dead.URL+" (") || strings.Contains(c.Fix, "that address") {
		t.Errorf("one of two down is not named: %+v", c)
	}

	// The public pool's failures are counted, so its fix has no address either.
	pool := tools.NewSearXNGClient(dead.URL+","+dead.URL+"/x", 0)
	pool.Public = true
	c, _ = checkEngine(context.Background(), Config{}, pool, false)
	if c.OK || c.Detail != "unreachable: all 2 public SearXNG instances failed: 2 unreachable" ||
		!strings.Contains(c.Fix, "public instances could not be reached") || !strings.Contains(c.Fix, "drsh setup search") || strings.Contains(c.Fix, "that address") {
		t.Errorf("an unreachable public pool: %+v", c)
	}
}

// A search that answers with nothing for a common subject passed as ✓, and
// the run then found nothing; no scraper passed as ✓ too, though every claim
// is then checked against a snippet. Both are warnings with a way out.
func TestDiagnoseWarnsAboutWeakSetups(t *testing.T) {
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[]}`)
	}))
	defer empty.Close()
	cfg := Config{SearXNGURL: empty.URL, ModelCallTimeout: time.Second, Scraper: "none"}
	if c := CheckSearch(context.Background(), cfg)[0]; !c.OK || !c.Warn || c.Fix == "" {
		t.Errorf("an empty search answer did not warn: %+v", c)
	}
	if c := checkScraper(context.Background(), cfg); !c.OK || !c.Warn ||
		!strings.Contains(c.Fix, "built-in reader") ||
		!strings.Contains(c.Fix, "JS-rendered pages and complex PDFs") ||
		!strings.Contains(c.Fix, "drsh setup scraper") {
		t.Errorf("no scraper fix did not reflect built-in reader and JS/PDF role: %+v", c)
	}
	cfg.SearchEngine, cfg.ExaAPIKey = "exa", "k"
	if c := checkScraper(context.Background(), cfg); c.Warn {
		t.Errorf("a hosted engine needs no scraper, yet it warned: %+v", c)
	}
}

// Any 404 fell back to the model list, which Anthropic's API serves too: a
// misspelt model passed doctor, and login saved it. There the 404 stands.
func TestMisspeltModelFailsOnAnthropicsOwnAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"type":"error","error":{"type":"not_found_error","message":"model: claude-typo"}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"data":[],"has_more":false}`)
	}))
	defer srv.Close()
	client := anthropic.NewClient(aoption.WithAPIKey("sk"), aoption.WithBaseURL(srv.URL), aoption.WithMaxRetries(0))
	if err := lookUpClaudeModel(context.Background(), client, "claude-typo", "api.anthropic.com"); err == nil {
		t.Error("a model Anthropic's API does not know passed")
	}
	if err := lookUpClaudeModel(context.Background(), client, "k3", "api.moonshot.ai"); err != nil {
		t.Errorf("a compatible endpoint without the route failed: %v", err)
	}
}

// Diagnose reports each probe step in order before running it so
// `drsh doctor` can drive a live spinner during slow checks.
func TestDiagnoseProgressReportsSteps(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer provider.Close()
	sx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"a","url":"https://a.example","content":"x"}]}`)
	}))
	defer sx.Close()

	cfg := Config{
		OpenAIAPIKey: "k", OpenAIBaseURL: provider.URL, OpenAIModel: "m",
		SearXNGURL: sx.URL, ModelCallTimeout: time.Second, Scraper: "none",
	}
	var steps []string
	checks := Diagnose(context.Background(), cfg, func(step string) {
		steps = append(steps, step)
	})
	if got := strings.Join(steps, ","); got != "checking model,checking context,checking search,checking scraper,checking pdf" {
		t.Errorf("steps without liteparse = %q, want model,context,search,scraper,pdf", got)
	}
	if len(checks) != 4 {
		t.Errorf("checks = %d, want 4", len(checks))
	}

	steps = nil
	cfg.LiteParsePath = "/nonexistent-liteparse-for-test"
	checks = Diagnose(context.Background(), cfg, func(step string) {
		steps = append(steps, step)
	})
	if got := strings.Join(steps, ","); got != "checking model,checking context,checking search,checking scraper,checking pdf" {
		t.Errorf("steps with liteparse = %q, want model,context,search,scraper,pdf", got)
	}
	if len(checks) != 4 {
		t.Errorf("checks with liteparse = %d, want 4", len(checks))
	}
}

// Doctor names the degoog that answered, says nothing of public instances
// though searxng_url is still auto, and gives each failure its own way out.
func TestDiagnoseDegoog(t *testing.T) {
	status, body := http.StatusOK, ""
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	cfg := Config{SearchEngine: "degoog", DegoogURL: sv.URL, SearXNGURL: "auto", ModelCallTimeout: time.Second}
	for _, tc := range []struct {
		status      int
		body        string
		detail, fix string
		ok, key     bool
	}{
		{200, `{"results":[{"url":"https://a.example","title":"a"}],"engineTimings":[{"name":"Bing","resultCount":1}]}`, "degoog at " + sv.URL + " answered (1 result)", "", true, false},
		{200, `{"results":[],"engineTimings":[]}`, "no web engine", "install a web engine", false, false},
		{200, `{"results":[],"engineTimings":[{"name":"Bing","status":"blocked"}]}`, "Bing (blocked)", "wait a few minutes", false, false},
		{401, `{}`, "unauthorized: degoog at " + sv.URL + ": status 401", "asks for an API key", false, true},
	} {
		status, body = tc.status, tc.body
		c := CheckSearch(context.Background(), cfg)[0]
		if c.OK != tc.ok || c.Warn || c.NeedsKey != tc.key || !strings.HasSuffix(c.Detail, tc.detail) && tc.ok ||
			!strings.Contains(c.Detail, tc.detail) || !strings.Contains(c.Fix, tc.fix) {
			t.Errorf("%d %s: %+v", tc.status, tc.body, c)
		}
	}
	sv.Close()
	if c := CheckSearch(context.Background(), cfg)[0]; c.OK || !strings.Contains(c.Detail, "cannot reach degoog at "+sv.URL) || !strings.Contains(c.Fix, "degoog is running") {
		t.Errorf("unreachable: %+v", c)
	}
}

// Doctor names the OpenSERP that answered, and gives each failure its own
// way out.
func TestDiagnoseOpenSERP(t *testing.T) {
	status, body := http.StatusOK, ""
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	cfg := Config{SearchEngine: "openserp", OpenSERPURL: sv.URL, OpenSERPEngines: "duckduckgo", SearXNGURL: "auto", ModelCallTimeout: time.Second}
	for _, tc := range []struct {
		status      int
		body        string
		detail, fix string
		ok          bool
	}{
		{200, `{"meta":{"engines_responded":["duckduckgo"]},"results":[{"type":"organic","url":"https://a.example","title":"a"}]}`, "OpenSERP at " + sv.URL + " answered (1 result)", "", true},
		{502, `{"error":"all_engines_failed","meta":{"engine_errors":[{"engine":"duckduckgo","error":"captcha_detected"}]}}`, "OpenSERP at " + sv.URL + ": no results, and its engines did not answer: duckduckgo (captcha detected)", "wait a few minutes", false},
		{400, `{"error":"bad_request","reason":"NO_ENGINES"}`, "none of the engines in openserp_engines: duckduckgo", "set openserp_engines", false},
		{200, `{}`, "not an OpenSERP's", "OPENSERP_URL", false},
		{200, `<!doctype html><html><body>Welcome</body></html>`, "OpenSERP at " + sv.URL + ": the answer is not an OpenSERP's (not JSON)", "OPENSERP_URL", false},
	} {
		status, body = tc.status, tc.body
		c := CheckSearch(context.Background(), cfg)[0]
		if c.OK != tc.ok || c.Warn || c.NeedsKey || !strings.Contains(c.Detail, tc.detail) || !strings.Contains(c.Fix, tc.fix) || tc.ok && c.Fix != "" {
			t.Errorf("%d %s: %+v", tc.status, tc.body, c)
		}
	}
	sv.Close()
	if c := CheckSearch(context.Background(), cfg)[0]; c.OK || !strings.Contains(c.Detail, "cannot reach OpenSERP at "+sv.URL) || !strings.Contains(c.Fix, "OpenSERP is running") {
		t.Errorf("unreachable: %+v", c)
	}
}

// slowEngine answers after wait, or fails when its context ends first.
type slowEngine struct {
	name string
	wait time.Duration
}

func (e slowEngine) Name() string { return e.name }

func (e slowEngine) Search(ctx context.Context, _ string) ([]tools.SearchResult, error) {
	select {
	case <-time.After(e.wait):
		return []tools.SearchResult{{URL: "https://a.example"}}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// An OpenSERP whose first engines are slow takes several requests, each with
// the client's own limit. Doctor's and setup's check (CheckSearch) held them
// all to one request's, and failed a search that a run completes.
func TestSearchCheckLetsOpenSERPFallBack(t *testing.T) {
	for name, wantOK := range map[string]bool{"openserp": true, "degoog": false} {
		synctest.Test(t, func(t *testing.T) {
			c, _ := checkEngine(t.Context(), Config{SearchEngine: name}, slowEngine{name, 2 * 90 * time.Second}, false)
			if c.OK != wantOK {
				t.Errorf("%s: %+v", name, c)
			}
		})
	}
}

// With a fallback, doctor checks each engine and says which a run would use:
// a refused first engine is a warning while another answers, and a failure
// when none does or when what failed is a setting, which a run stops at.
func TestDoctorChecksFallbacks(t *testing.T) {
	const (
		searxOK, searxDown = `{"results":[{"url":"https://a.example","title":"a"}]}`, `{"results":[],"unresponsive_engines":[["google","CAPTCHA"]]}`
		dgOK, dgDown       = `{"results":[{"url":"https://b.example","title":"b"}],"engineTimings":[]}`, `{"results":[],"engineTimings":[{"name":"X","status":"blocked"}]}`
		dgBare             = `{"results":[],"engineTimings":[]}`
	)
	serve := func(body *string) string {
		sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, *body)
		}))
		t.Cleanup(sv.Close)
		return sv.URL
	}
	var searx, dg string
	cfg := Config{SearXNGURL: serve(&searx), DegoogURL: serve(&dg), SearchFallback: "degoog", ModelCallTimeout: time.Second}
	const instead = "; a run searches with "
	for _, tc := range []struct {
		engine, fallback, searx, dg string
		marks, names                string
		uses                        string
	}{
		{"searxng", "degoog", searxOK, dgOK, "✓✓", "search fallback", ""},
		{"searxng", "degoog", searxDown, dgOK, "!✓", "search fallback", "degoog"},
		{"searxng", "degoog", searxOK, dgDown, "✓!", "search fallback", ""},
		{"searxng", "degoog", searxDown, dgDown, "✗✗", "search fallback", ""},
		{"degoog", "searxng", searxOK, dgBare, "✗✓", "search fallback", ""},
	} {
		searx, dg = tc.searx, tc.dg
		cfg.SearchEngine, cfg.SearchFallback = tc.engine, tc.fallback
		marks, names := "", []string{}
		checks := CheckSearch(context.Background(), cfg)
		for _, c := range checks {
			names = append(names, c.Name)
			switch {
			case !c.OK:
				marks += "✗"
			case c.Warn:
				marks += "!"
			default:
				marks += "✓"
			}
		}
		if marks != tc.marks || strings.Join(names, " ") != tc.names {
			t.Errorf("%s (%s, %s): %s %v", tc.engine, tc.searx, tc.dg, marks, names)
		}
		if _, uses, _ := strings.Cut(checks[0].Detail, instead); strings.TrimSuffix(uses, " instead") != tc.uses {
			t.Errorf("%s: %q, want a run to use %q", tc.engine, checks[0].Detail, tc.uses)
		}
	}
}

// A fallback that cannot be asked as set up fails its own line alone: the
// ones after it are checked all the same, and no run is said to start.
func TestDoctorChecksPastAFallbackWithNoAddress(t *testing.T) {
	for _, first := range []struct {
		body string
		ok   bool
	}{
		{`{"results":[{"url":"https://a.example","title":"a"}]}`, true},
		{`{"results":[],"unresponsive_engines":[["google","CAPTCHA"]]}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.HasPrefix(r.URL.Path, "/api/") {
				fmt.Fprint(w, `{"results":[{"url":"https://b.example","title":"b"}],"engineTimings":[]}`)
				return
			}
			fmt.Fprint(w, first.body)
		}))
		t.Cleanup(srv.Close)
		got := CheckSearch(context.Background(), Config{SearXNGURL: srv.URL, DegoogURL: srv.URL, SearchFallback: "openserp,degoog", ModelCallTimeout: time.Second})
		if len(got) != 3 {
			t.Fatalf("checks = %+v", got)
		}
		if got[0].OK != first.ok || strings.Contains(got[0].Detail, "a run searches with") {
			t.Errorf("first engine: %+v", got[0])
		}
		if got[1].OK || !strings.Contains(got[1].Detail, "set OPENSERP_URL") {
			t.Errorf("no address: %+v", got[1])
		}
		if !got[2].OK || got[2].Name != "fallback" || !strings.Contains(got[2].Detail, "answered") {
			t.Errorf("the one after it: %+v", got[2])
		}
	}
}

// An OpenSERP that found nothing is a run's answer when there is a fallback:
// doctor warns that it did, and does not say a run would use the next engine.
func TestDoctorTakesAnEmptyOpenSERPAsARunDoes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path != "/mega/search":
			fmt.Fprint(w, `{"results":[{"url":"https://a.example","title":"a"}]}`)
		case r.URL.Query().Get("engines") == "duckduckgo":
			fmt.Fprint(w, `{"meta":{"engines_responded":["duckduckgo"]},"results":[]}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := Config{SearchEngine: "openserp", OpenSERPURL: srv.URL, SearXNGURL: srv.URL, SearchFallback: "searxng", ModelCallTimeout: time.Second}
	got := CheckSearch(context.Background(), cfg)
	if len(got) != 2 || !got[0].OK || !got[0].Warn || !strings.Contains(got[0].Detail, "answered (0 results)") || strings.Contains(got[0].Detail, "a run searches with") {
		t.Errorf("with a fallback: %+v", got)
	}
	cfg.SearchFallback = ""
	if got := CheckSearch(context.Background(), cfg); len(got) != 1 || got[0].OK {
		t.Errorf("alone: %+v", got)
	}
}

// A 429 that a run moves on from fails the engine here too, though its HTML
// page would answer: doctor said the run searched with it. Last in the list,
// or alone, a run asks that page, and so does doctor.
func TestDoctorSwitchesOnA429AsARunDoes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"results":[{"url":"https://b.example","title":"b"}],"engineTimings":[]}`)
		case r.URL.Query().Get("format") == "json":
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<div id="urls"><article class="result"><h3><a href="https://a.example/1">A</a></h3><p class="content">a</p></article></div>`)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := Config{SearXNGURL: srv.URL, DegoogURL: srv.URL, SearchFallback: "degoog", ModelCallTimeout: 5 * time.Second}
	got := CheckSearch(context.Background(), cfg)
	if len(got) != 2 || !got[0].Warn || !strings.HasPrefix(got[0].Detail, "rate-limited: ") || !strings.HasSuffix(got[0].Detail, "; a run searches with degoog instead") || !got[1].OK || got[1].Warn {
		t.Errorf("first of two: %+v", got)
	}
	cfg.SearchEngine, cfg.SearchFallback = "degoog", "searxng"
	if got := CheckSearch(context.Background(), cfg); len(got) != 2 || !got[1].OK || got[1].Warn {
		t.Errorf("last of two: %+v", got)
	}
	cfg.SearchEngine, cfg.SearchFallback = "", ""
	if got := CheckSearch(context.Background(), cfg); len(got) != 1 || !got[0].OK || got[0].Warn {
		t.Errorf("alone: %+v", got)
	}
}

// An engine that answers, but later than planning waits for it, passed with no
// word that the plan is made with the next one.
func TestDoctorSaysWhenPlanningDoesNotWait(t *testing.T) {
	const sec = time.Second
	down, bad := errors.New("down"), fmt.Errorf("%w: key", tools.ErrSearchConfig)
	for name, tc := range map[string]struct {
		took []time.Duration
		errs []error
		line int
		note string
	}{
		"in time":             {[]time.Duration{9 * sec, sec}, []error{nil, nil}, 0, ""},
		"too slow":            {[]time.Duration{12 * sec, sec}, []error{nil, nil}, 0, "; it took 12s, and planning waits 10s for it, then searches with exa"},
		"alone":               {[]time.Duration{30 * sec}, []error{nil}, 0, ""},
		"both too slow":       {[]time.Duration{12 * sec, 11 * sec}, []error{nil, nil}, 0, "; it took 12s, and planning waits 10s for it, then goes on without search results"},
		"next is a bad key":   {[]time.Duration{12 * sec, sec}, []error{nil, bad}, 0, "; it took 12s, and planning waits 10s for it, then stops at exa's setting"},
		"after a quick fail":  {[]time.Duration{0, 12 * sec}, []error{down, nil}, 1, ""},
		"after a hang":        {[]time.Duration{30 * sec, 12 * sec}, []error{down, nil}, 1, "; it took 12s, and planning waits 10s for it, then goes on without search results"},
		"a slow one of three": {[]time.Duration{0, 12 * sec, sec}, []error{down, nil, nil}, 1, "; it took 12s, and planning waits 10s for it, then searches with brave"},
	} {
		t.Run(name, func(t *testing.T) {
			engines := []tools.Searcher{slowEngine{name: "searxng"}, slowEngine{name: "exa"}, slowEngine{name: "brave"}}[:len(tc.took)]
			checks := make([]Check, len(engines))
			notePlanning(checks, tc.errs, engines, tc.took)
			for i, c := range checks {
				want := ""
				if i == tc.line {
					want = tc.note
				}
				if c.Detail != want {
					t.Errorf("line %d: %q, want %q", i, c.Detail, want)
				}
			}
		})
	}
	// Measured on the queries themselves.
	synctest.Test(t, func(t *testing.T) {
		engines := []tools.Searcher{slowEngine{"searxng", 12 * sec}, slowEngine{"degoog", sec}}
		checks, errs := make([]Check, 2), make([]error, 2)
		took := queryEngines(t.Context(), Config{SearchFallback: "degoog"}, engines, checks, errs)
		notePlanning(checks, errs, engines, took)
		if !checks[0].OK || !strings.HasSuffix(checks[0].Detail, "planning waits 10s for it, then searches with degoog") || strings.Contains(checks[1].Detail, "planning") {
			t.Errorf("%+v, %v", checks, took)
		}
	})
}
