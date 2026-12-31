package ui

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"golang.org/x/text/unicode/norm"
)

// Meta is the structured trace written to the .json sidecar: full citations,
// per-sub-agent research notes, and the full event timeline.
type Meta struct {
	Images   *agent.ImageSelection `json:"images,omitempty"`
	Version  string                `json:"version"`
	Question string                `json:"question"`
	// Title is the report's short headline, "" when the run has none.
	Title     string    `json:"title,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	Depth     string    `json:"depth"`
	Model     string    `json:"model,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	ServedBy  []string  `json:"served_by,omitempty"`
	Harness   string    `json:"harness,omitempty"`
	// Domains are the sites the run was confined to (--domains).
	Domains    []string `json:"domains,omitempty"`
	Confidence string   `json:"confidence"`
	Tokens     int      `json:"tokens"`
	// CostUSD is the run's estimated cost in US dollars, its paid searches
	// included, absent when nothing it used has a known price. SearchCostUSD
	// is the paid searches' and page reads' part. web's readSpend reads them
	// where they are, right after the tokens.
	CostUSD          float64 `json:"cost_usd,omitempty"`
	SearchCostUSD    float64 `json:"search_cost_usd,omitempty"`
	Sources          int     `json:"sources"`
	ExecutiveSummary string  `json:"executive_summary"`
	Report           string  `json:"report"`
	// ReportSpec is the shape the report was asked for, absent for the
	// standard one.
	ReportSpec ReportSpec `json:"report_spec,omitzero"`
	// Clarifications are the reading the reader gave before the plan: what
	// the research and the report answered.
	Clarifications []Clarification `json:"clarifications,omitempty"`
	// Error is set when a late phase failed and the report is incomplete.
	Error string `json:"error,omitempty"`
	// Instant marks a report answered in one call from the search, with no
	// analysis or fact-check (instant mode).
	Instant bool `json:"instant,omitempty"`
	// PDFPages is how many pages the run's .pdf has; absent from runs saved
	// before it was kept. ReportCutOff marks a report the provider cut off
	// at its output limit: why one is shorter than its ReportSpec.Pages.
	PDFPages     int  `json:"pdf_pages,omitempty"`
	ReportCutOff bool `json:"report_cut_off,omitempty"`
	// ReshapedFrom is the run whose findings this report was written from
	// again (Reshape), nil for a run that did its own research.
	ReshapedFrom *ReshapeSource `json:"reshaped_from,omitempty"`
	// Replay says whether the run is a replay of a trace, or a reshape of
	// one. Nil is a run saved before the .json said either.
	Replay *bool `json:"replay,omitempty"`
	// Topics is the analyzer's per-topic evidence with its own confidence.
	Topics []agent.Topic `json:"topics,omitempty"`
	// Analysis is the whole analysis: the decision, its claims and conflicts,
	// the gaps and follow-ups. The Markdown report shows only what its body
	// does not already carry.
	Analysis *agent.Analysis `json:"analysis,omitempty"`
	// FactCheck is the verification pass's verdicts, so a consumer can see
	// which claims were checked rather than inferring it from the prose.
	FactCheck *agent.FactCheckResult `json:"fact_check,omitempty"`
	Citations []MetaCitation         `json:"citations"`
	// SourceClusters are the distinct sites or owners each claim and each
	// approved statement rests on; absent for a run with no claims and for
	// runs from before it was kept.
	SourceClusters *SourceClusters `json:"source_clusters,omitempty"`
	// EvidenceStrength rates the evidence behind each claim and approved
	// statement by a fixed rubric; absent as SourceClusters is.
	EvidenceStrength *EvidenceStrength `json:"evidence_strength,omitempty"`
	// Table is the checked claims as rows and columns, for a run in the table
	// format: what drsh export --csv writes.
	Table *ReportTable `json:"table,omitempty"`
	// CitationRepairs are the markers and links taken out of the report for
	// citing none of the run's sources.
	CitationRepairs []agent.CitationRepair `json:"citation_repairs,omitempty"`
	// Staleness are the conflicts whose sides were published far apart.
	Staleness []StaleConflict `json:"staleness,omitempty"`
	// Pages are the stored texts of the pages the run fetched, keyed by the
	// citation URL: the text each fact-check quote was located in. Without
	// them a quote could be read but never checked against its page. A page
	// is at most tools.ContentLimit (40000 bytes) of scraped text, and a run
	// at most 50 sources (maxRunSources), so this stays under about 2 MB.
	Pages map[string]string `json:"pages,omitempty"`
	// Passages are the fact-check's quotes, one per piece of evidence.
	Passages []MetaPassage `json:"passages,omitempty"`
	Notes    []MetaNote    `json:"sub_agent_notes"`
	// Revisits are how the pages the reader chose to revisit went, in the
	// order chosen; absent for a run that chose none.
	Revisits []RevisitOutcome `json:"revisits,omitempty"`
	// ConflictRound is what the search for the contradicted and disputed
	// claims' settlement did, or why it was skipped; absent for a run with no
	// such claims, or with the round off.
	ConflictRound *ConflictRound `json:"conflict_round,omitempty"`
	// Stages are what each stage of the run took and cost (agent.StageStats),
	// in the order it ran them; absent from older runs.
	Stages   []agent.StageStats `json:"stages,omitempty"`
	Timeline []TimelineEntry    `json:"timeline"`
}

// MetaCitation is one cited source with its verification status.
type MetaCitation struct {
	Query      string `json:"query"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Confidence string `json:"confidence"`
	Status     string `json:"status"`
	Domain     string `json:"domain"`
	// Cited reports whether the report body actually references this source.
	// Retrieving a page and citing it are different claims: a run can gather
	// twenty sources and build its answer on three.
	Cited bool `json:"cited"`
	// Reader names what produced the page's saved text (tools' Reader
	// names), absent for a snippet and for runs from before it was kept.
	Reader string `json:"reader,omitempty"`
	// SearchEngine is the search engine that found it (agent.Finding), absent
	// for a run with no search_fallback.
	SearchEngine string `json:"search_engine,omitempty"`
	// Paper is set for an academic paper: its identifiers, and how much of it
	// the run read.
	Paper *agent.Paper `json:"paper,omitempty"`
	// PageDates are when the source says it was published and last modified,
	// absent when neither is known.
	agent.PageDates
}

// MetaPassage is one quote the fact-check gave as evidence, resolved to the
// page it names the way governance resolves it ("#3" is the third finding,
// and URLs match by tools.CanonicalURL), so a reader of the sidecar does not
// reimplement either. Located is locate's answer, the same check that let the
// verdict stand or not; whether the quote supports the claim is the claim's
// status, not this.
type MetaPassage struct {
	// Verdict indexes fact_check.verdicts: a claim with two verdicts keeps
	// each one's quotes apart.
	Verdict int `json:"verdict"`
	// Page keys Pages; empty when the run fetched no page the source names.
	Page    string `json:"page,omitempty"`
	Quote   string `json:"quote"`
	Located bool   `json:"located"`
}

// MetaNote records a sub-agent's final state and last status line.
type MetaNote struct {
	SubID   string `json:"sub_id"`
	SubName string `json:"sub_name"`
	State   string `json:"state"`
	// Sources is how many sources this branch contributed to the run. A branch
	// can finish having contributed none — its results were all off-topic, or
	// all pages another branch had already claimed — and without this the
	// trace shows only that it finished, exactly like one that did the work.
	Sources  int    `json:"sources"`
	Progress int    `json:"progress"`
	Line     string `json:"last_line"`
}

// TimelineEntry is one rendered event in the run timeline.
type TimelineEntry struct {
	Type   string    `json:"type"`
	Phase  string    `json:"phase,omitempty"`
	Detail string    `json:"detail,omitempty"`
	Time   time.Time `json:"time"`
	Query  string    `json:"query,omitempty"`
	Terms  []string  `json:"terms,omitempty"`
	URL    string    `json:"url,omitempty"`
	SubID  string    `json:"sub_id,omitempty"`
	Line   string    `json:"line,omitempty"`
	// Status and Code are a Verify event's: how a page's read went, and why
	// it failed. Absent from runs saved before they were kept, whose Line
	// says as much as is known (ReadOutcomes).
	Status string `json:"status,omitempty"`
	Code   string `json:"code,omitempty"`
	// Fetch is how the read went (ok, degraded, unverified) where Status says
	// what became of the page instead: offtopic, or unused.
	Fetch string `json:"fetch,omitempty"`
	// FetchCode is why the read of URL itself failed, on the row of a paper
	// cited there by less than its text: Code can be another copy's.
	FetchCode string `json:"fetch_code,omitempty"`
	// Part and Call are a Call event's, which is nothing without them.
	Part string           `json:"part,omitempty"`
	Call *agent.CallState `json:"call,omitempty"`
}

func timelineEntry(e Event) TimelineEntry {
	t := TimelineEntry{
		Type: string(e.Type), Phase: e.Phase, Detail: e.Detail, Time: e.Time,
		Query: e.Query, Terms: e.Terms, URL: e.URL, SubID: e.SubID, Line: e.Line,
		Part: e.Part, Call: e.Call,
	}
	if e.Type == Verify {
		t.Status, t.Code, t.Fetch, t.FetchCode = e.Status, e.Code, e.Fetch, e.FetchCode
	}
	return t
}

// ReportTitle is what heads a report: the planner's headline with the
// question under it, or the question alone for a run with no headline
// (instant runs, older runs) or one that only repeats it. A long question
// made a heading of four lines; it is still printed whole, smaller.
func ReportTitle(title, question string) (head, sub string) {
	q, t := OneLine(question), OneLine(title)
	if t == "" || strings.EqualFold(t, q) {
		return q, ""
	}
	return t, q
}

// writeTitle writes a report's heading and, under it, the question as an
// emphasized paragraph of its own, which the PDF draws smaller
// (pdfSubtitle). Both are escaped: a model's headline or a question with
// "*" or "_" in it would otherwise change the Markdown around it.
func writeTitle(sb *strings.Builder, title, question string) {
	sb.WriteString(TitleMarkdown(title, question))
}

// TitleMarkdown is a report's heading as Markdown, the question under the
// title when there is one: what a reopened report (/resume) prints, the
// same as its files.
func TitleMarkdown(title, question string) string {
	head, sub := ReportTitle(title, question)
	out := "# " + escapeInline(head) + "\n\n"
	if sub != "" {
		out += "*" + escapeInline(sub) + "*\n\n"
	}
	return out
}

// mdEscaper escapes what would start inline Markdown in a line of text.
var mdEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`)

func escapeInline(s string) string { return mdEscaper.Replace(s) }

// ConfidenceMarkdown is the run's confidence as the report's files give it,
// "" for none. original says it stands over a saved edit, which no
// fact-check read, as the revision's file says.
func ConfidenceMarkdown(confidence string, original bool) string {
	if confidence == "" {
		return ""
	}
	label := "Confidence"
	if original {
		label += " (original)"
	}
	return "**" + label + ":** " + escapeInline(confidence) + "\n\n"
}

// WithConfidence puts the confidence line under body's title, where the
// report's files have it, or first when body has no title.
func WithConfidence(body, confidence string) string {
	line := ConfidenceMarkdown(confidence, false)
	if line == "" {
		return body
	}
	if first, rest, ok := strings.Cut(body, "\n"); ok && strings.HasPrefix(first, "# ") {
		return first + "\n\n" + line + strings.TrimLeft(rest, "\n")
	}
	return line + body
}

// MarkdownReport renders a self-contained Markdown document from a result,
// including an executive summary, the report body and a numbered citations
// list deduplicated by URL.
func MarkdownReport(res *agent.ResearchResult) string {
	body := condStr(res.Summary, "report")
	return markdownOf(&Meta{
		Images: res.Images, Title: res.Title, Question: res.Question, Confidence: condStr(res.Summary, "confidence"),
		Domains: res.Domains, Clarifications: res.Clarifications,
		ExecutiveSummary: condStr(res.Summary, "executive"), Report: body,
		Analysis: res.Analysis, Citations: citations(res, body),
		Model: res.Model, Provider: res.Provider, Harness: res.Harness, ServedBy: res.ServedBy,
	}, onlySearchSnippets(res.Findings))
}

// MetaMarkdown is a saved run's MarkdownReport, made from its .json: the .md
// beside that can be another run's, written over it.
func MetaMarkdown(m *Meta) string {
	read := slices.ContainsFunc(m.Citations, func(c MetaCitation) bool { return c.Status != "degraded" })
	return markdownOf(m, len(m.Citations) > 0 && !read)
}

// markdownOf is MarkdownReport of a run's .json. snippets is set when no page
// was read in full.
func markdownOf(m *Meta, snippets bool) string {
	var sb strings.Builder
	writeTitle(&sb, m.Title, m.Question)
	fmt.Fprintf(&sb, "**Confidence:** %s\n\n", m.Confidence)
	if snippets {
		what := "search snippets only; full page context was not read"
		switch n := abstractsIn(m.Citations); {
		case n > 0 && n == len(m.Citations):
			what = "paper abstracts only; no paper was read in full"
		case n > 0:
			what = "search snippets and paper abstracts only; full page context was not read"
		}
		fmt.Fprintf(&sb, "**Evidence:** %s.\n\n", what)
	}

	// A report from a few chosen sites reads differently from one off the
	// open web, and nothing else in it says which it is.
	if len(m.Domains) > 0 {
		fmt.Fprintf(&sb, "**Sources limited to:** %s\n\n", strings.Join(m.Domains, ", "))
	}
	sb.WriteString(ReadingMarkdown(m.Clarifications))
	if body := summaryBody(m.Question, &agent.Summary{Executive: m.ExecutiveSummary, Report: m.Report}); body != "" {
		sb.WriteString(WithReportImages(body, m.Images))
		sb.WriteString("\n\n")
	}

	// The report ends with what the fact-check made of its claims, in one
	// line and the claims the sources contradict, and with what it cites: a
	// reader handed the file alone could not tell whether any claim failed.
	// The rest of the pipeline's working (each verdict and its reason, the
	// searches the analysis would run next, the sources fetched but not
	// cited) read as the program talking to itself, and took more pages than
	// the answer: it is the audit's, in the .json, the serve page's Audit and drsh audit.
	writeFactCheck(&sb, m.Analysis, false)
	writeCitations(&sb, citedOnly(m.Citations))
	sb.WriteString("\n")
	if m.Model != "" {
		fmt.Fprintf(&sb, "**Model:** %s", agent.ModelLine(m.Model, m.Provider, m.Harness))
		if len(m.ServedBy) > 0 && !slices.Equal(m.ServedBy, []string{m.Model}) {
			fmt.Fprintf(&sb, " (served by %s)", strings.Join(m.ServedBy, ", "))
		}
		sb.WriteString("\n\n")
	}
	return sb.String()
}

func onlySearchSnippets(findings []agent.Finding) bool {
	if len(findings) == 0 {
		return false
	}
	for _, f := range findings {
		if f.Status != "degraded" {
			return false
		}
	}
	return true
}

// citedOnly are the sources the report body cites. A report that embeds no
// links at all gives nothing to split on, so then every source is listed
// rather than claiming the report cited none of them.
func citedOnly(cits []MetaCitation) []MetaCitation {
	cited, _ := splitCited(cits)
	if len(cited) == 0 {
		return cits
	}
	return cited
}

// citations is the deduplicated, URL-ordered citation list for a result, with
// each entry marked according to whether the report body references it.
//
// A page found under two addresses that differ only as CanonicalURL ignores,
// http and https say, is one entry under the first, cited when the body links
// any of them.
//
// A saved run's sources (SavedSources) are listed as they were saved.
//
// A finding without a URL is listed under its title: it is counted as a
// source, and leaving it out made "sources 5" arrive with a list of two.
func citations(res *agent.ResearchResult, body string) []MetaCitation {
	seen := map[string]bool{}
	saved := savedPages(res.Findings)
	var cits []MetaCitation
	for _, f := range res.Findings {
		key := f.URL
		if !res.SavedSources {
			key = cmp.Or(tools.CanonicalURL(f.URL), f.URL)
		}
		if key == "" {
			key = "title:" + f.Title
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		c := MetaCitation{
			Query: f.Query, Title: f.Title, URL: f.URL,
			Confidence: f.Confidence, Status: citationStatus(f), Domain: tools.DomainOf(f.URL),
			SearchEngine: f.SearchEngine, Paper: f.Paper, PageDates: f.PageDates,
		}
		// The status and reader are those of the text saved for the page,
		// which pages holds: a page found twice could pair one finding's
		// status with another's text.
		s, ok := saved[f.URL]
		if res.SavedSources {
			s, ok = f, fetched(f)
		}
		if ok {
			c.Status, c.Reader, c.Paper, c.PageDates = citationStatus(s), s.Reader, cmp.Or(s.Paper, c.Paper), s.PageDates
		}
		cits = append(cits, c)
	}
	markCited(cits, body)
	sort.Slice(cits, func(i, j int) bool { return cits[i].URL < cits[j].URL })
	return cits
}

// markCited marks the citations body links, each link's by its whole
// address: a link to "/guide/limits" does not cite "/guide". The page's
// http and https addresses are one citation, except in a run saved while
// they were two sources: there a link cites the entry that has its address.
func markCited(cits []MetaCitation, body string) {
	byPage := map[string][]int{}
	for i := range cits {
		cits[i].Cited = false
		if c := tools.CanonicalURL(cits[i].URL); c != "" {
			byPage[c] = append(byPage[c], i)
		}
	}
	for _, link := range linkTargets(body) {
		if entries := byPage[tools.CanonicalURL(link)]; len(entries) > 0 {
			cits[linkedEntry(cits, entries, link)].Cited = true
		}
	}
}

// linkedEntry is which of a page's entries link cites: the one with its
// address, else with its scheme, else the first.
func linkedEntry(cits []MetaCitation, entries []int, link string) int {
	for _, same := range []func(url string) bool{
		func(url string) bool { return url == link },
		func(url string) bool { return schemeOf(url) == schemeOf(link) },
	} {
		if n := slices.IndexFunc(entries, func(i int) bool { return same(cits[i].URL) }); n >= 0 {
			return entries[n]
		}
	}
	return entries[0]
}

// schemeOf is url's scheme, in lower case.
func schemeOf(url string) string {
	scheme, _, _ := strings.Cut(url, "://")
	return strings.ToLower(scheme)
}

// linkTargets are the addresses body links, bare ones included.
func linkTargets(body string) []string {
	src := []byte(body)
	var out []string
	_ = ast.Walk(markdownParser.Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			out = append(out, linkDestination(n))
		case *ast.AutoLink:
			out = append(out, string(n.URL(src)))
		}
		return ast.WalkContinue, nil
	})
	return out
}

func splitCited(in []MetaCitation) (cited, retrieved []MetaCitation) {
	for _, c := range in {
		if c.Cited {
			cited = append(cited, c)
		} else {
			retrieved = append(retrieved, c)
		}
	}
	return cited, retrieved
}

// writeCitations lists the cited sources one line each: the title linked
// to the page, its site, and how it was read when not in full. A title
// followed by its whole URL ran to three lines a source, and nine sources
// took a page and a half after an answer of half a page. The PDF prints
// this list smaller and without the URLs (pdfRefs); the .md keeps them in
// the links.
// Social titles sometimes contain an entire post. Keep the full title in
// metadata, but do not let one reference consume a page of the document.
func shortCitationTitle(title string) string {
	title = OneLine(title)
	runes := []rune(title)
	if len(runes) <= 140 {
		return title
	}
	short := string(runes[:137])
	if i := strings.LastIndex(short, " "); i > len(short)/2 {
		short = short[:i]
	}
	return strings.TrimSpace(short) + "…"
}

func writeCitations(sb *strings.Builder, cits []MetaCitation) {
	if len(cits) == 0 {
		return
	}
	fmt.Fprintf(sb, "## %s (%d)\n\n", citationsHeading, len(cits))
	for i, c := range cits {
		meta := strings.TrimPrefix(c.Domain, "www.")
		if note := cmp.Or(coverageWords(coverageOf(c.Paper)), sourceNote(c.Status)); note != "" {
			meta = strings.TrimPrefix(meta+" · "+note, " · ")
		}
		title := shortCitationTitle(c.Title)
		switch {
		case c.URL == "":
			fmt.Fprintf(sb, "%d. %s — %s\n", i+1, citeLabel.Replace(cmp.Or(title, "untitled")), strings.TrimPrefix(meta+" · no URL", " · "))
			continue
		case title == "":
			title = cmp.Or(strings.TrimPrefix(c.Domain, "www."), c.URL)
		}
		if meta != "" {
			meta = " — " + meta
		}
		fmt.Fprintf(sb, "%d. [%s](%s)%s\n", i+1, citeLabel.Replace(title), citeTarget.Replace(c.URL), meta)
	}
	sb.WriteString("\n")
}

// citationsHeading heads the report's source list; the PDF finds the list
// by it (pdfRefs).
const citationsHeading = "Citations"

// citeLabel and citeTarget make a page's title and URL, which the page
// chose, safe inside a Markdown link. Unescaped, a title holding
// "](https://elsewhere)" closed the label and set the link's target, and the
// exported .md and .pdf linked the real source's name to another site; a URL
// with a space or a parenthesis cut the link short.
var (
	citeLabel  = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, "\n", " ", "\r", " ")
	citeTarget = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\n", "", "\r", "")
)

// sourceNote says how a listed source was obtained, in the words the page's
// audit uses. A page read in full, the usual case, gets none: "— ok" after
// nearly every URL told the reader nothing, and its rare exceptions were
// lost among them.
func sourceNote(status string) string {
	switch status {
	case "ok":
		return ""
	case "degraded":
		return "snippet only"
	case "unverified":
		return "never fetched"
	}
	return status
}

// WriteMarkdown writes the Markdown report and returns the path written.
// writeAtomic replaces path with data whole or not at all: written to a
// file beside it and renamed over it. Written in place, the same question
// asked again truncated the earlier run's file before the new one was
// written, and a write that failed (a full disk, a kill) left neither; a
// reader of the JSON (the page, ask) could read it half written.
//
// The file keeps the mode the write in place gave it: the earlier file's,
// or for a new one 0644 less the umask, which the open applies. The mode is
// set when the file beside it is created, before any of the report is in
// it: created 0644 and narrowed after the write, a report kept 0600 was
// readable by all while it was written, and left so by a crash.
func writeAtomic(path string, data []byte) error {
	perm := os.FileMode(0o644)
	st, statErr := os.Stat(path)
	if statErr == nil {
		perm = st.Mode().Perm()
	}
	name := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.%d.tmp", filepath.Base(path), rand.Int64()))
	tmp, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if stagedHook != nil {
		stagedHook(name)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	// The umask may have made it narrower than the file it replaces; never
	// wider.
	if err == nil && statErr == nil {
		err = os.Chmod(name, perm)
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// writeAtomicInRoot writes data atomically to name inside root so exports for
// a serve-resumed run always land in the directory inode serve serves from.
func writeAtomicInRoot(root *os.Root, name string, data []byte) error {
	perm := os.FileMode(0o644)
	st, statErr := root.Stat(name)
	if statErr == nil {
		perm = st.Mode().Perm()
	}
	// Beside the file, in its own folder: a run's files are named
	// "<stem>/<stem>.json", and ".<stem>/…" is no folder at all.
	tmpName := filepath.Join(filepath.Dir(name), fmt.Sprintf(".%s.%d.tmp", filepath.Base(name), rand.Int64()))
	tmp, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && statErr == nil {
		err = root.Chmod(tmpName, perm)
	}
	if err == nil {
		err = root.Rename(tmpName, name)
	}
	if err != nil {
		_ = root.Remove(tmpName)
	}
	return err
}

// stagedHook, set only by tests, sees the file beside the report once the
// report is written into it, before it is renamed over the report.
var stagedHook func(name string)

// ReadingMarkdown is the reader's answers to the clarifying questions, each
// under the question it answered, "" when none were given. A report written
// for one reading of its question read as the answer to the question.
func ReadingMarkdown(cs []Clarification) string {
	if len(cs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("**Read as:**\n\n")
	for _, c := range cs {
		fmt.Fprintf(&sb, "- %s **%s**\n", cmp.Or(c.Question, "Asked of the plan:"), c.Answer)
	}
	return sb.String() + "\n"
}

// WithReading is body with the reading under its title, a leading "# "
// line, or ahead of it when it has none: the terminal prints the report's
// body, which the Markdown artifact's header does not head.
func WithReading(body string, cs []Clarification) string {
	reading := ReadingMarkdown(cs)
	if reading == "" {
		return body
	}
	if first, rest, ok := strings.Cut(body, "\n"); ok && strings.HasPrefix(first, "# ") {
		return first + "\n\n" + reading + strings.TrimLeft(rest, "\n")
	}
	return reading + body
}

// summaryBody retains an executive section already present in the report.
// Executive is usually an extracted opening paragraph, sometimes truncated;
// copying it back into that report would repeat the same text.
func summaryBody(question string, sum *agent.Summary) string {
	notes, body := leadingNotes(strings.TrimSpace(sum.Report))
	return strings.TrimSpace(notes + reportBody(question, sum, body))
}

// leadingNotes splits off the program's notes opening a report, each an
// italic paragraph of its own (an instant answer's, an incomplete run's).
// They stay first, and are no part of the opening the executive summary is
// matched against: matched with them, an instant answer's opening was not
// found and was printed again above the note that says it is unchecked.
func leadingNotes(body string) (notes, rest string) {
	for {
		para, after, _ := strings.Cut(body, "\n\n")
		p := strings.TrimSpace(para)
		// Italic, not bold: "__Resumen ejecutivo__" is a heading.
		italic := len(p) > 2 && p[0] == '_' && p[1] != '_' && p[len(p)-1] == '_' && p[len(p)-2] != '_'
		if !italic || strings.Contains(p, "\n") {
			return notes, body
		}
		notes += p + "\n\n"
		body = strings.TrimSpace(after)
	}
}

// reportBody is summaryBody for a body without its notes.
func reportBody(question string, sum *agent.Summary, body string) string {
	first, rest, _ := strings.Cut(body, "\n")
	if strings.HasPrefix(first, "# ") {
		title := strings.TrimSpace(strings.TrimPrefix(first, "# "))
		if sum.Executive != "" || title == question || strings.EqualFold(title, "Research Report: "+question) {
			body = strings.TrimSpace(rest)
		}
	}
	first, _, _ = strings.Cut(body, "\n")
	// A report's own executive heading counts whether the model wrote it as a
	// Markdown heading or in bold; either way, adding a second one above it
	// repeats both the heading and the paragraph under it.
	heading := strings.HasPrefix(first, "#") || agent.IsEmphasizedHeading(first)
	if heading && strings.EqualFold(strings.Trim(first, "#*_ \t"), "Executive Summary") {
		return body
	}
	exec := strings.TrimSpace(sum.Executive)
	if exec == "" {
		return body
	}
	prefix := strings.TrimSuffix(exec, "\n…")
	if heading {
		_, rest, _ := strings.Cut(body, "\n")
		rest = strings.TrimSpace(rest)
		if rest == prefix || strings.HasPrefix(rest, prefix+"\n") {
			// Match the extracted opening text, not an English-only heading:
			// localized reports already have their own executive section.
			return body
		}
	}
	if body == prefix || strings.HasPrefix(body, prefix+"\n") {
		return "## Executive Summary\n\n" + body
	}
	return strings.TrimSpace("## Executive Summary\n\n" + exec + "\n\n" + body)
}

// citationStatus reports how a cited source was obtained. A finding with no
// signal was never confirmed fetched, so it counts as unverified rather than
// being promoted to a clean fetch.
func citationStatus(f agent.Finding) string {
	if f.Status == "" {
		return "unverified"
	}
	return f.Status
}

// BuildMeta assembles the trace metadata from a result and its event timeline.
func BuildMeta(res *agent.ResearchResult, timeline []Event, depth string, tokens int, sources int) Meta {
	m := Meta{
		Images:           res.Images,
		Version:          "1",
		Question:         res.Question,
		Title:            res.Title,
		Timestamp:        res.Timestamp,
		Depth:            depth,
		Confidence:       condStr(res.Summary, "confidence"),
		Tokens:           tokens,
		CostUSD:          res.CostUSD,
		SearchCostUSD:    res.SearchCostUSD,
		Sources:          sources,
		ExecutiveSummary: condStr(res.Summary, "executive"),
		Report:           condStr(res.Summary, "report"),
		Error:            res.Error,
		Model:            res.Model,
		Provider:         res.Provider,
		ServedBy:         res.ServedBy,
		Harness:          res.Harness,
		Stages:           res.Stages,
		Domains:          res.Domains,
		FactCheck:        res.FactCheck,
		Instant:          res.Instant,
		PDFPages:         res.PDFPages,
	}
	if res.Summary != nil {
		m.ReportCutOff, m.CitationRepairs = res.Summary.CutOff, res.Summary.Repairs
	}
	if res.Analysis != nil {
		m.Topics, m.Analysis = res.Analysis.Topics, res.Analysis
		m.SourceClusters = sourceClusters(res.Analysis)
	}
	// The sidecar records the same cited/retrieved distinction the Markdown
	// export draws, so a consumer of the trace can tell which sources the
	// answer actually rests on.
	m.Citations = citations(res, condStr(res.Summary, "report"))
	m.Pages, m.Passages = passages(res)
	m.EvidenceStrength = evidenceStrength(res.Analysis, res.Findings)
	m.Staleness = staleConflicts(res.Analysis, res.FactCheck, m.Citations, m.Passages)

	notes := map[string]MetaNote{}
	var order []string
	for _, e := range timeline {
		m.Timeline = append(m.Timeline, timelineEntry(e))
		if e.Type == "citation" && e.SubID != "" {
			n, ok := notes[e.SubID]
			if !ok {
				order = append(order, e.SubID)
				n = MetaNote{SubID: e.SubID}
			}
			n.Sources++
			notes[e.SubID] = n
			continue
		}
		if e.Type != "subagent" || e.SubID == "" {
			continue
		}
		// A note records a sub-agent's *final* state. Keeping the first event
		// per sub-agent kept the "queued" announcement the tree emits before
		// the work starts, so every exported note read queued no matter how
		// the run went. Fields absent from a later event (a progress-only
		// update carries no state) keep the value they already had.
		n, ok := notes[e.SubID]
		if !ok {
			order = append(order, e.SubID)
			n = MetaNote{SubID: e.SubID}
		}
		if e.SubName != "" {
			n.SubName = e.SubName
		}
		if e.SubState != "" {
			n.State = e.SubState
		}
		if e.Line != "" {
			n.Line = e.Line
		}
		if e.Progress > n.Progress {
			n.Progress = e.Progress
		}
		notes[e.SubID] = n
	}
	for _, id := range order {
		m.Notes = append(m.Notes, notes[id])
	}
	return m
}

// passages collects the fetched pages and resolves every fact-check quote to
// one of them, keeping exactly the pages fetchedPages keeps: like it, a
// quote's page is the one saved for its canonical URL (savedByCanon), found as
// the check finds it (lookupPage), and a hostless URL is left out.
func passages(res *agent.ResearchResult) (map[string]string, []MetaPassage) {
	pages := map[string]string{}
	for u, f := range savedPages(res.Findings) {
		pages[u] = f.Content
	}
	byCanon := savedByCanon(res.Findings)
	if res.FactCheck == nil {
		return pages, nil
	}
	// Each page is normalised once for all the quotes that name it.
	texts := map[string]*pageText{}
	var out []MetaPassage
	for i, v := range res.FactCheck.Verdicts {
		for _, e := range v.Evidence {
			page, _ := lookupPage(tools.CanonicalURL(resolveSource(e.Source, res.Findings)), byCanon)
			if page != "" && texts[page] == nil {
				texts[page] = newPageText(pages[page])
			}
			out = append(out, MetaPassage{Verdict: i, Page: page, Quote: e.Quote, Located: page != "" && texts[page].locate(e.Quote)})
		}
	}
	return pages, out
}

// pageAddresses is, per canonical URL, the address a page found under
// several is listed under: the first found, as mergeFindings keeps it. Claims,
// citations and saved pages all name a page by it, so each finds the others.
// Not under "": a hostless URL ("/") canonicalises to it, and so does every
// quote source that names no page, which it would then back.
func pageAddresses(findings []agent.Finding) map[string]string {
	out := map[string]string{}
	for _, f := range findings {
		if c := tools.CanonicalURL(f.URL); c != "" && out[c] == "" {
			out[c] = f.URL
		}
	}
	return out
}

// savedPages is the finding whose text is saved for each page, by the page's
// address (pageAddresses): the first fetched one, unless a later one read
// the page in full where it had a snippet, as mergeFindings keeps them. The
// page's text, its status and its reader are all that one finding's.
func savedPages(findings []agent.Finding) map[string]agent.Finding {
	addrs := pageAddresses(findings)
	out := map[string]agent.Finding{}
	for _, f := range findings {
		u := addrs[tools.CanonicalURL(f.URL)]
		if u == "" || !fetched(f) {
			continue
		}
		if old, seen := out[u]; !seen || old.Status != "ok" && f.Status == "ok" {
			out[u] = f
		}
	}
	return out
}

// savedByCanon is, per canonical URL, the address whose saved text a quote
// naming the page is checked against. The fact-check's governance and the
// export resolve quotes by it, so both check the same text.
func savedByCanon(findings []agent.Finding) map[string]string {
	out := map[string]string{}
	for u := range savedPages(findings) {
		out[tools.CanonicalURL(u)] = u
	}
	return out
}

// saveLockWait is how long a save waits for a run's edits lock. A save
// checks under that lock that the run is still the one its edit was of,
// and a run written there between that check and the save's write would get
// the old report's edit. The run is written all the same, so it
// waits past the age at which a lock is one a crash left, never writing
// beside a save under way.
const saveLockWait = editsLockStale + editsLockWait

// runSuffixes are the files a saved run owns at its stem. A stem with any
// of them is a run's, even one whose .json is gone: its report, chat log,
// edits or trace written under a new run would read as that run's.
var runSuffixes = []string{".json", ".md", ".pdf", ".chat.jsonl", ".edits", ".trace.json", ReceiptSuffix}

// claimStem picks the stem a run is saved under in dir and runs write with
// it, holding that stem's edits lock. The stem is the question's slug, or
// when a run is saved there already, the first "<slug>-N" (N from 2) that
// holds none. The earlier run keeps its name: the page's links to it, its
// downloads, the kb's capture IDs and a conversation still open on it all
// address it by that name, and moved, they reached the new run or nothing.
// The slug ends in a digest, so "-N" never lands on another question's.
// A replay is saved the same way, in a directory of its own: written over
// the one before it, two models' replays of one trace could not be compared.
//
// This is the flat layout, every file in dir, which only replays keep;
// claimRunDir gives every other run a folder of its own.
func claimStem(dir, question string, write func(stem string) error) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	base := slug(question)
	for n := 1; ; n++ {
		stem := numberedStem(base, n)
		// Checked before the lock as well as under it: a stem a run owns is
		// passed over without taking its lock, which a crash may have left
		// broken.
		taken, err := stemTaken(filepath.Join(dir, stem))
		if err != nil {
			return err
		}
		if taken {
			continue
		}
		claimed := false
		err = lockEdits(filepath.Join(dir, stem+".json"), saveLockWait, func() error {
			taken, err := stemTaken(filepath.Join(dir, stem))
			if err != nil || taken {
				return err
			}
			claimed = true
			return write(stem)
		})
		if err != nil || claimed {
			return err
		}
	}
}

// numberedStem is the stem of a question's nth run: its slug, then
// "<slug>-N".
func numberedStem(base string, n int) string {
	if n > 1 {
		return fmt.Sprintf("%s-%d", base, n)
	}
	return base
}

// claimRunDir makes the folder a run is saved in, "<dir>/<stem>/", and runs
// write with the run's name in dir, "<stem>/<stem>": its files keep the
// stem, so one downloaded or copied out still says what it is of, and every
// file named from the .json's path (chat log, edits, revisions, trace) lands
// in the folder too. The stem is claimStem's, past any taken by an older
// run's flat files as well as by a folder. Making the folder claims it: two
// runs saving at once cannot both make it, so no lock is needed, and the
// run is not listed until its .json is written last.
func claimRunDir(dir, question string, write func(name string) error) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	base := slug(question)
	for n := 1; ; n++ {
		stem := numberedStem(base, n)
		taken, err := stemTaken(filepath.Join(dir, stem))
		if err != nil {
			return err
		}
		if taken {
			continue
		}
		switch err := os.Mkdir(filepath.Join(dir, stem), 0o755); {
		case errors.Is(err, fs.ErrExist):
			continue
		case err != nil:
			return err
		}
		return write(filepath.Join(stem, stem))
	}
}

// stemTaken reports whether a run owns any file at stem, a revision's
// export among them: a new run's first revision was written over one left
// without its .edits, and its download link served the new text. Anything
// named stem itself is a run's folder, or in the way of one. A file that
// cannot be looked at is an error, not a stem taken or free.
func stemTaken(stem string) (bool, error) {
	for _, suffix := range append([]string{"", ".assets"}, runSuffixes...) {
		_, err := os.Lstat(stem + suffix)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	entries, err := os.ReadDir(filepath.Dir(stem))
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if isRevisionExport(stem+".json", e.Name()) {
			return true, nil
		}
	}
	return false, nil
}

// claimStemInRoot is claimStem bound to an open os.Root directory handle.
func claimStemInRoot(root *os.Root, question string, write func(stem string) error) error {
	base := slug(question)
	for n := 1; ; n++ {
		stem := numberedStem(base, n)
		taken, err := stemTakenInRoot(root, stem)
		if err != nil {
			return err
		}
		if taken {
			continue
		}
		claimed := false
		err = lockEditsInRoot(root, stem+".json", saveLockWait, func() error {
			taken, err := stemTakenInRoot(root, stem)
			if err != nil || taken {
				return err
			}
			claimed = true
			return write(stem)
		})
		if err != nil || claimed {
			return err
		}
	}
}

// claimRunDirInRoot is claimRunDir bound to an open os.Root directory handle.
func claimRunDirInRoot(root *os.Root, question string, write func(name string) error) error {
	base := slug(question)
	for n := 1; ; n++ {
		stem := numberedStem(base, n)
		taken, err := stemTakenInRoot(root, stem)
		if err != nil {
			return err
		}
		if taken {
			continue
		}
		switch err := root.Mkdir(stem, 0o755); {
		case errors.Is(err, fs.ErrExist):
			continue
		case err != nil:
			return err
		}
		return write(filepath.Join(stem, stem))
	}
}

func stemTakenInRoot(root *os.Root, stem string) (bool, error) {
	for _, suffix := range append([]string{"", ".assets"}, runSuffixes...) {
		_, err := root.Lstat(stem + suffix)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if isRevisionExport(stem+".json", e.Name()) {
			return true, nil
		}
	}
	return false, nil
}

// condStr extracts a field from a Summary, tolerating a nil summary.
func condStr(s *agent.Summary, field string) string {
	if s == nil {
		return ""
	}
	switch field {
	case "confidence":
		return s.Confidence
	case "executive":
		return s.Executive
	case "report":
		return s.Report
	}
	return ""
}

// InRunDir reports whether the .json at path is that of a run saved in a
// folder of its own, "<stem>/<stem>.json" (claimRunDir), rather than
// straight in its reports directory as runs once were.
func InRunDir(path string) bool {
	dir := filepath.Dir(path)
	return dir != "." && filepath.Base(dir)+".json" == filepath.Base(path)
}

// RunName is the run whose .json is at path by its name in its reports
// directory (ReportsDir), with forward slashes, as the page names it.
func RunName(path string) string {
	if InRunDir(path) {
		return filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path)
	}
	return filepath.Base(path)
}

// ReportsDir is the reports directory the run whose .json is at path was
// saved in: the parent of its folder, for a run in one.
func ReportsDir(path string) string {
	if InRunDir(path) {
		return filepath.Dir(filepath.Dir(path))
	}
	return filepath.Dir(path)
}

// Stem is the slug a question's files start from, without extension: a
// checkpoint's name. A saved run may be "<stem>-N" (claimStem).
func Stem(question string) string { return slug(question) }

// slug turns a question into an artifact filename: a readable stem plus a
// short digest of the full question.
//
// The stem alone is ambiguous — every rune that is no letter or digit
// collapses to "-" and the edges are trimmed, so "What is X?" and "What is
// X" reduce to the same name and the second run overwrote the first's .md,
// .pdf and .json. A 128-bit digest of the untouched question makes
// collisions negligible; a rerun of the same question is saved as
// "<slug>-N" (claimStem). A run of separators is one dash: "boards
// (arduino, raspberry" was "boards--arduino--raspberry".
//
// Letters are kept from every script. Only ASCII ones were, so "München"
// was "M-nchen" and a question in Japanese or Russian was only
// "research-<digest>". Accented Latin folds to ASCII ("Munchen"); other
// scripts stay as letters, in UTF-8, which every current file system and
// the serve page's encoded links take.
func slug(s string) string {
	var sb strings.Builder
	kept, latin := false, false // the last rune written is a letter or digit; a Latin one
	for _, r := range norm.NFKD.String(s) {
		switch {
		case unicode.IsMark(r):
			// A mark goes with the letter before it: dropped from Latin (the
			// accent of "é"), kept in a script it is part of (Devanagari's
			// vowel signs), and dropped with no letter to go with.
			if kept && !latin {
				sb.WriteRune(r)
			}
		case slugFold[r] != "":
			sb.WriteString(slugFold[r])
			kept, latin = true, true
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			sb.WriteRune(r)
			kept, latin = true, r < 0x80 || unicode.Is(unicode.Latin, r)
		default:
			if !strings.HasSuffix(sb.String(), "-") {
				sb.WriteByte('-')
			}
			kept = false
		}
	}
	stem := norm.NFC.String(strings.Trim(sb.String(), "-"))
	if stem == "" {
		stem = "research"
	}
	// Long questions make unwieldy filenames; the digest keeps the trimmed
	// stem unambiguous.
	sum := sha256.Sum256([]byte(s))
	return cutStem(stem, 80) + "-" + hex.EncodeToString(sum[:16])
}

// cutStem is stem cut to at most n bytes, on a rune and never between a
// letter and its mark.
func cutStem(stem string, n int) string {
	if len(stem) <= n {
		return stem
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(stem[cut]) {
		cut--
	}
	for cut > 0 {
		r, _ := utf8.DecodeRuneInString(stem[cut:])
		if !unicode.IsMark(r) {
			break
		}
		_, size := utf8.DecodeLastRuneInString(stem[:cut])
		cut -= size
	}
	return strings.Trim(stem[:cut], "-")
}

// slugFold spells the Latin letters that do not decompose into a letter
// and an accent in ASCII, as they are usually written without the mark.
var slugFold = map[rune]string{
	'ß': "ss", 'ẞ': "SS", 'æ': "ae", 'Æ': "AE", 'œ': "oe", 'Œ': "OE", 'ø': "o", 'Ø': "O",
	'ł': "l", 'Ł': "L", 'đ': "d", 'Đ': "D", 'ð': "d", 'Ð': "D", 'þ': "th", 'Þ': "Th",
	'ı': "i", 'ħ': "h", 'Ħ': "H", 'ŧ': "t", 'Ŧ': "T",
}
