package tools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// appData is the JSON a script-built page carries beside its markup.
var appData = `<script type="application/json">{"rows":["` + strings.Repeat("tide gauge reading, ", 600) + `"]}</script>`

// fileView is a code forge's page for one file: controls and headings, the
// file's size, and blob where the file's text goes.
func fileView(blob string) string {
	return `<!doctype html><title>tides/gauge.go at main · harbour/tides</title><body><header><a href="/">Forge</a></header><main>` + appData + `
<h2><button>Files</button></h2><button>main</button>
<h1>gauge.go</h1><button aria-labelledby="tip1"></button><span aria-hidden="true" id="tip1">Copy path to clipboard</span>
<h2>Latest commit</h2><h2>History</h2><a href="/log">History</a>
<div>12 lines (9 loc) · 310 Bytes</div>
<h2>File metadata and controls</h2><ul><li><button>Code</button></li><li><button>Blame</button></li></ul><a href="/raw">Raw</a>
<section>` + blob + `</section></main></body>`
}

const gutter = `<div><div>1</div><div>2</div><div>3</div><div>4</div><div>5</div><div>6</div><div>7</div><div>8</div><div>9</div><div>10</div><div>11</div><div>12</div></div>`

// A code forge's file view was read as its buttons and headings and counted
// as a source read in full.
func TestAShellIsNotAPage(t *testing.T) {
	for name, body := range map[string]string{
		"file view with no file": fileView(""),
		"only line numbers":      fileView(`<div aria-hidden="true">` + gutter + `</div>`),
		"an unopened dialog":     fileView(`<div aria-hidden="true" role="dialog"><p>Are you sure you want to delete this file?</p></div>`),
		"a block not displayed":  fileView(`<div aria-hidden="true" style="display: none"><p>Your session has expired.</p></div>`),
		"loading":                `<title>gauge.go · harbour</title><main><div role="status"><span>Loading</span></div></main>`,
		"loading in a paragraph": `<title>gauge.go · harbour</title><main><p>Loading…</p><p>Please wait...</p></main>`,
	} {
		if p, err := extractHTML(body, nil); !errors.Is(err, errEmptyScrape) {
			t.Errorf("%s: read as %+v, %v", name, p, err)
		}
	}
}

// The file's text is on the page, hidden only from screen readers.
func TestAShellIsReadFromItsAriaHiddenText(t *testing.T) {
	p, err := extractHTML(fileView(`<div aria-hidden="true">`+gutter+`<div><div>// Level is the water level</div><div>func <span>Level</span>() float64</div></div></div>`), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"// Level is the water level", "func Level() float64", "12 lines (9 loc)"} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("no %q in:\n%s", want, p.Content)
		}
	}
	for _, label := range []string{"Copy path", "Blame", "\n11\n"} {
		if strings.Contains(p.Content, label) {
			t.Errorf("%q kept in:\n%s", label, p.Content)
		}
	}
}

// Refusing a short real page is worse than missing a shell: each of these is
// read as before, script data or not, and its aria-hidden text stays out.
func TestAShortPageIsStillRead(t *testing.T) {
	const hidden = `<span aria-hidden="true">decoration</span>`
	long := strings.Repeat("<li><a href=/g>North harbour gauge</a></li>", 30)
	for name, c := range map[string]struct{ body, want string }{
		"notice":               {`<title>Notice</title><main>` + appData + hidden + `<h1>Closed</h1><p>The office is closed on Monday.</p></main>`, "closed on Monday"},
		"API reference":        {`<title>level</title><main>` + appData + hidden + `<h1>level</h1><pre>level(gauge) -> float</pre></main>`, "level(gauge) -> float"},
		"status":               {`<title>Status</title><main>` + appData + hidden + `<h1>Status</h1><div>All systems operational</div></main>`, "All systems operational"},
		"no spaces":            {`<title>公告</title><main>` + appData + hidden + `<h1>公告</h1><div>服务正常</div></main>`, "服务正常"},
		"table":                {`<title>Level</title><main>` + appData + hidden + `<table><tr><th>m</th></tr><tr><td>2.1</td></tr></table></main>`, "2.1"},
		"index of links":       {`<title>Gauges</title><main>` + appData + hidden + `<ul>` + long + `</ul></main>`, "North harbour gauge"},
		"no script data":       {`<title>Version</title><main>` + hidden + `<h1>Version</h1><div>3.2.1</div></main>`, "3.2.1"},
		"linked data only":     {`<title>Version</title><main>` + strings.Replace(appData, "application/json", "application/ld+json", 1) + hidden + `<div>3.2.1</div></main>`, "3.2.1"},
		"about loading":        {`<title>Loading</title><main>` + hidden + `<p>Loading a barge takes an hour.</p></main>`, "takes an hour"},
		"a rendered file view": {strings.Replace(fileView(`<article><h1>Tides</h1><p>Reads tide gauges.</p></article>`), "<h1>gauge.go", hidden+"<h1>README.md", 1), "Reads tide gauges."},
	} {
		p, err := extractHTML(c.body, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !strings.Contains(p.Content, c.want) || strings.Contains(p.Content, "decoration") {
			t.Errorf("%s: read as:\n%s", name, p.Content)
		}
	}
}

func TestLineNumbersCountUpFromOne(t *testing.T) {
	for text, want := range map[string]bool{
		"123456789101112": true, "12345678910": true, "123456789": false, "1234567891013": false, "12345678910 lines": false, "": false,
	} {
		n := &html.Node{Type: html.ElementNode, Data: "div"}
		n.AppendChild(&html.Node{Type: html.TextNode, Data: text})
		if got := isLineNumbers(n); got != want {
			t.Errorf("isLineNumbers(%q) = %v, want %v", text, got, want)
		}
	}
}

// A revisit of a shell goes to the configured scraper, as for a page with no
// text at all; with none, it is a failed read.
func TestAShellFallsBackToTheScraper(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, fileView(""))
	}))
	defer server.Close()
	direct := NewDirectClient(5 * time.Second)
	direct.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	const url = "http://forge.example/tides/gauge.go"
	if f, sig := (&SearchTools{Direct: direct}).Revisit(context.Background(), url); f != nil || sig.Status == "ok" {
		t.Errorf("finding %+v, signal %+v, want it unread", f, sig)
	}
	hosted := &revisitScraper{}
	f, sig := (&SearchTools{Direct: direct, Scraper: hosted}).Revisit(context.Background(), url)
	if f == nil || f.Content != "live text" || hosted.n != 1 {
		t.Errorf("finding %+v, signal %+v after %d hosted reads", f, sig, hosted.n)
	}
}
