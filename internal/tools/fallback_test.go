package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// fakeEngine is a search server whose answer a test changes, counting the
// queries it got.
type fakeEngine struct {
	*httptest.Server
	asked  atomic.Int32
	mu     sync.Mutex
	status int
	body   string
}

func newFakeEngine(t *testing.T, status int, body string) *fakeEngine {
	t.Helper()
	e := &fakeEngine{status: status, body: body}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		e.asked.Add(1)
		e.mu.Lock()
		defer e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(e.status)
		fmt.Fprint(w, e.body)
	}))
	t.Cleanup(e.Close)
	return e
}

func (e *fakeEngine) answer(status int, body string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.status, e.body = status, body
}

const (
	searxPage    = `{"results":[{"title":"Heat pumps","url":"https://a.example/1","content":"heat pumps","engine":"google"}]}`
	searxRefused = `{"results":[],"unresponsive_engines":[["google","Suspended: too many requests"]]}`
	degoogPage   = `{"results":[{"title":"Heat pumps","url":"https://b.example/1","snippet":"heat pumps","source":"DuckDuckGo"}],"engineTimings":[{"name":"DuckDuckGo","resultCount":1,"status":"ok"}]}`
	degoogDown   = `{"results":[],"engineTimings":[{"name":"DuckDuckGo","resultCount":0,"status":"blocked"}]}`
	degoogBare   = `{"results":[],"engineTimings":[]}`
)

// fallbackTools searches SearXNG and then degoog, reading no page. now is the
// clock rests are measured on, and lines the run's log.
func fallbackTools(t *testing.T, searx, degoog string) (st *SearchTools, now *time.Time, lines *[]string) {
	t.Helper()
	st, err := NewSearchToolsFrom(Options{SearXNGURL: searx, Fallback: "degoog", DegoogURL: degoog, Scraper: ScraperNone}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	clock, log := time.Now(), []string{}
	st.chain.now = func() time.Time { return clock }
	st.SetLogger(func(l string) { log = append(log, strings.TrimSpace(l)) })
	return st, &clock, &log
}

// hanging is a SearXNG that never answers.
func hanging(t *testing.T) string {
	t.Helper()
	sv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(sv.Close)
	return sv.URL
}

func grepLines(lines []string, part string) (n int) {
	for _, l := range lines {
		if strings.Contains(l, part) {
			n++
		}
	}
	return n
}

// The search goes on at the second engine, says so once, leaves the first
// alone until its rest is over, and says when it is back.
func TestSearchFallsBackAndReturns(t *testing.T) {
	searx, degoog := newFakeEngine(t, 200, searxRefused), newFakeEngine(t, 200, degoogPage)
	st, now, lines := fallbackTools(t, searx.URL, degoog.URL)
	n := 0
	search := func() *SearchResults {
		t.Helper()
		n++ // another query each time: a repeated one asks no engine
		res, err := st.Search(context.Background(), fmt.Sprintf("heat pumps %d", n), []string{"heat"})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for range 3 {
		if res := search(); res.Engine != "degoog" || len(res.Findings) != 1 || res.Findings[0].Engine != "DuckDuckGo" {
			t.Fatalf("results = %+v", res)
		}
	}
	if searx.asked.Load() != 1 || degoog.asked.Load() != 3 {
		t.Errorf("asked SearXNG %d times and degoog %d, want 1 and 3", searx.asked.Load(), degoog.asked.Load())
	}
	const moved, back = "searxng rate-limited · searching with degoog", "searxng answers again · searching with it"
	if grepLines(*lines, moved) != 1 || grepLines(*lines, back) != 0 {
		t.Errorf("log = %q", *lines)
	}
	*now = now.Add(loadRest)
	// Refused still: asked once more, and nothing changed to say.
	if search().Engine != "degoog" || searx.asked.Load() != 2 || grepLines(*lines, moved) != 1 {
		t.Errorf("after a rest: asked %d, log %q", searx.asked.Load(), *lines)
	}
	*now = now.Add(loadRest)
	searx.answer(200, searxPage)
	if search().Engine != "searxng" || grepLines(*lines, back) != 1 {
		t.Errorf("once it answers: log %q", *lines)
	}
}

// An answer with no results is one: nothing else is asked.
func TestEmptyAnswerDoesNotFallBack(t *testing.T) {
	searx, degoog := newFakeEngine(t, 200, `{"results":[]}`), newFakeEngine(t, 200, degoogPage)
	st, _, _ := fallbackTools(t, searx.URL, degoog.URL)
	if res, err := st.Search(context.Background(), "q", nil); err != nil || res.Engine != "searxng" || degoog.asked.Load() != 0 {
		t.Errorf("%+v, %v; degoog asked %d times", res, err, degoog.asked.Load())
	}
}

// Which failures the next engine is asked for, and which are a setting to fix
// that it would hide.
func TestWhatFallsBack(t *testing.T) {
	keyed := func(code int) error { return fmt.Errorf("Exa: %w", &httpError{Code: code, Keyed: true, Service: true}) }
	for name, tc := range map[string]struct {
		err     error
		setting bool
	}{
		"429":              {&httpError{Code: 429}, false},
		"403":              {&httpError{Code: 403}, false},
		"5xx":              {&httpError{Code: 502}, false},
		"challenge":        {errChallenge, false},
		"engines down":     {&enginesDownError{}, false},
		"unreachable":      {&unreachableError{err: errors.New("x")}, false},
		"timeout":          {context.DeadlineExceeded, false},
		"spent credit":     {keyed(402), false},
		"rejected key":     {keyed(401), true},
		"not a degoog":     {&degoogError{err: errNotDegoog}, true},
		"empty degoog":     {&degoogError{err: errNoWebEngine}, true},
		"not an OpenSERP":  {&openserpError{err: errNotOpenSERP}, true},
		"no such engine":   {&openserpError{err: errNoSuchEngine}, true},
		"not a SearXNG":    {&httpError{Code: 404}, true},
		"one of two wrong": {&poolError{total: 2, errs: []error{&httpError{Code: 404}, &httpError{Code: 429}}}, false},
		"both wrong":       {&poolError{total: 2, errs: []error{&httpError{Code: 404}, &httpError{Code: 404}}}, true},
	} {
		if got := SettingFailure(tc.err); got != tc.setting {
			t.Errorf("%s: setting failure %v, want %v", name, got, tc.setting)
		}
	}
}

// A setting to fix ends the search with its own message, each time.
func TestSettingFailureIsNotCovered(t *testing.T) {
	bad, good := newFakeEngine(t, 200, degoogBare), newFakeEngine(t, 200, searxPage)
	st, err := NewSearchToolsFrom(Options{Engine: "degoog", DegoogURL: bad.URL, Fallback: "searxng", SearXNGURL: good.URL}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := st.Search(context.Background(), "q", nil); !errors.Is(err, errNoWebEngine) || EngineFailures(err) != nil ||
			!errors.Is(err, ErrSearchConfig) || !SettingStopped(err) {
			t.Errorf("err = %v", err)
		}
	}
	if bad.asked.Load() != 2 || good.asked.Load() != 0 {
		t.Errorf("asked %d and %d", bad.asked.Load(), good.asked.Load())
	}
}

// With every engine failing, the error names each and why, and the next
// query asks none of them.
func TestEveryEngineFailing(t *testing.T) {
	searx, degoog := newFakeEngine(t, 200, searxRefused), newFakeEngine(t, 200, degoogDown)
	st, _, _ := fallbackTools(t, searx.URL, degoog.URL)
	_, err := st.Search(context.Background(), "q", nil)
	if err == nil || !strings.Contains(err.Error(), "searxng rate-limited: ") || !strings.Contains(err.Error(), "google (Suspended") ||
		!strings.Contains(err.Error(), "; degoog unavailable: ") || !strings.Contains(err.Error(), "DuckDuckGo (blocked)") {
		t.Errorf("err = %v", err)
	}
	if SearchStatus(err) != "rate-limited" || SearchResting(err) || st.FailedLabel(err) != "searxng rate-limited, degoog unavailable" {
		t.Errorf("status %q, label %q", SearchStatus(err), st.FailedLabel(err))
	}
	_, err = st.Search(context.Background(), "q", nil)
	if !SearchResting(err) || !strings.HasPrefix(err.Error(), "not searched: ") || searx.asked.Load() != 1 || degoog.asked.Load() != 1 {
		t.Errorf("second query: %v; asked %d and %d", err, searx.asked.Load(), degoog.asked.Load())
	}
}

// A run that ends mid-search blames no engine.
func TestCancelledSearchDoesNotFallBack(t *testing.T) {
	degoog := newFakeEngine(t, 200, degoogPage)
	ctx, cancel := context.WithCancel(context.Background())
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	t.Cleanup(slow.Close)
	st, _, _ := fallbackTools(t, slow.URL, degoog.URL)
	if _, err := st.Search(ctx, "q", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if degoog.asked.Load() != 0 || st.chain.members[0].resting(time.Now()) != nil {
		t.Error("the engine was blamed for the run's end")
	}
}

// Each engine has its own limit: a 429 of the first pauses only its own
// searches, and the ones queued for it move on instead of waiting that out.
func TestFallbackHasItsOwnLimit(t *testing.T) {
	var asked atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	searx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked.Add(1) == 1 {
			close(entered)
			<-release
		}
		w.Header().Set("Retry-After", "50")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(searx.Close)
	degoog := newFakeEngine(t, 200, degoogPage)
	// Exa stands first: a SearXNG's 429 has its HTML page asked too.
	st, _, _ := fallbackTools(t, "http://unused.example", degoog.URL)
	exa := NewExaClient(searx.URL, "k", 0)
	st.Engine, st.chain.members[0].engine = exa, exa
	keys := map[string]*limit.Limiter{}
	st.SetLimiters(func(name, url string) *limit.Limiter {
		l := limit.New(limit.Options{Name: "search", Ceiling: 1, Deferred: true})
		keys[name+" "+url] = l
		return l
	})
	if len(keys) != 2 || keys["exa "] == nil || keys["degoog "+degoog.URL] == nil {
		t.Fatalf("limits for %v", keys)
	}
	st.SetLogger(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make([]error, 3)
	run := func(i int) { _, errs[i] = st.Search(ctx, fmt.Sprintf("heat pumps %d", i), []string{"heat"}) }
	wg.Go(func() { run(0) })
	<-entered
	wg.Go(func() { run(1) })
	wg.Go(func() { run(2) })
	time.Sleep(50 * time.Millisecond) // let them queue; the outcome holds either way
	close(release)
	wg.Wait()
	if slices.ContainsFunc(errs, func(e error) bool { return e != nil }) || asked.Load() != 1 || degoog.asked.Load() != 3 {
		t.Errorf("errors %v; asked the first %d times, degoog %d", errs, asked.Load(), degoog.asked.Load())
	}
}

// A site no engine indexes comes back as "engines down" from a SearXNG with
// one engine suspended: the check asks the next engine, which it says once for
// all its sites, and does not bench the first for the run.
func TestDomainCheckDoesNotBenchTheEngine(t *testing.T) {
	searx, degoog := newFakeEngine(t, 200, searxRefused), newFakeEngine(t, 200, degoogPage)
	st, _, lines := fallbackTools(t, searx.URL, degoog.URL)
	old := probeRetryWait
	probeRetryWait = time.Millisecond
	t.Cleanup(func() { probeRetryWait = old })
	var early []string
	st.OnSwitch = func(l string) { early = append(early, l) }
	got := st.CheckDomains(context.Background(), []string{"b.example", "c.example"})
	if len(got) != 2 || got[0].Status != DomainSnippetOnly {
		t.Errorf("check = %+v", got)
	}
	if st.chain.members[0].resting(time.Now()) != nil {
		t.Error("benched by the check")
	}
	if len(early) != 1 || early[0] != "searxng rate-limited · the site check also asks degoog" || len(*lines) != 0 {
		t.Errorf("reported %q; log %q", early, *lines)
	}
	// The run has not moved: its own first switch is still to be said.
	if _, err := st.Search(context.Background(), "heat pumps", []string{"heat"}); err != nil || grepLines(*lines, "searxng rate-limited · searching with degoog") != 1 {
		t.Errorf("%v; log %q", err, *lines)
	}
}

// A fallback that cannot work is refused before a run starts; a hosted one
// is there only when named, and searxng only with an address of its own.
func TestFallbackSettings(t *testing.T) {
	base := Options{SearXNGURL: "http://box:8888", DegoogURL: "http://dg:4444", ExaAPIKey: "k", BraveAPIKey: "k"}
	for _, tc := range []struct {
		change func(*Options)
		names  string
		err    string
	}{
		{func(*Options) {}, "", ""},
		{func(o *Options) { o.Fallback = "off" }, "", ""},
		{func(o *Options) { o.Fallback = " Degoog, exa,degoog ,searxng" }, "degoog exa", ""},
		{func(o *Options) { o.Engine, o.Fallback = "degoog", "searxng" }, "searxng", ""},
		{func(o *Options) { o.Engine, o.Fallback, o.SearXNGUnset = "degoog", "searxng", true }, "", "set SEARXNG_URL"},
		{func(o *Options) { o.Fallback, o.SearXNGURL = "exa", "auto" }, "exa", ""},
		{func(o *Options) { o.Fallback, o.SearXNGURL = "exa", "http://a:1, https://b:2/x" }, "exa", ""},
		// A typo is not a server that is down, wherever searxng stands.
		{func(o *Options) { o.Fallback, o.SearXNGURL = "exa", "localhost:8888" }, "", "searxng_url: want auto, or http://"},
		{func(o *Options) { o.Fallback, o.SearXNGURL = "exa", "http://a:1,b:2" }, "", "searxng_url: want auto"},
		{func(o *Options) { o.Fallback, o.SearXNGURL = "exa", "http://" }, "", "searxng_url: want auto"},
		{func(o *Options) { o.Engine, o.Fallback, o.SearXNGURL = "degoog", "searxng", "box:8888" }, "", "searxng_url: want auto"},
		// Copied from a browser, with what follows the address.
		{func(o *Options) { o.Fallback, o.SearXNGURL = "exa", "http://a:1/?q=tides" }, "", "searxng_url: want the service's address alone"},
		{func(o *Options) { o.Fallback, o.SearXNGURL = "exa", "http://a:1,http://b:2/#top" }, "", "searxng_url: want the service's address alone"},
		{func(o *Options) { o.Fallback, o.DegoogURL = "degoog", "http://dg:4444/?q=tides" }, "", "degoog_url: want the service's address alone"},
		{func(o *Options) { o.Fallback, o.OpenSERPURL = "openserp", "http://os:7000/#x" }, "", "openserp_url: want the service's address alone"},
		{func(o *Options) { o.SearXNGURL = "http://a:1/?q=tides" }, "", ""},
		{func(o *Options) { o.Engine, o.DegoogURL = "degoog", "http://dg:4444/?q=tides" }, "", ""},
		// With one engine it fails at the first search, as it always has.
		{func(o *Options) { o.SearXNGURL = "localhost:8888" }, "", ""},
		{func(o *Options) { o.Fallback = "bing" }, "", `search_fallback: unknown "bing"`},
		{func(o *Options) { o.Fallback = "openserp" }, "", "search_fallback openserp: set OPENSERP_URL"},
		{func(o *Options) { o.Fallback = "tavily" }, "", "search_fallback tavily: no API key: set TAVILY_API_KEY"},
	} {
		o := base
		tc.change(&o)
		st, err := NewSearchToolsFrom(o, 0)
		if tc.err != "" {
			if !errors.Is(err, ErrSearchConfig) || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: err = %v, want %q", o.Fallback, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		if st.chain != nil {
			for _, m := range st.chain.members[1:] {
				names = append(names, m.engine.Name())
			}
		}
		if got := strings.Join(names, " "); got != tc.names {
			t.Errorf("%q: %q, want %q", o.Fallback, got, tc.names)
		}
	}
	// Exa brings its pages' text and needs no reader; degoog behind it does.
	for fallback, reads := range map[string]bool{"": false, "tavily": false, "degoog": true} {
		s, err := NewScraper(Options{Engine: "exa", Fallback: fallback}, 0)
		if err != nil || (s != nil) != reads {
			t.Errorf("exa with %q: scraper %v, %v", fallback, s, err)
		}
	}
}

// A switch the planner's search makes is reported when it happens, once: the
// run's first search repeats nothing, also when the first engine is back.
func TestSwitchWhilePlanningIsReportedOnce(t *testing.T) {
	searx, degoog := newFakeEngine(t, 200, searxRefused), newFakeEngine(t, 200, degoogPage)
	st, now, lines := fallbackTools(t, searx.URL, degoog.URL)
	var early []string
	st.OnSwitch = func(l string) { early = append(early, l) }
	for _, q := range []string{"q", "q archived"} {
		if res, err := st.Leads(context.Background(), q, 5); err != nil || len(res) != 1 {
			t.Fatalf("leads %v, %v", res, err)
		}
	}
	if len(early) != 1 || early[0] != "searxng rate-limited · searching with degoog" || len(*lines) != 0 {
		t.Fatalf("while planning: %q; log %q", early, *lines)
	}
	*now = now.Add(loadRest)
	searx.answer(200, searxPage)
	if _, err := st.Search(context.Background(), "heat pumps", []string{"heat"}); err != nil {
		t.Fatal(err)
	}
	if len(early) != 1 || grepLines(*lines, "searching with degoog") != 0 || grepLines(*lines, "searxng answers again") != 1 {
		t.Errorf("in the run: %q; log %q", early, *lines)
	}
}

// openserpFirst searches OpenSERP and then SearXNG.
func openserpFirst(t *testing.T, reply openserpReply, searx string) *SearchTools {
	t.Helper()
	sv, _ := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": reply, "google": openserpFailed("captcha_detected", "captcha")})
	st, err := NewSearchToolsFrom(Options{Engine: "openserp", OpenSERPURL: sv.URL, Fallback: "searxng", SearXNGURL: searx, Scraper: ScraperNone}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// OpenSERP names the engine that searched and found nothing: that is an
// answer, whatever the engine after it did. An engine it does not name, or
// one whose links it could not read, is a failure still.
func TestOpenSERPFindingNothingIsAnAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		reply  openserpReply
		answer bool
	}{
		"found nothing":    {openserpBody(`"duckduckgo"`, ""), true},
		"none responded":   {openserpBody("", ""), false},
		"unreadable links": {openserpBody(`"duckduckgo"`, openserpGoto), false},
		"refused":          {openserpFailed("blocked", "blocked"), false},
	} {
		searx := newFakeEngine(t, 200, searxPage)
		st := openserpFirst(t, tc.reply, searx.URL)
		res, err := st.Search(context.Background(), "heat pumps", []string{"heat"})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		resting := st.chain.members[0].resting(time.Now()) != nil
		if (res.Engine == "openserp") != tc.answer || (searx.asked.Load() == 0) != tc.answer || resting == tc.answer {
			t.Errorf("%s: answered by %s, SearXNG asked %d times, resting %v", name, res.Engine, searx.asked.Load(), resting)
		}
	}
	// Without a fallback the client's own word stands: a failed search.
	sv, _ := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": openserpBody(`"duckduckgo"`, ""), "google": openserpBody(`"google"`, "")})
	st, err := NewSearchToolsFrom(Options{Engine: "openserp", OpenSERPURL: sv.URL, Scraper: ScraperNone}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Search(context.Background(), "q", nil); err == nil {
		t.Error("without a fallback: no error")
	}
}

// How long an engine rests, by the answer it gave: SearXNG and degoog report
// a CAPTCHA or a block of their own engines in a 200.
func TestRestByUpstreamRefusal(t *testing.T) {
	degoogSays := func(status ...string) string {
		var parts []string
		for _, s := range status {
			parts = append(parts, fmt.Sprintf(`{"name":"E","resultCount":0,"status":%q}`, s))
		}
		return `{"results":[],"engineTimings":[` + strings.Join(parts, ",") + `]}`
	}
	searxSays := func(why ...string) string {
		var parts []string
		for _, w := range why {
			parts = append(parts, fmt.Sprintf(`["e",%q]`, w))
		}
		return `{"results":[],"unresponsive_engines":[` + strings.Join(parts, ",") + `]}`
	}
	for _, tc := range []struct {
		engine, body string
		want         time.Duration
	}{
		{"searxng", searxSays("CAPTCHA"), refusalRest},
		{"searxng", searxSays("Suspended: CAPTCHA", "Suspended: access denied"), refusalRest},
		{"searxng", searxSays("Suspended: too many requests"), loadRest},
		{"searxng", searxSays("timeout"), loadRest},
		// One of them can answer as soon as its own trouble passes.
		{"searxng", searxSays("CAPTCHA", "timeout"), loadRest},
		{"degoog", degoogSays("blocked"), refusalRest},
		{"degoog", degoogSays("interstitial", "captcha"), refusalRest},
		{"degoog", degoogSays("rate_limited"), loadRest},
		{"degoog", degoogSays("blocked", "ok"), loadRest},
	} {
		sv := newFakeEngine(t, 200, tc.body)
		e, err := NewEngine(Options{Engine: tc.engine, SearXNGURL: sv.URL, DegoogURL: sv.URL}, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, searchErr := e.Search(context.Background(), "q")
		if got := engineRest(searchErr); searchErr == nil || got != tc.want {
			t.Errorf("%s %s: rests %v, want %v (%v)", tc.engine, tc.body, got, tc.want, searchErr)
		}
	}
	for reply, want := range map[openserpReply]time.Duration{
		openserpFailed("captcha_detected", "captcha"):              refusalRest,
		openserpFailed("blocked", "blocked"):                       refusalRest,
		openserpFailed("blocked", "rate_limited: 429 from engine"): loadRest,
		openserpFailed("search_timeout", "timeout"):                loadRest,
	} {
		if got := engineRest(openserpErr(t, reply)); got != want {
			t.Errorf("openserp %s: rests %v, want %v", reply.body, got, want)
		}
	}
	captcha := func() error { return newEnginesDown([][]string{{"google", "CAPTCHA"}}) }
	if got := engineRest(&poolError{total: 2, errs: []error{captcha(), errChallenge}}); got != refusalRest {
		t.Errorf("a pool refused throughout rests %v", got)
	}
	if got := engineRest(&poolError{total: 2, errs: []error{captcha(), context.DeadlineExceeded}}); got != loadRest {
		t.Errorf("a pool with a slow instance rests %v", got)
	}
}

// Results say which engine they came from only where there were several.
func TestBackendOfResults(t *testing.T) {
	searx, degoog := newFakeEngine(t, 200, searxRefused), newFakeEngine(t, 200, degoogPage)
	st, _, _ := fallbackTools(t, searx.URL, degoog.URL)
	if res, err := st.Search(context.Background(), "heat pumps", []string{"heat"}); err != nil || res.Backend != "degoog" {
		t.Errorf("%+v, %v", res, err)
	}
	searx.answer(200, searxPage)
	alone, err := NewSearchToolsFrom(Options{SearXNGURL: searx.URL, Scraper: ScraperNone}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := alone.Search(context.Background(), "heat pumps", []string{"heat"}); err != nil || res.Engine != "searxng" || res.Backend != "" {
		t.Errorf("one engine: %+v, %v", res, err)
	}
}

// limited is st with a search limit of its own for each engine, as a run has.
func limited(st *SearchTools) *SearchTools {
	st.SetLimiters(func(string, string) *limit.Limiter {
		return limit.New(limit.Options{Name: "search", Ceiling: 3, Deferred: true})
	})
	return st
}

// tooMany is a SearXNG that answers every request with a 429 to wait a minute
// out, counting its JSON and its HTML requests.
func tooMany(t *testing.T) (url string, json, html *atomic.Int32) {
	t.Helper()
	json, html = &atomic.Int32{}, &atomic.Int32{}
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "json" {
			json.Add(1)
		} else {
			html.Add(1)
		}
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(sv.Close)
	return sv.URL, json, html
}

// A SearXNG's 429 has its HTML page asked once the pause is over. With another
// engine to ask, the query goes there at once: the planner's searches ended,
// a minute's pause ahead of them, with the second engine never asked.
func TestRateLimitedSearXNGIsNotWaitedOut(t *testing.T) {
	url, json, html := tooMany(t)
	for name, addr := range map[string]string{"one": url, "a pool": url + "," + url + "/x"} {
		json.Store(0)
		degoog := newFakeEngine(t, 200, degoogPage)
		st, _, _ := fallbackTools(t, addr, degoog.URL)
		limited(st).SetLogger(nil)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i := range errs {
			wg.Go(func() { _, errs[i] = st.Leads(ctx, fmt.Sprintf("heat pumps %d", i), 5) })
		}
		wg.Wait()
		cancel()
		if slices.ContainsFunc(errs, func(e error) bool { return e != nil }) || degoog.asked.Load() != 4 {
			t.Errorf("%s: %v; degoog asked %d times", name, errs, degoog.asked.Load())
		}
		if html.Load() != 0 || json.Load() > 3 {
			t.Errorf("%s: %d JSON and %d HTML requests in the pause", name, json.Load(), html.Load())
		}
		m := st.chain.members[0]
		if why := m.resting(time.Now()); SearchStatus(why) != "rate-limited" || m.resting(time.Now().Add(loadRest)) != nil {
			t.Errorf("%s: rests for %v", name, why)
		}
	}
}

// A pause another query's 429 set is the limit's, not this instance's answer:
// its refused JSON, which its HTML page makes up for, is no block.
func TestPauseBeforeTheHTMLPageIsARateLimit(t *testing.T) {
	var st *SearchTools
	var asked atomic.Int32
	searx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		other, err := st.chain.members[0].limiter.Acquire(context.Background())
		if err != nil {
			t.Error(err)
		}
		other.RateLimited(time.Minute)
		other.Done(limit.Applied, 0)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(searx.Close)
	degoog := newFakeEngine(t, 200, degoogPage)
	st, _, _ = fallbackTools(t, searx.URL, degoog.URL)
	res, err := limited(st).Search(context.Background(), "heat pumps", []string{"heat"})
	if err != nil || res.Engine != "degoog" || asked.Load() != 1 {
		t.Fatalf("%+v, %v; asked %d", res, err, asked.Load())
	}
	why := st.chain.members[0].resting(time.Now())
	if SearchStatus(why) != "rate-limited" || engineRest(why) != loadRest || !strings.Contains(why.Error(), "holds searches for another") {
		t.Errorf("rests for %v", why)
	}
}

// With no engine left to ask, the pause is waited out as it is without a
// fallback, and the HTML page asked.
func TestLastEngineWaitsOutItsPause(t *testing.T) {
	searx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "json" {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<div id="urls"><article class="result"><h3><a href="https://a.example/1">Heat pumps</a></h3><p class="content">heat pumps</p></article></div>`)
	}))
	t.Cleanup(searx.Close)
	degoog := newFakeEngine(t, 200, degoogDown)
	st, err := NewSearchToolsFrom(Options{Engine: "degoog", DegoogURL: degoog.URL, Fallback: "searxng", SearXNGURL: searx.URL, Scraper: ScraperNone}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := limited(st).Search(context.Background(), "heat pumps", []string{"heat"}); err != nil || res.Engine != "searxng" || len(res.Findings) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
}

// DuckDuckGo's word that it found nothing stands when the engine after it
// fails in a way that ends OpenSERP's own list, or has only links that
// OpenSERP could not resolve.
func TestOpenSERPFindingNothingOutlastsALaterFailure(t *testing.T) {
	for name, google := range map[string]openserpReply{"failed": {500, "boom"}, "unresolved links": openserpBody(`"google"`, openserpGoto)} {
		t.Run(name, func(t *testing.T) { openserpEmptyThen(t, google) })
	}
}

func openserpEmptyThen(t *testing.T, google openserpReply) {
	t.Helper()
	sv, _ := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": openserpBody(`"duckduckgo"`, ""), "google": google})
	searx := newFakeEngine(t, 200, searxPage)
	o := Options{Engine: "openserp", OpenSERPURL: sv.URL, Fallback: "searxng", SearXNGURL: searx.URL, Scraper: ScraperNone}
	st, err := NewSearchToolsFrom(o, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := st.Search(context.Background(), "q", nil); err != nil || res.Engine != "openserp" || searx.asked.Load() != 0 || st.chain.members[0].resting(time.Now()) != nil {
		t.Errorf("%+v, %v; SearXNG asked %d times", res, err, searx.asked.Load())
	}
	o.Fallback = ""
	if st, err = NewSearchToolsFrom(o, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Search(context.Background(), "q", nil); err == nil {
		t.Errorf("without a fallback: %v", err)
	}
}

// An engine that hangs takes its share of a search's time, not all of it: the
// planner's ended with the next engine never asked.
func TestSlowEngineLeavesTimeForTheNext(t *testing.T) {
	degoog := newFakeEngine(t, 200, degoogPage)
	st, _, lines := fallbackTools(t, hanging(t), degoog.URL)
	st.Engine.(*SearXNGClient).HTTPClient.Timeout = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := limited(st).Leads(ctx, "heat pumps", 5)
	if err != nil || len(res) != 1 || degoog.asked.Load() != 1 || ctx.Err() != nil {
		t.Fatalf("%v, %v; degoog asked %d times", res, err, degoog.asked.Load())
	}
	if why := st.chain.members[0].resting(time.Now()); why == nil || !strings.Contains(why.Error(), "no answer within 1s") {
		t.Errorf("rests for %v", why)
	}
	if grepLines(*lines, "searching with degoog") != 1 {
		t.Errorf("log %q", *lines)
	}
}

// A search called off while the first engine hangs ends there.
func TestSlowEngineAndACancelledSearch(t *testing.T) {
	degoog := newFakeEngine(t, 200, degoogPage)
	st, _, _ := fallbackTools(t, hanging(t), degoog.URL)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := limited(st).Leads(ctx, "q", 5); !errors.Is(err, context.Canceled) || degoog.asked.Load() != 0 || st.chain.members[0].resting(time.Now()) != nil {
		t.Errorf("%v; degoog asked %d times", err, degoog.asked.Load())
	}
}

// A query that runs out of time behind others in an engine's queue goes to
// the next engine, which the log says with the reason, and the first is not
// benched.
func TestQueuedOutQueryDoesNotBenchTheEngine(t *testing.T) {
	searx, degoog := newFakeEngine(t, 200, searxPage), newFakeEngine(t, 200, degoogPage)
	st, _, lines := fallbackTools(t, searx.URL, degoog.URL)
	st.SetLimiters(func(string, string) *limit.Limiter {
		return limit.New(limit.Options{Name: "search", Ceiling: 1, Deferred: true})
	})
	busy, err := st.Limiter.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Done(limit.Success, 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if res, err := st.Leads(ctx, "heat pumps", 5); err != nil || len(res) != 1 || degoog.asked.Load() != 1 {
		t.Errorf("%v, %v; degoog asked %d times", res, err, degoog.asked.Load())
	}
	if why := st.chain.members[0].resting(time.Now()); why != nil || len(*lines) != 1 || grepLines(*lines, "searxng queue timed out · this search goes to degoog") != 1 {
		t.Errorf("rests for %v; log %q", why, *lines)
	}
}

// DuckDuckGo's word that it has nothing on a site is the domain check's
// answer too: no pages, not a search that failed, and no other engine asked.
func TestDomainCheckTakesOpenSERPsEmptyAnswer(t *testing.T) {
	old := probeRetryWait
	probeRetryWait = time.Millisecond
	t.Cleanup(func() { probeRetryWait = old })
	sv, _ := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": openserpBody(`"duckduckgo"`, ""), "google": openserpBody(`"google"`, openserpGoto)})
	searx := newFakeEngine(t, 200, searxPage)
	st, err := NewSearchToolsFrom(Options{Engine: "openserp", OpenSERPURL: sv.URL, Fallback: "searxng", SearXNGURL: searx.URL, Scraper: ScraperNone}, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := st.CheckDomains(context.Background(), []string{"site.invalid"})
	if len(got) != 1 || got[0].Status != DomainUnindexed || !strings.HasPrefix(got[0].Detail, "openserp returned no pages on it") || searx.asked.Load() != 0 {
		t.Errorf("%+v; SearXNG asked %d times", got, searx.asked.Load())
	}
}

// An address that serves another app is a setting to fix: taken for an outage,
// it sent every query to the next engine. A bot challenge, or an answer that
// broke off, has the next engine asked.
func TestAnotherServersAnswerIsNotAnOutage(t *testing.T) {
	const challenge, other, broken = "challenge", "setting", "unavailable"
	page := func(title, body string) string {
		return "\n<!doctype html><html><head><title>" + title + "</title></head><body>" + body + "</body></html>"
	}
	all := []string{EngineSearXNG, EngineDegoog, EngineOpenSERP}
	api, searx := all[1:], all[:1]
	for name, tc := range map[string]struct {
		body, want string
		engines    []string
	}{
		"a landing page":      {page("Invented Wiki", "Welcome"), other, all},
		"no title":            {page("", "Welcome"), other, all},
		"an app's shell":      {page("Invented App", `<div id="root"></div><script src="/app.js"></script>`), other, all},
		"a soft 404":          {page("404 — Page not found", "Nothing here."), other, all},
		"long docs":           {page("Invented Docs", strings.Repeat("How to add a CAPTCHA to a form. ", 80)), other, all},
		"other JSON":          {`["welcome"]`, other, all},
		"a JSON error":        {`{"error":"no such route"}`, other, all},
		"other results":       {`{"results":{"total":0}}`, other, all},
		"a path echoed":       {page("404 - Page not found", "No page at /searxng/search?q=heat+pumps"), other, all},
		"blocked":             {page("Request Blocked", "Your organization's policy does not allow this."), challenge, all},
		"blocked, in text":    {page("example.org", "<p>This request has been blocked by the web filter.</p>"), challenge, all},
		"forbidden":           {page("403 Forbidden", ""), challenge, all},
		"a proxy's outage":    {page("503 Service Unavailable", "nginx"), broken, all},
		"maintenance":         {page("Down for maintenance", "Back soon."), broken, all},
		"outage in a heading": {page("Example Search", "<h1>503 Service Unavailable</h1>"), broken, all},
		"upkeep in its text":  {page("Example Search", "<h1>We are under maintenance</h1><p>Please try later.</p>"), broken, all},
		"an app on upkeep":    {page("Maintenance Tracker", "Vehicle maintenance, in one place."), other, all},
		"IIS's not found": {page("404 - File or directory not found.",
			"The resource you are looking for might have been removed, had its name changed, or is temporarily unavailable."), other, all},
		"IIS's, titled otherwise": {page("Example Search",
			"<h2>404 - File or directory not found.</h2>The resource you are looking for is temporarily unavailable."), other, all},
		"long docs on outages": {page("Invented Docs", strings.Repeat("What a 503 Service Unavailable means. ", 80)), other, all},
		"SearXNG's own page":   {`<html><head><meta name="generator" content="searxng/2026.1.1"><title>SearXNG</title></head><body>Search</body></html>`, challenge, searx},
		"verify":               {page("Verify you are human", ""), challenge, all},
		"named in its text":    {page("example.org", "<h1>Security check</h1><p>Verify you are human by completing the action below.</p>"), challenge, all},
		"without scripts":      {page("example.org", "<noscript>Enable JavaScript and cookies to continue</noscript>"), challenge, all},
		"Anubis":               {page("Making sure you're not a bot!", ""), challenge, all},
		"in another language":  {page("Un momento…", "<script>window._cf_chl_opt={}</script>"), challenge, all},
		"a script alone":       {`<script>document.cookie = "a=1"; window.location.reload();</script>`, broken, api},
		"cut short":            {`{"results":[{"title":"He`, broken, all},
		"empty":                {"", broken, all},
		"garbage":              {"\x00\x01", broken, all},
	} {
		for _, engine := range tc.engines {
			html := strings.HasPrefix(strings.TrimSpace(tc.body), "<")
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", map[bool]string{true: "text/html", false: "application/json"}[html])
				fmt.Fprint(w, tc.body)
			}))
			t.Cleanup(first.Close)
			next := newFakeEngine(t, 200, `{"results":[{"title":"Heat pumps","url":"https://a.example/1","text":"heat pumps"}]}`)
			st, err := NewSearchToolsFrom(Options{Engine: engine, SearXNGURL: first.URL, DegoogURL: first.URL, OpenSERPURL: first.URL,
				Fallback: "exa", ExaAPIKey: "k", Scraper: ScraperNone}, 0)
			if err != nil {
				t.Fatal(err)
			}
			st.chain.members[1].engine.(*ExaClient).BaseURL = next.URL
			_, err = st.Search(context.Background(), "heat pumps", []string{"heat"})
			setting := tc.want == other
			if SettingStopped(err) != setting || (err != nil) != setting || (next.asked.Load() == 0) != setting {
				t.Errorf("%s, %s: %v; the next engine asked %d times", engine, name, err, next.asked.Load())
			}
			if setting && !strings.Contains(EngineFix(err), "_URL)") {
				t.Errorf("%s, %s: fix %q", engine, name, EngineFix(err))
			}
			if why := st.chain.members[0].resting(time.Now()); !setting && SearchStatus(why) != tc.want {
				t.Errorf("%s, %s: rests for %v, want %s", engine, name, why, tc.want)
			}
		}
	}
}

// A pool is a wrong address only when each of its instances is, and a search
// of one engine reads such a page as it always did.
func TestAnotherServersPageInAPoolAndAlone(t *testing.T) {
	serve := func(title string) string {
		sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, "<html><title>%s</title></html>", title)
		}))
		t.Cleanup(sv.Close)
		return sv.URL
	}
	wrong, wrong2, challenge := serve("Invented Wiki"), serve("404 — Page not found"), serve("Just a moment...")
	for urls, setting := range map[string]bool{wrong + "," + wrong2: true, wrong + "," + challenge: false} {
		degoog := newFakeEngine(t, 200, degoogPage)
		st, _, _ := fallbackTools(t, urls, degoog.URL)
		if _, err := st.Search(context.Background(), "heat pumps", nil); SettingStopped(err) != setting || (degoog.asked.Load() == 0) != setting {
			t.Errorf("%s: %v; degoog asked %d times", urls, err, degoog.asked.Load())
		}
	}
	_, err := NewSearXNGClient(wrong, 0).Search(context.Background(), "q")
	if !errors.Is(err, errChallenge) || err.Error() != wrong+": "+errChallenge.Error() {
		t.Errorf("SearXNG alone: %v", err)
	}
	// An empty answer is one, with fallbacks too; another JSON is one only alone.
	for body, asked := range map[string]bool{`{"results":[]}`: true, `{"error":"no such route"}`: false} {
		srv := newFakeEngine(t, 200, body)
		if res, err := NewSearXNGClient(srv.URL, 0).Search(context.Background(), "q"); err != nil || len(res) != 0 {
			t.Errorf("SearXNG alone, %s: %v, %v", body, res, err)
		}
		degoog := newFakeEngine(t, 200, degoogPage)
		st, _, _ := fallbackTools(t, srv.URL, degoog.URL)
		if _, err := st.Leads(context.Background(), "q", 5); (err == nil) != asked || degoog.asked.Load() != 0 {
			t.Errorf("%s: %v; degoog asked %d times", body, err, degoog.asked.Load())
		}
	}
	if _, err = NewDegoogClient(wrong, "", 0).Search(context.Background(), "q"); err == nil || !strings.HasPrefix(err.Error(), "decode degoog response: invalid character '<'") {
		t.Errorf("degoog alone: %v", err)
	}
}

// A proxy's outage page rests the engine for an outage's two minutes, and so
// each instance of a pool, the reader's own or public: rested as a challenge,
// the pool stayed off for ten, as it did when another instance was challenged.
// A search of one engine still reads the page as it did.
func TestOutagePageRestsSearXNGForAnOutage(t *testing.T) {
	var asked atomic.Int32
	serve := func(title string) string {
		sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked.Add(1)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, "<html><title>%s</title><body>nginx</body></html>", title)
		}))
		t.Cleanup(sv.Close)
		return sv.URL
	}
	down, down2, challenge, other := serve("503 Service Unavailable"), serve("Down for maintenance"), serve("Just a moment..."), serve("Invented Wiki")
	heading := serve("Example Search</title><h1>503 Service Unavailable</h1><title>")
	for name, tc := range map[string]struct {
		instances []string
		public    bool
		says      string
		rest      time.Duration
	}{
		"one":                      {[]string{down}, false, "unavailable", loadRest},
		"pool":                     {[]string{down, down2}, false, "unavailable", loadRest},
		"pool, one challenged":     {[]string{challenge, down}, false, "", loadRest},
		"pool, all challenged":     {[]string{challenge, serve("Just a moment...")}, false, "challenge", refusalRest},
		"public":                   {[]string{down, down2}, true, "unavailable", loadRest},
		"public, in a heading":     {[]string{heading}, true, "unavailable", loadRest},
		"public, one challenged":   {[]string{challenge, down}, true, "", loadRest},
		"public, all challenged":   {[]string{challenge, serve("Just a moment...")}, true, "challenge", refusalRest},
		"public, unrelated pages":  {[]string{other, serve("404 - Page not found")}, true, "challenge", refusalRest},
		"public, a lone unrelated": {[]string{other}, true, "challenge", refusalRest},
	} {
		t.Run(name, func(t *testing.T) {
			urls := strings.Join(tc.instances, ",")
			if tc.public {
				urls = "auto"
			}
			degoog := newFakeEngine(t, 200, degoogPage)
			st, now, lines := fallbackTools(t, urls, degoog.URL)
			pool := st.Engine.(*SearXNGClient)
			pool.now = func() time.Time { return *now }
			if tc.public {
				pool.discover = func(context.Context) ([]string, error) { return tc.instances, nil }
			}
			// search reports whether SearXNG was asked before degoog answered.
			n := 0
			search := func() bool {
				t.Helper()
				before := asked.Load()
				n++
				if res, err := st.Search(context.Background(), fmt.Sprintf("heat pumps %d", n), []string{"heat"}); err != nil || res.Engine != "degoog" {
					t.Fatalf("%+v, %v", res, err)
				}
				return asked.Load() != before
			}
			if !search() || grepLines(*lines, "searxng "+tc.says) != 1 || grepLines(*lines, "searching with degoog") != 1 {
				t.Errorf("log %q", *lines)
			}
			*now = now.Add(tc.rest - time.Second)
			if search() {
				t.Errorf("asked again before %s", tc.rest)
			}
			*now = now.Add(time.Second)
			if !search() {
				t.Errorf("not asked again after %s", tc.rest)
			}
		})
	}
	if _, err := NewSearXNGClient(down, 0).Search(context.Background(), "q"); err == nil || err.Error() != down+": "+errChallenge.Error() {
		t.Errorf("alone: %v", err)
	}
}
