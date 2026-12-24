package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

type openserpReply struct {
	status int
	body   string
}

// newOpenSERPServer answers each search with the reply for the engines it
// asks for, and records every request's query.
func newOpenSERPServer(t *testing.T, replies map[string]openserpReply) (*httptest.Server, *[]url.Values) {
	t.Helper()
	var asked []url.Values
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/mega/search" || q.Get("mode") != "any" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		asked = append(asked, q)
		reply, ok := replies[q.Get("engines")]
		if !ok {
			t.Errorf("asked for engines %q", q.Get("engines"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.status)
		_, _ = w.Write([]byte(reply.body))
	}))
	t.Cleanup(sv.Close)
	return sv, &asked
}

func openserpBody(responded, results string) openserpReply {
	return openserpReply{200, fmt.Sprintf(`{"query":{"text":"q"},"meta":{"engines_responded":[%s],"engines_failed":[],"version":"2.1"},"results":[%s]}`,
		responded, results)}
}

const (
	openserpPage = `{"type":"organic","title":"A","url":"https://example.com/a","snippet":"heat pumps","engine":"google"}`
	openserpAd   = `{"type":"ad","title":"Ad","url":"https://ads.example/x","snippet":"buy","engine":"google"}`
	openserpGoto = `{"type":"organic","title":"G","url":"https://www.google.com/goto?url=CAES","display_url":"example.org","engine":"google"}`
)

// openserpFailed is /mega/search's answer when the engine it asked failed.
func openserpFailed(code, message string) openserpReply {
	return openserpReply{502, fmt.Sprintf(`{"error":"all_engines_failed","code":502,"message":"all search engines failed","meta":{"engine":"mega","engine_errors":[{"engine":"e","error":%q,"message":%q}]}}`, code, message)}
}

var openserpUnknown = openserpReply{400, `{"error":"bad_request","code":400,"message":"NO_ENGINES: no valid search engines specified","reason":"NO_ENGINES"}`}

// openserpErr is the error of a search whose every engine answers reply.
func openserpErr(t *testing.T, reply openserpReply) error {
	t.Helper()
	sv, _ := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": reply, "google": reply})
	_, err := NewOpenSERPClient(sv.URL, "", 0).Search(context.Background(), "q")
	if err == nil {
		t.Fatalf("no error for %d %s", reply.status, reply.body)
	}
	return err
}

// Ads and links only Google can follow are not sources; what is left is, and
// one request is enough when there is any.
func TestOpenSERPKeepsOnlyPagesARunCanRead(t *testing.T) {
	video := `{"type":"video","title":"V","url":"https://v.example","engine":"google"}`
	sv, asked := newOpenSERPServer(t, map[string]openserpReply{
		"duckduckgo": openserpBody(`"duckduckgo"`, strings.Join([]string{openserpAd, openserpGoto, video, openserpPage}, ","))})
	got, err := NewOpenSERPClient(sv.URL+"/", "", 0).Search(context.Background(), "heat pumps & you")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].URL != "https://example.com/a" || got[0].Title != "A" || got[0].Content != "heat pumps" || got[0].Engine != "google" || got[0].Body != "" {
		t.Errorf("results = %+v", got)
	}
	if len(*asked) != 1 || (*asked)[0].Get("text") != "heat pumps & you" || (*asked)[0].Get("limit") != "10" {
		t.Errorf("asked %v", *asked)
	}
}

func TestGoogleGoto(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://www.google.com/goto?url=CAES": true,
		"https://google.co.uk/goto?url=CAES":   true,
		"https://www.google.com/goto/":         true,
		"/goto?url=CAES":                       true,
		"/search?q=x":                          false,
		"https://play.google.com/store/apps":   false,
		"https://www.google.com/about":         false,
		"https://example.com/goto?url=x":       false,
		"https://notgoogle.com/goto":           false,
		"::":                                   false,
	} {
		if got := googleGoto(raw); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
}

// OpenSERP's own fallback stops at the first engine that succeeds, even with
// no result, which hid the pages the next one had. Every way the first engine
// fails or comes back with nothing usable leads to the next.
func TestOpenSERPAsksTheNextEngine(t *testing.T) {
	for name, first := range map[string]openserpReply{
		"no result":         openserpBody(`"duckduckgo"`, ""),
		"an ad":             openserpBody(`"duckduckgo"`, openserpAd),
		"a goto link":       openserpBody(`"duckduckgo"`, openserpGoto),
		"a private address": openserpBody(`"duckduckgo"`, `{"type":"organic","title":"P","url":"http://192.168.1.1/x"}`),
		"captcha":           openserpFailed("captcha_detected", "captcha detected"),
		"timeout":           {504, `{"error":"request_timeout","code":504,"message":"request timed out"}`},
		"unknown":           openserpUnknown,
	} {
		sv, asked := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": first, "google": openserpBody(`"google"`, openserpPage)})
		got, err := NewOpenSERPClient(sv.URL, "DuckDuckGo, ddg,duck,,google", 0).Search(context.Background(), "q")
		if err != nil || len(got) != 1 || len(*asked) != 2 {
			t.Errorf("%s: %v, %v after %d requests", name, got, err, len(*asked))
		}
	}
}

// OpenSERP 0.8.22 caches an answer under its engines' names sorted, so a list
// got what was cached for the same engines in another order: only links of
// Google's, say, for a search that was to ask DuckDuckGo first.
func TestOpenSERPOrderSurvivesItsCache(t *testing.T) {
	cache := map[string]string{}
	var fresh []string // the engines really asked
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		names := strings.Split(r.URL.Query().Get("engines"), ",")
		sorted := slices.Sorted(slices.Values(names))
		key := r.URL.Query().Get("text") + "|" + strings.Join(sorted, ",")
		if cache[key] == "" {
			fresh = append(fresh, names[0])
			result := openserpGoto
			if names[0] == "duckduckgo" {
				result = openserpAd
			}
			cache[key] = openserpBody(`"`+names[0]+`"`, result).body
		}
		_, _ = w.Write([]byte(cache[key]))
	}))
	defer sv.Close()
	why := map[string]string{"duckduckgo": "nothing a run can read", "google": "only unresolved google.com/goto links"}
	for i, order := range []string{"duckduckgo,google", "google,duckduckgo"} {
		_, err := NewOpenSERPClient(sv.URL, order, 0).Search(context.Background(), "q")
		first, second, _ := strings.Cut(order, ",")
		if err == nil || !strings.Contains(err.Error(), "no results from "+first+" ("+why[first]+"), "+second+" ("+why[second]+")") {
			t.Errorf("%s: %v", order, err)
		}
		if i == 0 && len(fresh) != 2 {
			t.Errorf("engines asked: %v", fresh)
		}
	}
}

// With nothing usable from any, every engine is named with what it did.
func TestOpenSERPNamesEveryEngineThatFoundNothing(t *testing.T) {
	sv, asked := newOpenSERPServer(t, map[string]openserpReply{
		"duckduckgo": openserpBody(`"duckduckgo"`, ""),
		"google":     openserpFailed("blocked", "rate_limited"),
		"nosuch":     openserpUnknown,
	})
	_, err := NewOpenSERPClient(sv.URL, "duckduckgo,google,nosuch", 0).Search(context.Background(), "q")
	if err == nil || !strings.Contains(err.Error(), "google (blocked: rate_limited), nosuch (not an engine of this OpenSERP); no results from duckduckgo") || SearchStatus(err) != "rate-limited" {
		t.Errorf("err = %v", err)
	}
	if len(*asked) != 3 || !enginesDownOnly(err) {
		t.Errorf("%d requests; a --domains check would not ask a known site: %v", len(*asked), err)
	}
}

func TestOpenSERPFailuresAreToldApart(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	_, unreachable := NewOpenSERPClient(strings.Replace(dead.URL, "://", "://ann:dummy-pw@", 1), "", 0).Search(context.Background(), "q")
	one := func(status int, code, message string) error {
		return openserpErr(t, openserpReply{status, fmt.Sprintf(`{"error":%q,"code":%d,"message":%q,"meta":{"engine":"duckduckgo"}}`, code, status, message)})
	}
	for _, tc := range []struct {
		name              string
		err               error
		status, says, fix string
	}{
		{"all failed", openserpErr(t, openserpFailed("search_timeout", "all 2 attempts failed: timeout")), "unavailable",
			"its engines did not answer: duckduckgo (search timeout: all 2 attempts failed: timeout), google (search timeout", "wait a few minutes"},
		{"captcha", one(429, "captcha_detected", "captcha detected"), "unavailable", "duckduckgo (captcha detected)", "wait a few minutes"},
		{"blocked", one(403, "blocked", "search engine blocked the request"), "unavailable", "duckduckgo (blocked: search engine", "openserp_engines"},
		{"blocked by a 429", one(429, "blocked", "search engine blocked the request (HTTP 429)"), "unavailable", "duckduckgo (blocked: ", "openserp_engines"},
		{"its own timeout", one(504, "request_timeout", "request timed out"), "unavailable", "duckduckgo (request timeout: request timed out)", "wait a few minutes"},
		{"wrong engine name", openserpErr(t, openserpUnknown),
			"unavailable", "none of the engines in openserp_engines: duckduckgo, google", "set openserp_engines"},
		{"unreachable", unreachable, "unreachable", "cannot reach OpenSERP at http://127.0.0.1", "check that OpenSERP is running"},
		{"another server's page", openserpErr(t, openserpReply{404, "<html>a long page</html>"}), "unavailable", "not an OpenSERP's (status 404)", "OPENSERP_URL"},
		{"another server's page as a 200", openserpErr(t, openserpReply{200, "<!doctype html><html><body>Welcome</body></html>"}), "unavailable", "OpenSERP at http://127.0.0.1", "OPENSERP_URL"},
		{"another server's JSON", openserpErr(t, openserpReply{200, `{"results":[]}`}), "unavailable", "not an OpenSERP's", "OPENSERP_URL"},
		{"a proxy's own limit", openserpErr(t, openserpReply{429, "slow down"}), "rate-limited", "status 429", "OPENSERP_URL"},
	} {
		if got := SearchStatus(tc.err); got != tc.status {
			t.Errorf("%s: status %q, want %q", tc.name, got, tc.status)
		}
		msg, fix := tc.err.Error(), EngineFix(tc.err)
		if !strings.Contains(msg, tc.says) || !strings.Contains(fix, tc.fix) {
			t.Errorf("%s: %q → %q, want %q → %q", tc.name, msg, fix, tc.says, tc.fix)
		}
		if EnginesDownFix(tc.err) != "" || DegoogFix(tc.err) != "" {
			t.Errorf("%s: another engine's next step", tc.name)
		}
		if strings.Contains(msg+fix, "dummy-pw") {
			t.Errorf("%s: a credential is shown: %q", tc.name, msg)
		}
	}
	if fix := OpenSERPFix(errors.New("another engine's")); fix != "" {
		t.Errorf("fix for another engine: %q", fix)
	}
}

// OpenSERP gives a search 90 seconds: drsh waits past that for its answer,
// and gives up on a server that sends none.
func TestOpenSERPTimeout(t *testing.T) {
	if got := NewOpenSERPClient("http://box:7000", "", 0).HTTPClient.Timeout; got != 95*time.Second {
		t.Errorf("timeout = %v", got)
	}
	release := make(chan struct{})
	sv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer sv.Close()
	defer close(release)
	_, err := NewOpenSERPClient(sv.URL, "", 50*time.Millisecond).Search(context.Background(), "q")
	if err == nil || !strings.Contains(err.Error(), "OpenSERP request failed") || OpenSERPFix(err) == "" {
		t.Errorf("err = %v", err)
	}
}

// A CAPTCHA sent as a 429 is a search site's word on this address, which
// fewer searches at once do not lift. Only a 429 that names no engine, from
// a proxy in front, is about load.
func TestOpenSERPEngineRefusalsLeaveTheSearchLimitAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		reply     openserpReply
		limit, rl int
	}{
		"captcha":     {openserpReply{429, `{"error":"captcha_detected","code":429,"message":"captcha detected","meta":{"engine":"duckduckgo"}}`}, 3, 0},
		"blocked":     {openserpReply{429, `{"error":"blocked","code":429,"message":"search engine blocked the request (HTTP 429)"}`}, 3, 0},
		"all failed":  {openserpFailed("captcha_detected", ""), 3, 0},
		"a proxy's":   {openserpReply{429, `{"error":"Too many requests"}`}, 2, 1},
		"nothing yet": {openserpBody(`"google"`, ""), 3, 0},
	} {
		sv, _ := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": tc.reply, "google": tc.reply})
		st := &SearchTools{Engine: NewOpenSERPClient(sv.URL, "", 0), MaxURLsPerQuery: 3,
			Limiter: limit.New(limit.Options{Name: "search", Ceiling: 3})}
		var seen searchCounts
		if _, err := st.Search(WithSearchObserver(context.Background(), &seen), "heat pumps", nil); err == nil {
			t.Errorf("%s: no error", name)
		}
		if got := st.Limiter.Limit(); got != tc.limit || seen.rl != tc.rl {
			t.Errorf("%s: limit %d with %d 429s, want %d with %d", name, got, seen.rl, tc.limit, tc.rl)
		}
	}
}

func TestOpenSERPScopesThroughSiteOperators(t *testing.T) {
	sv, asked := newOpenSERPServer(t, map[string]openserpReply{"duckduckgo": openserpBody(`"duckduckgo"`, `{"type":"organic","title":"B","url":"https://b.example/x"}`)})
	st := &SearchTools{Engine: NewOpenSERPClient(sv.URL, "", 0)}
	if _, _, err := st.engineSearch(context.Background(), "wal", []string{"a.example", "b.example"}); err != nil {
		t.Fatal(err)
	}
	if got := (*asked)[0].Get("text"); got != "wal (site:a.example OR site:b.example)" {
		t.Errorf("text = %q", got)
	}
}

func TestOpenSERPEngineSettings(t *testing.T) {
	for _, bad := range []string{"", "localhost:7000", "ftp://ann:dummy-pw@x", "http://a:1,http://b:2"} {
		_, err := NewEngine(Options{Engine: "openserp", OpenSERPURL: bad}, 0)
		if !errors.Is(err, ErrSearchConfig) || strings.Contains(err.Error(), "dummy-pw") || !strings.Contains(strings.ToLower(err.Error()), "openserp_url") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	if _, err := NewScraper(Options{Scraper: "openserp"}, 0); !errors.Is(err, ErrSearchConfig) {
		t.Errorf("scraper: err = %v", err)
	}
	st, err := NewSearchToolsFrom(Options{Engine: "openserp", OpenSERPURL: "http://ann:dummy-pw@box:7000/", OpenSERPEngines: "google"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, direct := st.Scraper.(*DirectClient); !direct || InlineText("openserp") || Hosted("openserp") || engineURL(st.Engine) != "http://box:7000" {
		t.Errorf("scraper %T, url %q", st.Scraper, engineURL(st.Engine))
	}
	if got := st.Engine.(*OpenSERPClient).Engines; len(got) != 1 || got[0] != "google" {
		t.Errorf("engines = %v", got)
	}
}

// An engine that ignored site: and answered from elsewhere had its pages
// dropped after the search, and the next engine, which had the site, was
// never asked: a usable site was left out of the run.
func TestOpenSERPOffDomainResultsDoNotStopAtTheFirstEngine(t *testing.T) {
	sv, asked := newOpenSERPServer(t, map[string]openserpReply{
		"duckduckgo": openserpBody(`"duckduckgo"`, `{"type":"organic","title":"Other","url":"https://notexample.com/a","engine":"duckduckgo"}`),
		"google":     openserpBody(`"google"`, openserpPage),
	})
	st := &SearchTools{Engine: NewOpenSERPClient(sv.URL, "", 0), MaxURLsPerQuery: 3}
	if got := st.CheckDomains(context.Background(), []string{"example.com"}); got[0].Status != DomainSnippetOnly || got[0].Pages != 1 {
		t.Errorf("check = %+v", got[0])
	}
	if len(*asked) != 2 || (*asked)[1].Get("text") != "example.com site:example.com" {
		t.Errorf("asked %v", *asked)
	}
	// With no other engine, the answer is a site it found nothing on.
	_, err := NewOpenSERPClient(sv.URL, "duckduckgo", 0).SearchIn(context.Background(), "q", []string{"example.com"})
	if err == nil || !strings.Contains(err.Error(), "duckduckgo (nothing on the sites asked for)") || !enginesDownOnly(err) {
		t.Errorf("err = %v", err)
	}
}

// A site whose every engine refused was called unindexed because another site
// of the list was found, though nothing had searched it. One an engine did
// answer for, with no page, still is.
func TestOpenSERPRefusedDomainIsNotCalledUnindexed(t *testing.T) {
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, engine := r.URL.Query().Get("text"), r.URL.Query().Get("engines")
		reply := openserpFailed("captcha_detected", "captcha detected")
		switch {
		case strings.Contains(text, "site:example.com"):
			reply = openserpBody(`"google"`, openserpPage)
		case strings.Contains(text, "site:empty.example") && engine == "google":
			reply = openserpBody(`"google"`, "")
		case strings.Contains(text, "site:hidden.example") && engine == "google":
			reply = openserpBody(`"google"`, openserpGoto)
		}
		w.WriteHeader(reply.status)
		_, _ = w.Write([]byte(reply.body))
	}))
	defer sv.Close()
	st := &SearchTools{Engine: NewOpenSERPClient(sv.URL, "", 0), MaxURLsPerQuery: 3}
	got := st.CheckDomains(context.Background(), []string{"example.com", "refused.example", "empty.example", "hidden.example"})
	for i, want := range []struct{ status, detail string }{
		{DomainSnippetOnly, ""},
		{DomainSearchFail, "duckduckgo (captcha detected), google (captcha detected)"},
		{DomainUnindexed, "1 upstream engine unresponsive"},
		{DomainSearchFail, "google (only unresolved google.com/goto links)"},
	} {
		if got[i].Status != want.status || !strings.Contains(got[i].Detail, want.detail) {
			t.Errorf("%s = %s, %s; want %s, %q", got[i].Domain, got[i].Status, got[i].Detail, want.status, want.detail)
		}
	}
}

// In OpenSERP's raw_requests mode every link of a Google page can be a
// "/goto?url=…" with no host. Taken as results they stopped the search at
// Google, and were then dropped: it found nothing, with DuckDuckGo not asked.
func TestOpenSERPRelativeGotoLinksDoNotStopTheSearch(t *testing.T) {
	sv, asked := newOpenSERPServer(t, map[string]openserpReply{
		"google": openserpBody(`"google"`, `{"type":"organic","title":"A","url":"/goto?url=CAESa","engine":"google"},
			{"type":"organic","title":"B","url":"/goto?url=CAESb","engine":"google"}`),
		"duckduckgo": openserpBody(`"duckduckgo"`, openserpPage),
	})
	got, err := NewOpenSERPClient(sv.URL, "google,duckduckgo", 0).Search(context.Background(), "q")
	if err != nil || len(got) != 1 || got[0].URL != "https://example.com/a" || len(*asked) != 2 {
		t.Errorf("%+v, %v after %d requests", got, err, len(*asked))
	}
	_, err = NewOpenSERPClient(sv.URL, "google", 0).Search(context.Background(), "q")
	if err == nil || !strings.Contains(err.Error(), "google (only unresolved google.com/goto links)") {
		t.Errorf("err = %v", err)
	}
}
