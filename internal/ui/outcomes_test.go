package ui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// readRow is the event of a read that ended as status and code.
func readRow(url, status, code string) Event {
	s := agent.SourceSignal{URL: url, Domain: tools.DomainOf(url), Status: status, Code: code}
	return Event{Type: Verify, URL: url, Domain: s.Domain, Status: status, Code: code, Line: verifyLabel(s)}
}

func outcomesOf(events ...Event) []PageRead {
	m := &Meta{}
	for _, e := range events {
		m.Timeline = append(m.Timeline, timelineEntry(e))
	}
	return ReadOutcomes(m)
}

// withoutStatus is m's timeline as runs saved before the reasons were kept.
func withoutStatus(events ...Event) []PageRead {
	m := &Meta{}
	for _, e := range events {
		t := timelineEntry(e)
		t.Status, t.Code = "", ""
		m.Timeline = append(m.Timeline, t)
	}
	return ReadOutcomes(m)
}

func TestReadOutcomesCountsOnlyWhatASiteAnswered(t *testing.T) {
	const u = "https://lamps.example/a"
	spare := readRow(u, "degraded", "403")
	spare.Status, spare.Fetch, spare.Line = "unused", spare.Status, spare.Line+spareNote
	for _, c := range []struct {
		name string
		row  Event
		want []PageRead
		// legacy is what the display line alone tells.
		legacy []PageRead
	}{
		{"read", readRow(u, "ok", "200"), []PageRead{{URL: u, Read: true}}, []PageRead{{URL: u, Read: true}}},
		{"snippet kept", readRow(u, "degraded", "empty"), []PageRead{{URL: u, Code: "empty"}}, []PageRead{{URL: u}}},
		{"dropped", readRow(u, "dropped", "403"), []PageRead{{URL: u, Code: "403"}}, []PageRead{{URL: u, Code: "403"}}},
		{"past the budget", spare, []PageRead{{URL: u, Code: "403"}}, []PageRead{{URL: u}}},
		{"already cited", Event{Type: Verify, URL: u, Status: "duplicate", Line: "= lamps.example already cited"}, nil, nil},
		{"off topic", Event{Type: Verify, URL: u, Status: "offtopic"}, nil, nil},
		{"stopped", readRow(u, "dropped", tools.CodeCancelled), nil, nil},
		{"outside the site list", readRow(u, "dropped", tools.CodeOffScope), nil, nil},
		{"no reader", readRow(u, "unverified", ""), nil, nil},
		{"a search", Event{Type: Search, URL: u, Status: "ok"}, nil, nil},
	} {
		if got := outcomesOf(c.row); !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
		if got := withoutStatus(c.row); !slices.Equal(got, c.legacy) {
			t.Errorf("%s, from its line %q: %+v, want %+v", c.name, c.row.Line, got, c.legacy)
		}
	}
}

// A paper known by its abstract has a row under the index's address with the
// failure of a copy at another site, which was counted against the index.
func TestReadOutcomesLeavesOutPapersKnownByAbstract(t *testing.T) {
	const u = "https://index.example/paper"
	f := agent.Finding{URL: u, Status: "degraded", Paper: &tools.Paper{Coverage: tools.CoverageAbstract}}
	s := agent.SourceSignal{URL: u, Domain: "index.example", Status: "degraded", Code: "403"}
	row := Event{Type: Verify, URL: u, Status: s.Status, Code: s.Code, Line: readLabel(s, f)}
	if got := outcomesOf(row); len(got) != 0 {
		t.Errorf("line %q counted as %+v", row.Line, got)
	}
}

// Only a read has a status in the saved timeline: other events use the field
// for things of their own, which no reader of the .json was promised.
func TestTimelineKeepsTheStatusOfReadsAlone(t *testing.T) {
	b, err := json.Marshal([]TimelineEntry{timelineEntry(readRow("https://a.example/", "dropped", "403")),
		timelineEntry(Event{Type: Search, Status: "running", Code: "x"})})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); strings.Count(got, `"status"`) != 1 || !strings.Contains(got, `"status":"dropped","code":"403"`) {
		t.Errorf("timeline = %s", got)
	}
}

// An instant run fetches a page and then drops it for having no word of the
// question. Left out, its site kept only its failures and looked worse than it
// is. A result the search itself found off-topic was never fetched.
func TestReadOutcomesCountPagesDroppedAfterTheirFetch(t *testing.T) {
	const site = "https://lamps.example/"
	finding := func(page, content string) agent.Finding {
		return agent.Finding{Title: page, URL: site + page, Content: content, Status: "ok"}
	}
	abstract := finding("abstract", "Tulips.")
	abstract.Paper = &tools.Paper{Coverage: tools.CoverageAbstract}
	det := &agent.ResearchDetail{
		Findings: []agent.Finding{finding("read", "Tulips."), finding("snippet", "Roses."), abstract, finding("kept", "The Aurora lamp.")},
		Signals: []agent.SourceSignal{{URL: site + "read", Status: "ok"}, {URL: site + "snippet", Status: "degraded", Code: "403"},
			{URL: site + "abstract", Status: "degraded", Code: "403"}, {URL: site + "kept", Status: "ok"}},
	}
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{}, sink, nil, 1)
	d.emit(Event{Type: Verify, URL: site + "filtered", Status: "offtopic"})
	d.collectFindings(collectParams{sub: agent.SubTopic{ID: "1"}, det: det, read: func(string, string) {},
		overlapTerms: []string{"aurora", "lamp"}, nQueries: 1, perSource: 5, instant: true}, 0)
	dropped := 0
	for _, e := range sink.TimelineSnapshot() {
		if e.Status == "offtopic" {
			dropped++
		}
	}
	if dropped != 4 {
		t.Fatalf("%d off-topic rows, want the filtered result and the 3 pages dropped", dropped)
	}
	want := []PageRead{{URL: site + "read", Read: true}, {URL: site + "snippet", Code: "403"}, {URL: site + "kept", Read: true}}
	if got := outcomesOf(sink.TimelineSnapshot()...); !slices.Equal(got, want) {
		t.Errorf("outcomes = %+v, want %+v", got, want)
	}
}

// A publisher's refusal is on its paper's own row when the search snippet is
// cited there, and was left out with the rows that carry another copy's
// failure.
func TestReadOutcomesCountAPublishersOwnRefusal(t *testing.T) {
	const u = "https://journal.example/doi/10.1234/moss"
	for _, coverage := range []string{tools.CoverageInaccessible, tools.CoverageAbstract} {
		f := agent.Finding{URL: u, Status: "degraded", Paper: &tools.Paper{Coverage: coverage}}
		// The last copy tried failed too, elsewhere and another way.
		s := agent.SourceSignal{URL: u, Domain: "journal.example", Status: "degraded", Code: "404", FetchCode: "403"}
		for name, perSource := range map[string]int{"cited": 1, "past the budget": 0} {
			sink := &MultiSink{}
			NewDriver(&fakeAssistant{}, sink, nil, 1).collectFindings(collectParams{sub: agent.SubTopic{ID: "1"}, read: func(string, string) {},
				det: &agent.ResearchDetail{Findings: []agent.Finding{f}, Signals: []agent.SourceSignal{s}}, nQueries: 1, perSource: perSource}, 0)
			if got, want := outcomesOf(sink.TimelineSnapshot()...), []PageRead{{URL: u, Code: "403"}}; !slices.Equal(got, want) {
				t.Errorf("%s, %s: %+v, want %+v", coverage, name, got, want)
			}
		}
	}
}
