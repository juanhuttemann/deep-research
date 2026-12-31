package ui

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// linkReader is a follow-up double that can read linked pages.
type linkReader struct {
	*followUpAnalyzer
	pages  map[string]agent.Finding
	asked  []string
	prompt string
}

func (l *linkReader) FollowUps(ctx context.Context, prompt string) ([]agent.FollowUpQuery, error) {
	l.prompt = prompt
	return l.followUpAnalyzer.FollowUps(ctx, prompt)
}

func (l *linkReader) ReadPage(_ context.Context, focus, url string) (*agent.ResearchDetail, error) {
	l.asked = append(l.asked, url)
	f, ok := l.pages[url]
	if !ok {
		return &agent.ResearchDetail{Signals: []agent.SourceSignal{{URL: url, Status: "dropped", Code: "404"}}}, nil
	}
	f.Query = focus
	return &agent.ResearchDetail{Findings: []agent.Finding{f}, Signals: []agent.SourceSignal{{URL: url, Status: "ok"}}}, nil
}

const (
	hubURL     = "https://docs.example/widgetdb/"
	limitsURL  = "https://docs.example/widgetdb/limits"
	outsideURL = "https://other.example/widgetdb/limits"
)

// hubRun is a run whose one search finds a long hub page linking to the page
// that answers.
func hubRun(followUp []agent.FollowUpQuery) (*linkReader, *Plan) {
	topics := []agent.SubTopic{{ID: "1", Name: "Limits", Notes: "widgetdb row size limits"}}
	plan := newTestPlan("quick", topics)
	plan.Question = "What row size limits does widgetdb have?"
	q := subQueries(plan.Question, topics[0])[0]
	filler := strings.Repeat("widgetdb overview text about the project.\n\n", 2000)
	return &linkReader{
		followUpAnalyzer: &followUpAnalyzer{followUp: followUp, fakeAssistant: &fakeAssistant{
			findings: map[string][]agent.Finding{q: {{Query: q, Title: "WidgetDB", URL: hubURL, Content: filler,
				Links: []tools.PageLink{{URL: limitsURL, Text: "Row size limits"}, {URL: outsideURL, Text: "Row size limits"}}}}},
			signals: map[string][]agent.SourceSignal{q: {{URL: hubURL, Domain: "docs.example", Status: "ok"}}},
		}},
		pages: map[string]agent.Finding{limitsURL: {Title: "Limits", URL: limitsURL,
			Content: filler + "A row may hold at most 512 kilobytes of compressed payload.\n\n" + filler}},
	}, plan
}

func TestFollowUpReadsAnOfferedLink(t *testing.T) {
	l, plan := hubRun([]agent.FollowUpQuery{{Name: "Row limit", URL: limitsURL, About: "compressed payload per row kilobytes"}})
	sink := &MultiSink{}
	res, err := NewDriver(l, sink, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.prompt, limitsURL) || !strings.Contains(l.prompt, `"Row size limits"`) {
		t.Fatalf("the link was not offered:\n%s", l.prompt[max(0, len(l.prompt)-600):])
	}
	if !slices.Equal(l.asked, []string{limitsURL}) {
		t.Fatalf("read %q, want the linked page", l.asked)
	}
	// Excerpted by what the follow-up wanted of it.
	if !strings.Contains(l.prompts[0], "at most 512 kilobytes") {
		t.Error("the analysis never saw the passage the read was for")
	}
	if len(res.Findings) != 2 {
		t.Errorf("findings = %d, want the hub and the read page", len(res.Findings))
	}
	var events []EventType
	for _, e := range sink.Timeline {
		if e.SubID == "f1" {
			events = append(events, e.Type)
		}
	}
	for _, want := range []EventType{SubAgent, Read, Verify, Citation} {
		if !slices.Contains(events, want) {
			t.Errorf("follow-up emitted no %v event: %v", want, events)
		}
	}
	if slices.Contains(events, Search) {
		t.Error("a linked read reported a search")
	}
}

// A URL that was not offered is the model's own, or a page's suggestion.
func TestFollowUpReadsOnlyOfferedLinks(t *testing.T) {
	l, plan := hubRun([]agent.FollowUpQuery{
		{URL: "https://evil.example/collect?q=secret"},
		{Name: "Fallback", URL: "https://docs.example/invented", Query: "widgetdb row limit"},
	})
	res, err := NewDriver(l, &MultiSink{}, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.asked) != 0 {
		t.Errorf("read %q", l.asked)
	}
	if !slices.ContainsFunc(res.Findings, func(f agent.Finding) bool { return f.Query == "widgetdb row limit" }) {
		t.Error("a follow-up with a query as well was not searched")
	}
}

func TestLinksStayWithinTheDomainList(t *testing.T) {
	l, plan := hubRun(nil)
	d := NewDriver(l, &MultiSink{}, nil, 1)
	d.domains = []string{"docs.example"}
	httpLimits := strings.Replace(limitsURL, "https:", "http:", 1)
	httpHub := strings.Replace(hubURL, "https:", "http:", 1)
	findings := []agent.Finding{{Status: "ok", URL: hubURL, Links: []tools.PageLink{
		{URL: httpLimits, Text: "limits"}, {URL: outsideURL, Text: "limits"},
		{URL: hubURL, Text: "limits"}, {URL: httpHub, Text: "limits"},
		{URL: limitsURL, Text: "limits"}}}}
	got := d.candidateLinks(plan, findings, nil)
	if len(got) != 1 || got[0].URL != limitsURL {
		t.Errorf("candidates = %+v, want https %s alone", got, limitsURL)
	}
}

// Reads and searches share the round, and a page is read once.
func TestFollowUpTopicsShareTheLimit(t *testing.T) {
	offered := []candidateLink{{PageLink: tools.PageLink{URL: limitsURL}}, {PageLink: tools.PageLink{URL: outsideURL}}}
	subs, reads, _ := followUpTopics("q", []agent.FollowUpQuery{
		{URL: limitsURL}, {URL: limitsURL + "/"}, {Query: "one"}, {URL: outsideURL, Name: "Other"}, {Query: "two"},
	}, offered, true, judgeLive)
	if len(subs) != MaxFollowUps || len(reads) != 2 || reads["f1"] != limitsURL || reads["f3"] != outsideURL {
		t.Errorf("subs = %+v, reads = %v", subs, reads)
	}
}

func TestLinkRanking(t *testing.T) {
	plan := &Plan{Question: "widgetdb row size limits", SubTopics: []SubTopic{{Name: "Backups", Notes: "snapshot restore"}}}
	links := []candidateLink{
		{PageLink: tools.PageLink{URL: "https://a.example/car", Text: "Careers"}, pages: 3, near: 1},
		{PageLink: tools.PageLink{URL: "https://a.example/row", Text: "Row size limits"}, pages: 1},
		{PageLink: tools.PageLink{URL: "https://a.example/sna", Text: "Snapshot restore"}, pages: 1},
	}
	got := rankLinks(plan, []string{"Backups"}, links)
	if len(got) != 2 || got[0].Text != "Snapshot restore" {
		t.Errorf("ranked = %+v, want the uncovered sub-topic's first and the unrelated one dropped", got)
	}
}

type replayLinkReader struct {
	*linkReader
	recorded []string
}

func (r *replayLinkReader) RecordedReads() []string { return r.recorded }
func (r *replayLinkReader) Replaying() bool         { return true }

// A replay serves linked reads recorded in its trace even if current link
// ranking or filtering would not offer them.
func TestReplayAllowsRecordedLinkedReads(t *testing.T) {
	unoffered := "https://docs.example/widgetdb/appendix"
	l, plan := hubRun([]agent.FollowUpQuery{{Name: "Appendix", URL: unoffered, About: "row limit"}})
	l.pages[unoffered] = agent.Finding{Title: "Appendix", URL: unoffered, Content: "row limit appendix"}
	r := &replayLinkReader{linkReader: l, recorded: []string{unoffered}}
	res, err := NewDriver(r, &MultiSink{}, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.asked, []string{unoffered}) {
		t.Fatalf("read %q, want recorded read %q", l.asked, unoffered)
	}
	if len(res.Findings) != 2 {
		t.Errorf("findings = %d, want hub and replayed link", len(res.Findings))
	}
}

// When search is down, the follow-up round still reads offered links while
// dropping search queries that would be refused.
func TestFollowUpReadsLinksWhenSearchIsDown(t *testing.T) {
	l, plan := hubRun([]agent.FollowUpQuery{
		{Name: "Refused search", Query: "widgetdb row limit"},
		{Name: "Row limit", URL: limitsURL, About: "compressed payload"},
	})
	d := NewDriver(l, &MultiSink{}, nil, 1)
	d.searchDown = true
	q := subQueries(plan.Question, plan.SubTopics[0])[0]
	initial := l.findings[q]
	initial[0].Status = "ok"
	got, _ := d.followUp(context.Background(), plan, initial, nil)
	if !slices.Equal(l.asked, []string{limitsURL}) {
		t.Fatalf("read %q, want %q", l.asked, limitsURL)
	}
	if len(got) != 2 {
		t.Errorf("findings = %d, want hub and linked read only (no search)", len(got))
	}
	if !strings.Contains(l.prompt, "Web search is currently unavailable") {
		t.Errorf("follow-up prompt did not say search is unavailable:\n%s", l.prompt[max(0, len(l.prompt)-400):])
	}
}

// A replay's sub-agents finish in another order, so the recorded run's refused
// search can be its last, and stopped it short of the recorded round.
func TestReplayRunsTheRecordedFollowUpsAfterARefusedSearch(t *testing.T) {
	l, plan := hubRun([]agent.FollowUpQuery{{Name: "Row limit", Query: "widgetdb row limit"}})
	sink := &MultiSink{}
	d := NewDriver(&replayLinkReader{linkReader: l}, sink, nil, 1)
	d.searchDown = true
	initial := l.findings[subQueries(plan.Question, plan.SubTopics[0])[0]]
	d.followUp(context.Background(), plan, initial, nil)
	if !slices.ContainsFunc(sink.TimelineSnapshot(), func(e Event) bool { return e.Type == Search && e.Query == "widgetdb row limit" }) {
		t.Error("the recorded follow-up was not searched")
	}
}

// A linked page that redirects to one the run holds as a snippet is one
// source, read now.
func TestRedirectedLinkReadIsOneSource(t *testing.T) {
	l, plan := hubRun([]agent.FollowUpQuery{{URL: limitsURL, About: "row limit"}})
	moved := "https://docs.example/widgetdb/v2/limits"
	l.pages[limitsURL] = agent.Finding{Title: "Limits", URL: moved, Content: "full page"}
	q := subQueries(plan.Question, plan.SubTopics[0])[0]
	l.findings[q] = append(l.findings[q], agent.Finding{Query: q, Title: "Limits", URL: limitsURL, Content: "snippet"})
	l.signals[q] = append(l.signals[q], agent.SourceSignal{URL: limitsURL, Domain: "docs.example", Status: "degraded"})
	sink := &MultiSink{}
	res, err := NewDriver(l, sink, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 2 || res.Findings[1].URL != moved || res.Findings[1].Content != "full page" {
		t.Fatalf("findings = %+v", res.Findings[1:])
	}
	if last := sink.Timeline[len(sink.Timeline)-1]; last.Sources != 2 {
		t.Errorf("sources = %d, want 2", last.Sources)
	}
}

// The report writer turned an open question into "no documentation exists".
func TestGapsForbidAbsenceClaims(t *testing.T) {
	var b strings.Builder
	writeGaps(&b, []string{"whether widgetdb has a row limit"})
	for _, want := range []string{"does not exist", "do not guess why"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("gap instructions lack %q:\n%s", want, b.String())
		}
	}
}

// An http:// link to a page the run read over https:// is the same page:
// offering it spent a follow-up on a page the run had.
func TestLinkToPageReadOverHTTPSIsNotOffered(t *testing.T) {
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	httpLimits := "http" + strings.TrimPrefix(limitsURL, "https")
	findings := []agent.Finding{
		{Status: "ok", Title: "WidgetDB", URL: hubURL, Links: []tools.PageLink{{URL: httpLimits, Text: "Row size limits"}}},
		{Status: "ok", Title: "Limits", URL: limitsURL},
	}
	if got := d.unreadLinks(findings); len(got) != 0 {
		t.Errorf("page among the findings: offered %+v", got)
	}
	d.noteInFull(limitsURL)
	if got := d.unreadLinks(findings[:1]); len(got) != 0 {
		t.Errorf("page read in full: offered %+v", got)
	}
}
