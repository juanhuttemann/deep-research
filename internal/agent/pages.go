package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// URLs the model suggests. With no search engine, or one that
// refused or found nothing on the subject, the model is asked for URLs that
// would answer the query and the program fetches them (tools.SearchTools.Read). The model chooses
// what to read; the evidence is what the page says. A failed search used to be
// an error and nothing else, because the fallback it replaced took the
// model's account of each page as the page: invented findings, counted as
// sources. A page read here is fetched like any search result, and one that
// does not load is dropped.

// searchDetail is a search's results in the form the run takes them.
func searchDetail(query string, res *tools.SearchResults) *ResearchDetail {
	det := &ResearchDetail{
		Findings: make([]Finding, len(res.Findings)),
		Signals:  res.Signals,
		Skipped:  res.Skipped,
		Known:    res.Known,
	}
	for i, f := range res.Findings {
		det.Findings[i] = Finding{Query: query, Title: f.Title, Content: f.Content, URL: f.URL, Confidence: f.Confidence, Reader: f.Reader, SearchEngine: res.Backend, Links: f.Links, ImageLinks: f.ImageLinks, Paper: f.Paper, PageDates: f.WithPaper(f.Paper)}
	}
	if res.EngineErr != nil {
		det.SearchErr, det.SearchStatus = res.EngineErr, tools.SearchStatus(res.EngineErr)
	}
	return det
}

// Usable reports whether det gave the run anything: a page with text, or one
// the run already has.
func (det *ResearchDetail) Usable() bool {
	if det == nil {
		return false
	}
	if len(det.Known) > 0 {
		return true
	}
	for _, s := range det.Signals {
		if s.Status != "dropped" {
			return true
		}
	}
	return false
}

// searchOrNamed runs the configured search and, when it fails or gives
// nothing on the subject, fetches the URLs the model suggests.
func (a *impl) searchOrNamed(ctx context.Context, query string, terms []string) (*ResearchDetail, error) {
	res, err := a.searchTools.Search(ctx, query, terms)
	var det *ResearchDetail
	if err == nil {
		det = searchDetail(query, res)
		if det.Usable() {
			return det, nil
		}
	}
	if ctx.Err() != nil || errors.Is(err, tools.ErrPaidRefused) || errors.Is(err, tools.ErrSearchConfig) || tools.FetchesSpent(ctx) {
		return det, err
	}
	var why string
	if err != nil {
		why = a.searchTools.FailedLabel(err)
		a.logFailures(ctx, err)
	} else {
		why = fmt.Sprintf("%-9s nothing on the subject", res.Engine)
	}
	a.searchTools.LogIn(ctx, "  "+why+" · model suggesting URLs to fetch"+a.ownModel(withPhase(ctx, PhaseSearch)))
	named := a.readNamed(ctx, query, a.searchTools.Domains)
	if named == nil {
		return det, err
	}
	// A page read here was announced as it began, so it is returned however
	// it went, for the run to settle; the search's own failure travels with
	// it, for the run to count when no page loaded (see SearchErr).
	named.SearchErr, named.SearchStatus = err, tools.SearchStatus(err)
	if det != nil {
		named.SearchEmpty = len(det.Findings) == 0
		named.Findings = append(det.Findings, named.Findings...)
		named.Signals = append(det.Signals, named.Signals...)
		named.Skipped = append(det.Skipped, named.Skipped...)
		named.Known = append(det.Known, named.Known...)
	}
	return named, nil
}

// logFailures says why each engine of a search with fallbacks failed, before
// URLs the model suggests stand in for it: once one loads, the search's own
// error is shown nowhere else. What an engine rests for is said once, also when
// planning's search met it: its own line there was a passing status.
func (a *impl) logFailures(ctx context.Context, err error) {
	for _, f := range tools.EngineFailures(err) {
		if f.Tell() {
			a.searchTools.LogIn(ctx, fmt.Sprintf("  %s failed: %v", f.Engine, f.Err))
		}
	}
}

// readNamed asks the model for pages that answer query and reads them, nil
// when it named none that could be read. Only what loads is kept: whatever
// the model said about a page is not evidence.
func (a *impl) readNamed(ctx context.Context, query string, domains []string) *ResearchDetail {
	ctx = withPhase(ctx, PhaseSearch)
	out, err := a.search(ctx, a.suggestPrompt(queryTask(query), domains))
	if err != nil {
		a.searchTools.LogIn(ctx, "  the model suggested no URLs: "+err.Error())
		return nil
	}
	named := parseSearchResults(out, query)
	a.noteSuggested(named)
	res := a.searchTools.Read(ctx, query, namedResults(named))
	if len(res.Findings)+len(res.Known) == 0 {
		return nil
	}
	return searchDetail(query, res)
}

// namedResults are the model's findings as URLs to fetch: their URLs and
// titles, never their text.
func namedResults(findings []Finding) []tools.SearchResult {
	out := make([]tools.SearchResult, len(findings))
	for i, f := range findings {
		out[i] = tools.SearchResult{Title: f.Title, URL: f.URL}
	}
	return out
}

// recall is research with web search off: the model suggests URLs
// and, with a reader, each is read. One that loads is a source like any
// search's. One that does not is kept as the model described it, unverified,
// as every finding was before pages were read, so that a run with no network
// beyond the model still answers; only a page its server says does not exist
// is dropped, since the model misremembered or invented it.
func (a *impl) recall(ctx context.Context, query string) (*ResearchDetail, error) {
	ctx = withPhase(ctx, PhaseSearch)
	a.log("  llm agent searching" + a.ownModel(ctx) + " · " + a.phaseEffort(ctx, a.effort.Search))
	out, err := a.search(ctx, a.suggestPrompt(queryTask(query), nil))
	if err != nil {
		return nil, err
	}
	findings := parseSearchResults(out, query)
	a.noteSuggested(findings)
	if a.reader == nil {
		return unverified(findings), nil
	}
	det := recalled(findings, a.reader.Read(ctx, query, namedResults(findings)))
	a.noteRefused(det.Signals)
	return det, nil
}

// unverified is the model's findings with nothing read: every source is the
// model's word.
func unverified(findings []Finding) *ResearchDetail {
	signals := make([]SourceSignal, len(findings))
	for i, f := range findings {
		// Nothing was fetched here: the model supplied both the finding and
		// its URL. Claiming "ok" made the UI render "✓ domain 200 OK" for a
		// page that was never requested, and might not exist.
		signals[i] = SourceSignal{URL: f.URL, Domain: tools.DomainOf(f.URL), Status: "unverified"}
	}
	return &ResearchDetail{Findings: findings, Signals: signals}
}

// recalled puts what reading the model's pages found onto its findings, in
// the model's order.
func recalled(findings []Finding, res *tools.SearchResults) *ResearchDetail {
	read := make(map[string]int, len(res.Findings))
	for i, f := range res.Findings {
		read[tools.CanonicalURL(f.URL)] = i
	}
	known := make(map[string]bool, len(res.Known))
	for _, k := range res.Known {
		known[tools.CanonicalURL(k.URL)] = true
	}
	det := &ResearchDetail{Known: res.Known}
	for _, f := range findings {
		key := tools.CanonicalURL(f.URL)
		if known[key] {
			continue
		}
		sig := SourceSignal{URL: f.URL, Domain: tools.DomainOf(f.URL), Status: "unverified"}
		if i, ok := read[key]; ok {
			page := res.Findings[i]
			switch s := res.Signals[i]; {
			case s.Status == "ok":
				f.Title, f.Content, f.Reader, sig = page.Title, page.Content, page.Reader, s
				f.PageDates = page.WithPaper(page.Paper)
			case tools.PageGone(s):
				f.Content, sig = "", s
			default:
				sig.Code = s.Code
			}
		}
		det.Findings = append(det.Findings, f)
		det.Signals = append(det.Signals, sig)
	}
	return det
}

// maxAvoided bounds the URLs a suggestion prompt lists as already tried.
const maxAvoided = 40

// queryTask gives the model query to name pages for, fenced: a follow-up's
// query is written from pages, in their own terms.
func queryTask(query string) string { return "Name pages for this search query: " + Untrusted(query) }

// suggestPrompt is task as the model is asked for URLs: confined to the
// source list, and told which pages the run already has. Asked for each
// sub-topic alone, the model suggested the same best-known paper and
// nothing else for every one, and every topic after the first added no
// evidence. A page named again is not the fault: it is not fetched again,
// takes no slot of the topic's budget, and adds the topic's query to the
// page, so its excerpt covers this topic too. So the model may name a known
// page again when it is the best one for this topic, and is asked for pages
// not on the list beside it; another page of the same site is a new page.
func (a *impl) suggestPrompt(task string, domains []string) string {
	prompt := task
	if len(domains) > 0 {
		prompt += "\n\nName pages on these sites only: " + strings.Join(domains, ", ")
	}
	a.suggestedMu.Lock()
	tried := a.suggested[max(len(a.suggested)-maxAvoided, 0):]
	refused := slices.Clone(a.refusedSites)
	a.suggestedMu.Unlock()
	if len(refused) > 0 {
		// One run asked a publisher behind a bot check for four pages, each
		// refused the same way; the site, not the page, was the problem.
		prompt += "\n\nThese sites refused automated reading of pages this research named: " + strings.Join(refused, ", ") +
			". Prefer pages on other sites: an open copy of the same work, or a reliable page reporting it."
	}
	if len(tried) > 0 {
		prompt += "\n\nThe research already has or has tried these pages:\n" + Untrusted("- "+strings.Join(tried, "\n- ")) +
			"\nName one of them again only if it is among the best pages for this query; it is not fetched again. " +
			"Most of what you name must be pages not in this list, which add evidence for this query: " +
			"other pages on the same sites count."
	}
	return prompt
}

// noteSuggested records the URLs the model suggested, once each, for later
// suggestions to know. They are recorded however their fetch goes: a URL
// that failed would fail again.
func (a *impl) noteSuggested(findings []Finding) {
	a.suggestedMu.Lock()
	defer a.suggestedMu.Unlock()
	for _, f := range findings {
		if slices.ContainsFunc(a.suggested, func(u string) bool { return tools.CanonicalURL(u) == tools.CanonicalURL(f.URL) }) {
			continue
		}
		a.suggested = append(a.suggested, f.URL)
	}
}

// noteRefused records the sites of the signals whose site turned the
// reader away, once each.
func (a *impl) noteRefused(signals []SourceSignal) {
	a.suggestedMu.Lock()
	defer a.suggestedMu.Unlock()
	for _, sig := range signals {
		if tools.Refused(sig) && sig.Domain != "" && !slices.Contains(a.refusedSites, sig.Domain) {
			a.refusedSites = append(a.refusedSites, sig.Domain)
		}
	}
}

// NoteSignals tells the assistant how pages it did not fetch itself went,
// a resumed run's recorded searches: a site they found refusing is
// avoided by later suggestions as if this process had been refused.
func (a *impl) NoteSignals(signals []SourceSignal) { a.noteRefused(signals) }

// ReplaceUnread asks the model, in one call, for pages that carry the
// evidence of the unread ones and can be read, and reads them. Only pages
// that load are evidence: the unread pages are already kept on the model's
// word. One that fails is returned as dropped, for the run to say how its
// read ended: discarded, two refusals by one site left no trace. A suggestion
// on a site that refused is still fetched: a publisher that walls an
// article can serve its abstract, so the site is a hint to the model, never
// a filter.
func (a *impl) ReplaceUnread(ctx context.Context, query string, unread []SourceSignal) (*ResearchDetail, error) {
	reader := cmp.Or(a.reader, a.searchTools)
	if reader == nil || len(unread) == 0 {
		return nil, nil
	}
	ctx = withPhase(ctx, PhaseSearch)
	a.noteRefused(unread)
	a.log("  llm agent replacing " + strconv.Itoa(len(unread)) + " unread pages" + a.ownModel(ctx) + " · " + a.phaseEffort(ctx, a.effort.Search))
	out, err := a.search(ctx, a.suggestPrompt(replacePrompt(query, unread), reader.Domains))
	if err != nil {
		return nil, err
	}
	named := parseSearchResults(out, query)
	a.noteSuggested(named)
	if len(named) == 0 {
		return nil, nil
	}
	return searchDetail(query, reader.Read(ctx, query, namedResults(named))), nil
}

// replacePrompt is query with the pages that could not be read, and why.
func replacePrompt(query string, unread []SourceSignal) string {
	var sb strings.Builder
	sb.WriteString(queryTask(query))
	sb.WriteString("\n\nThese pages you named for this query could not be read:")
	for _, s := range unread {
		fmt.Fprintf(&sb, "\n- %s (%s)", Untrusted(s.URL), s.Code)
	}
	sb.WriteString("\nName other pages that carry the same evidence and can be read without a login or a bot check: " +
		"an open copy of the same work (PubMed Central, Europe PMC, arXiv, the authors' or institution's page), " +
		"or a reliable article that reports it. Do not name these pages again.")
	return sb.String()
}

// Revisit reads url again for the run (see Revisiter). It goes through the
// search tools, which hold it to the run's domain list, or with search
// off the reader. It is no model's suggestion, so it is not noted as one:
// later suggestions are not told the run has it unless the run reads it.
func (a *impl) Revisit(ctx context.Context, question, url string) (*ResearchDetail, error) {
	t := a.urlReader()
	if t == nil {
		return nil, ErrNoReader
	}
	f, sig := t.Revisit(ctx, url)
	return readDetail(question, f, sig), nil
}

// ReadPage reads a page the run's pages link to (see PageReader), through
// the same tools as Revisit.
func (a *impl) ReadPage(ctx context.Context, focus, url string) (*ResearchDetail, error) {
	t := a.urlReader()
	if t == nil {
		return nil, ErrNoReader
	}
	f, sig := t.ReadLinked(ctx, url)
	return readDetail(focus, f, sig), nil
}

// urlReader is what reads a page named by its URL: the search tools, or with
// search off the reader.
func (a *impl) urlReader() *tools.SearchTools {
	if a.searchTools != nil {
		return a.searchTools
	}
	return a.reader
}

// readDetail is one read's outcome in the form the run takes it.
func readDetail(query string, f *tools.SearchFinding, sig SourceSignal) *ResearchDetail {
	det := &ResearchDetail{Signals: []SourceSignal{sig}}
	if f != nil {
		det.Findings = []Finding{{Query: query, Title: cmp.Or(f.Title, f.URL), Content: f.Content, URL: f.URL, Reader: f.Reader, Links: f.Links, ImageLinks: f.ImageLinks, Paper: f.Paper, PageDates: f.WithPaper(f.Paper)}}
	}
	return det
}
