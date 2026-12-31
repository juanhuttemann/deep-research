package tools

import (
	"cmp"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// How much of a paper the run read.
const (
	// CoverageFullText is the paper's own text.
	CoverageFullText = "full_text"
	// CoverageAbstract is its abstract, or a publisher's page that shows
	// little more.
	CoverageAbstract = "abstract_only"
	// CoverageInaccessible is neither: a paywall, or a copy that did not load.
	CoverageInaccessible = "inaccessible"
)

// Paper is what identifies an academic paper wherever it is found, and how
// much of it the run read.
type Paper struct {
	DOI   string `json:"doi,omitempty"`
	ArXiv string `json:"arxiv_id,omitempty"`
	PMID  string `json:"pmid,omitempty"`
	PMCID string `json:"pmcid,omitempty"`
	// Published is YYYY-MM-DD, or as much of it as the index gives.
	Published string `json:"published,omitempty"`
	// FirstAuthor is the first author's family name. With the title and the
	// year it tells one paper from another of the same title.
	FirstAuthor string `json:"first_author,omitempty"`
	Coverage    string `json:"coverage"`
}

// paperID reports whether p has an identifier of its own.
func (p Paper) paperID() bool { return p.DOI != "" || p.ArXiv != "" || p.PMID != "" || p.PMCID != "" }

// Keys are the identities p goes by, title included when the author and year
// are known: two papers that share one are the same. None can be a page's
// address, so they mix with CanonicalURL's keys.
func (p Paper) Keys(title string) []string {
	var out []string
	for _, k := range [][2]string{{"doi", p.DOI}, {"arxiv", p.ArXiv}, {"pmid", p.PMID}, {"pmcid", p.PMCID}} {
		if k[1] != "" {
			out = append(out, k[0]+":"+k[1])
		}
	}
	name, author := plainTitle(title), plainTitle(p.FirstAuthor)
	if year := p.year(); name != "" && author != "" && year != "" {
		out = append(out, "title:"+name+"|"+author+"|"+year)
	}
	return out
}

func (p Paper) year() string {
	if len(p.Published) < 4 {
		return ""
	}
	return p.Published[:4]
}

// With is p with what q knows and p does not.
func (p Paper) With(q Paper) Paper {
	p.DOI, p.ArXiv = cmp.Or(p.DOI, q.DOI), cmp.Or(p.ArXiv, q.ArXiv)
	p.PMID, p.PMCID = cmp.Or(p.PMID, q.PMID), cmp.Or(p.PMCID, q.PMCID)
	p.Published, p.FirstAuthor = cmp.Or(p.Published, q.Published), cmp.Or(p.FirstAuthor, q.FirstAuthor)
	if coverageRank(q.Coverage) > coverageRank(p.Coverage) {
		p.Coverage = q.Coverage
	}
	return p
}

func coverageRank(c string) int {
	return slices.Index([]string{CoverageInaccessible, CoverageAbstract, CoverageFullText}, c)
}

// plainTitle is s's letters and digits alone, folded: indexes differ in case,
// accents, punctuation and spacing.
func plainTitle(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, fold(s))
}

var (
	arxivID   = regexp.MustCompile(`^(?i)(\d{4}\.\d{4,5}|[a-z-]+(?:\.[a-z]{2})?/\d{7})(?:v\d+)?$`)
	arxivDOI  = regexp.MustCompile(`^10\.48550/arxiv\.(.+)$`)
	doiPrefix = regexp.MustCompile(`^(?:https?://(?:dx\.)?doi\.org/|doi:\s*)`)
	doiInPath = regexp.MustCompile(`(?:^|/)(10\.\d{4,9}/[^\s?#]+)`)
	// doiTail is what publishers add after a DOI in a page's address: a view
	// of the page, a file type, a preprint server's version.
	doiTail   = regexp.MustCompile(`(?i)(?:/(?:full|pdf|abstract|epdf|html|fulltext|meta|full-text|full/html)|\.pdf|\.full|\.abstract|\.full\.pdf|\.full-text)$`)
	preprintV = regexp.MustCompile(`^(10\.1101/.+?)v\d+$`)
	// oxfordNum is the article number, and at times the title, Oxford
	// Academic's addresses carry after the DOI.
	oxfordNum = regexp.MustCompile(`^(10\.1093/[^/]+/[^/]+)/\d+(?:/.*)?$`)
	pmcPath   = regexp.MustCompile(`(?i)^(?:/pmc)?/articles/(PMC\d+)(?:\.\d+)?(?:/|$)`)
	pmidPath  = regexp.MustCompile(`^(?:/pubmed)?/(\d{1,9})/?$`)
)

// normalArXiv is an arXiv ID without its version, "" for what is none.
func normalArXiv(s string) string {
	m := arxivID.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}

// withDOI is p with doi, lower-cased as DOIs compare. One arXiv registered is
// its arXiv ID.
func (p Paper) withDOI(doi string) Paper {
	doi = strings.ToLower(strings.TrimRight(strings.TrimSpace(doi), "/.,;"))
	doi = doiPrefix.ReplaceAllString(doi, "")
	if m := arxivDOI.FindStringSubmatch(doi); m != nil {
		p.ArXiv = cmp.Or(p.ArXiv, normalArXiv(m[1]))
		return p
	}
	if doiInPath.MatchString(doi) && strings.HasPrefix(doi, "10.") {
		p.DOI = cmp.Or(p.DOI, doi)
	}
	return p
}

// PaperOf is the paper a page's address names, and whether it names one: an
// arXiv, PubMed or PMC page, doi.org, or a publisher's page with the DOI in
// its path.
func PaperOf(raw string) (Paper, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return Paper{}, false
	}
	var p Paper
	switch host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."); host {
	case "arxiv.org", "export.arxiv.org":
		_, id, _ := strings.Cut(strings.Trim(u.Path, "/"), "/")
		p.ArXiv = normalArXiv(strings.TrimSuffix(id, ".pdf"))
	case "pubmed.ncbi.nlm.nih.gov", "ncbi.nlm.nih.gov", "pmc.ncbi.nlm.nih.gov":
		if m := pmcPath.FindStringSubmatch(u.Path); m != nil {
			p.PMCID = strings.ToUpper(m[1])
		} else if m := pmidPath.FindStringSubmatch(u.Path); m != nil && host != "pmc.ncbi.nlm.nih.gov" {
			p.PMID = m[1]
		}
	default:
		if m := doiInPath.FindStringSubmatch(u.Path); m != nil {
			p = p.withDOI(pathDOI(m[1]))
			break
		}
		// PLOS and others name it in the query: article?id=10.1371/….
		for _, k := range []string{"doi", "id"} {
			if v := u.Query().Get(k); strings.HasPrefix(v, "10.") {
				p = p.withDOI(v)
			}
		}
	}
	return p, p.paperID()
}

// pathDOI is the DOI an address's path opens with, without what the
// publisher put after it.
func pathDOI(s string) string {
	s = strings.TrimRight(s, "/")
	for {
		cut := doiTail.ReplaceAllString(s, "")
		// "10.1000/full" is a DOI, not a view of "10.1000".
		if cut == s || !strings.Contains(cut, "/") {
			break
		}
		s = cut
	}
	for _, extra := range []*regexp.Regexp{preprintV, oxfordNum} {
		if m := extra.FindStringSubmatch(s); m != nil {
			s = m[1]
		}
	}
	return s
}

func arxivAbs(id string) string { return "https://arxiv.org/abs/" + id }
func arxivPDF(id string) string { return "https://arxiv.org/pdf/" + id }
func pubmedURL(id string) string {
	return "https://pubmed.ncbi.nlm.nih.gov/" + id + "/"
}
func pmcURL(id string) string { return "https://pmc.ncbi.nlm.nih.gov/articles/" + id + "/" }

// minPaperText is the least text a web page must have to be taken as the
// paper rather than its landing page: an abstract is under 3000 characters,
// and a publisher's page adds its menus and references to it.
const minPaperText = 8000

// paywallWords are what a publisher's page says when it withholds the text.
var paywallWords = []string{"access options", "buy article", "buy this article", "purchase access", "purchase article", "rent this article",
	"get full access to this article", "subscribe to journal", "subscribe to this journal", "log in to access", "access through your institution",
	"this is a preview of subscription content", "institutional subscriptions"}

// PaperCoverage is how much of a paper the text read at url holds.
func PaperCoverage(url, content, reader string) string {
	at, _ := PaperOf(url)
	// An index's page shows the abstract, however long the page is.
	arxiv := at.ArXiv != "" && strings.Contains(url, "/abs/")
	switch {
	case !arxiv && at.PMID == "" && readsAsPaper(&ScrapedContent{Content: content, Reader: reader}):
		return CoverageFullText
	case arxiv || showsAbstract(content):
		return CoverageAbstract
	}
	return CoverageInaccessible
}

// accessWords are what a page says of getting at the text, beside
// paywallWords: prose, and no abstract.
var accessWords = []string{"sign in", "log in", "to purchase", "short-term access", "personal account", "your institution", "institutional access",
	"subscribe to", "subscription to", "have access to this", "cookies"}

var (
	abstractLead = regexp.MustCompile(`(?im)^[>*_ \t]*(#*)[*_ \t]*(?:abstract|summary)\b[*_:. \t]*`)
	headingLine  = regexp.MustCompile(`(?m)^(#+)\s`)
	proseEnd     = regexp.MustCompile(`\pL{3}[)"”*_]*[.!?…](?:\s|$)|。`)
	blankLine    = regexp.MustCompile(`\n\s*\n`)
)

// Text under an Abstract heading is short at times. With no heading to say
// what it is, prose has to be longer than a page's notices are.
const (
	minAbstract       = 100
	minUnnamedProse   = 250
	anyHeadingIsLower = 6
)

// showsAbstract reports whether a page at a paper's address shows its
// abstract. Many show a citation, a picture of the first page and what access
// costs: no word of the paper.
func showsAbstract(text string) bool {
	if at := refsHead.FindStringIndex(text); at != nil {
		text = text[:at[0]]
	}
	for _, m := range abstractLead.FindAllStringSubmatchIndex(text, -1) {
		level := m[3] - m[2]
		if level == 0 {
			level = anyHeadingIsLower
		}
		if hasProse(sectionOf(text[m[1]:], level), minAbstract) {
			return true
		}
	}
	return !asksForAccess(text) && hasProse(text, minUnnamedProse)
}

// sectionOf is text up to its next heading of level or above. An abstract in
// parts has headings below its own.
func sectionOf(text string, level int) string {
	for _, m := range headingLine.FindAllStringSubmatchIndex(text, -1) {
		if m[3]-m[2] <= level {
			return text[:m[0]]
		}
	}
	return text
}

func asksForAccess(text string) bool {
	low := strings.ToLower(text)
	in := func(w string) bool { return strings.Contains(low, w) }
	return slices.ContainsFunc(paywallWords, in) || slices.ContainsFunc(accessWords, in)
}

// hasProse reports whether text has a paragraph of sentences at least least
// bytes long that is neither a citation nor about access.
func hasProse(text string, least int) bool {
	return slices.ContainsFunc(blankLine.Split(text, -1), func(p string) bool {
		p = strings.TrimSpace(p)
		return len(p) >= least && proseEnd.MatchString(p) && !doiLink.MatchString(p) && !asksForAccess(p)
	})
}

// readsAsPaper reports whether a page read at a paper's address holds the
// paper. Told wrong it is told short: an abstract passed off as the paper
// would claim a reading that never happened.
func readsAsPaper(page *ScrapedContent) bool {
	if page.Reader == ReaderDirectPDF || page.Reader == ReaderLiteParse {
		return true
	}
	text := page.Content
	// A landing page can list every reference under an abstract.
	if at := refsHead.FindStringIndex(text); at != nil {
		text = text[:at[0]]
	}
	if len(text) < minPaperText {
		return false
	}
	low := strings.ToLower(page.Content)
	return !slices.ContainsFunc(paywallWords, func(w string) bool { return strings.Contains(low, w) })
}

// pageDOI is the metadata a scraper passes on that names a page's DOI. A name a
// page gives twice comes as a list.
type pageDOI struct {
	Citation json.RawMessage `json:"citation_doi"`
	Prism    json.RawMessage `json:"prism.doi"`
	DC       json.RawMessage `json:"dc.identifier"`
}

func (d pageDOI) doi() string {
	for _, raw := range []json.RawMessage{d.Citation, d.Prism, d.DC} {
		var one string
		var all []string
		if json.Unmarshal(raw, &one) != nil {
			_ = json.Unmarshal(raw, &all)
		}
		for _, v := range append(all, one) {
			if p := (Paper{}).withDOI(v); p.paperID() {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

// metaDOI is the DOI a page's own meta tags give it, "" for none.
func metaDOI(root *html.Node) string {
	found := map[string]string{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "meta" {
			name, v := strings.ToLower(cmp.Or(attr(n, "name"), attr(n, "property"))), strings.TrimSpace(attr(n, "content"))
			if p := (Paper{}).withDOI(v); found[name] == "" && p.paperID() {
				found[name] = v
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return cmp.Or(found["citation_doi"], found["prism.doi"], found["dc.identifier"])
}

var (
	doiLink      = regexp.MustCompile(`(?i)(?:https?://(?:dx\.)?doi\.org/|\bdoi:\s*)(10\.\d{4,9}/[^\s"<>\]\[|)]+)`)
	abstractHead = regexp.MustCompile(`(?im)^[#*_\s]*(?:abstract|summary)[*_:.\s]*$`)
	refsHead     = regexp.MustCompile(`(?im)^[#*_\s]*(?:references|bibliography|literature cited)[*_:.\s]*$`)
)

// paperOfPage is the paper page is the page of, by its metadata, where it
// ended, or the DOI printed on it. The metadata goes first: an address can
// carry a DOI with more after it. A DOI in the text counts only on a page
// laid out as an article, above its references: an article about a paper
// links its DOI too, and is not the paper.
func paperOfPage(page *ScrapedContent) (Paper, bool) {
	at, _ := PaperOf(page.FinalURL)
	if p := (Paper{}).withDOI(page.DOI).With(at); p.paperID() {
		return p, true
	}
	text := page.Content
	if !abstractHead.MatchString(text) {
		return Paper{}, false
	}
	if at := refsHead.FindStringIndex(text); at != nil {
		text = text[:at[0]]
	}
	m := doiLink.FindStringSubmatch(text)
	if m == nil {
		return Paper{}, false
	}
	p := Paper{}.withDOI(pathDOI(m[1]))
	return p, p.paperID()
}
