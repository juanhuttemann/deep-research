package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// nextShell is a Next.js page as its server sends it: an empty mount point,
// and the page's article, menus and build details in __NEXT_DATA__.
const nextShell = `<!doctype html><html><head><title>Tide tables explained | Harbour Notes</title></head><body><div id="__next"></div>
<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{
"navigation":{"items":[{"label":"Read every guide we have written about the harbour and its tides"}]},
"article":{"id":"a-42","slug":"tide-tables","title":"Tide tables explained","className":"article-body wide",
"body":"<p>A tide table lists the times and heights of <strong>high and low water</strong> at one harbour.</p><p>Heights are given above chart datum, the lowest level the tide usually falls to.</p>",
"related":[{"summary":"Spring tides come twice a month, near the new and full moon, and run highest."}],
"style":"display: flex; gap: 4px; { color: red }"},
"footer":{"note":"Harbour Notes is written by volunteers and published every week of the year"}},
"__N_SSP":true},"page":"/guides/[slug]","query":{"slug":"tide-tables"},"buildId":"Xk2-build-of-the-site-for-the-week-of-the-spring-tides"}</script>
</body></html>`

// linkedShell is a page whose only text is its JSON-LD: an article with its
// publisher, and the site's own description beside it.
const linkedShell = `<!doctype html><html><head><title>Reading a tide gauge</title>
<script type="application/ld+json">[{"@context":"https://schema.org","@type":"WebSite","name":"Harbour Notes","description":"Harbour Notes is the volunteer guide to every harbour on the coast."},
{"@context":"https://schema.org","@type":"NewsArticle","headline":"Reading a tide gauge","description":"How to read the height of the water off a harbour&#39;s tide gauge.",
"articleBody":"A tide gauge is a staff marked in metres. Read the mark the water reaches, and add the gauge's zero to it.",
"publisher":{"@type":"Organization","name":"Harbour Notes","description":"Harbour Notes is the volunteer guide to every harbour on the coast."},
"author":{"@type":"Person","name":"A. Keeper","description":"Keeper of the harbour gauge for twenty years and author of many guides."}}]</script>
</head><body><div id="root"></div><script src="/app.js"></script></body></html>`

// A client-rendered page's text, which the server sends only in the data
// its framework renders from, was not read: the source fell back to its
// snippet, or was dropped with none.
func TestAScriptBuiltPageIsReadFromItsData(t *testing.T) {
	page, err := extractHTML(nextShell, nil)
	if err != nil {
		t.Fatalf("a Next.js page went unread: %v", err)
	}
	for _, want := range []string{"# Tide tables explained | Harbour Notes", "**high and low water**", "above chart datum", "Spring tides come twice a month"} {
		if !strings.Contains(page.Content, want) {
			t.Errorf("reading lacks %q:\n%s", want, page.Content)
		}
	}
	for _, chrome := range []string{"Read every guide", "volunteers", "build-of-the-site", "article-body", "display: flex", "tide-tables"} {
		if strings.Contains(page.Content, chrome) {
			t.Errorf("reading holds the page's furniture %q:\n%s", chrome, page.Content)
		}
	}
	if !page.fromData {
		t.Error("a reading from the page's data is not marked as one")
	}
}

func TestALinkedDataPageIsReadWithoutTheSite(t *testing.T) {
	page, err := extractHTML(linkedShell, nil)
	if err != nil {
		t.Fatalf("a page with JSON-LD went unread: %v", err)
	}
	want := "# Reading a tide gauge\n\nHow to read the height of the water off a harbour's tide gauge.\n\nA tide gauge is a staff marked in metres. Read the mark the water reaches, and add the gauge's zero to it."
	if page.Content != want {
		t.Errorf("reading:\n%s\nwant:\n%s", page.Content, want)
	}
}

func TestNuxtPagesAreReadFromTheirData(t *testing.T) {
	const prose = "The harbour master posts the day's tide times on the board by the slipway."
	for name, script := range map[string]string{
		"nuxt 3": `<script type="application/json" id="__NUXT_DATA__">[{"data":1},{"page":2},"` + prose + `","tide-board"]</script>`,
		"nuxt 2": `<script>window.__NUXT__=(function(a,b){return {data:[{text:"` + prose + `",id:a}]}}("tide-board",2));</script>`,
	} {
		page, err := extractHTML(`<title>Tide board</title><body><div id="__nuxt"></div>`+script+`</body>`, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if want := "# Tide board\n\n" + prose; page.Content != want {
			t.Errorf("%s: reading:\n%s\nwant:\n%s", name, page.Content, want)
		}
	}
}

// Nuxt's data was read string by string, without the keys that lead to each:
// Nuxt 3 writes its values as a flat array of references, Nuxt 2 as a
// script, and the cookie banner and footer were read as the page's text.
func TestNuxtDataIsReadWithItsKeys(t *testing.T) {
	const (
		heading = "Where the harbour master posts the tide times"
		prose   = "The board by the slipway shows the day's high and low water."
		cookie  = "We use cookies to remember your settings and measure our traffic."
		footer  = "Harbour Notes is written by volunteers and published every week."
	)
	want := "# Tide board\n\n## " + heading + "\n\n" + prose
	for name, script := range map[string]string{
		"nuxt 3": `<script type="application/json" id="__NUXT_DATA__">[["ShallowReactive",1],{"data":2,"state":5},["ShallowReactive",3],{"guide":4},{"title":6,"body":7,"tags":10},{"cookieBanner":8,"footer":9},"` +
			heading + `","` + prose + `","` + cookie + `","` + footer + `",["Set",-1,11],"tides"]</script>`,
		"nuxt 2": `<script>window.__NUXT__=(function(a,b,c,d){return {layout:"default",data:[{guide:{title:d,body:a,updated:new Date(1734000000000)}}],state:{cookieNotice:{text:b},footer:{note:c}}}}("` +
			prose + `","` + cookie + `","` + footer + `","` + heading + `"));</script>`,
	} {
		page, err := extractHTML(`<title>Tide board</title><body><div id="__nuxt"></div>`+script+`</body>`, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if page.Content != want {
			t.Errorf("%s: reading:\n%s\nwant:\n%s", name, page.Content, want)
		}
	}
}

// next-i18next's translations, kept under _nextI18Next.initialI18nStore
// beside the page's data, were read as the page's text.
func TestNextTranslationsAreNotThePage(t *testing.T) {
	const prose = "The board by the slipway shows the day's high and low water."
	script := `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{
"_nextI18Next":{"initialI18nStore":{"en":{"common":{"subscribe":"Subscribe to our newsletter to hear about every new harbour guide."}}},"initialLocale":"en","userConfig":null},
"guide":{"body":"` + prose + `","canvasCaption":"The tide board drawn on a canvas, with the high and low water marked."}}}}</script>`
	page, err := extractHTML(`<title>Tide board</title><body><div id="__next"></div>`+script+`</body>`, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Tide board\n\n" + prose + "\n\nThe tide board drawn on a canvas, with the high and low water marked."
	if page.Content != want {
		t.Errorf("reading:\n%s\nwant:\n%s", page.Content, want)
	}
}

// A framework's data holding only a title of sentence length was read as a
// page, and the search snippet given up for a reading with no text.
func TestATitleInTheDataIsNoPage(t *testing.T) {
	const title = "Where the harbour master posts the tide times"
	for name, script := range map[string]string{
		"next":   `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"post":{"title":"` + title + `","seoTitle":"` + title + ` today"}}}}</script>`,
		"nuxt 3": `<script type="application/json" id="__NUXT_DATA__">[{"data":1},{"article":2},{"headline":3},"` + title + `"]</script>`,
		"nuxt 2": `<script>window.__NUXT__={data:[{heading:"` + title + `"}]};</script>`,
		"repeat": `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"text":"Tide board for the harbour slipway and the outer pier"}}}</script>`,
	} {
		body := `<title>Tide board for the harbour slipway and the outer pier</title><body><div id="app"></div>` + script + `</body>`
		if page, err := extractHTML(body, nil); !errors.Is(err, errEmptyScrape) {
			t.Errorf("%s: %v, want an empty scrape; read:\n%+v", name, err, page)
		}
	}
}

// The data is read only when the page shows nothing: a page with text of its
// own is read as it shows it, and a shell whose data holds only a headline,
// labels or the site's description is still not read.
func TestPageDataIsReadOnlyForAnEmptyPage(t *testing.T) {
	page, err := extractHTML(`<title>Tides</title><body><main><p>The tide turns at noon today.</p></main>`+strings.TrimPrefix(linkedShell, "<!doctype html>")+`</body>`, nil)
	if err != nil || page.fromData || strings.Contains(page.Content, "tide gauge is a staff") {
		t.Errorf("a page with text was read from its data: %v\n%+v", err, page)
	}
	for name, body := range map[string]string{
		"headline": `<script type="application/ld+json">{"@type":"Article","headline":"Tides"}</script>`,
		"site":     `<script type="application/ld+json">{"@type":"Organization","description":"Harbour Notes is the volunteer guide to every harbour on the coast."}</script>`,
		"labels":   `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"label":"Sign in","title":"Tides"}}}</script>`,
		"outside":  `<script id="__NEXT_DATA__" type="application/json">{"props":{},"runtimeConfig":{"motd":"This sentence is configuration and never the page's own text."}}</script>`,
		"broken":   `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"body":"An unfinished payload that a broken build left on the page`,
	} {
		if _, err := extractHTML(`<title>Tides</title><body><div id="app"></div>`+body+`</body>`, nil); !errors.Is(err, errEmptyScrape) {
			t.Errorf("%s: %v, want an empty scrape", name, err)
		}
	}
}

// A revisit with a rendering scraper configured reads an app's shell with
// that scraper, as before, and keeps the reading from its data only when the
// scraper fails.
func TestAPageReadFromItsDataPrefersARenderingScraper(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, nextShell)
	}))
	defer srv.Close()
	const url = "http://harbour.example/guides/tide-tables"
	hosted := &revisitScraper{}
	f, sig := (&SearchTools{Direct: directRevisitTestClient(srv), Scraper: hosted}).Revisit(context.Background(), url)
	if f == nil || f.Content != "live text" || hosted.n != 1 {
		t.Errorf("with a scraper: finding %+v, signal %+v after %d hosted reads", f, sig, hosted.n)
	}
	f, sig = (&SearchTools{Direct: directRevisitTestClient(srv), Scraper: readerScraper{fail: true}}).Revisit(context.Background(), url)
	if f == nil || f.Reader != DirectReader() || !strings.Contains(f.Content, "above chart datum") {
		t.Errorf("with a failing scraper: finding %+v, signal %+v, want the data reading", f, sig)
	}
	f, sig = (&SearchTools{Direct: directRevisitTestClient(srv)}).Revisit(context.Background(), url)
	if f == nil || f.Reader != DirectReader() || !strings.Contains(f.Content, "above chart datum") {
		t.Errorf("with no scraper: finding %+v, signal %+v, want the data reading", f, sig)
	}
}
