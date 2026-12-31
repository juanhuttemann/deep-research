package ui

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// The kinds of failure the digest counts. A search service that is down is
// told apart from a page that could not be read.
const (
	failLimited     = "rate-limited"
	failBlocked     = "blocked"
	failEmpty       = "empty"
	failUnreadable  = "unreadable"
	failUnavailable = "unavailable"
)

// topicState is what one sub-agent did, for the digest: counts and its own
// queries, never a page's text.
type topicState struct {
	id, name             string
	queries              []string
	read, snippets, seen int
	failures             map[string]int
	// pages are the URLs its searches returned, those the run already had
	// included. Not in the digest: the conflict round's lineage reads them.
	pages []string
}

// noteTopic applies f to sub-agent sub's state.
func (d *Driver) noteTopic(sub agent.SubTopic, f func(*topicState)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.topics == nil {
		d.topics = map[string]*topicState{}
	}
	t := d.topics[sub.ID]
	if t == nil {
		t = &topicState{id: sub.ID, name: sub.Name, failures: map[string]int{}}
		d.topics[sub.ID] = t
	}
	f(t)
}

// noteQuery records a search of sub's and how it and its page reads failed.
func (d *Driver) noteQuery(sub agent.SubTopic, query string, det *agent.ResearchDetail, err error) {
	d.noteTopic(sub, func(t *topicState) {
		t.queries = append(t.queries, query)
		switch {
		case err != nil:
			t.failures[searchFailureKind(tools.SearchStatus(err))]++
		case det != nil && det.SearchStatus != "":
			// The pages are ones the model suggested in the search's place.
			t.failures[searchFailureKind(det.SearchStatus)]++
		case det == nil || det.SearchEmpty || len(det.Findings)+len(det.Known) == 0:
			t.failures[failEmpty]++
		}
		if det != nil {
			t.seen += len(det.Known)
			for _, k := range det.Known {
				t.pages = append(t.pages, k.URL)
			}
			t.reads(det.Signals)
		}
	})
}

// reads counts the page reads that failed, one left with its search snippet
// included.
func (t *topicState) reads(signals []agent.SourceSignal) {
	for _, s := range signals {
		if s.Status != "ok" && s.Status != "duplicate" && s.Code != "" {
			t.failures[readFailureKind(s.Code)]++
		}
	}
}

// noteEvidence records the pages sub ended with.
func (d *Driver) noteEvidence(sub agent.SubTopic, found []agent.Finding) {
	d.noteTopic(sub, func(t *topicState) {
		for _, f := range found {
			t.pages = append(t.pages, f.URL)
			t.read += btoi(f.Status == "ok")
			t.snippets += btoi(f.Status == "degraded")
		}
	})
}

// pagesOf are the pages sub-agent id's own searches returned, by the key the
// run keeps each under.
func (d *Driver) pagesOf(id string) map[string]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]bool{}
	if t := d.topics[id]; t != nil {
		for _, u := range t.pages {
			out[d.sourceKeyLocked(u)] = true
		}
	}
	return out
}

// searchFailureKind is the kind of a failed search's status
// (tools.SearchStatus).
func searchFailureKind(status string) string {
	switch status {
	case "rate-limited":
		return failLimited
	case "challenge", "blocked", "unauthorized", "quota":
		return failBlocked
	}
	return failUnavailable
}

// readFailureKind is the kind of a failed read's code (tools' scrapeCode).
func readFailureKind(code string) string {
	switch strings.TrimPrefix(code, "scraper_") {
	case "429":
		return failLimited
	case "401", "402", "403", "451", "challenge", "blocked", tools.CodeOffScope, tools.CodeRobots:
		return failBlocked
	case "empty":
		return failEmpty
	}
	return failUnreadable
}

// resource is a limit of the run and the share of it left, 0 to 1.
type resource struct {
	name string
	left float64
	// reserve is the share kept for the report (reportReserve).
	reserve float64
}

// runway is what is left of the caps the run has and of its time.
func (d *Driver) runway(ctx context.Context) []resource {
	var out []resource
	add := func(name string, left, reserve float64) {
		out = append(out, resource{name, min(max(left, 0), 1), reserve})
	}
	if a, ok := d.Agent.(interface{ Spending() agent.Spending }); ok {
		s := a.Spending()
		if b := s.Budget.MaxTokens; b > 0 {
			add("max_tokens", 1-float64(s.Tokens)/float64(b), reportReserve)
		}
		// With no price to count by, the share left would read as untouched.
		if b := s.Budget.MaxCostUSD; b > 0 && (s.CostUSD > 0 || !s.Unenforced()) {
			add("max_cost_usd", 1-s.CostUSD/b, reportReserve)
		}
	}
	if end, total, ok := d.timeLimit(ctx); ok {
		add("run_timeout", float64(end.Sub(d.now()))/float64(total), float64(reportTime(total))/float64(total))
	}
	return out
}

// timeLimit is when the run ends and the time it was given; ok is false for
// one with no deadline.
func (d *Driver) timeLimit(ctx context.Context) (end time.Time, total time.Duration, ok bool) {
	end, ok = ctx.Deadline()
	if !ok {
		return end, 0, false
	}
	total = cmp.Or(d.runTimeout, end.Sub(d.startTime))
	return end, total, total > 0
}

// digest is where the research stands, for a prompt that chooses what to
// search next: what each topic gathered, tried and failed at, what is left of
// the run, and the open contradictions. Everything in it is the program's
// count or the run's own words, but a follow-up's name and queries were
// written from pages, so those are fenced.
func (d *Driver) digest(ctx context.Context, open []contested) string {
	d.mu.Lock()
	topics := slices.Collect(maps.Values(d.topics))
	var sb strings.Builder
	slices.SortFunc(topics, func(a, b *topicState) int {
		return cmp.Or(cmp.Compare(topicRound(a.id), topicRound(b.id)), cmp.Compare(topicPlace(a.id), topicPlace(b.id)))
	})
	sb.WriteString("\nResearch state, counted by the program:\n")
	for _, t := range topics {
		t.write(&sb)
	}
	d.mu.Unlock()
	if left := d.runway(ctx); len(left) > 0 {
		parts := make([]string, len(left))
		for i, l := range left {
			parts[i] = fmt.Sprintf("%.0f%% of %s", l.left*100, l.name)
		}
		fmt.Fprintf(&sb, "- left of the run: %s\n", strings.Join(parts, ", "))
	}
	if len(open) > 0 {
		parts := make([]string, len(open))
		for i, c := range open {
			parts[i] = c.claim.ID + " " + c.first.Status
		}
		fmt.Fprintf(&sb, "- open contradictions: %s\n", strings.Join(parts, ", "))
	}
	sb.WriteString("Do not repeat a query listed above, nor one worded like a query that came back empty.\n")
	return sb.String()
}

func (t *topicState) write(sb *strings.Builder) {
	fmt.Fprintf(sb, "- %s: %d %s read", agent.Untrusted(OneLine(t.name)), t.read, plural(t.read, "page", "pages"))
	if t.snippets > 0 {
		fmt.Fprintf(sb, ", %d snippet only", t.snippets)
	}
	if t.seen > 0 {
		fmt.Fprintf(sb, ", %d the run already had", t.seen)
	}
	if len(t.queries) > 0 {
		quoted := make([]string, len(t.queries))
		for i, q := range t.queries {
			quoted[i] = strconv.Quote(q)
		}
		sb.WriteString("; tried: " + agent.Untrusted(strings.Join(quoted, ", ")))
	}
	if len(t.failures) > 0 {
		var kinds []string
		for _, k := range slices.Sorted(maps.Keys(t.failures)) {
			kinds = append(kinds, fmt.Sprintf("%d %s", t.failures[k], k))
		}
		sb.WriteString("; failed: " + strings.Join(kinds, ", "))
	}
	sb.WriteString("\n")
}

// topicRound orders the rounds a sub-agent can belong to: the plan's, the
// follow-ups', the conflict searches'.
func topicRound(id string) int { return btoi(isFollowUp(id)) + 2*btoi(isConflict(id)) }

func topicPlace(id string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(id, followUpPrefix+conflictPrefix))
	return n
}
