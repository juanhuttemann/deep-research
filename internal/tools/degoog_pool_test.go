package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscoverDegoogInstancesOrdersDirectFirstAndDeduplicates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"instances": [
				{"clearnet": ["https://cf-one.example/"], "cloudflare": true},
				{"clearnet": ["https://direct-one.example/", "ftp://ignored.example"], "cloudflare": false},
				{"clearnet": ["https://direct-one.example", "https://direct-two.example"], "cloudflare": false},
				{"clearnet": ["https://cf-two.example"], "cloudflare": true}
			]
		}`))
	}))
	defer srv.Close()

	got, err := DiscoverDegoogInstances(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("DiscoverDegoogInstances: %v", err)
	}
	want := []string{
		"https://direct-one.example",
		"https://direct-two.example",
		"https://cf-one.example",
		"https://cf-two.example",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDegoogPoolSkips401EmptyAndPrefersWorkingInstance(t *testing.T) {
	var authHits, emptyHits, okHits atomic.Int32

	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer authSrv.Close()

	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		emptyHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results":       []any{},
			"engineTimings": []map[string]any{{"name": "DuckDuckGo", "resultCount": 0, "status": "ok"}},
		})
	}))
	defer emptySrv.Close()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		okHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{{
				"title":   "Result",
				"url":     "https://example.org/page",
				"snippet": "Some text",
				"source":  "DuckDuckGo",
			}},
			"engineTimings": []map[string]any{{"name": "DuckDuckGo", "resultCount": 1, "status": "ok"}},
		})
	}))
	defer okSrv.Close()

	pool := &DegoogPool{
		HTTPClient:  okSrv.Client(),
		ResultLimit: 10,
		Public:      true,
		discover: func(context.Context) ([]string, error) {
			return []string{authSrv.URL, emptySrv.URL, okSrv.URL}, nil
		},
	}

	res, err := pool.Search(context.Background(), "tides")
	if err != nil {
		t.Fatalf("first search: %v", err)
	}
	if len(res) != 1 || res[0].URL != "https://example.org/page" {
		t.Fatalf("first search results = %+v", res)
	}
	if authHits.Load() != 1 || emptyHits.Load() != 1 || okHits.Load() != 1 {
		t.Fatalf("first hits = (%d, %d, %d), want (1, 1, 1)", authHits.Load(), emptyHits.Load(), okHits.Load())
	}

	// Second query must go straight to the preferred instance without re-probing 401/empty.
	res, err = pool.Search(context.Background(), "tides again")
	if err != nil || len(res) != 1 {
		t.Fatalf("second search: %v, %+v", err, res)
	}
	if authHits.Load() != 1 || emptyHits.Load() != 1 || okHits.Load() != 2 {
		t.Fatalf("second hits = (%d, %d, %d), want (1, 1, 2)", authHits.Load(), emptyHits.Load(), okHits.Load())
	}
}

func TestDegoogPoolAllRefusedIsPublicRefusalNotSettingFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	pool := &DegoogPool{
		HTTPClient: srv.Client(),
		Public:     true,
		now:        func() time.Time { return now },
		discover:   func(context.Context) ([]string, error) { return []string{srv.URL}, nil },
	}
	_, err := pool.Search(context.Background(), "tides")
	if err == nil {
		t.Fatal("expected error when all public degoog instances return 401")
	}
	if !strings.Contains(err.Error(), "public degoog instances") {
		t.Errorf("error = %q, want public degoog instances", err.Error())
	}
	if !PublicSearchRefused(err) {
		t.Errorf("PublicSearchRefused(%v) = false, want true", err)
	}
	if DegoogNeedsKey(err) {
		t.Errorf("DegoogNeedsKey(%v) = true, want false for public pool", err)
	}
	if fix := DegoogFix(err); fix != "" {
		t.Errorf("DegoogFix(%v) = %q, want empty for public pool", err, fix)
	}
	if SettingFailure(err) {
		t.Errorf("SettingFailure(%v) = true, want false for public pool", err)
	}
}

func TestPublicSearchFallbackSelection(t *testing.T) {
	cases := []struct {
		name string
		o    Options
		want bool
	}{
		{"defaults", Options{}, true},
		{"explicit auto", Options{Engine: "searxng", SearXNGURL: "auto"}, true},
		{"explicit off", Options{Engine: "searxng", SearXNGURL: "auto", Fallback: "off"}, false},
		{"fallbackOff flag", Options{Engine: "searxng", SearXNGURL: "auto", FallbackOff: true}, false},
		{"explicit fallback", Options{Engine: "searxng", SearXNGURL: "auto", Fallback: "tavily", TavilyAPIKey: "k"}, false},
		{"self-hosted searxng", Options{Engine: "searxng", SearXNGURL: "http://localhost:8888"}, false},
		{"non-searxng engine", Options{Engine: "tavily", TavilyAPIKey: "k", SearXNGURL: "auto"}, false},
	}
	for _, tc := range cases {
		if got := PublicSearchFallback(tc.o); got != tc.want {
			t.Errorf("%s: PublicSearchFallback = %v, want %v", tc.name, got, tc.want)
		}
	}

	e, err := NewEngine(Options{Engine: "degoog", DegoogURL: "auto"}, 0)
	if err != nil {
		t.Fatalf("NewEngine(degoog auto): %v", err)
	}
	if _, ok := e.(*DegoogPool); !ok {
		t.Fatalf("NewEngine(degoog auto) = %T, want *DegoogPool", e)
	}

	st, err := NewSearchToolsFrom(Options{SearXNGURL: "auto", Scraper: ScraperNone}, 0)
	if err != nil {
		t.Fatalf("NewSearchToolsFrom(auto): %v", err)
	}
	if !st.FallsBack() {
		t.Fatal("public SearXNG should automatically fall back to public degoog")
	}

	stOff, err := NewSearchToolsFrom(Options{SearXNGURL: "auto", FallbackOff: true, Scraper: ScraperNone}, 0)
	if err != nil {
		t.Fatalf("NewSearchToolsFrom(auto, FallbackOff): %v", err)
	}
	if stOff.FallsBack() {
		t.Fatal("FallbackOff should disable public SearXNG's automatic fallback")
	}
}

func TestDegoogPoolStopsImmediatelyOnBenchedError(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	pool := &DegoogPool{
		HTTPClient: srv.Client(),
		Public:     true,
		discover:   func(context.Context) ([]string, error) { return []string{srv.URL, srv.URL + "/second"}, nil },
	}
	benchedCtx := WithReady(context.Background(), func(func() bool) (bool, error) {
		return false, &benchedError{why: errChallenge}
	})
	_, err := pool.Search(benchedCtx, "tides")
	if _, ok := err.(*benchedError); !ok {
		t.Fatalf("Search err = %T (%v), want *benchedError", err, err)
	}
	if hits.Load() != 0 {
		t.Fatalf("hits = %d, want 0 when benched", hits.Load())
	}
	for _, in := range pool.instances {
		if in.resting(pool.clock()) != nil {
			t.Fatalf("instance %s should not be rested on benchedError", in.url)
		}
	}
}

func TestDiscovery404IsNotSettingFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	if _, err := DiscoverInstances(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("DiscoverInstances: expected error on 404")
	} else if SettingFailure(err) {
		t.Errorf("DiscoverInstances 404 treated as SettingFailure: %v", err)
	}

	if _, err := DiscoverDegoogInstances(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("DiscoverDegoogInstances: expected error on 404")
	} else if SettingFailure(err) {
		t.Errorf("DiscoverDegoogInstances 404 treated as SettingFailure: %v", err)
	}

	// In an engineChain, a 404 from searx.space must fall through to degoog
	// rather than stopping the run with settingError.
	okDegoog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results":       []map[string]any{{"title": "T", "url": "https://example.org", "snippet": "S", "source": "DuckDuckGo"}},
			"engineTimings": []map[string]any{{"name": "DuckDuckGo", "resultCount": 1, "status": "ok"}},
		})
	}))
	defer okDegoog.Close()

	searx := &SearXNGClient{
		HTTPClient: srv.Client(),
		Public:     true,
		discover:   func(ctx context.Context) ([]string, error) { return DiscoverInstances(ctx, srv.Client(), srv.URL) },
	}
	degoog := &DegoogPool{
		HTTPClient: okDegoog.Client(),
		Public:     true,
		discover:   func(context.Context) ([]string, error) { return []string{okDegoog.URL}, nil },
	}
	st := &SearchTools{Engine: searx, chain: newEngineChain(searx, []Searcher{degoog})}
	res, used, err := st.chainSearch(context.Background(), "tides", nil)
	if err != nil {
		t.Fatalf("chainSearch after searx.space 404: %v", err)
	}
	if used.Name() != EngineDegoog || len(res) != 1 {
		t.Fatalf("used=%s results=%d, want degoog with 1 result", used.Name(), len(res))
	}
}

func TestDegoogPoolDoesNotRestInstanceOnEnginesDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results":       []any{},
			"engineTimings": []map[string]any{{"name": "DuckDuckGo", "resultCount": 0, "status": "ok"}},
		})
	}))
	defer srv.Close()

	pool := &DegoogPool{
		HTTPClient: srv.Client(),
		Public:     true,
		discover:   func(context.Context) ([]string, error) { return []string{srv.URL}, nil },
	}
	if _, err := pool.Search(context.Background(), "obscure"); err == nil {
		t.Fatal("expected enginesDownError")
	}
	if why := pool.instances[0].resting(pool.clock()); why != nil {
		t.Fatalf("instance rested on enginesDownError: %v", why)
	}
}

func TestDegoogPoolRefusesRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redir.Close()

	pool := &DegoogPool{
		HTTPClient: redir.Client(),
		Public:     true,
		discover:   func(context.Context) ([]string, error) { return []string{redir.URL}, nil },
	}
	if _, err := pool.Search(context.Background(), "tides"); err == nil {
		t.Fatal("expected redirect refusal error")
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target received %d hits, want 0", targetHits.Load())
	}
}
