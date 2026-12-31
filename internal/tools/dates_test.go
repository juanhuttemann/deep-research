package tools

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

var datesNow = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

func datesIn(t *testing.T, page string) PageDates {
	t.Helper()
	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	return pageDates(root, datesNow)
}

func TestPageDates(t *testing.T) {
	const ld = `<script type="application/ld+json">`
	for name, c := range map[string]struct {
		page string
		want PageDates
	}{
		"json-ld article": {ld + `{"@type":"NewsArticle","datePublished":"2024-03-01T09:00:00+02:00","dateModified":"2025-01-05"}</script>`,
			PageDates{"2024-03-01", "2025-01-05"}},
		"json-ld graph prefers the article to the page": {ld + `{"@graph":[{"@type":"WebPage","datePublished":"2020-01-01"},{"@type":["Article"],"datePublished":"2024-03-01"}]}</script>`,
			PageDates{Published: "2024-03-01"}},
		"json-ld before meta, which fills what it lacks": {ld + `{"@type":"Article","datePublished":"2024-03-01"}</script>
			<meta property="article:published_time" content="2019-01-01"><meta property="article:modified_time" content="2024-04-02T00:00:00Z">`,
			PageDates{"2024-03-01", "2024-04-02"}},
		"a list of articles dates none":                {ld + `[{"@type":"Article","datePublished":"2024-03-01"},{"@type":"Article","datePublished":"2023-03-01"}]</script>`, PageDates{}},
		"a nested comment is not the page":             {ld + `{"@type":"Article","comment":{"@type":"BlogPosting","datePublished":"2024-03-01"}}</script>`, PageDates{}},
		"broken json-ld falls to meta":                 {ld + `{"@type":</script><meta name="citation_publication_date" content="2021/7/9">`, PageDates{Published: "2021-07-09"}},
		"month precision":                              {`<meta name="citation_date" content="2021/07">`, PageDates{Published: "2021-07"}},
		"PubMed Central's month":                       {`<meta name="citation_publication_date" content="2020 Feb">`, PageDates{Published: "2020-02"}},
		"a paper's first date, not its last version's": {`<meta name="citation_online_date" content="2023/08/02"><meta name="citation_date" content="2017/06/12">`, PageDates{Published: "2017-06-12"}},
		"and its day":                                  {`<meta name="citation_publication_date" content="2020 Feb 13">`, PageDates{Published: "2020-02-13"}},
		"marked time":                                  {`<time datetime="2020-02-02">old</time><time itemprop="datePublished" datetime="2024-03-01T00:00">x</time>`, PageDates{Published: "2024-03-01"}},
		"the only time":                                {`<header><time>March 1, 2024</time></header>`, PageDates{Published: "2024-03-01"}},
		"several unmarked times":                       {`<time datetime="2020-02-02">a</time><time datetime="2021-02-02">b</time>`, PageDates{}},
		"an update alone is no publication":            {`<time class="updated" datetime="2024-03-01">a</time>`, PageDates{Modified: "2024-03-01"}},
		"future":                                       {`<meta name="date" content="2027-01-01">`, PageDates{}},
		"malformed":                                    {`<meta name="date" content="last Tuesday"><time datetime="2024-13-45">x</time>`, PageDates{}},
		"unset fields":                                 {`<meta name="date" content="0001-01-01T00:00:00Z"><meta name="lastmod" content="1970-01-01">`, PageDates{}},
		"modified before published":                    {`<meta name="date" content="2024-03-01"><meta name="lastmod" content="2019-01-01">`, PageDates{Published: "2024-03-01"}},
		"none":                                         {`<p>On May 3, 2020 the tide rose.</p>`, PageDates{}},
	} {
		if got := datesIn(t, c.page); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// Dates come with the page whichever way its text is read.
func TestExtractHTMLKeepsDates(t *testing.T) {
	at, _ := url.Parse("https://tides.example/a")
	head := `<html><head><title>Tides</title><script type="application/ld+json">{"@type":"Article","datePublished":"2020-03-01","articleBody":"` +
		strings.Repeat("The tide rises and falls twice a day here. ", 20) + `"}</script></head><body>`
	for name, body := range map[string]string{
		"markup": "<main><p>" + strings.Repeat("The tide rises and falls twice a day here. ", 20) + "</p></main>",
		"data":   `<div id="root"></div>`,
	} {
		page, err := extractHTML(head+body+"</body></html>", at)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if page.Published != "2020-03-01" || page.fromData != (name == "data") {
			t.Errorf("%s: published %q, from data %v", name, page.Published, page.fromData)
		}
	}
}

func TestDaysBetween(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"2024-01-01", "2025-01-01", 366}, {"2025-01-01", "2024-01-01", -366}, {"2024-01-01", "2024-01-01", 0},
		{"2024", "2024-05-02", 0}, {"2023", "2025", 367}, {"2024-01", "2024-03-01", 30}, {"", "2024", 0}, {"soon", "2024", 0},
	} {
		if got := DaysBetween(c.a, c.b); got != c.want {
			t.Errorf("DaysBetween(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPublicBody(t *testing.T) {
	for u, want := range map[string]string{
		"https://www.census.gov/x": "www.census.gov", "https://www.gov.uk/x": "www.gov.uk", "https://stats.gob.mx/": "stats.gob.mx",
		"https://www.who.int/news": "www.who.int", "https://ec.europa.eu/eurostat": "ec.europa.eu", "https://www.stat.go.jp/": "www.stat.go.jp",
		"https://go.com/": "", "https://gov.de/": "", "https://comune.go.it/": "", "https://census.example/gov": "", "gov": "", "": "",
	} {
		if got := PublicBody(u); got != want {
			t.Errorf("PublicBody(%q) = %q, want %q", u, got, want)
		}
	}
}
