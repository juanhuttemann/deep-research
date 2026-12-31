package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeLitEnv makes the test binary act as LiteParse's lit command: its
// value is the behaviour to fake. It is a real process on every platform,
// so the runner's pipes, exit codes and kill are exercised as with lit.
const fakeLitEnv = "DEEP_RESEARCH_FAKE_LIT"

// fakeLitFIFOEnv names a FIFO the "slow" mode holds open while it runs.
const fakeLitFIFOEnv = "DEEP_RESEARCH_FAKE_LIT_FIFO"

// fakeLitMarkerEnv names the file the "slowonce" mode marks its first run in.
const fakeLitMarkerEnv = "DEEP_RESEARCH_FAKE_LIT_MARKER"

func TestMain(m *testing.M) {
	if mode, ok := os.LookupEnv(fakeLitEnv); ok {
		os.Exit(fakeLit(mode))
	}
	if mode, ok := os.LookupEnv(fakeBrowserEnv); ok {
		os.Exit(fakeBrowser(mode))
	}
	os.Exit(m.Run())
}

// fakeLit answers as lit would: the "ok" mode prints a Markdown document
// that echoes its arguments and the number of bytes read from stdin.
func fakeLit(mode string) int {
	in, _ := io.ReadAll(os.Stdin)
	switch mode {
	case "ok":
		fmt.Printf("# Invented Widget Specification\n\nargs: %s\nbytes: %d\n\n| Size | Load |\n|---|---|\n| M4 | 12 kN |\n\n%s\n",
			strings.Join(os.Args[1:], " "), len(in), strings.Repeat("Each widget is rated for its load at room temperature. ", 5))
	case "slides":
		fmt.Print(fakeLitSlides(strings.Join(os.Args[1:], " ")))
	case "fail", "nonode", "norun":
		return fakeLitFailure(mode)
	case "empty":
		fmt.Print("\n  \n")
	case "slow":
		// With a FIFO named, hold its write end open while stalling: its
		// reader sees EOF the moment this process ends, reaped or not.
		if fifo := os.Getenv(fakeLitFIFOEnv); fifo != "" {
			if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
				defer f.Close()
			}
		}
		time.Sleep(time.Minute)
	case "huge":
		chunk := strings.Repeat("x", 1<<16)
		for range litOutputLimit/len(chunk) + 2 {
			fmt.Print(chunk)
		}
	case "slowonce":
		// The first run stalls, later ones answer: the marker file says
		// which this is.
		marker := os.Getenv(fakeLitMarkerEnv)
		if _, err := os.Stat(marker); err != nil {
			_ = os.WriteFile(marker, nil, 0o600)
			time.Sleep(time.Minute)
		}
		fmt.Print("# Invented Widget Specification\n\nRead on the retry.\n")
	case "wrapper":
		// As npm's lit.cmd does, run the parser as a child: here one that
		// stalls, whose pid goes to the marker file.
		self, _ := os.Executable()
		child := exec.Command(self)
		child.Env = append(os.Environ(), fakeLitEnv+"=slow")
		if err := child.Start(); err != nil {
			return 2
		}
		_ = os.WriteFile(os.Getenv(fakeLitMarkerEnv), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		_ = child.Wait()
	case "version":
		fmt.Println("2.22.0")
	}
	return 0
}

// fakeLitSlides is an invented slide deck as lit run with args prints it: a
// placeholder where each picture is, unless told to leave pictures out.
func fakeLitSlides(args string) string {
	image := "![](img_p1_1.png)\n\n"
	if strings.Contains(args, "--image-mode off") {
		image = ""
	}
	filler := strings.Repeat(image+"General notes about the invented company and its offices.\n\n", 30)
	return "# Invented Widget Review\n\n" + filler +
		"## Coastal plant\n\n" + image + "Figures cover the pilot line only.\n\n" +
		image + "Widget output reached 412 units per shift.\n\n" + filler
}

// fakeLitFailure is lit failing on the file ("fail"), or what env and a
// shell answer for a lit script whose Node is gone.
func fakeLitFailure(mode string) int {
	if mode == "fail" {
		fmt.Fprintln(os.Stderr, "[liteparse] total: 1.0ms")
		fmt.Fprintln(os.Stderr, "Error: PDF error: invalid PDF format")
		return 1
	}
	fmt.Fprintln(os.Stderr, "env: 'node': No such file or directory\x1b[2J")
	fmt.Fprintln(os.Stderr, "env: use -[v]S to pass options in shebang lines")
	if mode == "norun" {
		return 126
	}
	return 127
}

// fakeLitParser is a LiteParse running the test binary in mode.
func fakeLitParser(t *testing.T, mode string) *LiteParse {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLitEnv, mode)
	return &LiteParse{Path: self, MaxPages: 7, Timeout: 10 * time.Second}
}

// pdfServer serves body as kind at every path, counting the requests and
// keeping the last Accept header.
type pdfServer struct {
	*httptest.Server
	hits   atomic.Int32
	accept atomic.Value
}

func newPDFServer(t *testing.T, kind string, body []byte) *pdfServer {
	t.Helper()
	s := &pdfServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.accept.Store(r.Header.Get("Accept"))
		w.Header().Set("Content-Type", kind)
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

// publicDirect is a DirectClient whose dials of any public name reach
// server, as in TestDirectPageReaderPreservesBodyAndRejectsPrivateTargets.
func publicDirect(server *httptest.Server, docs *LiteParse) *DirectClient {
	c := NewDirectClient(5 * time.Second)
	c.Docs = docs
	c.hosts = &hostGate{} // a 429 in one test is not to hold up another
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	return c
}

var inventedPDF = []byte("%PDF-1.7\n% invented test bytes, not a real document\n")

func TestPDFIsReadByLit(t *testing.T) {
	server := newPDFServer(t, "application/pdf", inventedPDF)
	c := publicDirect(server.Server, fakeLitParser(t, "ok"))
	p, err := c.ScrapeURL(context.Background(), "http://public.example/widget.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if p.Reader != ReaderLiteParse || p.Title != "Invented Widget Specification" || p.FinalURL != "http://public.example/widget.pdf" {
		t.Errorf("page = %+v", p)
	}
	for _, want := range []string{"args: parse - --format markdown --no-ocr --image-mode off --max-pages 7", fmt.Sprintf("bytes: %d", len(inventedPDF)), "| M4 | 12 kN |"} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("missing %q in %q", want, p.Content)
		}
	}
	if got := server.accept.Load(); got != "text/html,text/plain;q=0.9,application/pdf;q=0.8" {
		t.Errorf("Accept = %q", got)
	}
}

// Without a parser the built-in reader is as it was: PDFs are refused and
// it does not ask for them.
func TestNoParserLeavesPDFsToTheSnippet(t *testing.T) {
	server := newPDFServer(t, "application/pdf", inventedPDF)
	c := publicDirect(server.Server, nil)
	if _, err := c.ScrapeURL(context.Background(), "http://public.example/widget.pdf"); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Errorf("err = %v, want unsupported", err)
	}
	if got := server.accept.Load(); got != "text/html,text/plain;q=0.9" {
		t.Errorf("Accept = %q", got)
	}
	if NewLiteParse(Options{LiteParsePath: "  "}) != nil {
		t.Error("a blank path made a parser")
	}
}

// Generic bytes are a PDF only when they begin as one; any other binary
// never reaches lit.
func TestOctetStreamIsSniffed(t *testing.T) {
	server := newPDFServer(t, "application/octet-stream", inventedPDF)
	if p, err := publicDirect(server.Server, fakeLitParser(t, "ok")).ScrapeURL(context.Background(), "http://public.example/download"); err != nil || p.Reader != ReaderLiteParse {
		t.Errorf("PDF bytes served as octet-stream: page %+v, err %v", p, err)
	}
	binary := newPDFServer(t, "application/octet-stream", []byte("PK\x03\x04 an invented archive"))
	// The "fail" lit would say "invalid PDF format": the error must be the
	// reader's own refusal, made before any lit runs.
	_, err := publicDirect(binary.Server, fakeLitParser(t, "fail")).ScrapeURL(context.Background(), "http://public.example/archive")
	if err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Errorf("a non-PDF binary was handed on: %v", err)
	}
	image := newPDFServer(t, "image/png", inventedPDF)
	if _, err := publicDirect(image.Server, fakeLitParser(t, "fail")).ScrapeURL(context.Background(), "http://public.example/a.png"); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Errorf("an image was handed on: %v", err)
	}
}

func TestPDFOverTheLimitIsRefused(t *testing.T) {
	big := append(append([]byte{}, inventedPDF...), make([]byte, docLimit)...)
	server := newPDFServer(t, "application/pdf", big)
	_, err := publicDirect(server.Server, fakeLitParser(t, "fail")).ScrapeURL(context.Background(), "http://public.example/big.pdf")
	if err == nil || !strings.Contains(err.Error(), "exceeds extraction limit") {
		t.Errorf("err = %v, want the size limit", err)
	}
}

// Every way lit can fail is an error, which SearchTools turns into the
// result's snippet.
func TestLitFailuresAreErrors(t *testing.T) {
	for mode, want := range map[string]string{
		"fail":  "invalid PDF format",
		"empty": errEmptyScrape.Error(),
		"huge":  "output exceeds its limit",
	} {
		server := newPDFServer(t, "application/pdf", inventedPDF)
		_, err := publicDirect(server.Server, fakeLitParser(t, mode)).ScrapeURL(context.Background(), "http://public.example/x.pdf")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", mode, err, want)
		}
	}
	missing := &LiteParse{Path: "deep-research-no-such-lit", MaxPages: 1, Timeout: time.Second}
	if _, err := missing.Parse(context.Background(), inventedPDF); err == nil {
		t.Error("a missing lit command parsed")
	}
}

func TestSlowLitIsKilled(t *testing.T) {
	lp := fakeLitParser(t, "slow")
	lp.Timeout = 300 * time.Millisecond
	start := time.Now()
	_, err := lp.Parse(context.Background(), inventedPDF)
	if err == nil || !strings.Contains(err.Error(), "gave up after 300ms") {
		t.Errorf("err = %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("a stalled lit held the read for %s", took)
	}
}

// The download stays the reader's, with its checks: a private address is
// refused before any request, and so is a redirect to one, whatever the
// parser would make of the answer.
func TestPDFReadKeepsTheAddressChecks(t *testing.T) {
	server := newPDFServer(t, "application/pdf", inventedPDF)
	c := NewDirectClient(time.Second)
	c.Docs = fakeLitParser(t, "ok")
	if _, err := c.ScrapeURL(context.Background(), server.URL+"/x.pdf"); !errors.Is(err, errBlockedTarget) {
		t.Errorf("private URL read: %v", err)
	}
	if server.hits.Load() != 0 {
		t.Error("the private address was requested")
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, server.URL+"/x.pdf", http.StatusFound)
	}))
	defer redirect.Close()
	rc := publicDirect(redirect, fakeLitParser(t, "ok"))
	rc.HTTPClient.CheckRedirect = c.HTTPClient.CheckRedirect
	if _, err := rc.ScrapeURL(context.Background(), "http://public.example/x.pdf"); !errors.Is(err, errBlockedTarget) {
		t.Errorf("redirect to a private address followed: %v", err)
	}
	if server.hits.Load() != 0 {
		t.Error("the redirect's private target was requested")
	}
}

// A PDF lit cannot read keeps the search result's snippet, as before.
func TestFailedPDFReadKeepsTheSnippet(t *testing.T) {
	pdf := newPDFServer(t, "application/pdf", inventedPDF)
	sx := newSearXNGServer(t, []map[string]any{{"title": "Widget spec", "url": "http://public.example/widget.pdf", "content": "Search snippet"}})
	defer sx.Close()
	st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: publicDirect(pdf.Server, fakeLitParser(t, "fail")),
		MaxURLsPerQuery: 3, ScrapeParallelism: 1}
	got, err := st.Search(context.Background(), "widget", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Reader != "" {
		t.Errorf("findings = %+v", got.Findings)
	}
}

// liteparse_path reaches the built-in reader wherever it reads search
// results, model-named URLs, or --revisit PDFs.
func TestLiteParseIsWiredToTheBuiltInReader(t *testing.T) {
	o := Options{SearXNGURL: "http://127.0.0.1:1", Scraper: ScraperDirect, LiteParsePath: "lit"}
	st, err := NewSearchToolsFrom(o, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := st.Scraper.(*DirectClient)
	if !ok {
		t.Fatalf("scraper = %#v, want *DirectClient", st.Scraper)
	}
	assertDirectPDFWiring(t, "scraper", d, true)
	assertDirectPDFWiring(t, "revisit", st.directReader(), true)

	none := o
	none.Scraper = ScraperNone
	r, err := NewReader(none)
	if err != nil {
		t.Fatal(err)
	}
	nd, ok := r.namedReader().(*DirectClient)
	if !ok {
		t.Fatalf("model-named URLs: %#v", r.namedReader())
	}
	assertDirectPDFWiring(t, "named", nd, true)
	assertDirectPDFWiring(t, "reader revisit", r.directReader(), true)

	plain, err := NewReader(Options{Scraper: ScraperNone})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Named != nil || plain.Direct != nil {
		t.Errorf("without liteparse_path direct readers were made up front: named=%#v direct=%#v", plain.Named, plain.Direct)
	}
	assertDirectPDFWiring(t, "plain revisit", plain.directReader(), false)

	fc, err := NewSearchToolsFrom(Options{SearXNGURL: "http://127.0.0.1:1", FirecrawlURL: "http://127.0.0.1:2", LiteParsePath: "lit"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if fc.Scraper.Name() != ScraperFirecrawl || fc.Named != nil {
		t.Errorf("firecrawl setup: scraper %s, named %#v", fc.Scraper.Name(), fc.Named)
	}
	assertDirectPDFWiring(t, "firecrawl revisit", fc.directReader(), true)
}

func assertDirectPDFWiring(t *testing.T, label string, d *DirectClient, wantDocs bool) {
	t.Helper()
	if d.BuiltinPDF == nil {
		t.Errorf("%s: BuiltinPDF = nil", label)
	}
	if wantDocs {
		if d.Docs == nil || d.Docs.MaxPages != DefaultLiteParseMaxPages || d.Docs.Timeout != DefaultLiteParseTimeout {
			t.Errorf("%s: Docs = %#v, want default LiteParse", label, d.Docs)
		}
		return
	}
	if d.Docs != nil {
		t.Errorf("%s: Docs = %#v, want nil", label, d.Docs)
	}
}

// Revisiting a PDF with LiteParse enabled fetches fresh via DirectClient
// (preserving SSRF and --domains hop-by-hop redirect checks) and parses via
// lit, tagging ReaderLiteParse without calling any fallback scraper.
func TestRevisitReadsPDFWithLiteParseAndDomainScope(t *testing.T) {
	srv, hits := hostServer(t)
	direct := publicDirect(srv, fakeLitParser(t, "ok"))
	direct.HTTPClient.CheckRedirect = NewDirectClient(time.Second).HTTPClient.CheckRedirect
	hosted := &revisitScraper{}
	st := &SearchTools{Scraper: hosted, Direct: direct, Domains: []string{"listed.example"}}

	f, sig := st.Revisit(context.Background(), "http://listed.example/in")
	if f == nil || sig.Status != "ok" || f.Reader != ReaderLiteParse || f.Engine != EngineRevisit || f.URL != "http://listed.example/doc.pdf" {
		t.Fatalf("in-scope PDF revisit: finding=%+v signal=%+v", f, sig)
	}
	if IsDirectReader(f.Reader) {
		t.Errorf("IsDirectReader(%q) = true, want false so revisit reports not_comparable", f.Reader)
	}
	if !strings.Contains(f.Content, "| M4 | 12 kN |") {
		t.Errorf("content = %q, want LiteParse table", f.Content)
	}
	if hosted.n != 0 {
		t.Errorf("hosted fallback called %d times on readable PDF, want 0", hosted.n)
	}

	// Off-scope redirect on a PDF is blocked before fetching and never falls
	// back to the hosted scraper.
	if f, sig := st.Revisit(context.Background(), "http://listed.example/off"); f != nil || sig.Code != CodeOffScope {
		t.Errorf("off-scope PDF redirect: finding=%+v signal=%+v", f, sig)
	}
	if hits["unlisted.example"].Load() != 0 {
		t.Errorf("unlisted host fetched %d times, want 0", hits["unlisted.example"].Load())
	}
	if hosted.n != 0 {
		t.Errorf("hosted fallback called %d times after off-scope redirect, want 0", hosted.n)
	}

	// Private targets are rejected before any request.
	if f, sig := st.Revisit(context.Background(), "http://127.0.0.1/spec.pdf"); f != nil || sig.Code != CodeTargetRejected {
		t.Errorf("private PDF target: finding=%+v signal=%+v", f, sig)
	}
}

func TestLitVersion(t *testing.T) {
	if v, err := fakeLitParser(t, "version").Version(context.Background()); err != nil || v != "2.22.0" {
		t.Errorf("version %q, err %v", v, err)
	}
}

// The media type is matched whole: a lookalike never reaches lit, and a
// PDF type with parameters does.
func TestPDFMediaTypeIsMatchedExactly(t *testing.T) {
	for kind, want := range map[string]bool{
		"application/pdf":                           true,
		"Application/PDF; charset=binary":           true,
		"application/pdfx":                          false,
		`image/png; name="application/pdf"`:         false,
		"application/x-pdf-viewer":                  false,
		"application/octet-stream":                  true,
		`application/octet-stream; name="spec.pdf"`: true,
		"": false,
	} {
		if got := isPDF(strings.ToLower(kind), inventedPDF); got != want {
			t.Errorf("isPDF(%q) = %v, want %v", kind, got, want)
		}
	}
	lookalike := newPDFServer(t, "application/pdfx", inventedPDF)
	if _, err := publicDirect(lookalike.Server, fakeLitParser(t, "ok")).ScrapeURL(context.Background(), "http://public.example/x"); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Errorf("a lookalike type was read: %v", err)
	}
}

// hostServer answers by host: listed.example/off redirects to an unlisted
// host, listed.example/in to another listed page, and every page is a PDF.
// It counts the requests each host got.
func hostServer(t *testing.T) (*httptest.Server, map[string]*atomic.Int32) {
	t.Helper()
	hits := map[string]*atomic.Int32{"listed.example": {}, "unlisted.example": {}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		host = cmpOr(host, r.Host)
		if n := hits[host]; n != nil {
			n.Add(1)
		}
		switch {
		case host == "listed.example" && (r.URL.Path == "/off" || r.URL.Path == "/off.pdf"):
			http.Redirect(w, r, "http://unlisted.example/doc.pdf", http.StatusFound)
		case host == "listed.example" && r.URL.Path == "/in":
			http.Redirect(w, r, "http://listed.example/doc.pdf", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(inventedPDF)
		}
	}))
	t.Cleanup(s.Close)
	return s, hits
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Under --domains the built-in reader holds every redirect to the list on
// search results and on the URLs a model names, as on a revisit: a listed
// page that redirected off it had the unlisted site's PDF read and cited
// under the listed URL.
func TestDomainScopeHoldsSearchAndNamedReads(t *testing.T) {
	results := []map[string]any{
		{"title": "Off", "url": "http://listed.example/off", "content": "Off snippet"},
		{"title": "In", "url": "http://listed.example/in", "content": "In snippet"},
	}
	for _, named := range []bool{false, true} {
		server, hits := hostServer(t)
		reader := publicDirect(server, fakeLitParser(t, "ok"))
		st := &SearchTools{Domains: []string{"listed.example"}, MaxURLsPerQuery: 3, ScrapeParallelism: 1}
		var got *SearchResults
		if named {
			st.Named = reader
			got = st.Read(context.Background(), "q", []SearchResult{{Title: "Off", URL: "http://listed.example/off"}, {Title: "In", URL: "http://listed.example/in"}})
		} else {
			sx := newSearXNGServer(t, results)
			defer sx.Close()
			st.Engine, st.Scraper = NewSearXNGClient(sx.URL, time.Second), reader
			var err error
			if got, err = st.Search(context.Background(), "q", nil); err != nil {
				t.Fatal(err)
			}
		}
		if n := hits["unlisted.example"].Load(); n != 0 {
			t.Errorf("named=%v: the unlisted host was requested %d times", named, n)
		}
		var read []string
		for _, f := range got.Findings {
			if f.Reader == ReaderLiteParse {
				read = append(read, f.URL)
			}
		}
		if len(read) != 1 || read[0] != "http://listed.example/in" {
			t.Errorf("named=%v: read %v, want only the in-list redirect's PDF", named, read)
		}
	}
}

// With LiteParse on, the type is parsed before the reader picks a path: a
// substring match sent a PDF whose type named text in a parameter down the
// text path as raw bytes, and let a binary through the same way.
func TestTextInATypeParameterIsNotText(t *testing.T) {
	pdf := newPDFServer(t, `application/pdf; name="text/plain.pdf"`, inventedPDF)
	if p, err := publicDirect(pdf.Server, fakeLitParser(t, "ok")).ScrapeURL(context.Background(), "http://public.example/a"); err != nil || p.Reader != ReaderLiteParse {
		t.Errorf("PDF with a text-looking parameter: page %+v, err %v", p, err)
	}
	binary := newPDFServer(t, `application/zip; name="text/plain"`, []byte("PK\x03\x04 an invented archive"))
	if _, err := publicDirect(binary.Server, fakeLitParser(t, "fail")).ScrapeURL(context.Background(), "http://public.example/b"); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Errorf("a binary with a text-looking parameter was read: %v", err)
	}
	html := newPDFServer(t, "Text/HTML; charset=utf-8", []byte("<title>Invented</title><main><p>Plain page text for the reader.</p></main>"))
	if p, err := publicDirect(html.Server, fakeLitParser(t, "fail")).ScrapeURL(context.Background(), "http://public.example/c"); err != nil || p.Reader != DirectReader() {
		t.Errorf("HTML with LiteParse on: page %+v, err %v", p, err)
	}
}

// A search whose own deadline ends a PDF read while lit runs returns that
// deadline, so a search waiting on the same read retries it: the killed
// process's exit error, or the timeout message, read as the PDF's failure,
// and the waiter kept the snippet with time left.
func TestStoppedPDFReadIsRetriedByTheWaitingSearch(t *testing.T) {
	server := newPDFServer(t, "application/pdf", inventedPDF)
	lp := fakeLitParser(t, "slowonce")
	t.Setenv(fakeLitMarkerEnv, t.TempDir()+"/first")
	st := &SearchTools{Scraper: publicDirect(server.Server, lp)}
	const url = "http://public.example/widget.pdf"
	lead, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	leadErr := make(chan error, 1)
	go func() {
		_, err := st.scrapeShared(lead, url)
		leadErr <- err
	}()
	// The waiter joins once the leader's read has begun.
	deadline := time.Now().Add(5 * time.Second)
	for {
		st.flightsMu.Lock()
		_, flying := st.flights[CanonicalURL(url)]
		st.flightsMu.Unlock()
		if flying || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	page, err := st.scrapeShared(context.Background(), url)
	if err != nil || page == nil || page.Reader != ReaderLiteParse || !strings.Contains(page.Content, "Read on the retry") {
		t.Errorf("waiter: page %+v, err %v", page, err)
	}
	if err := <-leadErr; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("leader: err %v, want its own deadline", err)
	}
	// lit's own timeout stays the PDF's failure, which nobody retries.
	slow := fakeLitParser(t, "slow")
	slow.Timeout = 200 * time.Millisecond
	if _, err := slow.Parse(context.Background(), inventedPDF); err == nil || stoppedErr(err) {
		t.Errorf("lit's own timeout read as a stop: %v", err)
	}
}

// The --domains check reads a listed site's page before the run stores its
// list, and doctor --domains never stores it: with LiteParse on, a listed
// result that redirected off the list had an unlisted site's PDF read and
// the listed site called readable. Both of its reads, the result's page and
// an unindexed site's home page, are held to the list it is given.
func TestDomainCheckHoldsPDFReadsToTheList(t *testing.T) {
	saved := probeRetryWait
	probeRetryWait = 0
	t.Cleanup(func() { probeRetryWait = saved })
	hits := map[string]*atomic.Int32{"listed.example.com": {}, "unlisted.example.com": {}, "bare.example.com": {}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.Split(r.Host, ":")[0]
		if n := hits[host]; n != nil {
			n.Add(1)
		}
		switch {
		case host == "listed.example.com" && r.URL.Path == "/off", host == "bare.example.com":
			http.Redirect(w, r, "https://unlisted.example.com/doc.pdf", http.StatusFound)
		case host == "listed.example.com" && r.URL.Path == "/in":
			http.Redirect(w, r, "https://listed.example.com/doc.pdf", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(inventedPDF)
		}
	}))
	defer server.Close()
	reader := publicDirect(server, fakeLitParser(t, "ok"))
	reader.HTTPClient.Transport.(*http.Transport).TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
	// stored is a list a run stored earlier (ScopeTo); the list the check
	// is given wins over it either way.
	var stored []string
	check := func(results ...SearchResult) []DomainCheck {
		st := &SearchTools{Engine: &recordingEngine{results: results}, Scraper: reader, ScrapeParallelism: 1, Domains: stored}
		return st.CheckDomains(context.Background(), []string{"listed.example.com", "bare.example.com"})
	}
	for _, stored = range [][]string{nil, {"listed.example.com", "unlisted.example.com"}} {
		checkOffList(t, check, hits, stored)
	}
	stored = []string{"unlisted.example.com"}
	if got := check(SearchResult{URL: "https://listed.example.com/in"}); got[0].Status != DomainOK {
		t.Errorf("an in-list PDF did not pass under a stored list without it: %+v", got[0])
	}
}

// checkOffList is TestDomainCheckHoldsPDFReadsToTheList's off-list case,
// under one stored list.
func checkOffList(t *testing.T, check func(...SearchResult) []DomainCheck, hits map[string]*atomic.Int32, stored []string) {
	t.Helper()
	got := check(SearchResult{URL: "https://listed.example.com/off"})
	if got[0].Status == DomainOK {
		t.Errorf("stored %v: listed.example passed on an unlisted site's PDF: %+v", stored, got[0])
	}
	if !strings.Contains(got[1].Detail, "did not load") {
		t.Errorf("stored %v: bare.example.com's home page was read off the list: %+v", stored, got[1])
	}
	if n := hits["unlisted.example.com"].Load(); n != 0 {
		t.Errorf("stored %v: the unlisted host was requested %d times", stored, n)
	}
	if got = check(SearchResult{URL: "https://listed.example.com/in"}); got[0].Status != DomainOK {
		t.Errorf("stored %v: an in-list PDF did not pass: %+v", stored, got[0])
	}
}

// scrapeRecorder is an external scraper that reads every page and keeps the
// URLs it was asked for.
type scrapeRecorder struct {
	mu   sync.Mutex
	urls []string
}

func (s *scrapeRecorder) Name() string { return ScraperFirecrawl }

func (s *scrapeRecorder) ScrapeURL(_ context.Context, url string) (*ScrapedContent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.urls = append(s.urls, url)
	return &ScrapedContent{URL: url, Content: "Read by the scraper.", Reader: ReaderFirecrawl}, nil
}

// litBesideScraper searches for results with an external scraper and pdfs
// ahead of it, and returns each finding by URL.
func litBesideScraper(t *testing.T, pdfs *DirectClient, domains []string, urls ...string) (map[string]SearchFinding, []SourceSignal, *scrapeRecorder) {
	t.Helper()
	var results []map[string]any
	for _, u := range urls {
		results = append(results, map[string]any{"title": "Widget", "url": u, "content": "Search snippet"})
	}
	sc := &scrapeRecorder{}
	st := &SearchTools{Engine: NewSearXNGClient(newSearXNGServer(t, results).URL, time.Second), Scraper: sc, PDFs: pdfs,
		Domains: domains, MaxURLsPerQuery: 5, ScrapeParallelism: 2}
	got, err := st.Search(context.Background(), "widget", nil)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]SearchFinding{}
	for _, f := range got.Findings {
		found[f.URL] = f
	}
	return found, got.Signals, sc
}

// A set liteparse_path did nothing for search results once Firecrawl read
// the pages: it reads the PDFs among them, and Firecrawl the rest.
func TestLiteParseReadsPDFsBesideAnotherScraper(t *testing.T) {
	const pdf, upper, page, unnamed = "http://public.example/widget.pdf", "http://public.example/B.PDF?v=2", "http://public.example/widget", "http://public.example/pdf/1234"
	server := newPDFServer(t, "application/pdf", inventedPDF)
	found, _, sc := litBesideScraper(t, publicDirect(server.Server, fakeLitParser(t, "ok")), nil, pdf, upper, page, unnamed)
	for u, want := range map[string]string{pdf: ReaderLiteParse, upper: ReaderLiteParse, page: ReaderFirecrawl, unnamed: ReaderFirecrawl} {
		if found[u].Reader != want {
			t.Errorf("%s read by %q, want %q", u, found[u].Reader, want)
		}
	}
	if len(sc.urls) != 2 || server.hits.Load() != 2 {
		t.Errorf("scraper asked for %v, %d direct downloads; want the two pages and the two PDFs", sc.urls, server.hits.Load())
	}
}

// Whatever stops lit from reading a PDF, the scraper reads it as it would
// have without lit.
func TestPDFLiteParseCannotReadGoesToTheScraper(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer refusing.Close()
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer stalled.Close()
	impatient := publicDirect(stalled, fakeLitParser(t, "ok"))
	impatient.HTTPClient.Timeout = 100 * time.Millisecond
	landing := newPDFServer(t, "text/html", []byte("<html><body><main><h1>Widget</h1><p>"+strings.Repeat("A landing page about the widget. ", 20)+"</p></main></body></html>"))
	for name, pdfs := range map[string]func() *DirectClient{
		"lit fails": func() *DirectClient {
			return publicDirect(newPDFServer(t, "application/pdf", inventedPDF).Server, fakeLitParser(t, "fail"))
		},
		"no text": func() *DirectClient {
			return publicDirect(newPDFServer(t, "application/pdf", inventedPDF).Server, fakeLitParser(t, "empty"))
		},
		"site refuses":     func() *DirectClient { return publicDirect(refusing, fakeLitParser(t, "ok")) },
		"download stalls":  func() *DirectClient { return impatient },
		"HTML at the name": func() *DirectClient { return publicDirect(landing.Server, fakeLitParser(t, "ok")) },
	} {
		found, signals, sc := litBesideScraper(t, pdfs(), nil, "http://public.example/widget.pdf")
		if f := found["http://public.example/widget.pdf"]; f.Reader != ReaderFirecrawl || len(sc.urls) != 1 || len(signals) != 1 || signals[0].Status != "ok" {
			t.Errorf("%s: finding %+v, signals %+v, scraper asked for %v", name, f, signals, sc.urls)
		}
	}
}

// The direct download ahead of a scraper is held to the address checks and
// the domain list at every redirect. One seen leaving the list is not handed
// to the scraper, which would follow it.
func TestPDFBesideAScraperKeepsTheRedirectChecks(t *testing.T) {
	srv, hits := hostServer(t)
	pdfs := publicDirect(srv, fakeLitParser(t, "ok"))
	pdfs.HTTPClient.CheckRedirect = NewDirectClient(time.Second).HTTPClient.CheckRedirect
	found, signals, sc := litBesideScraper(t, pdfs, []string{"listed.example"}, "http://listed.example/off.pdf")
	if f := found["http://listed.example/off.pdf"]; f.Reader != "" || f.Content != "Search snippet" || len(signals) != 1 || signals[0].Code != CodeOffScope {
		t.Errorf("redirect off the list: finding %+v, signals %+v", f, signals)
	}
	if len(sc.urls) != 0 || hits["unlisted.example"].Load() != 0 {
		t.Errorf("off-list redirect followed: scraper asked for %v, unlisted host hit %d times", sc.urls, hits["unlisted.example"].Load())
	}

	private := newPDFServer(t, "application/pdf", inventedPDF)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, private.URL+"/x.pdf", http.StatusFound)
	}))
	defer redirect.Close()
	pdfs = publicDirect(redirect, fakeLitParser(t, "ok"))
	pdfs.HTTPClient.CheckRedirect = NewDirectClient(time.Second).HTTPClient.CheckRedirect
	found, _, _ = litBesideScraper(t, pdfs, nil, "http://public.example/x.pdf")
	if f := found["http://public.example/x.pdf"]; f.Reader != ReaderFirecrawl || private.hits.Load() != 0 {
		t.Errorf("redirect to a private address: finding %+v, private host hit %d times", f, private.hits.Load())
	}
}

// A search stopped while lit runs ends there: the scraper is not asked, and
// the stop is returned as one, so a search waiting on the read retries it.
func TestStoppedPDFReadDoesNotReachTheScraper(t *testing.T) {
	server := newPDFServer(t, "application/pdf", inventedPDF)
	sc := &scrapeRecorder{}
	st := &SearchTools{Scraper: sc, PDFs: publicDirect(server.Server, fakeLitParser(t, "slow"))}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := st.scrape(ctx, "http://public.example/x.pdf"); !stoppedErr(err) || len(sc.urls) != 0 {
		t.Errorf("err = %v, scraper asked for %v", err, sc.urls)
	}
}

// Page text the engine sent with a PDF result is used as it is.
func TestInlinePDFTextIsLeftAlone(t *testing.T) {
	server := newPDFServer(t, "application/pdf", inventedPDF)
	st := &SearchTools{Scraper: &scrapeRecorder{}, PDFs: publicDirect(server.Server, fakeLitParser(t, "ok"))}
	page, err := st.body(context.Background(), SearchResult{URL: "http://public.example/x.pdf", Engine: EngineExa, Body: "Text from the search."})
	if err != nil || page.Reader != ReaderExaSearch || page.Content != "Text from the search." || server.hits.Load() != 0 {
		t.Errorf("page %+v, err %v, %d downloads", page, err, server.hits.Load())
	}
}

// Only liteparse_path beside an external scraper adds the reader: without
// it a PDF goes to the scraper with no direct request, as before.
func TestPDFReaderIsWiredOnlyBesideAnotherScraper(t *testing.T) {
	for _, c := range []struct {
		name string
		o    Options
		want bool
	}{
		{"firecrawl", Options{FirecrawlURL: "http://127.0.0.1:2", LiteParsePath: "lit"}, true},
		{"exa", Options{Scraper: EngineExa, ExaAPIKey: "k", LiteParsePath: "lit"}, true},
		{"tavily", Options{Scraper: EngineTavily, TavilyAPIKey: "k", LiteParsePath: "lit"}, true},
		{"firecrawl without lit", Options{FirecrawlURL: "http://127.0.0.1:2"}, false},
		{"firecrawl with a browser only", Options{FirecrawlURL: "http://127.0.0.1:2", BrowserPath: "chromium"}, false},
		{"direct", Options{Scraper: ScraperDirect, LiteParsePath: "lit"}, false},
		{"none", Options{Scraper: ScraperNone, LiteParsePath: "lit"}, false},
	} {
		c.o.SearXNGURL = "http://127.0.0.1:1"
		st, err := NewSearchToolsFrom(c.o, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		r, err := NewReader(c.o)
		if err != nil {
			t.Fatal(err)
		}
		for _, pdfs := range []*DirectClient{st.PDFs, r.PDFs} {
			if (pdfs != nil) != c.want {
				t.Errorf("%s: PDFs = %#v, want set %v", c.name, pdfs, c.want)
			} else if c.want && (pdfs.Docs == nil || pdfs.Browser != nil) {
				t.Errorf("%s: PDFs = %#v, want lit and no browser", c.name, pdfs)
			}
		}
	}

	found, _, sc := litBesideScraper(t, nil, nil, "http://public.example/widget.pdf")
	if f := found["http://public.example/widget.pdf"]; f.Reader != ReaderFirecrawl || len(sc.urls) != 1 {
		t.Errorf("without liteparse_path: finding %+v, scraper asked for %v", f, sc.urls)
	}
}
