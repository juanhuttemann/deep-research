package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// The public APIs papers are found and read through. None takes a key.
const (
	ArXivURL     = "https://export.arxiv.org/api/query"
	NCBIURL      = "https://eutils.ncbi.nlm.nih.gov/entrez/eutils"
	PMCIDURL     = "https://pmc.ncbi.nlm.nih.gov/tools/idconv/api/v1/articles/"
	UnpaywallURL = "https://api.unpaywall.org/v2"
)

// ReaderPMC is the text of a paper from PMC's own XML, by E-utilities: PMC
// allows no program to read its article pages.
const ReaderPMC = "pmc-xml/1"

const (
	// paperResults is how many papers one search asks each index for.
	paperResults = 10
	// paperTimeout bounds one request, and paperWait how long one may wait
	// for its turn: the sub-agent's web results are waiting too.
	paperTimeout = 20 * time.Second
	paperWait    = 45 * time.Second
	// paperBody bounds an answer: a PMC article with its tables can run to
	// several megabytes of XML.
	paperBody = 16 << 20
)

// errPaperResting is an index left alone after a 429 for longer than a search
// waits.
var errPaperResting = errors.New("resting after too many requests")

// errNoFullText is an article PMC lists and whose text its publisher keeps.
var errNoFullText = errors.New("PMC has no open text of it")

// apiGate is one API's turn, one request at a time and gap apart. It is the
// process's, not a run's: drsh serve holds several runs, and the service
// counts them as one client.
type apiGate struct {
	gap  time.Duration
	slot chan struct{}
	mu   sync.Mutex
	next time.Time
}

func newAPIGate(gap time.Duration) *apiGate { return &apiGate{gap: gap, slot: make(chan struct{}, 1)} }

// arXiv's terms allow one request every three seconds on one connection.
// NCBI answers three a second without a key. Unpaywall states a daily count.
var (
	arxivGate     = newAPIGate(3 * time.Second)
	ncbiGate      = newAPIGate(400 * time.Millisecond)
	unpaywallGate = newAPIGate(100 * time.Millisecond)
)

// acquire waits for a turn. The gap runs from the end of the request before.
func (g *apiGate) acquire(ctx context.Context) (release func(), err error) {
	select {
	case g.slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	g.mu.Lock()
	wait := time.Until(g.next)
	g.mu.Unlock()
	if wait > paperWait {
		err = errPaperResting
	} else if wait > 0 {
		err = sleepFor(ctx, wait)
	}
	if err != nil {
		<-g.slot
		return nil, err
	}
	return func() {
		g.rest(g.gap)
		<-g.slot
	}, nil
}

// rest holds the next request back by d at least.
func (g *apiGate) rest(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if at := time.Now().Add(d); at.After(g.next) {
		g.next = at
	}
}

// Papers asks arXiv, PubMed and PMC for papers and Unpaywall for open copies.
type Papers struct {
	HTTPClient                                *http.Client
	ArXivURL, NCBIURL, PMCIDURL, UnpaywallURL string
	// Email is what Unpaywall requires with each request. It goes nowhere
	// else, and without one Unpaywall is not asked.
	Email string

	arxiv, ncbi, unpaywall *apiGate
	// limiters are the run's limit on each API, by its gate (SetLimiters):
	// one request at once, held after a 429, which the run is told of. The
	// gates keep the interval, for every run of the process.
	limiters map[*apiGate]*limit.Limiter
}

// SetLimiters gives each API its limit for the run, which open makes for the
// API's name and address.
func (p *Papers) SetLimiters(open func(name, url string) *limit.Limiter) {
	p.limiters = map[*apiGate]*limit.Limiter{
		p.arxiv:     open("arxiv", limit.Endpoint(p.ArXivURL)),
		p.ncbi:      open("pubmed", limit.Endpoint(p.NCBIURL)),
		p.unpaywall: open("unpaywall", limit.Endpoint(p.UnpaywallURL)),
	}
}

// turn waits for the run's limit on g's API and then for g. end gives both
// back with how the request went.
func (p *Papers) turn(ctx context.Context, g *apiGate) (end func(o limit.Outcome, retryAfter time.Duration), err error) {
	lim := p.limiters[g]
	if lim.Paused() > paperWait {
		return nil, errPaperResting
	}
	slot, err := lim.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	release, err := g.acquire(ctx)
	if err != nil {
		slot.Done(limit.Unsent, 0)
		return nil, err
	}
	return func(o limit.Outcome, retryAfter time.Duration) {
		if retryAfter > 0 {
			g.rest(retryAfter)
		}
		release()
		slot.Done(o, retryAfter)
	}, nil
}

// NewPapers is a client of the public APIs.
func NewPapers(env *Env, email string) *Papers {
	return &Papers{
		HTTPClient: &http.Client{Timeout: paperTimeout, Transport: Transport(env)},
		ArXivURL:   ArXivURL, NCBIURL: NCBIURL, PMCIDURL: PMCIDURL, UnpaywallURL: UnpaywallURL,
		Email: strings.TrimSpace(email),
		arxiv: arxivGate, ncbi: ncbiGate, unpaywall: unpaywallGate,
	}
}

// get asks address with params in g's turn and has read take the answer. The
// address is in no error: Unpaywall's carries the reader's email.
func (p *Papers) get(ctx context.Context, g *apiGate, address string, params url.Values, read func(io.Reader) error) error {
	end, err := p.turn(ctx, g)
	if err != nil {
		return err
	}
	went, retryAfter := limit.Other, time.Duration(0)
	defer func() { end(went, retryAfter) }()
	if len(params) > 0 {
		address += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("the request could not be made")
	}
	req.Header.Set("User-Agent", "deep-research-agent/1.0")
	resp, err := p.HTTPClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests {
			went, retryAfter = limit.RateLimited, max(limit.RetryAfter(resp.Header.Get("Retry-After"), time.Now()), 10*time.Second)
		}
		return &httpError{Code: resp.StatusCode, Service: true}
	}
	went = limit.Success
	return read(io.LimitReader(resp.Body, paperBody))
}

func xmlDecoder(r io.Reader) *xml.Decoder {
	d := xml.NewDecoder(r)
	d.Strict, d.Entity = false, xml.HTMLEntity
	return d
}

// foundPaper is a paper as an index describes it.
type foundPaper struct {
	Paper
	title, abstract string
}

// queryTerms are query's words without what an index's query language reads
// as syntax.
func queryTerms(query string) []string {
	var out []string
	for _, w := range strings.Fields(query) {
		w = strings.Trim(w, `"'()[]{}:;,.!?*&|`)
		switch strings.ToUpper(w) {
		case "", "AND", "OR", "NOT", "ANDNOT":
			continue
		}
		out = append(out, strings.Map(func(r rune) rune {
			if strings.ContainsRune(`"()[]:*`, r) {
				return ' '
			}
			return r
		}, w))
	}
	return out
}

// searchArXiv is arXiv's papers for query, by its relevance. The words are
// alternatives, so a query longer than any abstract still finds papers, and
// the run's terms judge them.
func (p *Papers) searchArXiv(ctx context.Context, query string) ([]foundPaper, error) {
	words := queryTerms(query)
	if len(words) == 0 {
		return nil, nil
	}
	return p.arXivPapers(ctx, url.Values{"search_query": {"all:" + strings.Join(words, " OR all:")},
		"sortBy": {"relevance"}, "max_results": {strconv.Itoa(paperResults)}})
}

// arXivByID is the papers with ids.
func (p *Papers) arXivByID(ctx context.Context, ids []string) ([]foundPaper, error) {
	return p.arXivPapers(ctx, url.Values{"id_list": {strings.Join(ids, ",")}, "max_results": {strconv.Itoa(len(ids))}})
}

func (p *Papers) arXivPapers(ctx context.Context, params url.Values) ([]foundPaper, error) {
	var feed struct {
		Entries []struct {
			ID        string `xml:"id"`
			Title     string `xml:"title"`
			Summary   string `xml:"summary"`
			Published string `xml:"published"`
			DOI       string `xml:"http://arxiv.org/schemas/atom doi"`
			Authors   []struct {
				Name string `xml:"name"`
			} `xml:"author"`
		} `xml:"entry"`
	}
	if err := p.get(ctx, p.arxiv, p.ArXivURL, params, func(r io.Reader) error { return xmlDecoder(r).Decode(&feed) }); err != nil {
		return nil, err
	}
	var out []foundPaper
	for _, e := range feed.Entries {
		// An error comes as an entry too, under an address that is no paper's.
		at, ok := PaperOf(e.ID)
		if !ok {
			continue
		}
		f := foundPaper{Paper: at.withDOI(e.DOI), title: spaced(e.Title), abstract: spaced(e.Summary)}
		f.Published, _, _ = strings.Cut(strings.TrimSpace(e.Published), "T")
		if len(e.Authors) > 0 {
			f.FirstAuthor = familyName(e.Authors[0].Name)
		}
		out = append(out, f)
	}
	return out, nil
}

func spaced(s string) string { return strings.Join(strings.Fields(s), " ") }

// familyName is the last word of a name written given name first.
func familyName(name string) string {
	words := strings.Fields(name)
	if len(words) == 0 {
		return ""
	}
	return words[len(words)-1]
}

// searchPubMed is PubMed's papers for query by its relevance. PubMed wants
// every word, so a query that finds none is asked again for any of terms.
func (p *Papers) searchPubMed(ctx context.Context, query string, terms []string) ([]foundPaper, error) {
	ids, err := p.pubMedIDs(ctx, strings.Join(queryTerms(query), " "))
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		var any []string
		for _, t := range terms {
			if w := strings.Join(queryTerms(t), " "); w != "" {
				any = append(any, "("+w+")")
			}
		}
		if ids, err = p.pubMedIDs(ctx, strings.Join(any, " OR ")); err != nil || len(ids) == 0 {
			return nil, err
		}
	}
	return p.pubMedByID(ctx, ids)
}

func (p *Papers) pubMedIDs(ctx context.Context, term string) ([]string, error) {
	if term == "" {
		return nil, nil
	}
	var data struct {
		Result struct {
			IDs []string `json:"idlist"`
		} `json:"esearchresult"`
	}
	err := p.get(ctx, p.ncbi, p.NCBIURL+"/esearch.fcgi", url.Values{"db": {"pubmed"}, "retmode": {"json"}, "sort": {"relevance"},
		"retmax": {strconv.Itoa(paperResults)}, "term": {term}}, func(r io.Reader) error { return json.NewDecoder(r).Decode(&data) })
	return data.Result.IDs, err
}

// inlineText is an element's text with the text of the elements in it
// (italics, subscripts), which a plain string field leaves out.
type inlineText string

func (t *inlineText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	s, err := elementText(d)
	*t = inlineText(spaced(s))
	return err
}

// elementText is the text up to the end of the element d is in.
func elementText(d *xml.Decoder) (string, error) {
	var sb strings.Builder
	for depth := 1; depth > 0; {
		tok, err := d.Token()
		if err != nil {
			return sb.String(), err
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			sb.Write(tok)
		}
	}
	return sb.String(), nil
}

type pubMedArticle struct {
	PMID    string     `xml:"MedlineCitation>PMID"`
	Title   inlineText `xml:"MedlineCitation>Article>ArticleTitle"`
	Authors []struct {
		LastName   string `xml:"LastName"`
		Collective string `xml:"CollectiveName"`
	} `xml:"MedlineCitation>Article>AuthorList>Author"`
	Abstract []struct {
		Label string `xml:"Label,attr"`
		Text  string `xml:",innerxml"`
	} `xml:"MedlineCitation>Article>Abstract>AbstractText"`
	Date struct {
		Year, Month, Day, MedlineDate string
	} `xml:"MedlineCitation>Article>Journal>JournalIssue>PubDate"`
	IDs []struct {
		Type string `xml:"IdType,attr"`
		ID   string `xml:",chardata"`
	} `xml:"PubmedData>ArticleIdList>ArticleId"`
}

// pubMedByID is the papers with PubMed IDs ids, in PubMed's order.
func (p *Papers) pubMedByID(ctx context.Context, ids []string) ([]foundPaper, error) {
	var set struct {
		Articles []pubMedArticle `xml:"PubmedArticle"`
	}
	if err := p.get(ctx, p.ncbi, p.NCBIURL+"/efetch.fcgi", url.Values{"db": {"pubmed"}, "retmode": {"xml"}, "id": {strings.Join(ids, ",")}},
		func(r io.Reader) error { return xmlDecoder(r).Decode(&set) }); err != nil {
		return nil, err
	}
	out := make([]foundPaper, 0, len(set.Articles))
	for _, a := range set.Articles {
		out = append(out, a.paper())
	}
	return out, nil
}

func (a pubMedArticle) paper() foundPaper {
	f := foundPaper{Paper: Paper{PMID: strings.TrimSpace(a.PMID), Published: a.published()}, title: string(a.Title)}
	for _, id := range a.IDs {
		switch id.Type {
		case "doi":
			f.Paper = f.withDOI(id.ID)
		case "pmc":
			f.PMCID = strings.ToUpper(strings.TrimSpace(id.ID))
		}
	}
	if len(a.Authors) > 0 {
		f.FirstAuthor = strings.TrimSpace(cmp.Or(a.Authors[0].LastName, a.Authors[0].Collective))
	}
	var parts []string
	for _, s := range a.Abstract {
		text, _ := elementText(xmlDecoder(strings.NewReader(s.Text)))
		if text = spaced(text); text != "" {
			if s.Label != "" {
				text = s.Label + ": " + text
			}
			parts = append(parts, text)
		}
	}
	f.abstract = strings.Join(parts, "\n\n")
	return f
}

// published is the issue's date as far as PubMed gives it. A journal dated by
// season or range ("2024 Jan-Feb") keeps its year.
func (a pubMedArticle) published() string {
	year := a.Date.Year
	if year == "" && len(a.Date.MedlineDate) >= 4 {
		year = a.Date.MedlineDate[:4]
	}
	if _, err := strconv.Atoi(year); err != nil {
		return ""
	}
	month, err := time.Parse("Jan", a.Date.Month)
	if err != nil {
		if month, err = time.Parse("1", strings.TrimLeft(a.Date.Month, "0")); err != nil {
			return year
		}
	}
	out := fmt.Sprintf("%s-%02d", year, int(month.Month()))
	if day, err := strconv.Atoi(a.Date.Day); err == nil && day > 0 && day < 32 {
		out += fmt.Sprintf("-%02d", day)
	}
	return out
}

// pmcIDs is what PMC knows of the papers with dois: their PubMed and PMC IDs.
func (p *Papers) pmcIDs(ctx context.Context, dois []string) ([]foundPaper, error) {
	var data struct {
		Records []struct {
			DOI   string      `json:"doi"`
			PMCID string      `json:"pmcid"`
			PMID  json.Number `json:"pmid"`
		} `json:"records"`
	}
	if err := p.get(ctx, p.ncbi, p.PMCIDURL, url.Values{"format": {"json"}, "ids": {strings.Join(dois, ",")}},
		func(r io.Reader) error { return json.NewDecoder(r).Decode(&data) }); err != nil {
		return nil, err
	}
	var out []foundPaper
	for _, r := range data.Records {
		if r.PMCID != "" || r.PMID != "" {
			out = append(out, foundPaper{Paper: Paper{PMCID: strings.ToUpper(r.PMCID), PMID: r.PMID.String()}.withDOI(r.DOI)})
		}
	}
	return out, nil
}

// pmcText is the article id's text from PMC, errNoFullText when its publisher
// lets PMC show it and not hand it out.
func (p *Papers) pmcText(ctx context.Context, id string) (*ScrapedContent, error) {
	page := &ScrapedContent{URL: pmcURL(id), FinalURL: pmcURL(id), Reader: ReaderPMC}
	err := p.get(ctx, p.ncbi, p.NCBIURL+"/efetch.fcgi", url.Values{"db": {"pmc"}, "retmode": {"xml"}, "id": {strings.TrimPrefix(id, "PMC")}},
		func(r io.Reader) error {
			title, abstract, body, err := articleText(xmlDecoder(r))
			if err != nil {
				return err
			}
			if strings.TrimSpace(body) == "" {
				return errNoFullText
			}
			page.Title = title
			page.Content = truncateUTF8Bare(strings.TrimSpace(abstract+"\n\n"+body), hostedContentLimit)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return page, nil
}

// openCopies is where Unpaywall says the paper with doi can be read, best
// first, and what it knows of the paper. None and no error is a paper it
// knows no open copy of.
func (p *Papers) openCopies(ctx context.Context, doi string) (copies []string, found foundPaper, err error) {
	type location struct {
		URL     string `json:"url"`
		PDF     string `json:"url_for_pdf"`
		Landing string `json:"url_for_landing_page"`
	}
	var data struct {
		Title     string     `json:"title"`
		Published string     `json:"published_date"`
		Best      *location  `json:"best_oa_location"`
		Locations []location `json:"oa_locations"`
	}
	// PathEscape: a DOI may hold a slash, a "#" or a "?" of its own.
	address := p.UnpaywallURL + "/" + url.PathEscape(doi)
	if err := p.get(ctx, p.unpaywall, address, url.Values{"email": {p.Email}},
		func(r io.Reader) error { return json.NewDecoder(r).Decode(&data) }); err != nil {
		return nil, foundPaper{}, err
	}
	found = foundPaper{Paper: Paper{DOI: doi, Published: data.Published}, title: spaced(data.Title)}
	if data.Best != nil {
		data.Locations = append([]location{*data.Best}, data.Locations...)
	}
	seen := map[string]bool{}
	for _, l := range data.Locations {
		for _, u := range []string{l.PDF, l.URL, l.Landing} {
			if key := CanonicalURL(u); u != "" && !seen[key] && checkScrapeTarget(u) == nil {
				seen[key] = true
				copies = append(copies, u)
				if at, ok := PaperOf(u); ok {
					found.ArXiv, found.PMCID = cmp.Or(found.ArXiv, at.ArXiv), cmp.Or(found.PMCID, at.PMCID)
				}
			}
		}
	}
	return copies, found, nil
}
