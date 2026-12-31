package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// PaperScope is what a run asks of academic papers in one search.
type PaperScope struct {
	// Search asks arXiv and PubMed beside the web engine. Without it a paper
	// the web search finds is still known for one, and read where it is open.
	Search bool
	// Asked is set when the run asked for papers outright, which overrides
	// OwnEngine.
	Asked bool
	// Terms judge the papers of a search or read that has none of its own.
	Terms []string
}

type paperScopeKey struct{}

// WithPapers has the searches and reads made under ctx treat papers as such.
func WithPapers(ctx context.Context, scope PaperScope) context.Context {
	return context.WithValue(ctx, paperScopeKey{}, scope)
}

// SearchesPapers reports whether a run that leaves the choice open may ask the
// paper indexes.
func (s *SearchTools) SearchesPapers() bool { return s.Papers != nil && !s.OwnEngine }

// paperScope is ctx's, and whether papers are looked for at all.
func (s *SearchTools) paperScope(ctx context.Context) (PaperScope, bool) {
	scope, ok := ctx.Value(paperScopeKey{}).(PaperScope)
	return scope, ok && s.Papers != nil && (scope.Asked || !s.OwnEngine)
}

type fetchFailedKey struct{}

// WithFetchFailed has the reads made under ctx call onFail for a copy of a
// paper that was begun (WithFetchStart) and did not load, before the next copy
// is tried: the finding names only the copy that was read.
func WithFetchFailed(ctx context.Context, onFail func(SourceSignal)) context.Context {
	return context.WithValue(ctx, fetchFailedKey{}, onFail)
}

// paperHit is a paper among a search's results.
type paperHit struct {
	Paper
	title string
	// abstract is the index's, and abstractURL the page that shows it.
	abstract, abstractURL string
	// page is the paper's page as the web search found it.
	page string
	// copies are open copies Unpaywall knows, best first; closed is set when
	// it knows the paper and no copy.
	copies []string
	closed bool
	// sought is set once Unpaywall was asked, whatever it answered.
	sought bool
}

// open reports whether the paper's text is known to be free to read somewhere.
func (h *paperHit) open() bool { return h.ArXiv != "" || h.PMCID != "" || len(h.copies) > 0 }

// paperKeys are r's identities as a paper, none for another page.
func (r SearchResult) paperKeys() []string {
	if r.paper == nil {
		return nil
	}
	return r.paper.Keys(cmp.Or(r.paper.title, r.Title))
}

// The sites the paper indexes are on: with a domain list, an index is asked
// only when its site is listed.
func (s *SearchTools) arXivListed() bool { return s.listed(arxivAbs("")) }
func (s *SearchTools) ncbiListed() bool  { return s.listed(pubmedURL("0")) || s.listed(pmcURL("PMC0")) }
func (s *SearchTools) listed(url string) bool {
	return len(s.Domains) == 0 || InDomains(url, s.Domains)
}

// findPapers asks the paper indexes for query while the engine searches the
// web. An index that fails leaves the search to the others.
func (s *SearchTools) findPapers(ctx context.Context, query string, terms []string) <-chan []SearchResult {
	out := make(chan []SearchResult, 1)
	scope, on := s.paperScope(ctx)
	if !on || !scope.Search {
		out <- nil
		return out
	}
	type index struct {
		name   string
		listed bool
		search func(context.Context) ([]foundPaper, error)
	}
	indexes := []index{
		{"arxiv", s.arXivListed(), func(ctx context.Context) ([]foundPaper, error) { return s.Papers.searchArXiv(ctx, query) }},
		{"pubmed", s.ncbiListed(), func(ctx context.Context) ([]foundPaper, error) { return s.Papers.searchPubMed(ctx, query, terms) }},
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, paperWait)
		defer cancel()
		found := make([][]foundPaper, len(indexes))
		var wg sync.WaitGroup
		for i, x := range indexes {
			if !x.listed {
				continue
			}
			wg.Go(func() {
				var err error
				if found[i], err = x.search(ctx); err != nil {
					s.logIn(ctx, fmt.Sprintf("  %-9s failed: %v", x.name, err))
					return
				}
				s.logIn(ctx, fmt.Sprintf("  %-9s %d papers", x.name, len(found[i])))
			})
		}
		wg.Wait()
		var res []SearchResult
		for i, x := range indexes {
			for _, f := range found[i] {
				res = append(res, s.paperResult(f, x.name))
			}
		}
		out <- res
	}()
	return out
}

// paperResult is an index's paper as a search result, its abstract the
// snippet it is judged by.
func (s *SearchTools) paperResult(f foundPaper, index string) SearchResult {
	h := &paperHit{Paper: f.Paper, title: f.title, abstract: f.abstract, abstractURL: s.abstractPage(f.Paper)}
	return SearchResult{Title: f.title, URL: h.abstractURL, Content: f.abstract, Engine: index, paper: h}
}

// abstractPage is the index's page for p, on a listed site when p has one.
func (s *SearchTools) abstractPage(p Paper) string {
	if p.ArXiv != "" {
		return arxivAbs(p.ArXiv)
	}
	if p.PMCID != "" && (p.PMID == "" || !s.listed(pubmedURL(p.PMID))) {
		return pmcURL(p.PMCID)
	}
	if p.PMID != "" {
		return pubmedURL(p.PMID)
	}
	return ""
}

// withPapers is the web's results with the papers among them known for what
// they are and found's joined to them, one result a paper, each looked up in
// the indexes: it is judged by its own title and abstract, not by a search's
// words on the page.
func (s *SearchTools) withPapers(ctx context.Context, web, found []SearchResult) []SearchResult {
	if _, on := s.paperScope(ctx); !on {
		return web
	}
	for i, r := range web {
		if p, ok := PaperOf(r.URL); ok {
			web[i].paper = &paperHit{Paper: p, page: r.URL}
		}
	}
	return joinPapers(s.lookUp(ctx, joinPapers(append(web, s.inScope(ctx, readable(found))...))))
}

// joinPapers keeps one result for each paper, in the place of its first. One
// that shares an ID with two others joins them all.
func joinPapers(in []SearchResult) []SearchResult {
	var out []SearchResult
	at := map[string]int{}
	joined := false
	for _, r := range in {
		keys := r.paperKeys()
		i := slices.IndexFunc(keys, func(k string) bool { _, ok := at[k]; return ok })
		if i < 0 {
			for _, k := range keys {
				at[k] = len(out)
			}
			out = append(out, r)
			continue
		}
		joined = true
		n := at[keys[i]]
		out[n] = joinPaper(out[n], r)
		for _, k := range append(keys, out[n].paperKeys()...) {
			if _, ok := at[k]; !ok {
				at[k] = n
			}
		}
	}
	if joined {
		// Joined, a paper has IDs it did not when the ones before it were
		// compared. Each pass leaves fewer results, so this ends.
		return joinPapers(out)
	}
	return out
}

// joinPaper is a with what b knows of the same paper.
func joinPaper(a, b SearchResult) SearchResult {
	h, o := *a.paper, b.paper
	h.Paper = h.With(o.Paper)
	h.title, h.page = cmp.Or(h.title, o.title), cmp.Or(h.page, o.page)
	if h.abstract == "" {
		h.abstract, h.abstractURL = o.abstract, o.abstractURL
	}
	if len(h.copies) == 0 {
		h.copies = o.copies
	}
	h.closed, h.sought = (h.closed || o.closed) && !h.open(), h.sought || o.sought
	a.Title = cmp.Or(h.title, a.Title, b.Title)
	a.Content, a.Body = cmp.Or(h.abstract, a.Content, b.Content), cmp.Or(a.Body, b.Body)
	if h.title != "" && a.other != nil {
		// The paper is judged by its own words from here on, as far as they
		// are known; the other result stays for its address.
		other := *a.other
		other.Title = h.title
		if h.abstract != "" {
			other.Content = ""
		}
		a.other = &other
	}
	a.paper = &h
	return a
}

// withTerms is ctx with terms as what its papers are judged by. A search that
// has none of its own, a follow-up's, takes the scope's.
func (s *SearchTools) withTerms(ctx context.Context, terms []string) (context.Context, PaperScope) {
	scope, _ := s.paperScope(ctx)
	if len(terms) > 0 {
		scope.Terms = terms
	}
	return WithPapers(ctx, scope), scope
}

// fits reports whether the paper r mentions any of terms, folded. Without
// terms there is nothing to judge it by.
func fits(r SearchResult, terms []string) bool {
	return len(terms) == 0 || relevance(terms, r.Title, r.Content) > 0
}

// rankPapers is rankByRelevance where there are papers. The ones that could
// still take a place in the budget are looked for as open copies, and judged
// again by what that says of them, until none is left to ask about.
func (s *SearchTools) rankPapers(ctx context.Context, in []SearchResult, terms []string) (kept, off []ScoredResult) {
	kept, off = s.judgePapers(ctx, in, terms)
	// The sub-agent waits for all of it, and Unpaywall may not be answering.
	ctx, cancel := context.WithTimeout(ctx, paperWait)
	defer cancel()
	for {
		results, near := make([]SearchResult, len(kept)), s.withinReach(kept)
		for i, r := range kept {
			results[i] = r.SearchResult
		}
		if len(near) == 0 {
			return kept, off
		}
		asked := make([]SearchResult, len(near))
		for i, n := range near {
			asked[i] = results[n]
		}
		s.findCopies(ctx, asked)
		for i, n := range near {
			results[n] = asked[i]
		}
		var out []ScoredResult
		kept, out = s.judgePapers(ctx, joinPapers(results), terms)
		off = append(off, out...)
	}
}

// withinReach are the places in ranked, best first, of the papers to ask
// Unpaywall about: those that would be within the budget with an open copy,
// and those as near as twice the budget, whose titles it may correct. What the
// run has already read takes no place.
func (s *SearchTools) withinReach(ranked []ScoredResult) (at []int) {
	budget := max(s.MaxURLsPerQuery, 0)
	var ahead []ScoredResult
	for i, r := range ranked {
		if s.hasRead(r.SearchResult) || s.Skip != nil && s.Skip(r.URL) {
			continue
		}
		if s.wantsCopy(r.SearchResult) {
			best := r
			h := *r.paper
			h.copies = []string{r.URL}
			// Unpaywall may date a paper that no index does.
			h.Published = cmp.Or(h.Published, "9999")
			best.paper = &h
			better := 0
			for _, a := range ahead {
				if s.betterPaper(a, best) <= 0 {
					better++
				}
			}
			if better < budget || len(ahead) < 2*budget {
				at = append(at, i)
			}
		}
		ahead = append(ahead, r)
	}
	return at
}

// judgePapers orders in and splits off what is off the subject, which a paper
// that mentions none of the terms is, however few the terms. Ties go to text
// free to read, to a known paper and to the newer. A search with no terms of
// its own ranks its pages by the scope's and drops none of them: made from a
// query, those judge papers, which come with an abstract.
func (s *SearchTools) judgePapers(ctx context.Context, in []SearchResult, terms []string) (kept, off []ScoredResult) {
	_, scope := s.withTerms(ctx, terms)
	ranked, below := rankByRelevance(in, scope.Terms)
	folded := foldAll(judgeable(scope.Terms))
	for _, r := range ranked {
		if r.paper != nil && !fits(r.SearchResult, folded) {
			off = append(off, r)
			continue
		}
		kept = append(kept, r)
	}
	for _, r := range below {
		if r.paper == nil && len(terms) == 0 {
			kept = append(kept, r)
			continue
		}
		off = append(off, r)
	}
	slices.SortStableFunc(kept, s.betterPaper)
	return kept, off
}

// openTo reports whether the paper's text is free to read at a copy the run may
// go to: with a domain list, on a listed site.
func (s *SearchTools) openTo(h *paperHit) bool {
	return h.ArXiv != "" && s.listed(arxivPDF(h.ArXiv)) || h.PMCID != "" && s.listed(pmcURL(h.PMCID)) || len(h.copies) > 0
}

// betterPaper orders by relevance, and results as relevant by how much of
// them can be read. A page that is no paper is read freely.
func (s *SearchTools) betterPaper(a, b ScoredResult) int {
	rank := func(r ScoredResult) (open, known int, date string) {
		if r.paper == nil {
			return 1, 0, ""
		}
		if s.openTo(r.paper) {
			open = 1
		}
		if r.paper.paperID() {
			known = 1
		}
		return open, known, r.paper.Published
	}
	aOpen, aKnown, aDate := rank(a)
	bOpen, bKnown, bDate := rank(b)
	return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(bOpen, aOpen), cmp.Compare(bKnown, aKnown), cmp.Compare(bDate, aDate))
}

// lookUp completes the papers of in from the indexes that know their IDs: the
// title, the abstract and the other IDs. It asks twice, since an ID the first
// answers give (a DOI's PubMed ID) can lead to the abstract. What an index does
// not answer is left unknown.
func (s *SearchTools) lookUp(ctx context.Context, in []SearchResult) []SearchResult {
	ctx, cancel := context.WithTimeout(ctx, paperWait)
	defer cancel()
	out := slices.Clone(in)
	asked := map[string]bool{}
	for range 2 {
		want := unknownPapers(out, asked)
		var wg sync.WaitGroup
		var mu sync.Mutex
		ask := func(name string, ids []string, listed bool, find func(context.Context, []string) ([]foundPaper, error)) {
			if len(ids) == 0 || !listed {
				return
			}
			wg.Go(func() {
				found, err := find(ctx, ids)
				if err != nil {
					s.logIn(ctx, fmt.Sprintf("  %-9s lookup failed: %v", name, err))
					return
				}
				mu.Lock()
				defer mu.Unlock()
				for _, f := range found {
					addFound(out, s.paperResult(f, name))
				}
			})
		}
		ask("arxiv", want.arxiv, s.arXivListed(), s.Papers.arXivByID)
		ask("pubmed", want.pmid, s.ncbiListed(), s.Papers.pubMedByID)
		// Apart: one request takes IDs of one kind.
		ask("pmc", want.doi, s.ncbiListed(), s.Papers.pmcIDs)
		ask("pmc", want.pmcid, s.ncbiListed(), s.Papers.pmcIDs)
		wg.Wait()
	}
	return out
}

// paperIDs are the IDs to look up, by the index that knows them.
type paperIDs struct{ arxiv, pmid, doi, pmcid []string }

// unknownPapers are the papers of in known only in part, less the IDs asked,
// which it adds them to.
func unknownPapers(in []SearchResult, asked map[string]bool) (want paperIDs) {
	add := func(to *[]string, kind, id string) {
		if !asked[kind+id] {
			asked[kind+id] = true
			*to = append(*to, id)
		}
	}
	for _, r := range in {
		switch h := r.paper; {
		case h == nil:
		case h.ArXiv != "" && h.abstract == "":
			add(&want.arxiv, "arxiv:", h.ArXiv)
		case h.PMID != "" && h.abstract == "":
			add(&want.pmid, "pmid:", h.PMID)
		case h.DOI != "" && h.PMCID == "" && h.PMID == "":
			add(&want.doi, "doi:", h.DOI)
		case h.PMCID != "" && h.DOI == "" && h.PMID == "":
			add(&want.pmcid, "pmcid:", h.PMCID)
		}
	}
	return want
}

// addFound joins found to the results of the same paper, and adds none: a
// lookup is no search.
func addFound(out []SearchResult, found SearchResult) {
	keys := found.paperKeys()
	for i, r := range out {
		if slices.ContainsFunc(r.paperKeys(), func(k string) bool { return slices.Contains(keys, k) }) {
			out[i] = joinPaper(r, found)
		}
	}
}

// wantsCopy reports a paper Unpaywall can be asked about and was not: one with
// a DOI and no open text the run may go to.
func (s *SearchTools) wantsCopy(r SearchResult) bool {
	return s.Papers.Email != "" && r.paper != nil && r.paper.DOI != "" && !r.paper.sought && !s.openTo(r.paper)
}

// findCopies asks Unpaywall where each paper of out that wants a copy can be
// read.
func (s *SearchTools) findCopies(ctx context.Context, out []SearchResult) {
	ctx, cancel := context.WithTimeout(ctx, paperWait)
	defer cancel()
	var wg sync.WaitGroup
	for i, r := range out {
		if !s.wantsCopy(r) {
			continue
		}
		h := *r.paper
		h.sought = true
		r.paper = &h
		out[i] = r
		wg.Go(func() {
			copies, found, err := s.Papers.openCopies(ctx, r.paper.DOI)
			var he *httpError
			if errors.As(err, &he) && he.Code == 404 {
				return // a DOI it does not index
			}
			if err != nil {
				s.logIn(ctx, fmt.Sprintf("  %-9s failed: %v", "unpaywall", err))
				return
			}
			h := &paperHit{Paper: found.Paper, title: found.title, closed: len(copies) == 0}
			for _, u := range copies {
				if s.listed(u) {
					h.copies = append(h.copies, u)
				}
			}
			out[i] = joinPaper(r, SearchResult{Title: found.title, paper: h})
		})
	}
	wg.Wait()
}

// namedPapers is pages, which a model named, with the papers among them looked
// up and in order of relevance in the places they had. A paper known to be off
// the subject is skipped. The pages have no text to judge yet, and stay.
func (s *SearchTools) namedPapers(ctx context.Context, pages []SearchResult) (kept []SearchResult, skipped []SkippedSource) {
	scope, on := s.paperScope(ctx)
	if !on {
		return pages, nil
	}
	folded := foldAll(judgeable(scope.Terms))
	var at []int
	var papers []ScoredResult
	pages = s.withPapers(ctx, pages, nil)
	s.findCopies(ctx, pages)
	for _, r := range joinPapers(pages) {
		if r.paper != nil {
			p := ScoredResult{SearchResult: r, Score: relevance(folded, r.Title, r.Content)}
			// Unresolved, its title is the model's word.
			if resolved := r.paper.title != ""; resolved && !fits(r, folded) {
				skipped = append(skipped, skippedSource(p))
				continue
			}
			at, papers = append(at, len(kept)), append(papers, p)
		}
		kept = append(kept, r)
	}
	slices.SortStableFunc(papers, s.betterPaper)
	for i, n := range at {
		kept[n] = papers[i].SearchResult
	}
	return kept, skipped
}

// papersAlone is a search whose engine failed and whose papers were found.
func (s *SearchTools) papersAlone(ctx context.Context, query string, engineErr error, candidates []SearchResult, skipped, known []SkippedSource) *SearchResults {
	s.logIn(ctx, fmt.Sprintf("  web search failed: %v · papers only", engineErr))
	fs, sg, us := s.fetchAll(ctx, candidates)
	return &SearchResults{Query: query, Findings: fs, URLsFound: us, Signals: sg, Skipped: skipped, Known: known, EngineErr: engineErr}
}

// readLinkedPaper is ReadLinked for a link to a paper; ok is false for any
// other page.
func (s *SearchTools) readLinkedPaper(ctx context.Context, url string) (f *SearchFinding, sig SourceSignal, ok bool) {
	if _, on := s.paperScope(ctx); !on || !s.listed(url) || checkScrapeTarget(url) != nil {
		return nil, sig, false
	}
	// Not screened: the follow-up chose this very page.
	page := s.withPapers(ctx, []SearchResult{{URL: url, Engine: EngineFollowUp}}, nil)
	r := page[0]
	if r.paper == nil {
		return nil, sig, false
	}
	if s.hasRead(r) {
		return nil, SourceSignal{URL: url, Domain: DomainOf(url), Status: "duplicate"}, true
	}
	s.findCopies(ctx, page)
	found, sig := s.fetchPaper(ctx, page[0])
	if sig.Status == "dropped" {
		return nil, sig, true
	}
	return &found, sig, true
}

// paperCopy is one place a paper's text can be read.
type paperCopy struct {
	url  string
	read func(context.Context) (*ScrapedContent, error)
	// partial is set for a page that cannot hold the text: the publisher's,
	// for a paper with no open copy.
	partial bool
}

// indexed reports a page of one of the indexes, which paperCopies reads by the
// paper's ID.
func indexed(url string) bool {
	at, ok := PaperOf(url)
	return ok && (at.ArXiv != "" || at.PMCID != "" || at.PMID != "")
}

// webCopy is a copy read as any page is. It is named as a model's page is, so
// that it is read with no scraper set.
func (s *SearchTools) webCopy(url string) paperCopy {
	return paperCopy{url: url, read: func(ctx context.Context) (*ScrapedContent, error) {
		return s.bodyAt(ctx, SearchResult{URL: url, Engine: EngineModel})
	}}
}

// paperCopies are the places r's text can be read, the surest first: PMC's
// own XML, arXiv, the copies Unpaywall knows, and last the page the web search
// found, which for a journal's paper is as often its landing page.
func (s *SearchTools) paperCopies(r SearchResult) []paperCopy {
	h := r.paper
	var all []paperCopy
	if h.PMCID != "" {
		all = append(all, paperCopy{url: pmcURL(h.PMCID), read: func(ctx context.Context) (*ScrapedContent, error) { return s.Papers.pmcText(ctx, h.PMCID) }})
	}
	if h.ArXiv != "" {
		all = append(all, s.webCopy(arxivPDF(h.ArXiv)))
	}
	for _, u := range h.copies {
		if !indexed(u) {
			all = append(all, s.webCopy(u))
		}
	}
	if c, ok := s.foundPage(r); ok {
		all = append(all, c)
	}
	seen := map[string]bool{}
	return slices.DeleteFunc(all, func(c paperCopy) bool {
		key := CanonicalURL(c.url)
		drop := seen[key] || !s.listed(c.url)
		seen[key] = true
		return drop
	})
}

// foundPage is the paper's page as the web search found it, when it is worth
// reading: one with no open copy adds nothing to an abstract at hand.
func (s *SearchTools) foundPage(r SearchResult) (paperCopy, bool) {
	h := r.paper
	if h.page == "" || indexed(h.page) || h.closed && h.abstract != "" {
		return paperCopy{}, false
	}
	c := s.webCopy(h.page)
	c.partial = h.closed
	if strings.TrimSpace(r.Body) != "" || r.other != nil {
		c.read = func(ctx context.Context) (*ScrapedContent, error) { return s.body(ctx, r) }
		return c, true
	}
	return c, s.Scraper != nil || r.Engine == EngineModel || r.Engine == EngineFollowUp
}

// hasRead reports whether the run has read the paper r in full.
func (s *SearchTools) hasRead(r SearchResult) bool {
	return s.Skip != nil && slices.ContainsFunc(r.paperKeys(), s.Skip)
}

// pagePaper is page, read at r's address, as the paper it is the page of: a
// publisher's address often names no paper, and the page does. ok is false for
// a page that is no paper's. at is the address its read was announced under.
//
// A page that holds the text is the paper read. One that shows only the
// abstract is resolved as any paper is, unless the run has read the paper or
// its abstract is off the subject.
func (s *SearchTools) pagePaper(ctx context.Context, r SearchResult, page *ScrapedContent, at string) (f SearchFinding, sig SourceSignal, ok bool) {
	scope, on := s.paperScope(ctx)
	if !on {
		return f, sig, false
	}
	p, ok := paperOfPage(page)
	if !ok {
		return f, sig, false
	}
	r.Title = cmp.Or(page.Title, r.Title)
	r.paper = &paperHit{Paper: p}
	one := s.lookUp(ctx, []SearchResult{r})
	have := *page
	have.URL = r.URL
	read := paperRead{short: &have, shortAt: at}
	if PaperCoverage(cmp.Or(page.FinalURL, r.URL), page.Content, page.Reader) == CoverageFullText {
		read = paperRead{full: &have, fullAt: at}
	} else if !s.hasRead(one[0]) && fits(one[0], foldAll(judgeable(scope.Terms))) {
		s.findCopies(ctx, one)
		read = s.readCopies(ctx, s.paperCopies(one[0]), read, r.URL)
	}
	f, sig = s.citePaper(ctx, one[0], read)
	return f, sig, true
}

// paperOn is the paper page is the page of, read at url, and how much of it the
// page holds, nil for none. A page the reader chose is kept as it is: its paper
// is looked up nowhere, and only named, since its address may not.
func (s *SearchTools) paperOn(ctx context.Context, page *ScrapedContent, url string) *Paper {
	if _, on := s.paperScope(ctx); !on {
		return nil
	}
	at := *page
	at.FinalURL = url
	p, ok := paperOfPage(&at)
	if !ok {
		return nil
	}
	p.Coverage = PaperCoverage(url, page.Content, page.Reader)
	return &p
}

// paperRead is what trying a paper's copies came to: the page with its text,
// or the first page that shows only part of it, each with the address its read
// was announced under, and why the last one that failed did.
type paperRead struct {
	full, short     *ScrapedContent
	fullAt, shortAt string
	failed          error
	// own is the failure at the result's own address, not settled yet: the
	// result can still be cited there, for its excerpt.
	own SourceSignal
}

// settleCopy reports a copy that is not the page cited.
func settleCopy(ctx context.Context, url, code string) {
	if onFail, ok := ctx.Value(fetchFailedKey{}).(func(SourceSignal)); ok {
		onFail(SourceSignal{URL: url, Domain: DomainOf(url), Status: "dropped", Code: code})
	}
}

// readCopies tries copies in turn until one gives the paper's text, got being
// what was read before. Each is announced as it begins, and one that is not
// the page returned is settled. home is the result's own address.
func (s *SearchTools) readCopies(ctx context.Context, copies []paperCopy, got paperRead, home string) paperRead {
	for _, c := range copies {
		if onStart, ok := ctx.Value(fetchStartKey{}).(func(string)); ok {
			onStart(c.url)
		}
		page, err := c.read(ctx)
		if err == nil && strings.TrimSpace(page.Content) == "" {
			err = errEmptyScrape
		}
		if err != nil {
			got.failed = err
			if c.url == home {
				got.own = SourceSignal{URL: home, Code: scrapeCode(err)}
			} else {
				settleCopy(ctx, c.url, scrapeCode(err))
			}
			if ctx.Err() != nil {
				return got
			}
			continue
		}
		// A copy: the scrape is shared with other searches.
		read := *page
		read.URL = c.url
		if page.Reader == ReaderPMC || !c.partial && readsAsPaper(page) {
			got.full, got.fullAt = &read, c.url
			break
		}
		if got.short != nil {
			if showsAbstract(got.short.Content) || !showsAbstract(page.Content) {
				settleCopy(ctx, c.url, shownBy(page))
				continue
			}
			settleCopy(ctx, got.shortAt, shownBy(got.short))
		}
		got.short, got.shortAt = &read, c.url
	}
	return got
}

// shownBy is the coverage of a page that does not hold the paper's text.
func shownBy(page *ScrapedContent) string {
	if showsAbstract(page.Content) {
		return CoverageAbstract
	}
	return CoverageInaccessible
}

// fetchPaper reads the paper r at the first copy that gives its text.
func (s *SearchTools) fetchPaper(ctx context.Context, r SearchResult) (SearchFinding, SourceSignal) {
	got := s.readCopies(ctx, s.paperCopies(r), paperRead{}, r.URL)
	if page, at := cmp.Or(got.full, got.short), cmp.Or(got.fullAt, got.shortAt); page != nil && misnamed(r, page) {
		if f, sig, ok := s.pagePaper(ctx, SearchResult{Title: r.Title, URL: r.URL, Content: r.Content, Engine: r.Engine, other: r.other}, page, at); ok {
			return f, sig
		}
	}
	return s.citePaper(ctx, r, got)
}

// misnamed reports that r is known by the DOI in its address alone, which no
// index knows, and that the page there names another: the address carried more
// than the DOI.
func misnamed(r SearchResult, page *ScrapedContent) bool {
	own := (Paper{}).withDOI(page.DOI)
	return r.paper.title == "" && r.paper.DOI != "" && page.URL == r.paper.page && own.paperID() && own.DOI != r.paper.DOI
}

// citePaper is the paper r as got read it. Without its text it is its
// abstract, and is marked degraded as a page known by its snippet is: neither
// was read in full. The signal is under the address the read was announced
// under, which a redirect can make another than the finding's.
func (s *SearchTools) citePaper(ctx context.Context, r SearchResult, got paperRead) (SearchFinding, SourceSignal) {
	h := r.paper
	paper := h.Paper
	out := SearchFinding{Title: cmp.Or(h.title, r.Title), Engine: r.Engine, Paper: &paper}
	status, at := "ok", ""
	use := func(page *ScrapedContent, announced, coverage string) {
		out.Title = cmp.Or(out.Title, page.Title)
		out.URL, out.Content, out.Reader, paper.Coverage = page.URL, page.Content, page.Reader, coverage
		out.PageDates = page.PageDates
		at = announced
	}
	switch {
	case got.full != nil:
		use(got.full, got.fullAt, CoverageFullText)
		out.Links, out.ImageLinks = pageLinks(out.URL, got.full), pageImageLinks(out.URL, got.full)
	case h.abstract != "":
		status, at = "degraded", h.abstractURL
		out.URL, out.Content, paper.Coverage = h.abstractURL, h.abstract, CoverageAbstract
	case got.short != nil && showsAbstract(got.short.Content):
		status = "degraded"
		use(got.short, got.shortAt, CoverageAbstract)
	default:
		status, at = "degraded", r.URL
		out.URL, out.Content, paper.Coverage = r.URL, r.snippet(), CoverageInaccessible
		if strings.TrimSpace(out.Content) == "" {
			status = "dropped"
		}
		if got.short != nil && got.short.URL == r.URL {
			at = got.shortAt
		}
	}
	if got.short != nil && got.shortAt != at {
		settleCopy(ctx, got.shortAt, shownBy(got.short))
	}
	if got.own.URL != "" && got.own.URL != at {
		settleCopy(ctx, got.own.URL, got.own.Code)
	}
	signal := SourceSignal{URL: at, Domain: DomainOf(at), Status: status}
	if status != "ok" {
		signal.Code = got.why(paper.Coverage)
		if got.own.URL == at {
			signal.FetchCode = got.own.Code
		}
	}
	return out, signal
}

// why is the code of a paper not read in full: the copy that failed, or that
// the page read shows nothing of the paper.
func (got paperRead) why(coverage string) string {
	if got.failed != nil {
		return scrapeCode(got.failed)
	}
	if got.short != nil && coverage == CoverageInaccessible {
		return CoverageInaccessible
	}
	return ""
}
