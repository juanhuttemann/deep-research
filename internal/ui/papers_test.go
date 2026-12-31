package ui

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

const (
	mossPreprint = "https://arxiv.org/pdf/2401.01234"
	mossAbstract = "https://pubmed.ncbi.nlm.nih.gov/111/"
	mossJournal  = "https://journal.example/doi/10.1234/moss"
)

// mossPaper is a finding of one paper, as read at url.
func mossPaper(url, status, coverage, content string, p agent.Paper) agent.Finding {
	p.Coverage = coverage
	return agent.Finding{Query: "at " + url, Title: "Glowmoss luminescence", URL: url, Status: status, Content: content, Paper: &p}
}

func paperDriver() *Driver {
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	d.papers = paperUse{any: true}
	return d
}

func TestPapersOfPlan(t *testing.T) {
	marked := []SubTopic{{ID: "1"}, {ID: "2", Papers: true}}
	for _, tc := range []struct {
		plan Plan
		want paperUse
	}{
		{Plan{SubTopics: marked}, paperUse{any: true}},
		{Plan{SubTopics: marked[:1]}, paperUse{}},
		{Plan{SubTopics: marked[:1], Academic: "on"}, paperUse{asked: true, any: true}},
		{Plan{SubTopics: marked, Academic: "off"}, paperUse{}},
		{Plan{SubTopics: marked, Academic: "on", Instant: true}, paperUse{}},
	} {
		if got := papersOf(&tc.plan); got != tc.want {
			t.Errorf("papersOf(%+v) = %+v, want %+v", tc.plan, got, tc.want)
		}
	}
}

// The planner is asked to mark topics only where the marks are used.
func TestPlannerIsAskedForPapersInAutoAlone(t *testing.T) {
	for setting, want := range map[string]bool{"": true, "on": false, "off": false} {
		a := &fakeAssistant{}
		if _, err := Run(context.Background(), Options{Assistant: a, Question: "q", DepthMode: "quick", Academic: setting, PlanOnly: true, Quiet: true,
			Stdout: io.Discard, Stderr: io.Discard, OutDir: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		if len(a.breadths) != 1 || a.breadths[0].Papers != want {
			t.Errorf("academic %q: breadths = %+v, want Papers %v", setting, a.breadths, want)
		}
	}
}

// A preprint one topic read and the journal page another found are one source,
// cited at the copy that was read in full.
func TestOnePaperFromTwoTopicsIsOneSource(t *testing.T) {
	d := paperDriver()
	in := []agent.Finding{
		mossPaper(mossAbstract, "degraded", tools.CoverageAbstract, "The abstract.", agent.Paper{PMID: "111", DOI: "10.1234/moss"}),
		{Query: "web", Title: "Another", URL: "https://site.example/a", Status: "ok"},
		mossPaper(mossPreprint, "ok", tools.CoverageFullText, "The paper.", agent.Paper{ArXiv: "2401.01234", DOI: "10.1234/moss"}),
	}
	got := mergeFindings(d.unaliased(d.mergePapers(in, 0)))
	if len(got) != 2 {
		t.Fatalf("findings = %+v, want two", got)
	}
	f := got[0]
	want := agent.Paper{DOI: "10.1234/moss", ArXiv: "2401.01234", PMID: "111", Coverage: tools.CoverageFullText}
	if f.URL != mossPreprint || f.Status != "ok" || f.Content != "The paper." || *f.Paper != want {
		t.Errorf("finding = %+v, paper %+v", f, *f.Paper)
	}
	if !slices.Equal(f.AlsoFoundBy, []string{"at " + mossPreprint}) {
		t.Errorf("also found by %q", f.AlsoFoundBy)
	}
	// What a later search finds at the old address is that source too.
	if again := d.unaliased([]agent.Finding{{URL: mossAbstract}}); again[0].URL != mossPreprint {
		t.Errorf("the abstract's page is %q", again[0].URL)
	}
}

// Better text read later at an address that had moved is cited there.
func TestAPaperMovesBackToTheCopyRead(t *testing.T) {
	d := paperDriver()
	d.aliasURL(mossJournal, mossAbstract)
	p := agent.Paper{DOI: "10.1234/moss"}
	got := mergeFindings(d.unaliased(d.mergePapers([]agent.Finding{
		mossPaper(mossAbstract, "degraded", tools.CoverageAbstract, "The abstract.", p),
		mossPaper(mossJournal, "ok", tools.CoverageFullText, "The paper.", p)}, 0)))
	if len(got) != 1 || got[0].URL != mossJournal || got[0].Content != "The paper." {
		t.Errorf("findings = %+v, want the journal's page", got)
	}
}

// A finding that has an ID of two papers seen apart joins them; the numbers an
// analysis has given its findings are never joined.
func TestPaperGroups(t *testing.T) {
	in := []agent.Finding{
		mossPaper("https://a.example/1", "ok", tools.CoverageFullText, "", agent.Paper{DOI: "10.1/a"}),
		mossPaper("https://b.example/1", "ok", tools.CoverageFullText, "", agent.Paper{PMID: "7"}),
		{URL: "https://c.example/1"},
		mossPaper("https://d.example/1", "ok", tools.CoverageFullText, "", agent.Paper{DOI: "10.1/a", PMID: "7"}),
	}
	if got := paperGroups(in, 0); len(got) != 1 || !slices.Equal(got[0], []int{0, 1, 3}) {
		t.Errorf("groups = %v, want one of 0, 1 and 3", got)
	}
	got := paperGroups(in, 3)
	slices.SortFunc(got, func(a, b []int) int { return a[0] - b[0] })
	if len(got) != 2 || !slices.Equal(got[0], []int{0, 3}) || !slices.Equal(got[1], []int{1}) {
		t.Errorf("groups = %v, want 0 with 3, and 1 apart", got)
	}
}

// A paper read as a plain page (a revisit) gets its identity, and an index's
// page is the abstract however it was fetched.
func TestPlainPagesOfPapersAreMarked(t *testing.T) {
	in := []agent.Finding{
		{URL: "https://arxiv.org/abs/2401.01234", Status: "ok", Content: "Abstract."},
		{URL: mossPreprint, Status: "ok", Content: "x", Reader: tools.ReaderDirectPDF},
		{URL: "https://site.example/a", Status: "ok"},
		{URL: mossAbstract, Status: "unverified"},
	}
	markPapers(in)
	if in[0].Paper == nil || in[0].Paper.Coverage != tools.CoverageAbstract || in[0].Status != "degraded" {
		t.Errorf("abstract page: %+v %+v", in[0], in[0].Paper)
	}
	if in[1].Paper == nil || in[1].Paper.Coverage != tools.CoverageFullText || in[1].Status != "ok" {
		t.Errorf("PDF: %+v %+v", in[1], in[1].Paper)
	}
	if in[2].Paper != nil || in[3].Paper != nil {
		t.Error("a page that is no paper, or was never fetched, was marked")
	}
}

// paperSearch is an assistant whose searches return det by query.
type paperSearch struct {
	*fakeAssistant
	det map[string]*agent.ResearchDetail
}

func (p *paperSearch) ResearchDetail(_ context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	if d := p.det[q]; d != nil {
		return d, nil
	}
	return &agent.ResearchDetail{}, nil
}

func detail(f agent.Finding, known ...agent.SkippedSource) *agent.ResearchDetail {
	if f.URL == "" {
		return &agent.ResearchDetail{Known: known}
	}
	return &agent.ResearchDetail{Findings: []agent.Finding{f}, Signals: []agent.SourceSignal{{URL: f.URL, Domain: tools.DomainOf(f.URL), Status: f.Status}}, Known: known}
}

// The whole run: two topics find one paper, and a follow-up finds it at an
// address nobody read. It is one citation, with its coverage, and the queries
// of all three.
func TestRunCitesAPaperOnce(t *testing.T) {
	id := agent.Paper{DOI: "10.1234/moss"}
	full := mossPaper(mossPreprint, "ok", tools.CoverageFullText, "The paper on glowmoss.", id)
	a := &paperSearch{fakeAssistant: &fakeAssistant{followUps: []agent.FollowUpQuery{{Name: "Moss glow", Query: "three"}}}, det: map[string]*agent.ResearchDetail{
		"one": detail(full), "two": detail(mossPaper(mossAbstract, "degraded", tools.CoverageAbstract, "The abstract.", id)),
		"three": detail(agent.Finding{}, agent.SkippedSource{URL: mossJournal, Domain: "journal.example", Title: "Glowmoss", Paper: &id})}}
	sink := &MultiSink{}
	d := NewDriver(a, sink, nil, 1)
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "One", Query: "one", Terms: []string{"one", "moss"}, Papers: true},
		{ID: "2", Name: "Two", Query: "two", Terms: []string{"two", "moss"}}})
	plan.Question = "Does glowmoss glow?"
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	cits := citations(res, "")
	if len(cits) != 1 || cits[0].URL != mossPreprint || cits[0].Paper == nil || cits[0].Paper.Coverage != tools.CoverageFullText {
		t.Fatalf("citations = %+v", cits)
	}
	found := append([]string{res.Findings[0].Query}, res.Findings[0].AlsoFoundBy...)
	if !slices.Contains(found, "three") || len(found) < 3 {
		t.Errorf("found by %q, want all three searches", found)
	}
	if d.sources != 1 {
		t.Errorf("counted %d sources, want 1", d.sources)
	}
}

// The conflict round can read in full a paper the claims cite by its abstract:
// their citations and quotes follow it.
func TestConflictRoundFollowsAPaperToItsBetterCopy(t *testing.T) {
	d := paperDriver()
	d.conflicts = &ConflictRound{}
	id := agent.Paper{DOI: "10.1234/moss"}
	before := []agent.Finding{mossPaper(mossAbstract, "degraded", tools.CoverageAbstract, "The abstract.", id)}
	after := mergeFindings(d.unaliased(d.mergePapers(append(slices.Clone(before), mossPaper(mossPreprint, "ok", tools.CoverageFullText, "The paper.", id)), 1)))
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Sources: []string{mossAbstract, "https://site.example/a"}}}}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Evidence: []agent.Evidence{{Source: mossAbstract}, {Source: "#1"}}}}}
	claims := []contested{{claim: a.Claims[0], first: fc.Verdicts[0]}}
	named := followMoved(a, fc, claims, before, after)
	if named[0].URL != mossPreprint || before[0].URL != mossAbstract {
		t.Errorf("named %q, before %q", named[0].URL, before[0].URL)
	}
	if got := a.Claims[0].Sources; !slices.Equal(got, []string{mossPreprint, "https://site.example/a"}) {
		t.Errorf("claim cites %q", got)
	}
	ev := fc.Verdicts[0].Evidence
	if ev[0].Source != mossPreprint || ev[1].Source != "#1" || claims[0].claim.Sources[0] != mossPreprint || claims[0].first.Evidence[0].Source != mossPreprint {
		t.Errorf("evidence %+v, contested %+v", ev, claims[0])
	}
	if !readInFull(named, after)[tools.CanonicalURL(mossPreprint)] {
		t.Error("the paper read in full since is not a new page to judge on")
	}
}

// A follow-up link to a paper whose text is closed is not a page read in full.
func TestLinkedPaperKnownByItsAbstractStaysDegraded(t *testing.T) {
	d := paperDriver()
	d.Agent = &abstractReader{fakeAssistant: &fakeAssistant{}}
	found, kept := d.runLinkRead(context.Background(), agent.SubTopic{ID: "f1", Name: "Moss", Query: "moss"}, mossJournal)
	if kept != 1 || len(found) != 1 || found[0].Status != "degraded" {
		t.Fatalf("found %+v, kept %d", found, kept)
	}
	if d.haveInFull(mossJournal) || d.haveInFull(mossAbstract) || d.haveInFull("doi:10.1234/moss") {
		t.Error("the abstract counts as the paper read in full")
	}
}

type abstractReader struct{ *fakeAssistant }

func (*abstractReader) ReadPage(context.Context, string, string) (*agent.ResearchDetail, error) {
	return detail(mossPaper(mossAbstract, "degraded", tools.CoverageAbstract, "The abstract.", agent.Paper{DOI: "10.1234/moss"})), nil
}

// paperMeta is a saved run with a paper of each coverage and a web page.
func paperMeta() *Meta {
	return &Meta{Question: "Does glowmoss glow?", Report: "It does.",
		Citations: []MetaCitation{
			{Title: "Full", URL: mossPreprint, Domain: "arxiv.org", Status: "ok", Cited: true,
				Paper: &agent.Paper{ArXiv: "2401.01234", DOI: "10.1234/moss", Published: "2024-01-02", Coverage: tools.CoverageFullText}},
			{Title: "Short", URL: mossAbstract, Domain: "pubmed.ncbi.nlm.nih.gov", Status: "degraded", Cited: true,
				Paper: &agent.Paper{PMID: "111", Coverage: tools.CoverageAbstract}},
			{Title: "Closed", URL: mossJournal, Domain: "journal.example", Status: "degraded", Cited: true,
				Paper: &agent.Paper{DOI: "10.1234/other", Coverage: tools.CoverageInaccessible}},
			{Title: "Page", URL: "https://site.example/a", Domain: "site.example", Status: "ok", Cited: true},
		}}
}

func TestAuditShowsPaperCoverage(t *testing.T) {
	got := AuditText(paperMeta(), AuditOptions{})
	for _, want := range []string{
		"Papers: 1 read in full · 1 abstract only · 1 not accessible",
		"✓ Full text", "~ Abstract only", "✗ Not accessible", "✓ Fetched",
		"2024-01-02 · DOI 10.1234/moss · arXiv 2401.01234", "PMID 111",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the audit lacks %q:\n%s", want, got)
		}
	}
	m := paperMeta()
	m.Citations = m.Citations[3:]
	if got := AuditText(m, AuditOptions{}); strings.Contains(got, "Papers:") {
		t.Errorf("a run with no papers totals them:\n%s", got)
	}
}

func TestCitationsSayHowMuchOfAPaperWasRead(t *testing.T) {
	md := MetaMarkdown(paperMeta())
	for _, want := range []string{"](" + mossPreprint + ") — arxiv.org · full text\n", "· abstract only\n", "· not accessible\n", "](https://site.example/a) — site.example\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("the report lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "snippet only") {
		t.Errorf("a paper is called a snippet:\n%s", md)
	}
	drawn := strings.Join(pdfDrawnStrings(t, buildReportPDF(md, "", nil)), " ")
	for _, want := range []string{"full text", "abstract only", "not accessible"} {
		if !strings.Contains(strings.Join(strings.Fields(drawn), " "), want) {
			t.Errorf("the PDF lacks %q: %q", want, drawn)
		}
	}
}

// The setting is part of the plan: read back as saved, refused when misspelt.
func TestPlanCarriesAcademic(t *testing.T) {
	plan := PlanFor("q", DepthMode{Key: "quick"}, []SubTopic{{ID: "1", Name: "A", Papers: true}}, 0)
	plan.Academic = "on"
	b, _ := json.Marshal(plan)
	got, err := ReadPlan(strings.NewReader(string(b)))
	if err != nil || got.Academic != "on" || !got.SubTopics[0].Papers {
		t.Errorf("read back %+v, %v", got, err)
	}
	if _, err := ReadPlan(strings.NewReader(strings.Replace(string(b), `"academic":"on"`, `"academic":"maybe"`, 1))); err == nil || !strings.Contains(err.Error(), "academic") {
		t.Errorf("err = %v, want the key named", err)
	}
}

// copyReader reads links with the search tools, whose services are local.
type copyReader struct {
	*fakeAssistant
	st *tools.SearchTools
}

func (c *copyReader) ReadPage(ctx context.Context, _, url string) (*agent.ResearchDetail, error) {
	f, sig := c.st.ReadLinked(ctx, url)
	return &agent.ResearchDetail{Signals: []agent.SourceSignal{sig},
		Findings: []agent.Finding{{Title: f.Title, URL: f.URL, Content: f.Content, Paper: f.Paper}}}, nil
}

func (*copyReader) Name() string { return "fake" }

func (*copyReader) ScrapeURL(_ context.Context, url string) (*tools.ScrapedContent, error) {
	return &tools.ScrapedContent{URL: url, Content: "The paper.", Reader: tools.ReaderDirectPDF}, nil
}

// A link to a paper's abstract is read at its PDF. The row that settles is the
// one announced, or it spins for good, and the link is another name of the
// page read.
func TestLinkedPaperSettlesTheCopyRead(t *testing.T) {
	const link = "https://arxiv.org/abs/2401.01234"
	index := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom"><entry><id>http://arxiv.org/abs/2401.01234v1</id><title>Moss</title><summary>Glows.</summary></entry></feed>`)
	}))
	defer index.Close()
	a := &copyReader{fakeAssistant: &fakeAssistant{}, st: &tools.SearchTools{Papers: tools.NewPapers(nil, "")}}
	a.st.Scraper, a.st.Papers.ArXivURL = a, index.URL
	d := paperDriver()
	d.Agent = a
	sub := agent.SubTopic{ID: "f1", Name: "Moss", Query: "moss"}
	if _, kept := d.runLinkRead(d.paperContext(context.Background(), sub), sub, link); kept != 1 {
		t.Fatalf("kept %d", kept)
	}
	var read, verified []string
	for _, e := range d.Sink.Timeline {
		switch e.Type {
		case Read:
			read = append(read, e.URL)
		case Verify:
			verified = append(verified, e.Status+" "+e.URL)
		}
	}
	if !slices.Equal(read, []string{mossPreprint}) || !slices.Equal(verified, []string{"ok " + mossPreprint}) {
		t.Errorf("read %q, verified %q", read, verified)
	}
	if !d.haveInFull(link) || d.unaliased([]agent.Finding{{URL: link}})[0].URL != mossPreprint {
		t.Error("the link is not known as the paper read")
	}
}

// A follow-up's papers are judged by its query, which is all it has.
func TestFollowUpPapersAreJudgedByTheQuery(t *testing.T) {
	if got := paperTerms(agent.SubTopic{ID: "f1", Query: "glowmoss luminescence"}); !slices.Equal(got, []string{"glowmoss", "luminescence"}) {
		t.Errorf("terms = %q", got)
	}
	if got := paperTerms(agent.SubTopic{Query: "a query", Terms: []string{"own"}}); !slices.Equal(got, []string{"own"}) {
		t.Errorf("terms = %q, want the topic's own", got)
	}
}

// recallReader is a run with no web search: the model's pages are read.
type recallReader struct{ *fakeAssistant }

func (recallReader) ResearchDetail(context.Context, string, []string) (*agent.ResearchDetail, error) {
	return detail(agent.Finding{Title: "Moss", URL: "https://arxiv.org/abs/2401.01234", Status: "ok", Content: "Glowmoss glows.", Reader: "direct/3"}), nil
}

// With web search off no page is treated as a paper, whatever the setting or a
// plan handed in says. The plan keeps its setting, for a resume.
func TestSearchOffRunHasNoPapers(t *testing.T) {
	plan := func() *Plan {
		return &Plan{Question: "What glows?", Depth: depthMode("standard"), Academic: "on", SubTopics: []SubTopic{{ID: "1", Name: "Moss", Papers: true}}}
	}
	run := func(off bool) (kept *Plan, status string, paper *agent.Paper) {
		t.Helper()
		given := plan()
		res, err := Run(context.Background(), Options{Question: "What glows?", Assistant: recallReader{&fakeAssistant{}}, Plan: given, NoPapers: func(*Plan) bool { return off },
			NoFollowUps: true, Quiet: true, OutDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, OnPlan: func(p *Plan) { kept = p }})
		if err != nil || len(res.Report.Findings) == 0 {
			t.Fatalf("report %+v, %v", res.Report, err)
		}
		f := res.Report.Findings[0]
		return kept, f.Status, f.Paper
	}
	if kept, status, paper := run(true); kept.Academic != "on" || status != "ok" || paper != nil {
		t.Errorf("search off: academic %q, status %q, paper %+v", kept.Academic, status, paper)
	}
	if kept, status, paper := run(false); kept.Academic != "on" || status != "degraded" || paper == nil {
		t.Errorf("search on: academic %q, status %q, paper %+v", kept.Academic, status, paper)
	}
}

// A run that read abstracts alone says so: they are neither snippets nor pages
// never fetched, and an abstract is more than a line or two.
func TestAuditSaysClaimsWereCheckedAgainstAbstracts(t *testing.T) {
	audit := func(cits ...MetaCitation) (string, string) {
		m := paperMeta()
		m.Citations = cits
		return strings.Join(strings.Fields(AuditText(m, AuditOptions{})), " "), markdownOf(m, true)
	}
	abstract, snippet := paperMeta().Citations[1], MetaCitation{Title: "S", URL: "https://site.example/s", Status: "degraded"}
	for _, tc := range []struct {
		cits         []MetaCitation
		audit, paper string
	}{
		{[]MetaCitation{abstract}, "No paper was read in full: the source is an abstract, so each claim was checked against it, not the paper.", "**Evidence:** paper abstracts only; no paper was read in full."},
		{[]MetaCitation{abstract, abstract}, "No paper was read in full: all 2 sources are abstracts, so each claim was checked against those, not the papers.", "**Evidence:** paper abstracts only; no paper was read in full."},
		{[]MetaCitation{abstract, snippet}, "of 2 sources, 1 abstract only and 1 search snippets or never fetched", "**Evidence:** search snippets and paper abstracts only;"},
		{[]MetaCitation{snippet}, "the source is search snippets or never fetched", "**Evidence:** search snippets only;"},
	} {
		got, md := audit(tc.cits...)
		if !strings.Contains(got, tc.audit) || !strings.Contains(md, tc.paper) {
			t.Errorf("want %q and %q in:\n%s\n%s", tc.audit, tc.paper, got, md)
		}
	}
}

// Renamed in the brief, a sub-topic is still one that papers answer: with one
// marked, losing the mark turned papers off for the run.
func TestRenamedTopicKeepsItsPapers(t *testing.T) {
	plan := &Plan{Question: "q", Depth: depthMode("standard"), SubTopics: []SubTopic{{ID: "1", Name: "Mos", Query: "mos", Terms: []string{"mos"}, Papers: true}}}
	renameTopic(NewByteReader([]byte("s\r")), NewRenderer(discardWriter{}, Theme{}), plan, "1")
	if got := plan.SubTopics[0]; got.Name != "Moss" || got.Query != "" || !got.Papers || !papersOf(plan).any {
		t.Errorf("renamed = %+v", got)
	}
}

// abstractThenIndex is a run whose revisit reads a paper's abstract and whose
// search is the real one, over a local arXiv index and a web engine that finds
// nothing.
type abstractThenIndex struct {
	*fakeAssistant
	st *tools.SearchTools
}

func (a *abstractThenIndex) SkipSources(skip func(string) bool) { a.st.Skip = skip }
func (a *abstractThenIndex) SetSourceBudget(n int)              { a.st.MaxURLsPerQuery = n }

func (a *abstractThenIndex) Revisit(_ context.Context, question, url string) (*agent.ResearchDetail, error) {
	return &agent.ResearchDetail{Signals: []agent.SourceSignal{{URL: url, Domain: "arxiv.org", Status: "ok"}},
		Findings: []agent.Finding{{Title: "Moss", URL: url, Query: question, Content: "Abstract: glowmoss luminescence rose.", Reader: "direct/3"}}}, nil
}

func (a *abstractThenIndex) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	res, err := a.st.Search(ctx, query, terms)
	if err != nil {
		return nil, err
	}
	det := &agent.ResearchDetail{Signals: res.Signals, Known: res.Known, Skipped: res.Skipped}
	for _, f := range res.Findings {
		det.Findings = append(det.Findings, agent.Finding{Title: f.Title, URL: f.URL, Query: query, Content: f.Content, Reader: f.Reader, Paper: f.Paper})
	}
	return det, nil
}

// paperIndex serves one arXiv feed and one PubMed record of the glowmoss paper,
// either left out when empty.
func paperIndex(t *testing.T, arxiv, pubmed string) *tools.Papers {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/esearch.fcgi") && pubmed != "":
			_, _ = io.WriteString(w, `{"esearchresult":{"idlist":["111"]}}`)
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi"):
			_, _ = io.WriteString(w, `<PubmedArticleSet>`+pubmed+`</PubmedArticleSet>`)
		case strings.HasSuffix(r.URL.Path, "/arxiv"):
			_, _ = io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom">`+arxiv+`</feed>`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(srv.Close)
	p := tools.NewPapers(nil, "")
	p.HTTPClient, p.ArXivURL, p.NCBIURL, p.PMCIDURL = srv.Client(), srv.URL+"/arxiv", srv.URL, srv.URL+"/idconv"
	return p
}

// pubMedRecord is PubMed's record of a paper on glowmoss with doi. The search
// asks PubMed alone where arXiv's site is not listed: arXiv is asked once in
// three seconds.
func pubMedRecord(doi string) string {
	return `<PubmedArticle><MedlineCitation><PMID>111</PMID><Article><ArticleTitle>Glowmoss luminescence</ArticleTitle><Abstract><AbstractText>Glowmoss luminescence rose.</AbstractText></Abstract></Article></MedlineCitation>` +
		`<PubmedData><ArticleIdList><ArticleId IdType="doi">` + doi + `</ArticleId></ArticleIdList></PubmedData></PubmedArticle>`
}

// pageReviser revisits with the real reader, over html at every address.
type pageReviser struct{ *abstractThenIndex }

func (p *pageReviser) Revisit(ctx context.Context, question, url string) (*agent.ResearchDetail, error) {
	f, sig := p.st.Revisit(ctx, url)
	if f == nil {
		return &agent.ResearchDetail{Signals: []agent.SourceSignal{sig}}, nil
	}
	return &agent.ResearchDetail{Signals: []agent.SourceSignal{sig},
		Findings: []agent.Finding{{Title: f.Title, URL: f.URL, Query: question, Content: f.Content, Reader: f.Reader, Paper: f.Paper}}}, nil
}

func directOver(t *testing.T, html string) *tools.DirectClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, html)
	}))
	t.Cleanup(srv.Close)
	c := tools.NewDirectClient(5 * time.Second)
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	return c
}

// runRevisits runs a over one sub-topic on glowmoss after revisiting urls, and
// checks the saved count against the citations.
func runRevisits(t *testing.T, a agent.Assistant, urls ...string) (*agent.ResearchResult, []RevisitOutcome) {
	t.Helper()
	plan := &Plan{Question: "Does glowmoss glow?", Depth: depthMode("standard"), Academic: "on", NoFollowUps: true, MaxSources: 8,
		SubTopics: []SubTopic{{ID: "1", Name: "Moss", Query: "glowmoss luminescence", Terms: []string{"glowmoss", "luminescence"}}}}
	for _, u := range urls {
		plan.Revisit = append(plan.Revisit, Revisit{URL: u})
	}
	sink := &MultiSink{}
	d := NewDriver(a, sink, nil, 1)
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if m := BuildMeta(res, sink.Timeline, "standard", d.tokens, d.sources); m.Sources != len(m.Citations) {
		t.Errorf("the .json counts %d sources and lists %d", m.Sources, len(m.Citations))
	}
	last := 0
	for _, e := range sink.Timeline {
		last = cmp.Or(e.Sources, last)
	}
	if last != len(res.Findings) {
		t.Errorf("the last event counts %d sources, want %d", last, len(res.Findings))
	}
	return res, d.Revisits()
}

// A revisited publisher's page names its paper by its metadata alone: PubMed's
// record of the paper is the same source.
func TestRevisitedPublisherPageIsItsPaper(t *testing.T) {
	const page = "http://publisher.example/articles/42786"
	html := `<html><head><title>Moss</title><meta name="citation_doi" content="10.1234/moss"></head><body><article><h1>Moss</h1>` + strings.Repeat("<p>Glowmoss glows at night in the damp woods of the north.</p>", 300) + `</article></body></html>`
	a := &pageReviser{&abstractThenIndex{&fakeAssistant{}, &tools.SearchTools{Engine: noResults{}, Papers: paperIndex(t, "", pubMedRecord("10.1234/moss")), Direct: directOver(t, html),
		Domains: []string{"publisher.example", "nih.gov"}, ScrapeParallelism: 1}}}
	res, outs := runRevisits(t, a, page)
	if len(outs) != 1 || outs[0].Outcome != RevisitRead {
		t.Fatalf("revisits %+v", outs)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("findings %+v, want one source", res.Findings)
	}
	if f := res.Findings[0]; f.URL != page || f.Status != "ok" || f.Paper == nil || f.Paper.DOI != "10.1234/moss" || f.Paper.Coverage != tools.CoverageFullText {
		t.Errorf("cited %q %q, paper %+v", f.URL, f.Status, f.Paper)
	}
}

// twoCopies revisits a paper's abstract and its PDF.
type twoCopies struct{ *abstractThenIndex }

func (c *twoCopies) Revisit(ctx context.Context, question, url string) (*agent.ResearchDetail, error) {
	det, err := c.abstractThenIndex.Revisit(ctx, question, url)
	if url == mossPreprint {
		det.Findings[0].Content, det.Findings[0].Reader = "The paper.", tools.ReaderDirectPDF
	}
	return det, err
}

// Two copies of a paper, both revisited, are both read and are one source.
func TestTwoRevisitedCopiesAreOneSource(t *testing.T) {
	for _, urls := range [][]string{{"https://arxiv.org/abs/2401.01234", mossPreprint}, {mossPreprint, "https://arxiv.org/abs/2401.01234"}} {
		a := &twoCopies{&abstractThenIndex{&fakeAssistant{}, &tools.SearchTools{Engine: noResults{}, Papers: paperIndex(t, "", pubMedRecord("10.1234/another")), Domains: []string{"nih.gov"}, ScrapeParallelism: 1}}}
		res, outs := runRevisits(t, a, urls...)
		if len(outs) != 2 || outs[0].Outcome != RevisitRead || outs[1].Outcome != RevisitRead {
			t.Errorf("revisits %+v, want both read", outs)
		}
		if len(res.Findings) != 2 || res.Findings[0].URL != mossPreprint || res.Findings[0].Paper.Coverage != tools.CoverageFullText || res.Findings[1].Paper.PMID != "111" {
			t.Errorf("findings %+v, want the PDF and the other paper", res.Findings)
		}
	}
}

// Two pages counted apart, which a third shows to be one paper, are one source.
func TestPapersJoinedLaterCountOnce(t *testing.T) {
	d := paperDriver()
	d.record(mossJournal)
	d.record(mossAbstract)
	in := []agent.Finding{
		mossPaper(mossJournal, "ok", tools.CoverageFullText, "a", agent.Paper{DOI: "10.1234/moss"}),
		mossPaper(mossAbstract, "degraded", tools.CoverageAbstract, "b", agent.Paper{PMID: "111"}),
		mossPaper(mossPreprint, "degraded", tools.CoverageAbstract, "c", agent.Paper{DOI: "10.1234/moss", PMID: "111"}),
	}
	got := mergeFindings(d.unaliased(d.mergePapers(in, 0)))
	d.mergePapers(got, 0)
	if len(got) != 1 || d.sources != 1 {
		t.Errorf("%d findings, %d sources", len(got), d.sources)
	}
}

type noResults struct{}

func (noResults) Name() string                                                 { return "searxng" }
func (noResults) Search(context.Context, string) ([]tools.SearchResult, error) { return nil, nil }

// A revisited abstract is not the paper read in full: the search that finds the
// paper reads its text, and the run cites it once, there.
func TestRevisitedAbstractLeavesThePaperToRead(t *testing.T) {
	papers := paperIndex(t, `<entry><id>http://arxiv.org/abs/2401.01234v1</id><title>Glowmoss luminescence</title><summary>Glowmoss luminescence rose.</summary></entry>`, "")
	a := &abstractThenIndex{&fakeAssistant{}, &tools.SearchTools{Engine: noResults{}, Papers: papers, Scraper: &copyReader{}, ScrapeParallelism: 1}}
	plan := &Plan{Question: "Does glowmoss glow?", Depth: depthMode("standard"), Academic: "on", NoFollowUps: true, MaxSources: 8,
		SubTopics: []SubTopic{{ID: "1", Name: "Moss", Query: "glowmoss luminescence", Terms: []string{"glowmoss", "luminescence"}}},
		Revisit:   []Revisit{{URL: "https://arxiv.org/abs/2401.01234"}}}
	sink := &MultiSink{}
	d := NewDriver(a, sink, nil, 1)
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Revisits(); len(got) != 1 || got[0].Outcome != RevisitRead {
		t.Fatalf("revisits %+v, want the page read", got)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("findings %+v, want one source", res.Findings)
	}
	if f := res.Findings[0]; f.URL != mossPreprint || f.Status != "ok" || f.Paper == nil || f.Paper.Coverage != tools.CoverageFullText || f.Content != "The paper." {
		t.Errorf("cited %+v, paper %+v", f, f.Paper)
	}
	i := slices.IndexFunc(sink.Timeline, func(e Event) bool { return e.Type == Verify })
	if e := sink.Timeline[i]; e.Status != "degraded" || e.Coverage != tools.CoverageAbstract {
		t.Errorf("the revisit's row = %+v", e)
	}
}

// Two sources found to be one lower the count on every surface; a count that a
// newer one overtook on its way does not.
func TestLiveSourceCountFollowsAMerge(t *testing.T) {
	r := NewRenderer(discardWriter{}, Theme{})
	defer r.Close()
	d := paperDriver()
	d.Sink.Sinks = []Sink{r}
	shows := func(when string, want int) {
		t.Helper()
		r.mu.Lock()
		defer r.mu.Unlock()
		last := d.Sink.Timeline[len(d.Sink.Timeline)-1]
		if r.sources != want || last.Sources != 0 && last.Sources != want {
			t.Errorf("%s: the terminal shows %d and the event says %d, want %d", when, r.sources, last.Sources, want)
		}
	}
	d.record(mossJournal)
	d.record(mossAbstract)
	d.emit(Event{Type: Token, Sources: 2})
	d.emit(Event{Type: Token, Sources: 1})
	shows("a late count", 2)
	d.mergePapers([]agent.Finding{
		mossPaper(mossJournal, "ok", tools.CoverageFullText, "a", agent.Paper{DOI: "10.1234/moss"}),
		mossPaper(mossAbstract, "degraded", tools.CoverageAbstract, "b", agent.Paper{PMID: "111"}),
		mossPaper(mossPreprint, "degraded", tools.CoverageAbstract, "c", agent.Paper{DOI: "10.1234/moss", PMID: "111"}),
	}, 0)
	shows("two found to be one", 1)
	d.emit(Event{Type: Token, Tokens: 5})
	shows("usage alone", 1)
	sources, _ := d.record("https://site.example/new")
	d.emit(Event{Type: Citation, Sources: sources})
	shows("a source after it", 2)
}
