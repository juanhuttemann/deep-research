package tools

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// newDegoogServer answers every search with status and body, recording the
// last request's query and headers.
func newDegoogServer(t *testing.T, status int, body string) (*httptest.Server, *url.Values, *http.Header) {
	t.Helper()
	var q url.Values
	var hdr http.Header
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/search" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		q, hdr = r.URL.Query(), r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(sv.Close)
	return sv, &q, &hdr
}

const (
	degoogAnswer = `{"results":[
		{"title":"A","url":"https://example.com/a","snippet":"heat pumps snippet","content":"heat pumps snippet","source":"Startpage","sources":["Startpage","Bing"],"score":30},
		{"title":"B","url":"https://example.com/b","snippet":"another","source":"Bing","score":10}],
		"engineTimings":[{"name":"Startpage","resultCount":1,"status":"ok"},{"name":"Bing","resultCount":1,"status":"ok"},
			{"name":"Ecosia","resultCount":0,"status":"blocked","errorReason":"Ecosia upstream returned HTTP 403","httpStatus":403}]}`
	degoogRefused = `{"results":[],"engineTimings":[
		{"name":"Startpage","resultCount":0,"status":"rate_limited","errorReason":"Startpage upstream returned HTTP 429","httpStatus":429},
		{"name":"Google","resultCount":0,"status":"interstitial"},
		{"name":"DuckDuckGo","resultCount":0,"status":"ok"},
		{"name":"Degoog","resultCount":0,"status":"ok"}]}`
	degoogNoEngine = `{"results":[],"engineTimings":[]}`
)

func degoogErr(t *testing.T, status int, body, key string) error {
	t.Helper()
	sv, _, _ := newDegoogServer(t, status, body)
	_, err := NewDegoogClient(sv.URL, key, 0).Search(context.Background(), "q")
	if err == nil {
		t.Fatalf("no error for %d %s", status, body)
	}
	return err
}

func TestDegoogSearchReadsSnippets(t *testing.T) {
	sv, q, hdr := newDegoogServer(t, http.StatusOK, degoogAnswer)
	c := NewDegoogClient(sv.URL+"/", "", 0)
	got, err := c.Search(context.Background(), "heat pumps & you")
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("q") != "heat pumps & you" {
		t.Errorf("query = %v", *q)
	}
	if _, sent := (*hdr)["Authorization"]; sent {
		t.Error("an Authorization header was sent with no key set")
	}
	if len(got) != 2 || got[0].Title != "A" || got[0].Content != "heat pumps snippet" || got[0].Engine != "Startpage" || got[0].Body != "" {
		t.Errorf("results = %+v", got)
	}
	// degoog has no result-count parameter, and merges dozens.
	c.ResultLimit = 1
	if got, _ := c.Search(context.Background(), "q"); len(got) != 1 {
		t.Errorf("%d results past the limit", len(got))
	}
}

func TestDegoogSendsItsKeyAsABearer(t *testing.T) {
	sv, _, hdr := newDegoogServer(t, http.StatusOK, degoogAnswer)
	if _, err := NewDegoogClient(sv.URL, " dg-key ", 0).Search(context.Background(), "q"); err != nil {
		t.Fatal(err)
	}
	if got := hdr.Get("Authorization"); got != "Bearer dg-key" {
		t.Errorf("Authorization = %q", got)
	}
}

// Each way a degoog fails has its own message and its own next step: a new
// install with no engine, one whose engines are refused, one that wants a
// key, and one that is not running all left a run with no source.
func TestDegoogFailuresAreToldApart(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	_, unreachable := NewDegoogClient(strings.Replace(dead.URL, "://", "://ann:dummy-pw@", 1), "", 0).Search(context.Background(), "q")
	const pass = `{"error":"You shall not pass!"}`
	for _, tc := range []struct {
		name              string
		err               error
		status, says, fix string
	}{
		{"no engine", degoogErr(t, 200, degoogNoEngine, ""), "unavailable", "no web engine is installed", "install a web engine"},
		{"own index only", degoogErr(t, 200, `{"results":[],"engineTimings":[{"name":"Degoog","resultCount":0,"status":"ok"}]}`, ""), "unavailable", "no web engine is installed", "install a web engine"},
		{"engines refused", degoogErr(t, 200, degoogRefused, ""), "rate-limited", "Startpage (rate limited: Startpage upstream returned HTTP 429), Google (interstitial); no results from DuckDuckGo", "wait a few minutes"},
		{"no key", degoogErr(t, 401, pass, ""), "unauthorized", "401", "asks for an API key"},
		{"wrong key", degoogErr(t, 401, pass, "dg-secret"), "unauthorized", "401", "did not take the API key"},
		{"unreachable", unreachable, "unreachable", "cannot reach degoog at http://127.0.0.1", "check that degoog is running"},
		{"its own limit", degoogErr(t, 429, `{"error":"Too many requests"}`, ""), "rate-limited", "429", "own rate limit"},
		{"another server's page", degoogErr(t, 404, "<html>a long page</html>", ""), "unavailable", "not a degoog's (status 404)", "DEGOOG_URL"},
		{"another server's JSON", degoogErr(t, 200, `{"results":[]}`, ""), "unavailable", "not a degoog's", "DEGOOG_URL"},
	} {
		if got := SearchStatus(tc.err); got != tc.status {
			t.Errorf("%s: status %q, want %q", tc.name, got, tc.status)
		}
		msg, fix := tc.err.Error(), DegoogFix(tc.err)
		if !strings.Contains(msg, tc.says) || !strings.Contains(fix, tc.fix) {
			t.Errorf("%s: %q → %q, want %q → %q", tc.name, msg, fix, tc.says, tc.fix)
		}
		// Refused engines are the same error on both, and only one of them has
		// a settings.yml.
		if fix := EnginesDownFix(tc.err); fix != "" {
			t.Errorf("%s: SearXNG's next step for a degoog: %q", tc.name, fix)
		}
		if strings.Contains(msg+fix, "dg-secret") || strings.Contains(msg+fix, "dummy-pw") {
			t.Errorf("%s: a credential is shown: %q", tc.name, msg)
		}
		if want := tc.status == "unauthorized"; DegoogNeedsKey(tc.err) != want {
			t.Errorf("%s: DegoogNeedsKey = %v", tc.name, !want)
		}
	}
	if fix := DegoogFix(errors.New("another engine's")); fix != "" {
		t.Errorf("fix for another engine: %q", fix)
	}
}

// DuckDuckGo said ok with no results, in a burst, for queries that have
// results. Read as an answer, that told a run nothing on the web matched.
func TestDegoogSilentEnginesAreNoProofOfAbsence(t *testing.T) {
	err := degoogErr(t, 200, `{"results":[],"engineTimings":[{"name":"DuckDuckGo","resultCount":0,"status":"ok"}]}`, "")
	if !strings.Contains(err.Error(), "no results from DuckDuckGo, which can be a refusal") {
		t.Errorf("err = %v", err)
	}
	if !enginesDownOnly(err) {
		t.Error("the --domains check would not ask a known site before calling this one unindexed")
	}
}

// Pages its engines found and the owner's domain rules dropped are an empty
// answer, not a failure of the engines.
func TestDegoogResultsItsRulesDroppedAreAnEmptyAnswer(t *testing.T) {
	sv, _, _ := newDegoogServer(t, 200, `{"results":[],"engineTimings":[{"name":"Bing","resultCount":3,"status":"ok"},{"name":"Google","resultCount":0,"status":"blocked"}]}`)
	if got, err := NewDegoogClient(sv.URL, "", 0).Search(context.Background(), "q"); err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
}

// Only degoog's own 429 is the load this run puts on it. An engine it
// reports rate-limited inside a 200 refuses the instance, which fewer
// searches at once do not lift.
func TestDegoogOnlyItsOwn429LowersTheSearchLimit(t *testing.T) {
	for _, tc := range []struct {
		status    int
		body      string
		limit, rl int
	}{
		{200, degoogRefused, 3, 0},
		{429, `{"error":"Too many requests"}`, 2, 1},
	} {
		sv, _, _ := newDegoogServer(t, tc.status, tc.body)
		st := &SearchTools{Engine: NewDegoogClient(sv.URL, "", 0), MaxURLsPerQuery: 3,
			Limiter: limit.New(limit.Options{Name: "search", Ceiling: 3})}
		var seen searchCounts
		_, err := st.Search(WithSearchObserver(context.Background(), &seen), "heat pumps", nil)
		if SearchStatus(err) != "rate-limited" {
			t.Errorf("%d: err = %v", tc.status, err)
		}
		if got := st.Limiter.Limit(); got != tc.limit || seen.rl != tc.rl {
			t.Errorf("%d: limit %d with %d 429s, want %d with %d", tc.status, got, seen.rl, tc.limit, tc.rl)
		}
	}
}

func TestDegoogScopesThroughSiteOperators(t *testing.T) {
	sv, q, _ := newDegoogServer(t, 200, degoogAnswer)
	st := &SearchTools{Engine: NewDegoogClient(sv.URL, "", 0)}
	if _, _, err := st.engineSearch(context.Background(), "wal", []string{"a.example", "b.example"}); err != nil {
		t.Fatal(err)
	}
	if got := q.Get("q"); got != "wal (site:a.example OR site:b.example)" {
		t.Errorf("q = %q", got)
	}
}

func TestDegoogEngineSettings(t *testing.T) {
	for _, bad := range []string{"", "localhost:4444", "ftp://ann:dummy-pw@x", "http://a:1,http://b:2"} {
		_, err := NewEngine(Options{Engine: "degoog", DegoogURL: bad}, 0)
		if !errors.Is(err, ErrSearchConfig) || strings.Contains(err.Error(), "dummy-pw") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	if _, err := NewScraper(Options{Scraper: "degoog"}, 0); !errors.Is(err, ErrSearchConfig) {
		t.Errorf("scraper: err = %v", err)
	}
	st, err := NewSearchToolsFrom(Options{Engine: "degoog", DegoogURL: "http://ann:dummy-pw@box:4444/"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Snippets only: the built-in reader reads the pages, and the saved
	// limit's key carries no credential.
	if _, direct := st.Scraper.(*DirectClient); !direct || InlineText("degoog") || Hosted("degoog") || engineURL(st.Engine) != "http://box:4444" {
		t.Errorf("scraper %T, url %q", st.Scraper, engineURL(st.Engine))
	}
}
