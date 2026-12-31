package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const teaPage = `<html><body><main><p>Tea steeps for two minutes in water that is just off the boil.</p></main></body></html>`

// gatedDirect is publicDirect with limits and rules of its own.
func gatedDirect(server *httptest.Server) *DirectClient {
	c := publicDirect(server, nil)
	c.hosts, c.robots = &hostGate{}, &robotsCache{}
	return c
}

// One host is never asked for more than two pages at once, redirects to it
// included, while other hosts' pages are fetched beside it.
func TestPagesOfOneHostAreFetchedTwoAtATime(t *testing.T) {
	var mu sync.Mutex
	running, most := map[string]int{}, map[string]int{}
	total, mostTotal := 0, 0
	// Every fetch is held until all that may run at once do: two of the busy
	// host's and one of each other's.
	const others = 4
	full := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "http://busy.example/from-"+r.Host, http.StatusFound)
			return
		}
		mu.Lock()
		running[r.Host]++
		total++
		most[r.Host] = max(most[r.Host], running[r.Host])
		mostTotal = max(mostTotal, total)
		if total == maxPerHost+others {
			close(full)
		}
		mu.Unlock()
		select {
		case <-full:
		case <-time.After(5 * time.Second):
		}
		mu.Lock()
		running[r.Host]--
		total--
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(teaPage))
	}))
	defer server.Close()
	c := gatedDirect(server)
	var urls []string
	for i := range 6 {
		urls = append(urls, fmt.Sprintf("http://busy.example/%d", i), fmt.Sprintf("http://alias%d.example/moved", i))
	}
	for i := range others {
		urls = append(urls, fmt.Sprintf("http://other%d.example/", i))
	}
	var wg sync.WaitGroup
	for _, u := range urls {
		wg.Go(func() {
			if _, err := c.ScrapeURL(context.Background(), u); err != nil {
				t.Errorf("%s: %v", u, err)
			}
		})
	}
	wg.Wait()
	if most["busy.example"] != maxPerHost {
		t.Errorf("busy.example had %d fetches at once, want %d", most["busy.example"], maxPerHost)
	}
	if mostTotal != maxPerHost+others {
		t.Errorf("%d fetches at once over all hosts, want %d: hosts wait on each other", mostTotal, maxPerHost+others)
	}
}

// Waiting for a turn is not reading: with it counted, the last pages of a slow
// site timed out before they were asked for.
func TestWaitingForAHostIsOffThePagesTime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(teaPage))
	}))
	defer server.Close()
	c := gatedDirect(server)
	c.HTTPClient.Timeout = 700 * time.Millisecond
	var wg sync.WaitGroup
	for i := range 10 { // the last pair starts after 800ms
		wg.Go(func() {
			if _, err := c.ScrapeURL(context.Background(), fmt.Sprintf("http://slow.example/%d", i)); err != nil {
				t.Errorf("page %d: %v", i, err)
			}
		})
	}
	wg.Wait()
}

// A 429 holds back the host's next page, for what Retry-After asks up to a
// cap, and no other host's.
func TestA429RestsItsHost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/limited" {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(teaPage))
	}))
	defer server.Close()
	c := gatedDirect(server)
	read := func(u string) (time.Duration, error) {
		at := time.Now()
		_, err := c.ScrapeURL(context.Background(), u)
		return time.Since(at), err
	}
	if _, err := read("http://busy.example/limited"); scrapeCode(err) != "429" {
		t.Fatalf("err = %v, want the page's 429", err)
	}
	if took, err := read("http://other.example/"); err != nil || took > 700*time.Millisecond {
		t.Errorf("another host waited %s (%v)", took, err)
	}
	if took, err := read("http://busy.example/next"); err != nil || took < 500*time.Millisecond {
		t.Errorf("the host was asked again after %s (%v), want its Retry-After waited out", took, err)
	}
}

func TestHostGateWaits(t *testing.T) {
	g := &hostGate{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	g.rest("a.example", time.Hour)
	if _, err := g.acquire(ctx, "a.example", 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the caller's stop", err)
	}
	// The turn it gave up is free, and a second release frees no other's.
	st := g.hosts["a.example"]
	if len(st.slots) != 0 || st.users != 0 {
		t.Errorf("a stopped wait kept its turn: %d slots, %d users", len(st.slots), st.users)
	}
	release, err := g.acquire(context.Background(), "b.example", 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	if _, err := g.acquire(context.Background(), "c.example", 0); err != nil {
		t.Fatal(err)
	}
	if g.hosts["b.example"] != nil || g.hosts["a.example"] == nil {
		t.Errorf("hosts kept = %v, want the resting one and not the idle one", g.hosts)
	}
}

const teaRobots = `# invented
User-agent: *
Disallow: /

User-agent: OtherBot
User-agent: Deep-Research-Agent/1.0
Disallow: /private
Allow: /private/open
Disallow: /*.cgi$
Disallow: /caf%c3%a9
Crawl-delay: 0.3
Sitemap: https://tea.example/map.xml
`

func TestRobotsRules(t *testing.T) {
	for _, tc := range []struct {
		name, robots, path string
		want               bool
	}{
		{"own group over *", teaRobots, "/", true},
		{"disallowed", teaRobots, "/private/x", false},
		{"longer allow", teaRobots, "/private/open/x", true},
		{"star and end", teaRobots, "/a/b.cgi", false},
		{"past the end", teaRobots, "/a/b.cgi?x=1", true},
		{"escapes", teaRobots, "/café/menu", false},
		{"* group", "User-agent: *\nDisallow: /a", "/a", false},
		{"another's group", "User-agent: OtherBot\nDisallow: /", "/a", true},
		{"empty disallow", "User-agent: *\nDisallow:", "/a", true},
		{"tie allows", "User-agent: *\nDisallow: /a\nAllow: /a", "/a", true},
		{"split groups", "User-agent: *\nDisallow: /a\n\nUser-agent: *\nDisallow: /b", "/a", false},
		{"query", "User-agent: *\nDisallow: /*?print=", "/a?print=1", false},
		{"not robots.txt", "<html>Not here</html>", "/a", true},
	} {
		u, err := url.Parse("https://tea.example" + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := parseRobots(tc.robots).allows(u); got != tc.want {
			t.Errorf("%s: %s allowed = %v, want %v", tc.name, tc.path, got, tc.want)
		}
	}
	for value, want := range map[string]time.Duration{"0.3": 300 * time.Millisecond, "3600": maxHostWait, "1e300": maxHostWait,
		"-1": 0, "soon": 0, "NaN": 0} {
		if got := parseRobots("User-agent: *\nCrawl-delay: " + value).delay; got != want {
			t.Errorf("Crawl-delay: %s = %s, want %s", value, got, want)
		}
	}
	// A pattern built to backtrack is matched in one pass.
	if matchRobotsPath("/"+strings.Repeat("*a", 40)+"*b", "/"+strings.Repeat("a", 5000)) {
		t.Error("matched a path with no b")
	}
}

// robotsSite serves one robots.txt per host and counts what was asked for.
type robotsSite struct {
	*httptest.Server
	robots, pages atomic.Int32
}

func newRobotsSite(t *testing.T, robots http.HandlerFunc) *robotsSite {
	t.Helper()
	s := &robotsSite{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			s.robots.Add(1)
			robots(w, r)
			return
		case "/moved":
			http.Redirect(w, r, "/private/x", http.StatusFound)
			return
		}
		s.pages.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(teaPage))
	}))
	t.Cleanup(s.Close)
	return s
}

// With respect_robots a disallowed page is not fetched, by a redirect either,
// and robots.txt is asked for once. Without it none is asked for.
func TestRespectRobots(t *testing.T) {
	site := newRobotsSite(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(teaRobots)) })
	c := gatedDirect(site.Server)
	ctx := context.Background()
	if _, err := c.ScrapeURL(ctx, "http://tea.example/private/x"); err != nil || site.robots.Load() != 0 {
		t.Fatalf("off: err %v, robots.txt asked for %d times", err, site.robots.Load())
	}
	c.RespectRobots = true
	site.pages.Store(0)
	for _, path := range []string{"/private/x", "/moved"} {
		if _, err := c.ScrapeURL(ctx, "http://tea.example"+path); scrapeCode(err) != CodeRobots {
			t.Errorf("%s: err = %v, want it disallowed", path, err)
		}
	}
	if n := site.pages.Load(); n != 0 {
		t.Errorf("%d disallowed pages fetched", n)
	}
	// Crawl-delay spaces the starts: the third is two delays after the first.
	at := time.Now()
	var wg sync.WaitGroup
	for i := range 3 {
		wg.Go(func() {
			if _, err := c.ScrapeURL(ctx, fmt.Sprintf("http://tea.example/%d", i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if took := time.Since(at); took < 600*time.Millisecond {
		t.Errorf("three pages took %s, want them 300ms apart", took)
	}
	if n := site.robots.Load(); n != 1 {
		t.Errorf("robots.txt asked for %d times, want once", n)
	}
}

// A robots.txt a site cannot give allows the page, and is not asked for again
// at the next one.
func TestRobotsFailOpen(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"500":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"404":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
		"timeout": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			site := newRobotsSite(t, answer)
			c := gatedDirect(site.Server)
			c.RespectRobots = true
			c.HTTPClient.Timeout = 300 * time.Millisecond
			for range 2 {
				if _, err := c.ScrapeURL(context.Background(), "http://tea.example/private/x"); err != nil {
					t.Errorf("err = %v, want the page read", err)
				}
			}
			if n := site.robots.Load(); n != 1 {
				t.Errorf("robots.txt asked for %d times, want once", n)
			}
		})
	}
}

// A read held to a domain list has its robots.txt held to it too: an unlisted
// host it redirects to is not asked, and the page is read as with any
// robots.txt that cannot be had. A read with no list still gets the rules.
func TestRobotsRedirectKeepsToTheDomainList(t *testing.T) {
	var offList atomic.Int32
	site := newRobotsSite(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "tea.example" {
			offList.Add(1)
			_, _ = w.Write([]byte(teaRobots))
			return
		}
		http.Redirect(w, r, "http://rules.example/robots.txt", http.StatusFound)
	})
	c := gatedDirect(site.Server)
	c.RespectRobots = true
	const page = "http://tea.example/private/x"
	if _, err := c.ScrapeURL(WithRedirectScope(context.Background(), []string{"tea.example"}), page); err != nil {
		t.Errorf("err = %v, want the page read", err)
	}
	if n := offList.Load(); n != 0 {
		t.Errorf("the unlisted host was asked %d times", n)
	}
	if _, err := c.ScrapeURL(context.Background(), page); scrapeCode(err) != CodeRobots {
		t.Errorf("no list: err = %v, want the page disallowed", err)
	}
}

// Sites that keep their robots.txt on one shared host ask it two at a time,
// each having given up its own site's turn.
func TestRobotsRedirectsTakeTheirHostsTurn(t *testing.T) {
	var running, most atomic.Int32
	site := newRobotsSite(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "rules.example" {
			http.Redirect(w, r, "http://rules.example/robots.txt", http.StatusFound)
			return
		}
		n := running.Add(1)
		defer running.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(50 * time.Millisecond)
		_, _ = w.Write([]byte(teaRobots))
	})
	c := gatedDirect(site.Server)
	c.RespectRobots = true
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if _, err := c.ScrapeURL(context.Background(), fmt.Sprintf("http://tea%d.example/private/x", i)); scrapeCode(err) != CodeRobots {
				t.Errorf("site %d: err = %v, want the shared rules kept to", i, err)
			}
		})
	}
	wg.Wait()
	if n := most.Load(); n != maxPerHost {
		t.Errorf("the shared host had %d fetches at once, want %d", n, maxPerHost)
	}
}

// A 429 for the robots.txt allows the page, once the host has had its rest.
func TestA429ForRobotsRestsItsHost(t *testing.T) {
	site := newRobotsSite(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	c := gatedDirect(site.Server)
	c.RespectRobots = true
	at := time.Now()
	if _, err := c.ScrapeURL(context.Background(), "http://tea.example/private/x"); err != nil {
		t.Errorf("err = %v, want the page read", err)
	}
	if took := time.Since(at); took < 900*time.Millisecond {
		t.Errorf("the page was asked for after %s, want the Retry-After waited out", took)
	}
}

// A disallowed page is not handed to another scraper: a search keeps its
// snippet, a PDF is not passed on, and a revisit ends there.
func TestADisallowedPageGoesToNoOtherScraper(t *testing.T) {
	site := newRobotsSite(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(teaRobots)) })
	c := gatedDirect(site.Server)
	c.RespectRobots = true
	hosted := &revisitScraper{}
	st := &SearchTools{Scraper: c, Named: c}
	f, sig := st.fetch(context.Background(), SearchResult{Title: "Tea", URL: "http://tea.example/private/x", Content: "Tea snippet"})
	if sig.Status != "degraded" || sig.Code != CodeRobots || f.Content != "Tea snippet" {
		t.Errorf("search: %+v, %+v", f, sig)
	}
	st = &SearchTools{Scraper: hosted, Direct: c, PDFs: c}
	if _, sig := st.Revisit(context.Background(), "http://tea.example/private/x"); sig.Code != CodeRobots {
		t.Errorf("revisit: %+v", sig)
	}
	if _, err := st.scrape(context.Background(), "http://tea.example/private/x.pdf"); scrapeCode(err) != CodeRobots {
		t.Errorf("PDF: %v", err)
	}
	if hosted.n != 0 {
		t.Errorf("the hosted scraper was asked %d times for a disallowed page", hosted.n)
	}
}

// Every reader the options build keeps to robots.txt, or none.
func TestRespectRobotsReachesEveryReader(t *testing.T) {
	for _, on := range []bool{false, true} {
		st, err := NewReader(Options{RespectRobots: on})
		if err != nil {
			t.Fatal(err)
		}
		named, _ := (&SearchTools{Named: namedDirect(Options{RespectRobots: on}, nil)}).namedReader().(*DirectClient)
		for name, c := range map[string]*DirectClient{"scraper": st.Scraper.(*DirectClient), "revisit": st.directReader(), "named": named} {
			if c.RespectRobots != on {
				t.Errorf("respect_robots %v: the %s reader has %v", on, name, c.RespectRobots)
			}
		}
	}
}

// originFunc is the origin a render's documents are fetched from.
type originFunc func(*http.Request) (*http.Response, error)

func (f originFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// renderHeld renders start as DirectClient.render does, its first turn taken,
// startup before the browser asks for anything, with the page's script or
// server sending it on to hop.
func renderHeld(t *testing.T, c *DirectClient, start, hop string, startup time.Duration, origin func(f *fakeCDP) http.RoundTripper) error {
	t.Helper()
	f := newFakeCDP(t)
	f.redirects[start] = hop
	f.html[hop] = []string{renderedTide}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	at, err := url.Parse(start)
	if err != nil {
		return err
	}
	release, err := c.hostTurn(ctx, at, &readClock{})
	if err != nil {
		return err
	}
	time.Sleep(startup)
	ctx, end := c.withDocumentTurns(ctx, at, release)
	defer end()
	opts := f.opts(nil)
	opts.fetch, opts.turn = newPageClient(origin(f)), documentTurnOf(ctx)
	_, err = renderPage(ctx, dialFake(t, ctx, f), start, opts)
	return err
}

// The documents a browser is sent on to count against the host they are on,
// and renders whose pages stay on one host do not wait on each other for good.
func TestBrowserDocumentsTakeTheirHostsTurn(t *testing.T) {
	for name, start := range map[string]string{"from other hosts": "https://tea%d.example/app", "from the host itself": "https://busy.example/app%d"} {
		t.Run(name, func(t *testing.T) {
			c := &DirectClient{hosts: &hostGate{}}
			var running, most atomic.Int32
			origin := func(f *fakeCDP) http.RoundTripper {
				return originFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Hostname() == "busy.example" {
						n := running.Add(1)
						defer running.Add(-1)
						for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
						}
						time.Sleep(50 * time.Millisecond)
					}
					return f.RoundTrip(r)
				})
			}
			var wg sync.WaitGroup
			for i := range 6 {
				wg.Go(func() {
					if err := renderHeld(t, c, fmt.Sprintf(start, i), fmt.Sprintf("https://busy.example/page%d", i), 0, origin); err != nil {
						t.Errorf("render %d: %v", i, err)
					}
				})
			}
			wg.Wait()
			if n := most.Load(); n != maxPerHost {
				t.Errorf("the host had %d documents fetched at once, want %d", n, maxPerHost)
			}
		})
	}
}

// A document answered 429 rests its host, and Crawl-delay spaces documents.
func TestBrowserDocumentsPaceTheirHost(t *testing.T) {
	site := newRobotsSite(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(teaRobots)) })
	c := gatedDirect(site.Server)
	c.RespectRobots = true
	var mu sync.Mutex
	var starts []time.Time
	limited := false
	origin := func(f *fakeCDP) http.RoundTripper {
		return originFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			starts = append(starts, time.Now())
			mu.Unlock()
			resp, err := f.RoundTrip(r)
			if err == nil && limited && r.URL.Path == "/page" {
				resp.StatusCode = http.StatusTooManyRequests
				resp.Header.Set("Retry-After", "4")
			}
			return resp, err
		})
	}
	const start, hop = "http://tea.example/app", "http://tea.example/page"
	// The browser takes longer to start than the site's 300ms.
	if err := renderHeld(t, c, start, hop, 400*time.Millisecond, origin); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 || starts[1].Sub(starts[0]) < 250*time.Millisecond {
		t.Errorf("documents started at %v, want them the site's 300ms apart", starts)
	}
	limited = true
	if err := renderHeld(t, c, start, hop, 0, origin); scrapeCode(err) != "429" {
		t.Fatalf("err = %v, want the document's 429", err)
	}
	if rest := time.Until(c.hosts.hosts["tea.example"].next); rest < 3*time.Second || rest > maxHostWait {
		t.Errorf("the host rests %s, want the 4s its Retry-After asked", rest)
	}
	if err := renderHeld(t, c, "http://tea.example/private/x", hop, 0, origin); !errors.Is(err, errRobots) {
		t.Errorf("err = %v, want the page disallowed", err)
	}
}
