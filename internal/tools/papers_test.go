package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// paperWorld is every service a paper is found and read through, at one local
// server, and the pages a reader is sent to.
type paperWorld struct {
	arxiv, pubmed string            // the answer of a search or a lookup
	pubmedIDs     []string          // what esearch finds
	pmc           map[string]string // JATS by number
	idconv        string
	unpaywall     map[string]string // by DOI
	pages         map[string]string // the reader's, by URL
	dois          map[string]string // what their metadata names

	mu    sync.Mutex
	asked []string // path and query of each request
	read  []string
}

func (w *paperWorld) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	w.asked = append(w.asked, r.URL.String())
	w.mu.Unlock()
	switch {
	case r.URL.Path == "/arxiv":
		fmt.Fprintf(rw, `<feed xmlns="http://www.w3.org/2005/Atom" xmlns:arxiv="http://arxiv.org/schemas/atom">%s</feed>`, w.arxiv)
	case r.URL.Path == "/ncbi/esearch.fcgi":
		_ = json.NewEncoder(rw).Encode(map[string]any{"esearchresult": map[string]any{"idlist": w.pubmedIDs}})
	case r.URL.Path == "/ncbi/efetch.fcgi" && r.URL.Query().Get("db") == "pubmed":
		fmt.Fprintf(rw, `<PubmedArticleSet>%s</PubmedArticleSet>`, w.pubmed)
	case r.URL.Path == "/ncbi/efetch.fcgi":
		fmt.Fprintf(rw, `<pmc-articleset>%s</pmc-articleset>`, w.pmc[r.URL.Query().Get("id")])
	case r.URL.Path == "/idconv":
		fmt.Fprint(rw, cmp.Or(w.idconv, `{"records":[]}`))
	case strings.HasPrefix(r.URL.Path, "/unpaywall/"):
		body, ok := w.unpaywall[strings.TrimPrefix(r.URL.Path, "/unpaywall/")]
		if !ok {
			http.NotFound(rw, r)
			return
		}
		fmt.Fprint(rw, body)
	default:
		http.NotFound(rw, r)
	}
}

func (w *paperWorld) Name() string { return "fake" }

func (w *paperWorld) ScrapeURL(_ context.Context, u string) (*ScrapedContent, error) {
	w.mu.Lock()
	w.read = append(w.read, u)
	w.mu.Unlock()
	text, ok := w.pages[u]
	if !ok {
		return nil, &httpError{Code: 403}
	}
	reader := ReaderDirectPDF
	if strings.HasPrefix(text, "<html>") {
		reader = "direct/3"
	}
	return &ScrapedContent{URL: u, Content: text, Reader: reader, DOI: w.dois[u]}, nil
}

func (w *paperWorld) askedOf(prefix string) (out []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, a := range w.asked {
		if strings.HasPrefix(a, prefix) {
			out = append(out, a)
		}
	}
	return out
}

// tools is a search over w's services and web's results, in a run with public
// search.
func (w *paperWorld) tools(t *testing.T, web ...map[string]any) *SearchTools {
	t.Helper()
	server := httptest.NewServer(w)
	t.Cleanup(server.Close)
	st := newSearchTools(newSearXNGServer(t, web).URL, "", time.Second)
	st.Scraper, st.OwnEngine = w, false
	st.Papers = &Papers{HTTPClient: server.Client(), ArXivURL: server.URL + "/arxiv", NCBIURL: server.URL + "/ncbi",
		PMCIDURL: server.URL + "/idconv", UnpaywallURL: server.URL + "/unpaywall",
		arxiv: newAPIGate(0), ncbi: newAPIGate(0), unpaywall: newAPIGate(0)}
	return st
}

func arxivEntry(id, title, abstract, date, author, doi string) string {
	if doi != "" {
		doi = "<arxiv:doi>" + doi + "</arxiv:doi>"
	}
	return fmt.Sprintf(`<entry><id>http://arxiv.org/abs/%sv2</id><title>%s</title><summary>%s</summary><published>%sT00:00:00Z</published><author><name>%s</name></author>%s</entry>`,
		id, title, abstract, date, author, doi)
}

func pubmedEntry(pmid, title, abstract, year, author, doi, pmc string) string {
	return fmt.Sprintf(`<PubmedArticle><MedlineCitation><PMID>%s</PMID><Article><Journal><JournalIssue><PubDate><Year>%s</Year><Month>Mar</Month></PubDate></JournalIssue></Journal>
<ArticleTitle>%s</ArticleTitle><Abstract><AbstractText Label="RESULTS">%s</AbstractText></Abstract><AuthorList><Author><LastName>%s</LastName></Author></AuthorList></Article></MedlineCitation>
<PubmedData><ArticleIdList><ArticleId IdType="doi">%s</ArticleId><ArticleId IdType="pmc">%s</ArticleId></ArticleIdList></PubmedData></PubmedArticle>`,
		pmid, year, title, abstract, author, doi, pmc)
}

func jats(body string) string {
	return `<article><front><article-meta><title-group><article-title>Glowmoss</article-title></title-group><abstract><p>Short.</p></abstract></article-meta></front><body>` + body + `</body>` +
		`<back><ref-list><ref>Cited elsewhere</ref></ref-list></back></article>`
}

var mossTerms = []string{"glowmoss", "luminescence"}

func searchPapers(t *testing.T, st *SearchTools, scope PaperScope) *SearchResults {
	t.Helper()
	res, err := st.Search(WithPapers(context.Background(), scope), "glowmoss luminescence", mossTerms)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func onePaper(t *testing.T, res *SearchResults) (SearchFinding, SourceSignal) {
	t.Helper()
	if len(res.Findings) != 1 || res.Findings[0].Paper == nil {
		t.Fatalf("findings = %+v, want one paper", res.Findings)
	}
	return res.Findings[0], res.Signals[0]
}

func TestPaperOfReadsTheAddressesPapersHave(t *testing.T) {
	for raw, want := range map[string]Paper{
		"https://arxiv.org/abs/2401.01234v3":                                 {ArXiv: "2401.01234"},
		"http://www.arxiv.org/pdf/2401.01234.pdf":                            {ArXiv: "2401.01234"},
		"https://arxiv.org/abs/hep-th/9901001":                               {ArXiv: "hep-th/9901001"},
		"https://doi.org/10.1234/ABC.5":                                      {DOI: "10.1234/abc.5"},
		"https://journal.example/doi/full/10.1234/abc.5":                     {DOI: "10.1234/abc.5"},
		"https://journal.example/article?id=10.1234/abc.5":                   {DOI: "10.1234/abc.5"},
		"https://pubmed.ncbi.nlm.nih.gov/12345678/":                          {PMID: "12345678"},
		"https://pmc.ncbi.nlm.nih.gov/articles/PMC7654321/":                  {PMCID: "PMC7654321"},
		"https://www.ncbi.nlm.nih.gov/pmc/articles/PMC7654321/pdf/paper.pdf": {PMCID: "PMC7654321"},
		// Oxford Academic's own article number follows the DOI.
		"https://academic.oup.com/jxb/advance-article-abstract/doi/10.1093/jxb/erz521/5628918": {DOI: "10.1093/jxb/erz521"},
		"https://academic.oup.com/nar/article/doi/10.1093/nar/25.17.3389":                      {DOI: "10.1093/nar/25.17.3389"},
	} {
		if got, ok := PaperOf(raw); !ok || got != want {
			t.Errorf("PaperOf(%q) = %+v, %v, want %+v", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"https://example.com/2401.01234", "https://arxiv.org/list/cs/new", "https://pubmed.ncbi.nlm.nih.gov/?term=moss", "", "not a url"} {
		if got, ok := PaperOf(raw); ok {
			t.Errorf("PaperOf(%q) = %+v, want none", raw, got)
		}
	}
}

// The DOI arXiv gives its own papers is the same identity as the arXiv ID.
func TestArXivDOINamesTheArXivPaper(t *testing.T) {
	a, _ := PaperOf("https://doi.org/10.48550/arXiv.2401.01234")
	b, _ := PaperOf("https://arxiv.org/abs/2401.01234")
	if !slices.ContainsFunc(a.Keys(""), func(k string) bool { return slices.Contains(b.Keys(""), k) }) {
		t.Errorf("keys %q and %q share none", a.Keys(""), b.Keys(""))
	}
}

// Two papers of one title are one only with the same first author and year.
func TestTitleAloneMakesNoSamePaper(t *testing.T) {
	base := Paper{FirstAuthor: "Árnason", Published: "2024-02-01"}
	key := base.Keys("On Glowmoss: a Survey")[0]
	same := Paper{FirstAuthor: "arnason", Published: "2024"}.Keys("on glowmoss — a survey")
	if len(same) != 1 || same[0] != key {
		t.Errorf("keys = %q, want %q", same, key)
	}
	for _, p := range []Paper{{FirstAuthor: "Berg", Published: "2024"}, {FirstAuthor: "Arnason", Published: "2023"}, {Published: "2024"}, {FirstAuthor: "Arnason"}} {
		if slices.Contains(p.Keys("On Glowmoss: a Survey"), key) {
			t.Errorf("%+v is taken for the same paper", p)
		}
	}
}

// The preprint and the journal version are one result, read at PMC's text.
func TestPreprintAndJournalVersionAreOneSource(t *testing.T) {
	w := &paperWorld{
		arxiv:     arxivEntry("2401.01234", "Glowmoss luminescence", "We measure glowmoss luminescence.", "2024-01-02", "Ada Berg", "10.1234/moss"),
		pubmedIDs: []string{"111"},
		pubmed:    pubmedEntry("111", "Glowmoss <i>luminescence</i>", "Glowmoss luminescence rose.", "2024", "Berg", "10.1234/MOSS", "PMC99"),
		pmc:       map[string]string{"99": jats(`<sec><title>Results</title><p>Glowmoss glows at 510 nm.</p></sec>`)},
	}
	st := w.tools(t, map[string]any{"title": "Glowmoss luminescence", "url": "https://journal.example/doi/10.1234/moss", "content": "glowmoss luminescence"})
	f, sig := onePaper(t, searchPapers(t, st, PaperScope{Search: true}))
	if f.URL != "https://pmc.ncbi.nlm.nih.gov/articles/PMC99/" || sig.URL != f.URL || sig.Status != "ok" || f.Reader != ReaderPMC {
		t.Errorf("read %q by %q, signal %+v", f.URL, f.Reader, sig)
	}
	if !strings.Contains(f.Content, "## Results") || !strings.Contains(f.Content, "510 nm") || strings.Contains(f.Content, "Cited elsewhere") {
		t.Errorf("content = %q", f.Content)
	}
	want := Paper{DOI: "10.1234/moss", ArXiv: "2401.01234", PMID: "111", PMCID: "PMC99", Published: "2024-01-02", FirstAuthor: "Berg", Coverage: CoverageFullText}
	if *f.Paper != want {
		t.Errorf("paper = %+v, want %+v", *f.Paper, want)
	}
	if len(w.read) != 0 {
		t.Errorf("the reader was sent to %q, though PMC has the text", w.read)
	}
}

// A copy that does not load is settled, and the next one is read and cited.
func TestPaperIsReadAtTheNextCopy(t *testing.T) {
	w := &paperWorld{
		arxiv:     arxivEntry("2401.01234", "Glowmoss luminescence", "Glowmoss luminescence.", "2024-01-02", "Ada Berg", "10.1234/moss"),
		pubmedIDs: []string{"111"},
		pubmed:    pubmedEntry("111", "Glowmoss luminescence", "Glowmoss luminescence.", "2024", "Berg", "10.1234/moss", "PMC99"),
		pages:     map[string]string{"https://arxiv.org/pdf/2401.01234": "The whole paper."},
	}
	st := w.tools(t)
	var began, failed []string
	ctx := WithFetchStart(WithPapers(context.Background(), PaperScope{Search: true}), func(u string) { began = append(began, u) })
	ctx = WithFetchFailed(ctx, func(s SourceSignal) { failed = append(failed, s.Status+" "+s.URL) })
	res, err := st.Search(ctx, "glowmoss luminescence", mossTerms)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := onePaper(t, res)
	if f.URL != "https://arxiv.org/pdf/2401.01234" || f.Paper.Coverage != CoverageFullText {
		t.Errorf("read %q, %q", f.URL, f.Paper.Coverage)
	}
	pmc := "https://pmc.ncbi.nlm.nih.gov/articles/PMC99/"
	if !slices.Equal(began, []string{pmc, f.URL}) || !slices.Equal(failed, []string{"dropped " + pmc}) {
		t.Errorf("began %q, failed %q", began, failed)
	}
}

func TestPaperCoverage(t *testing.T) {
	const page = "https://journal.example/doi/10.1234/moss"
	web := map[string]any{"title": "Glowmoss luminescence", "url": page, "content": "Glowmoss luminescence, an excerpt"}
	entry := pubmedEntry("111", "Glowmoss luminescence", "Glowmoss luminescence rose.", "2024", "Berg", "10.1234/moss", "")
	const excerpt = "Glowmoss luminescence, an excerpt"
	shown := "<html># Moss\n\n## Abstract\n\n" + mossProse + "\n\n## Get access\n\nBuy this article."
	for name, tc := range map[string]struct {
		w                *paperWorld
		status, coverage string
		url, content     string
	}{
		"the abstract when no copy is open": {
			&paperWorld{pubmedIDs: []string{"111"}, pubmed: entry}, "degraded", CoverageAbstract, "https://pubmed.ncbi.nlm.nih.gov/111/", "RESULTS: Glowmoss luminescence rose."},
		"a publisher page that shows the abstract alone": {
			&paperWorld{pages: map[string]string{page: shown}}, "degraded", CoverageAbstract, page, shown},
		"a publisher page that shows no abstract": {
			&paperWorld{pages: map[string]string{page: accessPage}}, "degraded", CoverageInaccessible, page, excerpt},
		"a long publisher page behind a paywall": {
			&paperWorld{pages: map[string]string{page: "<html>" + strings.Repeat("Glowmoss and its kin. ", 900) + "Access through your institution"}}, "degraded", CoverageInaccessible, page, excerpt},
		"neither": {
			&paperWorld{}, "degraded", CoverageInaccessible, page, excerpt},
		"the publisher's open page": {
			&paperWorld{pages: map[string]string{page: "<html>" + strings.Repeat("Glowmoss glows at night. ", 900)}}, "ok", CoverageFullText, page, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f, sig := onePaper(t, searchPapers(t, tc.w.tools(t, web), PaperScope{Search: true}))
			if sig.Status != tc.status || f.Paper.Coverage != tc.coverage || f.URL != tc.url || (tc.content != "" && f.Content != tc.content) {
				t.Errorf("status %q coverage %q url %q content %.60q", sig.Status, f.Paper.Coverage, f.URL, f.Content)
			}
			// The publisher's page failed on its own row only where nothing
			// stands in for it: on the index's row, it has one of its own.
			if got := sig.FetchCode != ""; got != (name == "neither") {
				t.Errorf("fetch code %q on the row of %s", sig.FetchCode, sig.URL)
			}
		})
	}
}

// Relevance leads; at a tie, open text, then a known ID, then the newer.
func TestPapersRankByRelevanceThenAccessThenDate(t *testing.T) {
	r := func(name string, score float64, p *paperHit) ScoredResult {
		return ScoredResult{SearchResult: SearchResult{Title: name, paper: p}, Score: score}
	}
	in := []ScoredResult{
		r("closed older", 1, &paperHit{Paper: Paper{DOI: "10.1/a", Published: "2020"}}),
		r("closed newer", 1, &paperHit{Paper: Paper{DOI: "10.1/b", Published: "2024-03"}}),
		r("unnamed newest", 1, &paperHit{Paper: Paper{Published: "2026"}}),
		r("open older", 1, &paperHit{Paper: Paper{ArXiv: "1901.00001", Published: "2019"}}),
		r("relevant", 2, &paperHit{Paper: Paper{Published: "1999"}}),
	}
	slices.SortStableFunc(in, (&SearchTools{}).betterPaper)
	var got []string
	for _, x := range in {
		got = append(got, x.Title)
	}
	if want := []string{"relevant", "open older", "closed newer", "closed older", "unnamed newest"}; !slices.Equal(got, want) {
		t.Errorf("order = %q, want %q", got, want)
	}
}

// Papers and pages share one budget, and a paper that mentions none of the
// terms is listed and not fetched.
func TestPapersShareTheBudgetAndOffTopicOnesAreNotRead(t *testing.T) {
	w := &paperWorld{arxiv: arxivEntry("2401.00001", "Glowmoss luminescence", "Glowmoss luminescence.", "2024-01-02", "A B", "") +
		arxivEntry("2401.00002", "Glowmoss luminescence again", "Glowmoss luminescence.", "2024-01-02", "C D", "") +
		arxivEntry("2401.00003", "Tax law", "Of tariffs.", "2024-01-02", "E F", ""),
		pages: map[string]string{"https://arxiv.org/pdf/2401.00001": "one", "https://arxiv.org/pdf/2401.00002": "two", "https://site.example/moss": "web"}}
	st := w.tools(t, map[string]any{"title": "Glowmoss luminescence", "url": "https://site.example/moss", "content": "glowmoss luminescence"})
	st.MaxURLsPerQuery = 2
	res := searchPapers(t, st, PaperScope{Search: true})
	if len(res.Findings) != 2 {
		t.Errorf("read %d sources, want the budget of 2", len(res.Findings))
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Paper == nil || res.Skipped[0].Paper.ArXiv != "2401.00003" {
		t.Errorf("skipped = %+v, want the paper on tax law", res.Skipped)
	}
	if slices.Contains(w.read, "https://arxiv.org/pdf/2401.00003") {
		t.Error("the off-topic paper was fetched")
	}
}

func TestPaperIndexesAreAskedOnlyWhenTheScopeSaysSo(t *testing.T) {
	for name, tc := range map[string]struct {
		ctx           context.Context
		own           bool
		domains       []string
		arxiv, pubmed bool
	}{
		"no scope":                    {ctx: context.Background()},
		"a topic not marked":          {ctx: WithPapers(context.Background(), PaperScope{})},
		"a marked topic":              {ctx: WithPapers(context.Background(), PaperScope{Search: true}), arxiv: true, pubmed: true},
		"a marked topic, own engine":  {ctx: WithPapers(context.Background(), PaperScope{Search: true}), own: true},
		"asked for, own engine":       {ctx: WithPapers(context.Background(), PaperScope{Search: true, Asked: true}), own: true, arxiv: true, pubmed: true},
		"arxiv.org listed":            {ctx: WithPapers(context.Background(), PaperScope{Search: true}), domains: []string{"arxiv.org"}, arxiv: true},
		"PMC listed":                  {ctx: WithPapers(context.Background(), PaperScope{Search: true}), domains: []string{"pmc.ncbi.nlm.nih.gov"}, pubmed: true},
		"another site listed":         {ctx: WithPapers(context.Background(), PaperScope{Search: true, Asked: true}), domains: []string{"example.org"}},
		"the site above PubMed's one": {ctx: WithPapers(context.Background(), PaperScope{Search: true}), domains: []string{"nih.gov"}, pubmed: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := &paperWorld{}
			st := w.tools(t)
			st.OwnEngine, st.Domains = tc.own, tc.domains
			if _, err := st.Search(tc.ctx, "glowmoss luminescence", mossTerms); err != nil {
				t.Fatal(err)
			}
			if a, p := len(w.askedOf("/arxiv")) > 0, len(w.askedOf("/ncbi")) > 0; a != tc.arxiv || p != tc.pubmed {
				t.Errorf("asked arXiv %v, PubMed %v, want %v, %v", a, p, tc.arxiv, tc.pubmed)
			}
		})
	}
}

// The email goes to Unpaywall alone, and no error or log line repeats it.
func TestUnpaywallEmailGoesNowhereElse(t *testing.T) {
	const email = "reader@lab.example"
	w := &paperWorld{pubmedIDs: []string{"111"},
		pubmed:    pubmedEntry("111", "Glowmoss luminescence", "Glowmoss luminescence rose.", "2024", "Berg", "10.1234/moss", ""),
		unpaywall: map[string]string{"10.1234/moss": `{"title":"Glowmoss luminescence","best_oa_location":{"url_for_pdf":"https://repo.example/moss.pdf"}}`},
		pages:     map[string]string{"https://repo.example/moss.pdf": "The whole paper."}}
	st := w.tools(t)
	f, _ := onePaper(t, searchPapers(t, st, PaperScope{Search: true}))
	if f.Paper.Coverage != CoverageAbstract || len(w.askedOf("/unpaywall")) != 0 {
		t.Errorf("without an email: coverage %q, asked %q", f.Paper.Coverage, w.askedOf("/unpaywall"))
	}

	st.Papers.Email = email
	f, _ = onePaper(t, searchPapers(t, st, PaperScope{Search: true}))
	if f.URL != "https://repo.example/moss.pdf" || f.Paper.Coverage != CoverageFullText {
		t.Errorf("read %q, %q, want the open copy", f.URL, f.Paper.Coverage)
	}
	for _, a := range w.askedOf("/") {
		if strings.Contains(a, url.QueryEscape(email)) != strings.HasPrefix(a, "/unpaywall") {
			t.Errorf("request %q", a)
		}
	}

	st.Domains = []string{"pubmed.ncbi.nlm.nih.gov"}
	if f, _ = onePaper(t, searchPapers(t, st, PaperScope{Search: true})); f.Paper.Coverage != CoverageAbstract {
		t.Errorf("a copy off the listed sites was read: %q", f.URL)
	}

	st.Papers.UnpaywallURL = "http://127.0.0.1:1"
	if _, _, err := st.Papers.openCopies(context.Background(), "10.1234/moss"); err == nil || strings.Contains(err.Error(), "lab.example") {
		t.Errorf("err = %v, want one without the address", err)
	}
}

// PubMed wants every word: a question it finds nothing for is asked by terms.
func TestPubMedIsAskedAgainByTerms(t *testing.T) {
	w := &paperWorld{}
	if _, err := w.tools(t).Papers.searchPubMed(context.Background(), `how does "glowmoss" glow (at night)?`, mossTerms); err != nil {
		t.Fatal(err)
	}
	var terms []string
	for _, a := range w.askedOf("/ncbi/esearch") {
		u, _ := url.Parse(a)
		terms = append(terms, u.Query().Get("term"))
	}
	if want := []string{"how does glowmoss glow at night", "(glowmoss) OR (luminescence)"}; !slices.Equal(terms, want) {
		t.Errorf("terms = %q, want %q", terms, want)
	}
}

// A search whose engine failed keeps the papers it found, and says so.
func TestPapersSurviveARefusedWebSearch(t *testing.T) {
	w := &paperWorld{arxiv: arxivEntry("2401.00001", "Glowmoss luminescence", "Glowmoss luminescence.", "2024-01-02", "A B", "")}
	st := w.tools(t)
	down := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusTooManyRequests) }))
	defer down.Close()
	st.Engine = newSearchTools(down.URL, "", time.Second).Engine
	st.chain = nil
	res := searchPapers(t, st, PaperScope{Search: true})
	if f, _ := onePaper(t, res); f.Paper.ArXiv != "2401.00001" || res.EngineErr == nil {
		t.Errorf("finding %+v, engine error %v", f, res.EngineErr)
	}
}

// A paper the run has read is known at every address and by every ID.
func TestAPaperReadIsKnownByItsIDs(t *testing.T) {
	w := &paperWorld{arxiv: arxivEntry("2401.01234", "Glowmoss luminescence", "Glowmoss luminescence.", "2024-01-02", "A B", "10.1234/moss")}
	st := w.tools(t)
	st.Skip = func(k string) bool { return k == "doi:10.1234/moss" }
	res := searchPapers(t, st, PaperScope{Search: true})
	if len(res.Findings) != 0 || len(res.Known) != 1 || res.Known[0].Paper == nil {
		t.Errorf("findings %+v, known %+v", res.Findings, res.Known)
	}
}

// One request at a time, a gap between two, and a rest after a 429.
func TestAPIGatePacesRequests(t *testing.T) {
	g := newAPIGate(30 * time.Millisecond)
	began := time.Now()
	for range 3 {
		release, err := g.acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	if took := time.Since(began); took < 60*time.Millisecond {
		t.Errorf("three requests in %v, want two gaps of 30ms", took)
	}
	g.rest(time.Hour)
	if _, err := g.acquire(context.Background()); !errors.Is(err, errPaperResting) {
		t.Errorf("err = %v, want errPaperResting rather than a wait", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newAPIGate(0).acquire(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestOwnEngine(t *testing.T) {
	for _, tc := range []struct {
		o    Options
		want bool
	}{
		{Options{SearXNGURL: "auto"}, false},
		{Options{SearXNGURL: "http://localhost:8080"}, true},
		{Options{Engine: "degoog", DegoogURL: "http://localhost:4444"}, true},
		{Options{Engine: "degoog", DegoogURL: "auto"}, false},
		{Options{Engine: "openserp", OpenSERPURL: "http://localhost:7000"}, true},
		{Options{Engine: "exa"}, false},
		{Options{Engine: "brave"}, false},
	} {
		if got := OwnEngine(tc.o); got != tc.want {
			t.Errorf("OwnEngine(%+v) = %v", tc.o, got)
		}
	}
}

// mossProse is an abstract, and accessPage a publisher's page with none.
const (
	mossProse = "Glowmoss gives off light at night. We measured its luminescence across forty sites over three winters and found that it rose with the humidity of the soil."

	accessPage = "<html># Glowmoss luminescence\n\nA. Berg\n\nJournal of Moss, Volume 12, Issue 1, 1961, Pages 108-112, https://doi.org/10.1234/moss\n\nPublished: 01 January 1961\n\n" +
		"## Extract\n\nThis content is only available as a PDF.\n\n![First page of the article](p1.png)\n\n" +
		"## Get access\n\nAccess to this journal is often provided through institutional subscriptions. If you are a member of an institution with an active account, you may be able to sign in with it here. Others can purchase the article for a day, and read it on this site alone. " +
		"It cannot be printed or saved."
)

func TestShowsAbstract(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		want bool
	}{
		"under a heading, on a page that sells access": {"## Abstract\n\n" + mossProse + "\n\n## Purchase access\n\nSign in.", true},
		"in parts":                         {"## Abstract\n\n### Background\n\n" + mossProse, true},
		"after the word":                   {"**Abstract:** " + mossProse, true},
		"no heading, on a page of prose":   {mossProse + " " + mossProse, true},
		"a tab of that name":               {"Abstract\n\n## References\n\n1. " + mossProse, false},
		"a heading over access terms":      {"## Abstract\n\nYou do not have access to this article. To read it in full, sign in with the account of your library or your society.", false},
		"no heading, on a page for access": {accessPage, false},
		"nothing":                          {"", false},
	} {
		if got := showsAbstract(tc.text); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The page's own DOI corrects one its address carries more after, so that the
// index's record and the copies are the paper's.
func TestThePagesDOICorrectsItsAddress(t *testing.T) {
	const page = "https://publisher.example/article/doi/10.1234/moss/5628918"
	web := map[string]any{"title": "Glowmoss luminescence", "url": page, "content": "glowmoss luminescence"}
	for name, text := range map[string]string{"access page": accessPage, "whole paper": "<html>" + strings.Repeat("Glowmoss glows at night. ", 900)} {
		w := &paperWorld{idconv: `{"records":[{"doi":"10.1234/moss","pmid":"111"}]}`,
			pubmed:    pubmedEntry("111", "Glowmoss luminescence", "Glowmoss luminescence rose.", "2024", "Berg", "10.1234/moss", ""),
			unpaywall: map[string]string{"10.1234/moss": `{"best_oa_location":{"url_for_pdf":"https://repo.example/moss.pdf"}}`},
			pages:     map[string]string{page: text, "https://repo.example/moss.pdf": "The whole paper."}, dois: map[string]string{page: "10.1234/moss"}}
		st := w.tools(t, web)
		st.Papers.Email = "reader@lab.example"
		f, sig := onePaper(t, searchPapers(t, st, PaperScope{}))
		if sig.Status != "ok" || f.Paper.DOI != "10.1234/moss" || f.Paper.PMID != "111" || f.Paper.Coverage != CoverageFullText {
			t.Errorf("%s: signal %+v, paper %+v", name, sig, f.Paper)
		}
	}
}

// An Oxford Academic page and PubMed's record of its paper are one result, and
// the resolver is asked for the DOI alone.
func TestOxfordPageJoinsItsPubMedRecord(t *testing.T) {
	w := &paperWorld{pubmedIDs: []string{"111"}, pubmed: pubmedEntry("111", "Glowmoss luminescence", "Glowmoss luminescence rose.", "2024", "Berg", "10.1093/moss/abc12", "")}
	st := w.tools(t, map[string]any{"title": "Glowmoss luminescence", "url": "https://academic.oup.com/moss/advance-article-abstract/doi/10.1093/moss/abc12/5628918", "content": "glowmoss luminescence"})
	st.Papers.Email = "reader@lab.example"
	onePaper(t, searchPapers(t, st, PaperScope{Search: true}))
	if got := w.askedOf("/unpaywall/"); len(got) != 1 || !strings.HasPrefix(got[0], "/unpaywall/10.1093%2Fmoss%2Fabc12?") {
		t.Errorf("asked %q", got)
	}
}

// What the resolver says of a paper, its open copy and its title, counts
// before the budget is spent.
func TestPapersAreChosenByWhatTheResolverSays(t *testing.T) {
	const closed, open, pdf = "https://dl.example/doi/10.1234/closed", "https://dl.example/doi/10.1234/open", "https://dl.example/open.pdf"
	for name, first := range map[string]string{
		"no copy":       `{"title":"Glowmoss luminescence"}`,
		"another title": `{"title":"Tax law","oa_locations":[{"url":"https://dl.example/tax.pdf"}]}`,
	} {
		w := &paperWorld{unpaywall: map[string]string{"10.1234/closed": first,
			"10.1234/open": `{"title":"Glowmoss luminescence","oa_locations":[{"url":"` + pdf + `"}]}`},
			pages: map[string]string{pdf: "The whole paper.", "https://dl.example/tax.pdf": "Of tariffs."}}
		check := func(how string, res *SearchResults) {
			t.Helper()
			if f, _ := onePaper(t, res); f.URL != pdf {
				t.Errorf("%s, %s: read %q", name, how, f.URL)
			}
		}
		tools := func(web ...map[string]any) *SearchTools {
			st := w.tools(t, web...)
			st.Domains, st.MaxURLsPerQuery, st.Papers.Email = []string{"dl.example"}, 1, "reader@lab.example"
			return st
		}
		check("named by a model", tools().Read(WithPapers(context.Background(), PaperScope{Terms: mossTerms}), "glowmoss",
			[]SearchResult{{Title: "Glowmoss luminescence", URL: closed}, {Title: "Glowmoss luminescence", URL: open}}))
		check("found on the web", searchPapers(t, tools(map[string]any{"title": "Glowmoss luminescence", "url": closed, "content": "A paper"},
			map[string]any{"title": "Glowmoss luminescence", "url": open, "content": "A paper"}), PaperScope{}))
	}
}

// With one slot, equally relevant papers are all asked about until none could
// take it: the open copy is the last one's.
func TestTheLastOfTiedPapersCanBeTheOpenOne(t *testing.T) {
	const pdf = "https://repo.example/open.pdf"
	w := &paperWorld{unpaywall: map[string]string{"10.1234/open": `{"title":"Glowmoss luminescence","oa_locations":[{"url":"` + pdf + `"}]}`},
		pages: map[string]string{pdf: "The whole paper."}}
	var web []map[string]any
	for _, id := range []string{"a", "b", "c", "open"} {
		if id != "open" {
			w.unpaywall["10.1234/"+id] = `{"title":"Glowmoss luminescence"}`
		}
		web = append(web, map[string]any{"title": "Glowmoss luminescence", "url": "https://journal.example/doi/10.1234/" + id, "content": "A paper"})
	}
	// Less relevant, so out of reach whatever Unpaywall says of it.
	web = append(web, map[string]any{"title": "Glowmoss", "url": "https://journal.example/doi/10.1234/less", "content": "A paper"})
	st := w.tools(t, web...)
	st.MaxURLsPerQuery, st.Papers.Email = 1, "reader@lab.example"
	if f, _ := onePaper(t, searchPapers(t, st, PaperScope{})); f.URL != pdf {
		t.Errorf("read %q, want the open copy", f.URL)
	}
	if got := w.askedOf("/unpaywall/"); len(got) != 4 {
		t.Errorf("asked %q, want the four tied papers", got)
	}
}

// A 429 is the run's limiter's: it is told of the pause, and the next request
// waits it out.
func TestPaperRequestsGoThroughTheRunsLimiter(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			rw.Header().Set("Retry-After", "50")
			rw.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer server.Close()
	p := NewPapers(nil, "")
	p.HTTPClient, p.ArXivURL, p.arxiv, p.ncbi, p.unpaywall = server.Client(), server.URL, newAPIGate(0), newAPIGate(0), newAPIGate(0)
	limiters, changes := map[string]*limit.Limiter{}, []limit.Change(nil)
	p.SetLimiters(func(name, _ string) *limit.Limiter {
		limiters[name] = limit.New(limit.Options{Name: "papers", Ceiling: 1, OnChange: func(c limit.Change) { changes = append(changes, c) }})
		return limiters[name]
	})
	if _, err := p.searchArXiv(context.Background(), "moss"); err == nil {
		t.Fatal("a 429 was no error")
	}
	if len(changes) != 1 || changes[0].Reason != limit.ReasonRateLimited || changes[0].RetryAfter != 50*time.Second {
		t.Errorf("changes = %+v", changes)
	}
	if _, err := p.searchArXiv(context.Background(), "moss"); !errors.Is(err, errPaperResting) || calls.Load() != 1 {
		t.Errorf("err = %v after %d calls, want none sent while paused", err, calls.Load())
	}
	if limiters["arxiv"].Paused() == 0 || limiters["pubmed"].Paused() != 0 {
		t.Error("the pause is not arXiv's alone")
	}
	st := limiters["arxiv"].Stats()
	if st.RateLimited != 1 || !st.Used {
		t.Errorf("stats = %+v", st)
	}
}

func TestPaperCoverageOfAPageReadAsAnyOther(t *testing.T) {
	long := strings.Repeat("Glowmoss glows at night. ", 900)
	for _, tc := range []struct{ url, content, reader, want string }{
		{"https://arxiv.org/abs/2401.01234", long, "direct/3", CoverageAbstract},
		{"https://pubmed.ncbi.nlm.nih.gov/111/", long, "direct/3", CoverageAbstract},
		{"https://arxiv.org/pdf/2401.01234", "short", ReaderDirectPDF, CoverageFullText},
		{"https://journal.example/doi/10.1234/moss", long, "direct/3", CoverageFullText},
		{"https://journal.example/doi/10.1234/moss", "Abstract. " + mossProse, "direct/3", CoverageAbstract},
		{"https://journal.example/doi/10.1234/moss", accessPage, "direct/3", CoverageInaccessible},
	} {
		if got := PaperCoverage(tc.url, tc.content, tc.reader); got != tc.want {
			t.Errorf("PaperCoverage(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

const piiPage = "https://publisher.example/science/article/pii/S0001"

// A publisher's page whose address names no paper is one by its metadata: it
// is resolved, and read at the open copy.
func TestPublisherPageWithoutADOIInItsAddressIsAPaper(t *testing.T) {
	web := map[string]any{"title": "Glowmoss luminescence", "url": piiPage, "content": "glowmoss luminescence"}
	world := func() *paperWorld {
		return &paperWorld{
			idconv:    `{"records":[{"doi":"10.1234/moss","pmid":"111"}]}`,
			pubmed:    pubmedEntry("111", "Glowmoss luminescence", "Glowmoss luminescence rose.", "2024", "Berg", "10.1234/moss", ""),
			unpaywall: map[string]string{"10.1234/moss": `{"best_oa_location":{"url_for_pdf":"https://repo.example/moss.pdf"}}`},
			pages:     map[string]string{piiPage: "<html>Abstract. Access through your institution"}, dois: map[string]string{piiPage: "doi:10.1234/moss"}}
	}
	t.Run("open copy", func(t *testing.T) {
		w := world()
		w.pages["https://repo.example/moss.pdf"] = "The whole paper."
		st := w.tools(t, web)
		st.Papers.Email = "reader@lab.example"
		var failed []string
		ctx := WithFetchFailed(WithPapers(context.Background(), PaperScope{}), func(s SourceSignal) { failed = append(failed, s.URL) })
		res, err := st.Search(ctx, "glowmoss luminescence", mossTerms)
		if err != nil {
			t.Fatal(err)
		}
		f, sig := onePaper(t, res)
		if f.URL != "https://repo.example/moss.pdf" || sig.Status != "ok" || f.Paper.Coverage != CoverageFullText || f.Paper.PMID != "111" {
			t.Errorf("read %q %+v, paper %+v", f.URL, sig, f.Paper)
		}
		if !slices.Equal(failed, []string{piiPage}) {
			t.Errorf("settled %q, want the publisher's page", failed)
		}
	})
	t.Run("no open copy", func(t *testing.T) {
		f, sig := onePaper(t, searchPapers(t, world().tools(t, web), PaperScope{}))
		if sig.Status != "degraded" || f.Paper.Coverage != CoverageAbstract || f.Paper.DOI != "10.1234/moss" {
			t.Errorf("signal %+v, paper %+v", sig, f.Paper)
		}
	})
	t.Run("no papers in the run", func(t *testing.T) {
		w := world()
		res, err := w.tools(t, web).Search(context.Background(), "glowmoss luminescence", mossTerms)
		if err != nil || res.Findings[0].Paper != nil || len(w.asked) != 0 {
			t.Errorf("findings %+v, asked %q, %v", res.Findings, w.asked, err)
		}
	})
}

// A followed link to such a page is known by its metadata too.
func TestFollowedPublisherPageIsAPaper(t *testing.T) {
	w := &paperWorld{pubmed: pubmedEntry("111", "Glowmoss luminescence", "Glowmoss luminescence rose.", "2024", "Berg", "10.1234/moss", ""),
		idconv: `{"records":[{"doi":"10.1234/moss","pmid":"111"}]}`}
	st := w.tools(t)
	page := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/html")
		fmt.Fprint(rw, `<html><head><meta name="citation_doi" content="10.1234/moss"></head><body><p>Access through your institution to read the article about glowmoss.</p></body></html>`)
	}))
	t.Cleanup(page.Close)
	st.Direct = publicDirect(page, nil)
	f, sig := st.ReadLinked(WithPapers(context.Background(), PaperScope{}), "http"+strings.TrimPrefix(piiPage, "https"))
	if f == nil || f.Paper == nil || sig.Status != "degraded" {
		t.Errorf("finding %+v, signal %+v", f, sig)
	}
}

func TestPaperOfPage(t *testing.T) {
	want := Paper{DOI: "10.1234/moss"}
	for name, tc := range map[string]struct {
		page ScrapedContent
		ok   bool
	}{
		"metadata":              {ScrapedContent{DOI: "https://dx.doi.org/10.1234/MOSS"}, true},
		"where it ended":        {ScrapedContent{FinalURL: "https://journal.example/doi/10.1234/moss"}, true},
		"printed on an article": {ScrapedContent{Content: "# Moss\n\nhttps://doi.org/10.1234/moss\n\n## Abstract\n\nIt glows."}, true},
		"news about a paper":    {ScrapedContent{Content: "Moss glows, says a study (https://doi.org/10.1234/moss)."}, false},
		"a reference":           {ScrapedContent{Content: "## Abstract\n\nOurs.\n\n## References\n\n1. https://doi.org/10.1234/moss"}, false},
	} {
		got, ok := paperOfPage(&tc.page)
		if ok != tc.ok || ok && got != want {
			t.Errorf("%s: %+v, %v", name, got, ok)
		}
	}
}

func TestReadersKeepAPagesDOI(t *testing.T) {
	at, _ := url.Parse(piiPage)
	got, err := convertHTML(`<html><head><meta name="citation_doi" content="10.1234/moss"><meta name="citation_reference" content="10.1234/other"></head><body><p>Glowmoss.</p></body></html>`, at, func(*html.Node) {})
	if err != nil || got.page.DOI != "10.1234/moss" {
		t.Errorf("built-in reader: %+v, %v", got, err)
	}
	for raw, want := range map[string]string{
		`{"citation_doi":"10.1234/moss"}`:                 "10.1234/moss",
		`{"dc.Identifier":["issn 1","doi:10.1234/moss"]}`: "doi:10.1234/moss",
		`{"title":"x"}`: "",
	} {
		var d struct{ pageDOI }
		if err := json.Unmarshal([]byte(raw), &d); err != nil || d.doi() != want {
			t.Errorf("%s: %q, %v, want %q", raw, d.doi(), err, want)
		}
	}
}

// A search with no terms, a follow-up's, judges papers by the scope's, and
// drops no web page by them.
func TestFollowUpPapersAreScreenedByTheScopesTerms(t *testing.T) {
	w := &paperWorld{arxiv: arxivEntry("2401.00001", "Protein translation", "Ribosomes.", "2024-01-02", "A B", "") +
		arxivEntry("2401.00002", "Glowmoss luminescence", "Glowmoss.", "2024-01-02", "C D", ""),
		pages: map[string]string{"https://arxiv.org/pdf/2401.00002": "two", "https://arxiv.org/pdf/2401.00001": "one", "https://site.example/a": "web"}}
	st := w.tools(t, map[string]any{"title": "Elsewhere", "url": "https://site.example/a", "content": "no such words"})
	res, err := st.Search(WithPapers(context.Background(), PaperScope{Search: true, Terms: mossTerms}), "glowmoss luminescence", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 2 || res.Findings[0].Paper == nil || res.Findings[1].URL != "https://site.example/a" {
		t.Errorf("findings = %+v, want the paper on the subject, then the page", res.Findings)
	}
	if len(res.Skipped) != 1 || slices.Contains(w.read, "https://arxiv.org/pdf/2401.00001") {
		t.Errorf("skipped %+v, read %q", res.Skipped, w.read)
	}
}

// A paper is judged by its own title and abstract, not by the words a search
// or a model put beside its address.
func TestPapersAreJudgedByTheirOwnAbstract(t *testing.T) {
	const pdf = "https://arxiv.org/pdf/2401.00001"
	offTopic := func() *paperWorld {
		return &paperWorld{arxiv: arxivEntry("2401.00001", "Tax law", "Of tariffs.", "2024-01-02", "A B", ""), pages: map[string]string{pdf: "text"}}
	}
	onTopic := func() *paperWorld {
		return &paperWorld{arxiv: arxivEntry("2401.00001", "Glowmoss", "Its luminescence.", "2024-01-02", "A B", ""), pages: map[string]string{pdf: "text"}}
	}
	misled := map[string]any{"title": "Glowmoss luminescence", "url": pdf, "content": "glowmoss luminescence"}
	sparse := map[string]any{"title": "arXiv", "url": pdf, "content": "PDF"}
	for name, tc := range map[string]struct {
		w     *paperWorld
		web   map[string]any
		reads bool
	}{"a snippet that misleads": {offTopic(), misled, false}, "a snippet that says nothing": {onTopic(), sparse, true}} {
		res := searchPapers(t, tc.w.tools(t, tc.web), PaperScope{})
		if got := len(res.Findings) == 1; got != tc.reads || slices.Contains(tc.w.read, pdf) != tc.reads || len(res.Skipped) == 1 == tc.reads {
			t.Errorf("%s: findings %+v, skipped %+v, read %q", name, res.Findings, res.Skipped, tc.w.read)
		}
	}
	w := offTopic()
	res := w.tools(t).Read(WithPapers(context.Background(), PaperScope{Terms: mossTerms}), "glowmoss", []SearchResult{{Title: "Glowmoss luminescence", URL: pdf}})
	if len(res.Findings) != 0 || len(res.Skipped) != 1 || len(w.read) != 0 {
		t.Errorf("named by a model: findings %+v, skipped %+v, read %q", res.Findings, res.Skipped, w.read)
	}
}

// The papers a model named take their places in order of relevance; its other
// pages keep theirs.
func TestNamedPapersAreOrderedByRelevance(t *testing.T) {
	w := &paperWorld{arxiv: arxivEntry("2401.00001", "Glowmoss", "Of soils.", "2024-01-02", "A B", "") +
		arxivEntry("2401.00002", "Glowmoss", "Its luminescence.", "2024-01-02", "C D", "")}
	kept, _ := w.tools(t).namedPapers(WithPapers(context.Background(), PaperScope{Terms: mossTerms}), []SearchResult{
		{URL: "https://arxiv.org/abs/2401.00001"}, {URL: "https://site.example/a"}, {URL: "https://arxiv.org/abs/2401.00002"}})
	if len(kept) != 3 || kept[0].paper == nil || kept[0].paper.ArXiv != "2401.00002" || kept[1].paper != nil {
		t.Errorf("kept %+v", kept)
	}
}

// A copy off the listed sites is no open text: the paper ranks as closed, and
// Unpaywall is asked for one on them.
func TestAnExcludedCopyIsNotOpen(t *testing.T) {
	w := &paperWorld{pubmedIDs: []string{"111", "222"},
		pubmed: pubmedEntry("111", "Glowmoss luminescence", "Glowmoss.", "2020", "Berg", "10.1234/old", "PMC99") +
			pubmedEntry("222", "Glowmoss luminescence", "Glowmoss.", "2025", "Dahl", "10.1234/new", ""),
		unpaywall: map[string]string{"10.1234/old": `{"oa_locations":[{"url":"https://repo.example/old.pdf"}]}`, "10.1234/new": `{}`},
		pages:     map[string]string{"https://repo.example/old.pdf": "The whole paper."}}
	st := w.tools(t)
	st.Domains = []string{"pubmed.ncbi.nlm.nih.gov"}
	st.MaxURLsPerQuery = 1
	if f, _ := onePaper(t, searchPapers(t, st, PaperScope{Search: true})); f.Paper.PMID != "222" {
		t.Errorf("cited PMID %s, want the newer of two known by their abstracts", f.Paper.PMID)
	}
	st.Domains = append(st.Domains, "repo.example")
	st.Papers.Email = "reader@lab.example"
	if f, _ := onePaper(t, searchPapers(t, st, PaperScope{Search: true})); f.URL != "https://repo.example/old.pdf" {
		t.Errorf("cited %q, want the listed copy", f.URL)
	}
}

// Every read announced for a link is settled, once, or is the one the signal
// names.
func TestFollowedPaperLinkNamesTheCopyRead(t *testing.T) {
	const pdf = "https://arxiv.org/pdf/2401.00001"
	w := &paperWorld{arxiv: arxivEntry("2401.00001", "Glowmoss", "Glows.", "2024-01-02", "A B", ""), pages: map[string]string{pdf: "text"}}
	var began []string
	ctx := WithFetchStart(WithPapers(context.Background(), PaperScope{}), func(u string) { began = append(began, u) })
	f, sig := w.tools(t).ReadLinked(ctx, "https://arxiv.org/abs/2401.00001")
	if f == nil || !slices.Equal(began, []string{pdf}) || sig.URL != pdf || f.URL != pdf {
		t.Errorf("began %q, signal %+v, finding %+v", began, sig, f)
	}
}
