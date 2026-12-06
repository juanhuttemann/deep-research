package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/transform"
)

// qPrefix is the research question every sub-agent query is anchored on.
const qPrefix = "What are the practical trade-offs between sync.Mutex and sync.RWMutex in Go? "

// noiseResult is one search result the corpus expects to be kept or rejected.
type noiseResult struct {
	title    string
	url      string
	snippet  string
	relevant bool
}

// noiseCorpus is the calibration corpus for relevance scoring: four
// sub-agent queries from one run's plan, each with the mix a metasearch
// engine really returns for a long technical question — the handful of pages
// that answer it, and unrelated pages that share an incidental word with it
// ("trade", "practical", "guidelines", "read", "performance"). Those near
// misses are the point: scoring on the query's own words let them through,
// and the terms a planner names for the branch must not.
//
// Every site, title and snippet here is invented. The corpus is modelled on
// the shape and ratios of a live capture, not on its content.
var noiseCorpus = []struct {
	query   string
	terms   []string
	results []noiseResult
}{
	{
		query: qPrefix + "Locking Semantics",
		terms: []string{"Mutex", "RWMutex", "RLock"},
		results: []noiseResult{
			{"Venta de flores al por mayor", "https://viveros.example/mayorista", "Plantas ornamentales y ramos de temporada, con horario de apertura ampliado.", false},
			{"Lock It Right the First Time", "https://gophernotes.example/lock-it-right", "Go's sync.Mutex and sync.RWMutex: when the read-write lock changes the picture and when it does not.", true},
			{"Wholesale nursery price list", "https://viveros.example/precios", "Average wholesale prices for cut stems, updated every Wednesday morning.", false},
			{"The sync package, end to end", "https://gosnippets.example/sync-package", "Alongside sync.Mutex you can reach for sync.RWMutex, which adds RLock and RUnlock.", true},
			{"Fastener Holdings (FSTN) rivals, 2026", "https://tickerwatch.example/fstn", "The only metrics a day trader should watch before the opening bell.", false},
			{"Mutual exclusion, one page at a time", "https://concurrencynotes.example/mutual-exclusion", "sync.Mutex is the plain lock; sync.RWMutex admits many readers or a single writer.", true},
			{"Full-time family travel: the practical realities", "https://slowroads.example/living", "Travelling full time as a family is not a long holiday. It is a practical decision about money.", false},
			{"Choosing a lock in production Go", "https://fieldreports.example/locks-in-production", "Race conditions, sync.Mutex, sync.RWMutex, and the strategy we settled on after a year.", true},
			{"Spring bulb auction calendar", "https://viveros.example/subastas", "Growers meet fortnightly; entry stays free for registered buyers this season.", false},
			{"Garden centre opening hours", "https://pottingshed.example/hours", "Our shops open at eight on weekdays and close early on bank holidays.", false},
		},
	},
	{
		query: qPrefix + "Read Heavy Performance",
		terms: []string{"RWMutex", "read-heavy", "Mutex", "benchmark"},
		results: []noiseResult{
			{"General technology discussion board", "https://boards.example/technology", "A community for news and argument about how technology gets built and used.", false},
			{"Concurrency control, mutex and read-write lock", "https://leafstack.example/concurrency-control", "sync.RWMutex grants shared read access; sync.Mutex can be too strict when reads dominate.", true},
			{"Voxel sandbox game community", "https://boards.example/sandbox-survival", "The official board for a small independent survival and exploration game.", false},
			{"Locking, in depth", "https://runtimejournal.example/locking-in-depth", "sync.Mutex and sync.RWMutex both prevent two goroutines touching the same state at once.", true},
			{"Voice chat channels for study groups", "https://studyhall.example/channels", "If you have not set up a voice server yet, this walkthrough covers the basics.", false},
			{"Shifting trade routes and the new tariffs", "https://worldledger.example/trade-routes", "Reports of the end of global trade are overstated, though tariff schedules keep moving.", false},
			{"Choosing a lock in production Go", "https://fieldreports.example/locks-in-production", "Race conditions, sync.Mutex, sync.RWMutex, and the strategy we settled on after a year.", true},
			{"Free cosmetic item event is live", "https://patchnotes.example/cosmetic-event", "A short quest chain hands out the reward in a few minutes of play.", false},
			{"Preventing data races the boring way", "https://plainconcurrency.example/data-races", "Reach for sync.RWMutex when the workload is read heavy, and avoid nesting locks.", true},
			{"How the trade deadline shaped a lost season", "https://sidelinecolumn.example/deadline", "A thin bench, poor save percentage and weak performance down the closing stretch.", false},
		},
	},
	{
		query: qPrefix + "Contention Scalability",
		terms: []string{"Mutex", "RWMutex", "contention"},
		results: []noiseResult{
			{"Woodworking channel uploads", "https://clips.example/workshop", "Short builds filmed in a small garage workshop, posted most weeks.", false},
			{"Choosing a lock in production Go", "https://fieldreports.example/locks-in-production", "Race conditions, sync.Mutex, sync.RWMutex, and the strategy we settled on after a year.", true},
			{"Encyclopedia entry: a video essayist", "https://reference.example/wiki/essayist", "A commentator known for long form retrospectives on obscure films.", false},
			{"The sync package, end to end", "https://gosnippets.example/sync-package", "Both sync.Mutex and sync.RWMutex satisfy the same small locking interface.", true},
			{"Landscape photography portfolio", "https://portfolio.example/landscapes", "Prints and a short note on the cameras used for each series.", false},
			{"Atomic flags versus locks", "https://plainconcurrency.example/atomics-vs-locks", "Practical advice on picking between sync.Mutex and sync.RWMutex once contention shows up.", true},
			{"Archive of talk recordings", "https://clips.example/archive", "A back catalogue of conference talks, sorted by year and track.", false},
			{"Fastener Holdings (FSTN) rivals, 2026", "https://tickerwatch.example/fstn", "The only metrics a day trader should watch before the opening bell.", false},
			{"Locks in Go, with worked examples", "https://kernelnotes.example/go-locks", "sync.RWMutex is still a lock, but it separates many readers from one writer.", true},
			{"Improve an existing trading bot", "https://gigboard.example/listing-248094", "Wanted: better structure and trade filtering for a pullback strategy bot.", false},
		},
	},
	{
		query: qPrefix + "Use Case Guidelines",
		terms: []string{"sync.Mutex", "sync.RWMutex", "locking"},
		results: []noiseResult{
			{"Riverbend State College", "https://riverbend.example/index", "An independent college with undergraduate programmes across six faculties.", false},
			{"3.1.4 Period to be considered — registry guidelines", "https://registry.example/mark-guidelines", "Under the regulation a mark becomes open to revocation; these guidelines set out the period.", false},
			{"Understanding the two locks in Go", "https://gophernotes.example/understanding-locks", "Go gives you sync.Mutex and sync.RWMutex; this walks through when each one earns its keep.", true},
			{"Tuition and fees", "https://riverbend.example/tuition", "Registering for classes means accepting financial responsibility for the term's charges.", false},
			{"A complete guide to locking in Go", "https://plainconcurrency.example/complete-guide", "In concurrent programming a mutex gives mutual exclusion; sync.Mutex is the plain form and sync.RWMutex the read-write one.", true},
			{"Academic programmes", "https://riverbend.example/programmes", "The college offers just over a hundred undergraduate and postgraduate programmes.", false},
			{"Choosing a lock in production Go", "https://fieldreports.example/locks-in-production", "Race conditions, sync.Mutex, sync.RWMutex, and the strategy we settled on after a year.", true},
			{"Student portal information", "https://riverbend.example/portal", "Your gateway to campus services, timetables and the new personal dashboard.", false},
			{"Preventing data races the boring way", "https://plainconcurrency.example/data-races", "This walkthrough prevents races with sync.Mutex before reaching for anything cleverer.", true},
			{"Full-time family travel: the practical realities", "https://slowroads.example/living", "Travelling full time as a family is not a long holiday. It is a practical decision about money.", false},
		},
	},
}

// Every labelled-relevant result must clear the floor and every labelled
// noise result must fall below it, on real engine output.
func TestRelevanceSeparatesSignalFromNoise(t *testing.T) {
	for _, f := range noiseCorpus {
		for _, r := range f.results {
			got := relevance(foldAll(f.terms), r.title, r.snippet)
			if r.relevant && got < minRelevance {
				t.Errorf("relevant source scored %.3f (floor %.2f): %s", got, minRelevance, r.url)
			}
			if !r.relevant && got >= minRelevance {
				t.Errorf("noise scored %.3f (floor %.2f): %s", got, minRelevance, r.url)
			}
		}
	}
}

// Ranking, not just filtering, is what saves a run: the relevant pages sit
// below the noise in engine order, so a budget applied to the engine's
// ranking spends every slot before reaching them.
func TestRankByRelevancePromotesSignalOverEngineOrder(t *testing.T) {
	for _, f := range noiseCorpus {
		var in []SearchResult
		want := 0
		for _, r := range f.results {
			in = append(in, SearchResult{Title: r.title, URL: r.url, Content: r.snippet})
			if r.relevant {
				want++
			}
		}
		kept, skipped := rankByRelevance(in, f.terms)
		if len(kept) != want {
			t.Errorf("%s: kept %d results, want the %d relevant ones", f.query, len(kept), want)
		}
		if len(skipped) != len(in)-want {
			t.Errorf("%s: skipped %d, want %d", f.query, len(skipped), len(in)-want)
		}
		relevant := map[string]bool{}
		for _, r := range f.results {
			relevant[r.url] = r.relevant
		}
		for _, r := range kept {
			if !relevant[r.URL] {
				t.Errorf("%s: kept noise %s", f.query, r.URL)
			}
		}
		// A budget of three must now be spent entirely on relevant pages.
		for i, r := range kept {
			if i < 3 && !relevant[r.URL] {
				t.Errorf("%s: budget slot %d went to noise %s", f.query, i, r.URL)
			}
		}
	}
}

// Scoring needs enough terms to judge with. A plan without them — the
// planner's fallback, or a model that skipped the field — must leave the
// engines' order alone rather than judge every page on one word.
func TestRelevanceDisabledWithoutDistinctiveTerms(t *testing.T) {
	for _, terms := range [][]string{nil, {}, {"mutex"}, {"Go", "mutex"}} {
		in := []SearchResult{
			{Title: "First", URL: "https://example.com/1", Content: "anything"},
			{Title: "Second", URL: "https://example.com/2", Content: "anything"},
		}
		kept, skipped := rankByRelevance(in, terms)
		if len(kept) != 2 || len(skipped) != 0 {
			t.Errorf("%q: filtered without enough terms (kept %d, skipped %d)", terms, len(kept), len(skipped))
		}
		if kept[0].URL != in[0].URL || kept[1].URL != in[1].URL {
			t.Errorf("%q: engine order not preserved: %+v", terms, kept)
		}
	}
}

// Equal scores must not reshuffle the engines' own ranking.
func TestRankByRelevanceIsStable(t *testing.T) {
	in := []SearchResult{
		{Title: "sync.Mutex guide", URL: "https://a.example/1", Content: "sync.Mutex and sync.RWMutex"},
		{Title: "sync.Mutex guide", URL: "https://b.example/2", Content: "sync.Mutex and sync.RWMutex"},
	}
	kept, _ := rankByRelevance(in, []string{"sync.Mutex", "sync.RWMutex"})
	if len(kept) != 2 || kept[0].URL != in[0].URL || kept[1].URL != in[1].URL {
		t.Errorf("tie broke engine order: %+v", kept)
	}
}

// A result set with nothing relevant in it must come back empty. Abstaining
// here — keeping the engine order when no result clears the floor — looks
// prudent and is not: a live run proved it admits an entire noise set intact
// in exactly the case the floor exists for, and the sub-agent then cited a
// retailer and a courier for a question about Go locks. A run that found no
// usable evidence has to say so.
func TestRelevanceRejectsAnAllNoiseResultSet(t *testing.T) {
	in := []SearchResult{
		{Title: "Parcel tracking", URL: "https://courier.example/track", Content: "Find where your package is with the tracking number."},
		{Title: "Grocery delivery slots", URL: "https://retailer.example/slots", Content: "Book a delivery slot for this week's shop."},
	}
	kept, skipped := rankByRelevance(in, []string{"Mutex", "RWMutex", "contention"})
	if len(kept) != 0 {
		t.Errorf("kept noise rather than reporting no evidence: %+v", kept)
	}
	if len(skipped) != 2 {
		t.Errorf("rejections not reported: %+v", skipped)
	}
}

// The planner qualifies identifiers ("sync.RWMutex") that pages often write
// bare: the sync package's own documentation scored zero against them.
func TestRelevanceMatchesQualifiedIdentifiersBare(t *testing.T) {
	terms := []string{"sync.Mutex", "sync.RWMutex"}
	if got := relevance(foldAll(terms), "sync package - sync - Go Packages",
		"A RWMutex.RLock cannot be upgraded into a RWMutex.Lock"); got != 1 {
		t.Errorf("bare identifiers scored %.2f, want 1", got)
	}
	// A short last segment is not a stand-in for the whole term.
	if got := relevance(foldAll([]string{"google.com", "node.js"}), "Comments on JSON", ""); got != 0 {
		t.Errorf("short segments matched: %.2f", got)
	}
}

// "Go" is inside "good", "ago" and "Google": as a term it let every page
// clear the floor. Too short to judge, it is left out of the score.
func TestRelevanceIgnoresTermsTooShortToMatch(t *testing.T) {
	in := []SearchResult{{Title: "A good recipe", URL: "https://food.example/1", Content: "Cooked long ago."}}
	kept, skipped := rankByRelevance(in, []string{"Go", "RWMutex", "contention"})
	if len(kept) != 0 || len(skipped) != 1 {
		t.Errorf("a page matching only \"go\" inside other words was kept: %+v", kept)
	}
}

// Planners write phrases where they were asked for words, and a page never
// carries the phrase verbatim: "ventajas energía nuclear" rejected every page
// on "Ventajas de la energía nuclear". A phrase matches on all of its words.
func TestRelevanceMatchesPhrasesByTheirWords(t *testing.T) {
	terms := []string{"ventajas energía nuclear", "residuos radiactivos"}
	if got := relevance(foldAll(terms), "Ventajas de la energía nuclear", "Los residuos son radiactivos durante siglos."); got != 1 {
		t.Errorf("phrase terms scored %.2f, want 1", got)
	}
	// Every word must be there: sharing one word is not mentioning the phrase.
	if got := relevance(foldAll(terms), "Ventajas de viajar en tren", ""); got != 0 {
		t.Errorf("a page sharing one word of each phrase scored %.2f", got)
	}
}

// A long block mentions every query word once somewhere in its bulk; the
// sentence that is about the query must still win.
func TestExcerptPrefersAFocusedPassageOverABulkyOne(t *testing.T) {
	bulky := "Reference: " + strings.Repeat("widget node scaling cluster field value ", 60)
	focused := "Widget clusters scale nodes on a schedule."
	page := strings.Repeat("Unrelated paragraph about billing.\n\n", 30) + bulky + "\n\n" + focused + "\n\n" +
		strings.Repeat("Another unrelated paragraph.\n\n", 30)
	if got := ExcerptFor(page, []string{"widget node scaling"}, nil, 300); !strings.Contains(got, focused) {
		t.Errorf("excerpt chose the bulk over the focused passage:\n%s", got)
	}
}

func TestExcerptKeepsTheOpeningWhenNothingMatches(t *testing.T) {
	page := strings.Repeat("abcdefghij ", 500)
	if got := ExcerptFor(page, []string{"unrelated query"}, nil, 100); got != page[:100] {
		t.Errorf("no-match excerpt = %q, want the page's first 100 bytes", got)
	}
	if got := ExcerptFor("short page", []string{"anything"}, nil, 100); got != "short page" {
		t.Errorf("a page under the limit was changed: %q", got)
	}
}

// Excerpted by several queries, a page gives each query its best passage: one
// query made of all their words chose the blocks matching most words overall.
func TestExcerptForGivesEachQueryItsPassage(t *testing.T) {
	var b strings.Builder
	for i := range 30 {
		fmt.Fprintf(&b, "WidgetCloud node %d costs a dollar per hour, billed per node-hour.\n\n", i)
	}
	b.WriteString("Database Savings Plans apply to all WidgetCloud usage with a one-year commitment.\n\n")
	for i := range 30 {
		fmt.Fprintf(&b, "WidgetCloud backup %d is billed per GB-month.\n\n", i)
	}
	page := b.String()
	got := ExcerptFor(page, []string{"WidgetCloud nodes are billed per node-hour"}, []string{"Savings Plans do not apply to WidgetCloud"}, 600)
	if !strings.Contains(got, "Database Savings Plans apply") || !strings.Contains(got, "billed per node-hour") {
		t.Errorf("excerpt lacks one query's passage:\n%s", got)
	}
	if one := ExcerptFor(page, []string{"WidgetCloud node price per hour"}, nil, 600); strings.Contains(one, "Savings Plans") {
		t.Errorf("the single-query excerpt was expected to miss it (the case this fixes):\n%s", one)
	}
}

// Thirty-six claims' best blocks in one tier filled a page's excerpt with
// weak matches and pushed out the passage the page was cited for: the
// claims citing the page come first.
func TestExcerptForPutsTheCitingClaimFirst(t *testing.T) {
	var b strings.Builder
	for i := range 40 {
		fmt.Fprintf(&b, "Topic %d paragraph mentions heating item%d and cooling item%d.\n\n", i, i, i)
	}
	b.WriteString("Dual-fuel is indicated when the load exceeds 40,000 BTU/hr and the design temperature is below 5F.\n\n")
	var others []string
	for i := range 40 {
		others = append(others, fmt.Sprintf("heating item%d", i))
	}
	got := ExcerptFor(b.String(), []string{"dual-fuel load 40,000 BTU/hr design temperature 5F"}, others, 500)
	if !strings.Contains(got, "Dual-fuel is indicated") {
		t.Errorf("the citing claim's passage was pushed out:\n%s", got)
	}
}

// foldWith skips the Unicode transform when the lowered text is ASCII, on the
// assumption that the transform hands ASCII back unchanged. This holds it to
// the transform-always fold it replaced, including text that lowering turns
// into ASCII (the Kelvin sign) or out of it (a dotted capital I).
func TestFoldMatchesTheFullTransform(t *testing.T) {
	full := func(s string) string {
		out, _, err := transform.String(newFolder(), strings.ToLower(s))
		if err != nil {
			t.Fatalf("transform %q: %v", s, err)
		}
		return out
	}
	for _, s := range []string{
		"", "Iterator", "sync.RWMutex", "Go 1.23 range-over-func\n\ttabs",
		"Energía Nuclear", "naïve café", "K", "İstanbul", "ＡＢＣ",
		"日本語のテキスト", "ガギグ", "Ünïcödé and ASCII", "\x7f\x00",
	} {
		if got, want := fold(s), full(s); got != want {
			t.Errorf("fold(%q) = %q, the full transform gives %q", s, got, want)
		}
	}
}

func TestHasQueryMatchFiltersUnrelatedPages(t *testing.T) {
	page := "AcmeDB stores columnar blocks with dictionary encoding and predicate pushdown."
	if !HasQueryMatch(page, []string{"AcmeDB predicate pushdown"}) {
		t.Errorf("expected lexical match on related query")
	}
	if HasQueryMatch(page, []string{"PostgreSQL vacuum freeze autovacuum"}) {
		t.Errorf("expected no match on unrelated query")
	}
	if !HasQueryMatch(page, nil) {
		t.Errorf("empty query list should match by default")
	}
}

func TestExcerptNumberedUsesFullPageBlockIndices(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&b, "Filler section %d describing general administration notes %s.\n\n", i, strings.Repeat("padding ", 20))
	}
	b.WriteString("Target benchmark: WidgetEngine reaches 9,420 ops/sec under 16 threads.\n\n")
	b.WriteString("Caveat: benchmark excludes cold startup overhead.")
	got := ExcerptNumbered(b.String(), []string{"WidgetEngine 9,420 ops/sec"}, nil, 400, 3)
	if !strings.Contains(got, "[3.16] Target benchmark: WidgetEngine reaches 9,420 ops/sec") {
		t.Errorf("expected full-page block index [3.16] in numbered excerpt:\n%s", got)
	}
}

func TestExcerptWithRefsPinsCitedBlockAndAdjacentCaveat(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "General note %d about AcmeCache configuration parameter %d %s.\n\n", i, i, strings.Repeat("details ", 18))
	}
	// Block 21: paraphrased by claim without exact lexical match.
	b.WriteString("Default retention window is fourteen days for standard tenants.\n\n")
	// Block 22: adjacent caveat not mentioned in the claim at all.
	b.WriteString("Correction: enterprise plans override this to ninety days.\n\n")
	got := ExcerptWithRefs(b.String(), "AcmeCache retention", 400, []string{"AcmeCache keeps data for two weeks"}, []int{21}, 600)
	if !strings.Contains(got, "fourteen days") {
		t.Errorf("pinned block 21 missing:\n%s", got)
	}
	if !strings.Contains(got, "enterprise plans override this to ninety days") {
		t.Errorf("adjacent caveat block 22 missing:\n%s", got)
	}
}

func TestExcerptWithRefsKeepsSecondBlockForCitingClaim(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&b, "Unrelated section %d discussing topic %d %s.\n\n", i, i, strings.Repeat("filler ", 20))
	}
	b.WriteString("AlphaStore uses append-only segments for crash recovery.\n\n")
	b.WriteString("AlphaStore throughput measured 42,500 writes/sec on NVMe.\n\n")
	got := ExcerptWithRefs(b.String(), "AlphaStore", 400, []string{"AlphaStore uses append-only segments and reached 42,500 writes/sec on NVMe"}, nil, 500)
	if !strings.Contains(got, "append-only segments") || !strings.Contains(got, "42,500 writes/sec") {
		t.Errorf("expected both blocks of citing claim to survive:\n%s", got)
	}
}

func TestQuestionTermsExtractsDistinctiveTokens(t *testing.T) {
	cases := []struct {
		name     string
		question string
		want     []string
	}{
		{
			name:     "english interrogative and stopwords filtered",
			question: "How much did the Orion Bridge project cost?",
			want:     []string{"Orion", "Bridge", "project", "cost"},
		},
		{
			name:     "qualified identifiers preserved",
			question: "What are the trade-offs between sync.Mutex and sync.RWMutex in Go?",
			want:     []string{"trade", "offs", "sync.Mutex", "sync.RWMutex"},
		},
		{
			name:     "contractions filtered",
			question: "Why doesn't AcmeDB support nested transactions?",
			want:     []string{"AcmeDB", "support", "nested", "transactions"},
		},
		{
			name:     "non-english accents preserved and deduped by fold",
			question: "¿Cuánto costó la energía nuclear y la energia solar en Iberia?",
			want:     []string{"Cuánto", "costó", "energía", "nuclear", "solar", "Iberia"},
		},
		{
			name:     "unsegmented japanese abstains rather than keeping clause",
			question: "東京の人口は？",
			want:     nil,
		},
		{
			name:     "punctuated unsegmented japanese abstains rather than keeping clauses",
			question: "東京と大阪、人口が多いのはどちらですか？",
			want:     nil,
		},
		{
			name:     "mixed japanese with segmented latin identifiers keeps latin terms",
			question: "PostgreSQL と MySQL、どちらが速い？",
			want:     []string{"PostgreSQL", "MySQL"},
		},
		{
			name:     "short or stopword-only yields none",
			question: "What is it?",
			want:     nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := QuestionTerms(tc.question)
			if len(got) != len(tc.want) {
				t.Fatalf("QuestionTerms(%q) = %q, want %q", tc.question, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("QuestionTerms(%q)[%d] = %q, want %q (all=%q)", tc.question, i, got[i], tc.want[i], got)
				}
			}
		})
	}
}

func TestTermOverlapScoresDistinctiveTermsAndAbstains(t *testing.T) {
	terms := QuestionTerms("How much did the Orion Bridge project cost?")
	if got := TermOverlap("The Orion Bridge project cost 420 million credits.", terms); got <= 0 {
		t.Errorf("on-topic page scored %.2f, want > 0", got)
	}
	// Stopwords alone must not create overlap with an off-topic page.
	if got := TermOverlap("How much did the bakery charge for what was in the window?", terms); got != 0 {
		t.Errorf("off-topic page with stopwords scored %.2f, want 0", got)
	}
	// Qualified identifiers match their bare last segment.
	idTerms := QuestionTerms("How does sync.RWMutex handle writer starvation?")
	if got := TermOverlap("RWMutex blocks readers when a writer waits.", idTerms); got <= 0 {
		t.Errorf("bare identifier page scored %.2f, want > 0", got)
	}
	// Non-English accents match unaccented spellings.
	esTerms := QuestionTerms("¿Cuánto costó la energía nuclear?")
	if got := TermOverlap("La energia nuclear tuvo un costo elevado.", esTerms); got <= 0 {
		t.Errorf("unaccented Spanish page scored %.2f, want > 0", got)
	}
	// Fewer than minDistinctiveTerms abstains (returns 1) rather than dropping.
	for _, few := range [][]string{nil, {"Valkey"}, {"東京の人口は"}, {"Go", "Valkey"}} {
		if got := TermOverlap("Completely unrelated text.", few); got != 1 {
			t.Errorf("TermOverlap with %q = %.2f, want 1 (abstain)", few, got)
		}
	}
}

func TestQuestionTermsFiltersOffTopicSearchResults(t *testing.T) {
	terms := QuestionTerms("What is the payload capacity of the Borealis cargo glider?")
	in := []SearchResult{
		{Title: "Spring nursery bulb prices", URL: "https://nursery.example/bulbs", Content: "Seasonal flower bulbs delivered weekly."},
		{Title: "Borealis glider technical sheet", URL: "https://aero.example/borealis", Content: "The Borealis cargo glider carries a 900 kg payload."},
		{Title: "Local bus timetable", URL: "https://transit.example/bus", Content: "Weekday departures every fifteen minutes."},
	}
	kept, skipped := rankByRelevance(in, terms)
	if len(kept) != 1 || kept[0].URL != "https://aero.example/borealis" {
		t.Fatalf("kept = %+v, want only borealis page", kept)
	}
	if len(skipped) != 2 {
		t.Errorf("skipped = %d, want 2 off-topic results", len(skipped))
	}
}

// Canonically equivalent NFC and NFD spellings must produce the same terms,
// search relevance decisions, and page overlap scores.
func TestQuestionTermsMatchesNFCAndNFDSpellings(t *testing.T) {
	nfc := "Âge moyen ?"
	nfd := "A\u0302ge moyen ?"
	nfcTerms := QuestionTerms(nfc)
	nfdTerms := QuestionTerms(nfd)
	if !slices.Equal(nfcTerms, nfdTerms) || len(nfcTerms) != 2 {
		t.Fatalf("NFC terms = %q, NFD terms = %q; want identical 2-term slice", nfcTerms, nfdTerms)
	}
	relevant := "L'age moyen des conducteurs est de 41 ans."
	unrelated := "Horaires d'ouverture de la boulangerie locale."
	for _, terms := range [][]string{nfcTerms, nfdTerms} {
		if got := TermOverlap(relevant, terms); got <= 0 {
			t.Errorf("relevant page scored %.2f for %q, want > 0", got, terms)
		}
		if got := TermOverlap(unrelated, terms); got != 0 {
			t.Errorf("unrelated page scored %.2f for %q, want 0", got, terms)
		}
		kept, skipped := rankByRelevance([]SearchResult{
			{Title: "Boulangerie", URL: "https://shop.example/bread", Content: unrelated},
			{Title: "Statistiques", URL: "https://stats.example/age", Content: relevant},
		}, terms)
		if len(kept) != 1 || kept[0].URL != "https://stats.example/age" || len(skipped) != 1 {
			t.Errorf("rankByRelevance(%q): kept=%+v skipped=%+v", terms, kept, skipped)
		}
	}
}

// Instant mode extracts all distinctive question terms (often 6+), so a sparse
// relevant hit matching 1 of 7 terms must not be rejected by checked mode's
// 20% planner floor, while checked mode keeps its 20% floor unchanged.
func TestInstantSearchKeepsSparseRelevantHitWithManyTerms(t *testing.T) {
	q := "How fast does the Borealis cargo glider fly in cold weather?"
	terms := QuestionTerms(q)
	if len(terms) < 6 {
		t.Fatalf("QuestionTerms(%q) = %q, want >= 6 terms", q, terms)
	}
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "Spring nursery bulb prices", "url": "https://nursery.example/bulbs", "content": "Seasonal bulbs delivered weekly."},
		{"title": "Borealis", "url": "https://aero.example/borealis", "content": ""},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil // keep snippet/title without live HTTP fetch
	st.MaxURLsPerQuery = 2

	// Instant search context keeps the sparse 1/7 hit and drops the 0/7 hit.
	res, err := st.Search(WithAnyTermMatch(context.Background()), q, terms)
	if err != nil {
		t.Fatalf("instant search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://aero.example/borealis" {
		t.Fatalf("instant URLsFound = %q, want only borealis hit", res.URLsFound)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].URL != "https://nursery.example/bulbs" {
		t.Errorf("instant Skipped = %+v, want only nursery noise", res.Skipped)
	}

	// Checked mode preserves the 20% minRelevance cutoff (1/7 < 0.2).
	checkedKept, checkedSkipped := rankByRelevance([]SearchResult{
		{Title: "Spring nursery bulb prices", URL: "https://nursery.example/bulbs", Content: "Seasonal bulbs delivered weekly."},
		{Title: "Borealis", URL: "https://aero.example/borealis", Content: ""},
	}, terms)
	if len(checkedKept) != 0 || len(checkedSkipped) != 2 {
		t.Errorf("checked mode rankByRelevance: kept=%+v skipped=%+v, want 0 kept / 2 skipped", checkedKept, checkedSkipped)
	}

	// With both a sparse and a richer hit, instant mode still ranks richer first.
	richKept, _ := rankByRelevanceAny([]SearchResult{
		{Title: "Borealis", URL: "https://aero.example/sparse", Content: ""},
		{Title: "Borealis cargo glider cold weather speeds", URL: "https://aero.example/rich", Content: "Cruise speed in cold weather."},
	}, terms)
	if len(richKept) != 2 || richKept[0].URL != "https://aero.example/rich" {
		t.Errorf("instant ranking = %+v, want rich hit ranked first", richKept)
	}
}

// Punctuation in an unsegmented script (Japanese) must not split a sentence
// into two clause-long "terms" that cause both search ranking and post-fetch
// overlap filtering to reject directly relevant pages.
func TestPunctuatedJapaneseQuestionAbstainsAtBothStages(t *testing.T) {
	q := "東京と大阪、人口が多いのはどちらですか？"
	page := "東京都の人口は約1400万人です。大阪府の人口は約880万人です。"
	terms := QuestionTerms(q)
	if len(terms) != 0 {
		t.Fatalf("QuestionTerms(%q) = %q, want empty so unsegmented clauses abstain", q, terms)
	}
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "日本の都市人口", "url": "https://stats.example/jp-pop", "content": page},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil
	st.MaxURLsPerQuery = 2

	res, err := st.Search(WithAnyTermMatch(context.Background()), q, terms)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://stats.example/jp-pop" || len(res.Skipped) != 0 {
		t.Errorf("search dropped relevant Japanese page: urls=%q skipped=%+v", res.URLsFound, res.Skipped)
	}
	if got := TermOverlap(page, terms); got <= 0 {
		t.Errorf("TermOverlap rejected relevant Japanese page: %.2f", got)
	}
}

// Punctuation-bearing identifiers such as C++ and C# must survive instant
// term extraction and match in both search and fetched page overlap, while
// checked-mode rankByRelevance keeps its existing judgeable (>=3 bytes) rule.
func TestQuestionTermsPreservesSymbolIdentifiers(t *testing.T) {
	cppQ := "How does C++ manage heap allocation?"
	cppTerms := QuestionTerms(cppQ)
	if !slices.Contains(cppTerms, "C++") {
		t.Fatalf("QuestionTerms(%q) = %q, want C++ preserved", cppQ, cppTerms)
	}
	cppPage := "C++ operator new obtains storage, and operator delete releases it."
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "Nursery prices", "url": "https://nursery.example/bulbs", "content": "Seasonal bulbs delivered weekly."},
		{"title": "C++", "url": "https://docs.example/cpp", "content": cppPage},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil
	st.MaxURLsPerQuery = 2
	res, err := st.Search(WithAnyTermMatch(context.Background()), cppQ, cppTerms)
	if err != nil {
		t.Fatalf("instant search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://docs.example/cpp" {
		t.Fatalf("instant URLsFound = %q, want only C++ hit", res.URLsFound)
	}
	if got := TermOverlap(cppPage, cppTerms); got <= 0 {
		t.Errorf("TermOverlap rejected C++ page: %.2f", got)
	}

	csQ := "How does C# handle async tasks?"
	csTerms := QuestionTerms(csQ)
	if !slices.Contains(csTerms, "C#") {
		t.Fatalf("QuestionTerms(%q) = %q, want C# preserved", csQ, csTerms)
	}
	csPage := "C# awaits continuations on the synchronization context."
	kept, skipped := rankByRelevanceAny([]SearchResult{
		{Title: "Nursery prices", URL: "https://nursery.example/bulbs", Content: "Seasonal bulbs."},
		{Title: "C#", URL: "https://docs.example/cs", Content: ""},
	}, csTerms)
	if len(kept) != 1 || kept[0].URL != "https://docs.example/cs" || len(skipped) != 1 {
		t.Errorf("rankByRelevanceAny(C#): kept=%+v skipped=%+v", kept, skipped)
	}
	if got := TermOverlap(csPage, csTerms); got <= 0 {
		t.Errorf("TermOverlap rejected C# page: %.2f", got)
	}

	// Checked mode's judgeable rule remains unchanged (2-byte terms excluded).
	if len(judgeable([]string{"C#", "mutex"})) != 1 {
		t.Errorf("checked judgeable changed for 2-byte term: %q", judgeable([]string{"C#", "mutex"}))
	}
}

// Significant leading punctuation such as the dot in ".NET" must stay attached
// in instant mode so ".NET" matches .NET pages without admitting unrelated
// "internet" pages via substring matching on "net".
func TestQuestionTermsPreservesLeadingDotIdentifier(t *testing.T) {
	q := "How does .NET manage heap allocation?"
	terms := QuestionTerms(q)
	if !slices.Contains(terms, ".NET") {
		t.Fatalf("QuestionTerms(%q) = %q, want .NET preserved", q, terms)
	}
	dotNetPage := "The .NET runtime collects short-lived objects in generation zero."
	internetPage := "Fast internet for rural homes with satellite dishes."
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "Rural broadband", "url": "https://isp.example/rural", "content": internetPage},
		{"title": ".NET overview", "url": "https://docs.example/dotnet", "content": dotNetPage},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil
	st.MaxURLsPerQuery = 2

	res, err := st.Search(WithAnyTermMatch(context.Background()), q, terms)
	if err != nil {
		t.Fatalf("instant search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://docs.example/dotnet" {
		t.Fatalf("instant URLsFound = %q, want only .NET hit", res.URLsFound)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].URL != "https://isp.example/rural" {
		t.Errorf("instant Skipped = %+v, want rural internet page skipped", res.Skipped)
	}
	if got := TermOverlap(dotNetPage, terms); got <= 0 {
		t.Errorf("TermOverlap rejected .NET page: %.2f", got)
	}
	if got := TermOverlap(internetPage, terms); got != 0 {
		t.Errorf("TermOverlap admitted unrelated internet page: %.2f", got)
	}
}

// Standalone dot-prefixed identifiers with a >=4-char suffix (".local") must
// match at their dot — including inside hostnames such as "printer.local" —
// while rejecting both bare "local" and longer identifiers such as
// ".localization" at both stages, and preserving qualified-name suffix matching
// for names such as "sync.RWMutex".
func TestInstantMatchingRequiresLeadingDotForDotPrefixedIdentifiers(t *testing.T) {
	q := "How are .local names resolved?"
	terms := QuestionTerms(q)
	if !slices.Contains(terms, ".local") {
		t.Fatalf("QuestionTerms(%q) = %q, want .local preserved", q, terms)
	}
	hostnamePage := "Connect to printer.local via multicast DNS."
	bareLocalPage := "A local garden club meets on Saturdays."
	longerDotPage := "The .localization setting enables translations."
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "Garden club", "url": "https://garden.example/club", "content": bareLocalPage},
		{"title": "Translations", "url": "https://i18n.example/config", "content": longerDotPage},
		{"title": "mDNS guide", "url": "https://net.example/mdns", "content": hostnamePage},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil
	st.MaxURLsPerQuery = 3

	res, err := st.Search(WithAnyTermMatch(context.Background()), q, terms)
	if err != nil {
		t.Fatalf("instant search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://net.example/mdns" {
		t.Fatalf("instant URLsFound = %q, want only printer.local hit", res.URLsFound)
	}
	if len(res.Skipped) != 2 {
		t.Errorf("instant Skipped = %+v, want bare local and .localization skipped", res.Skipped)
	}
	if got := TermOverlap(hostnamePage, terms); got <= 0 {
		t.Errorf("TermOverlap rejected printer.local page: %.2f", got)
	}
	if got := TermOverlap(bareLocalPage, terms); got != 0 {
		t.Errorf("TermOverlap admitted bare local page: %.2f", got)
	}
	if got := TermOverlap(longerDotPage, terms); got != 0 {
		t.Errorf("TermOverlap admitted .localization page: %.2f", got)
	}
	// Qualified identifiers still match their bare last segment in instant mode.
	idTerms := QuestionTerms("How does sync.RWMutex handle writer starvation?")
	if got := TermOverlap("RWMutex blocks readers when a writer waits.", idTerms); got <= 0 {
		t.Errorf("qualified identifier bare-segment match regressed: %.2f", got)
	}
}

// Instant matching must require a word/identifier start boundary so inner
// substrings such as "bats" inside "acrobats" do not pass either search or
// fetched-page overlap, while inflections and genuine matches still pass.
func TestInstantMatchingRequiresWordStartBoundary(t *testing.T) {
	q := "How do bats echolocate?"
	terms := QuestionTerms(q)
	if !slices.Equal(terms, []string{"bats", "echolocate"}) {
		t.Fatalf("QuestionTerms(%q) = %q, want [bats echolocate]", q, terms)
	}
	circusPage := "Acrobats train for circus shows every afternoon."
	batPage := "Bats emit ultrasonic pulses to locate insects in flight."
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "Acrobats train for circus shows", "url": "https://circus.example/acrobats", "content": circusPage},
		{"title": "Nocturnal bats", "url": "https://bio.example/bats", "content": batPage},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil
	st.MaxURLsPerQuery = 2

	res, err := st.Search(WithAnyTermMatch(context.Background()), q, terms)
	if err != nil {
		t.Fatalf("instant search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://bio.example/bats" {
		t.Fatalf("instant URLsFound = %q, want only bat page", res.URLsFound)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].URL != "https://circus.example/acrobats" {
		t.Errorf("instant Skipped = %+v, want acrobats page skipped", res.Skipped)
	}
	if got := TermOverlap(circusPage, terms); got != 0 {
		t.Errorf("TermOverlap admitted acrobats page: %.2f", got)
	}
	if got := TermOverlap(batPage, terms); got <= 0 {
		t.Errorf("TermOverlap rejected bat page: %.2f", got)
	}
	// Inflections (prefix matches at a word start) still match.
	inflectTerms := QuestionTerms("How does sync.Mutex handle lock contention?")
	if got := TermOverlap("Mutexes serialize critical sections cleanly.", inflectTerms); got <= 0 {
		t.Errorf("inflection match regressed: %.2f", got)
	}
}

// Instant matching must accept complete words and recognized inflections in
// either direction ("bat" <-> "bats") while rejecting unrelated words sharing
// a prefix ("bat" vs "batch") at both search and fetched-page stages.
func TestInstantMatchingRejectsUnrelatedPrefixAndMatchesInflections(t *testing.T) {
	// Singular question "bat" must reject "batch" and keep "bats".
	singQ := "How does a bat echolocate?"
	singTerms := QuestionTerms(singQ)
	batchPage := "Batch jobs run at midnight on the scheduler."
	batsPage := "Bats emit ultrasonic pulses in complete darkness."
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "Batch processing", "url": "https://jobs.example/batch", "content": batchPage},
		{"title": "Nocturnal bats", "url": "https://bio.example/bats", "content": batsPage},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil
	st.MaxURLsPerQuery = 2

	res, err := st.Search(WithAnyTermMatch(context.Background()), singQ, singTerms)
	if err != nil {
		t.Fatalf("singular instant search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://bio.example/bats" {
		t.Fatalf("singular URLsFound = %q, want only bats hit", res.URLsFound)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].URL != "https://jobs.example/batch" {
		t.Errorf("singular Skipped = %+v, want batch hit skipped", res.Skipped)
	}
	if got := TermOverlap(batchPage, singTerms); got != 0 {
		t.Errorf("TermOverlap admitted batch page for bat question: %.2f", got)
	}
	if got := TermOverlap(batsPage, singTerms); got <= 0 {
		t.Errorf("TermOverlap rejected bats page for bat question: %.2f", got)
	}

	// Plural question "bats" must match singular "bat" at both stages.
	plurQ := "How do bats echolocate?"
	plurTerms := QuestionTerms(plurQ)
	singBatPage := "A bat emits ultrasonic pulses to locate insects."
	srv2 := newSearXNGServer(t, []map[string]any{
		{"title": "Batch processing", "url": "https://jobs.example/batch", "content": batchPage},
		{"title": "Bat acoustics", "url": "https://bio.example/bat", "content": singBatPage},
	})
	st2 := newSearchTools(srv2.URL, "", 5*time.Second)
	st2.Scraper = nil
	st2.MaxURLsPerQuery = 2

	res2, err := st2.Search(WithAnyTermMatch(context.Background()), plurQ, plurTerms)
	if err != nil {
		t.Fatalf("plural instant search failed: %v", err)
	}
	if len(res2.URLsFound) != 1 || res2.URLsFound[0] != "https://bio.example/bat" {
		t.Fatalf("plural URLsFound = %q, want only singular bat hit", res2.URLsFound)
	}
	if got := TermOverlap(singBatPage, plurTerms); got <= 0 {
		t.Errorf("TermOverlap rejected singular bat page for bats question: %.2f", got)
	}
}

// Space-delimited scripts with Unicode spacing combining marks (such as
// Devanagari vowel signs) must keep marks inside word tokens consistently
// across extraction and instant matching at both search and fetched-page
// stages.
func TestInstantMatchingPreservesUnicodeSpacingMarks(t *testing.T) {
	q := "किताब कहानी"
	terms := QuestionTerms(q)
	if !slices.Equal(terms, []string{"किताब", "कहानी"}) {
		t.Fatalf("QuestionTerms(%q) = %q, want [किताब कहानी]", q, terms)
	}
	matchPage := "यह किताब कहानी संग्रह है।"
	unrelatedPage := "आज मौसम बहुत साफ है।"
	srv := newSearXNGServer(t, []map[string]any{
		{"title": "मौसम", "url": "https://weather.example/hi", "content": unrelatedPage},
		{"title": "किताब कहानी", "url": "https://books.example/hi", "content": matchPage},
	})
	st := newSearchTools(srv.URL, "", 5*time.Second)
	st.Scraper = nil
	st.MaxURLsPerQuery = 2

	res, err := st.Search(WithAnyTermMatch(context.Background()), q, terms)
	if err != nil {
		t.Fatalf("Hindi instant search failed: %v", err)
	}
	if len(res.URLsFound) != 1 || res.URLsFound[0] != "https://books.example/hi" {
		t.Fatalf("Hindi URLsFound = %q, want only books hit", res.URLsFound)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].URL != "https://weather.example/hi" {
		t.Errorf("Hindi Skipped = %+v, want weather hit skipped", res.Skipped)
	}
	if got := TermOverlap(matchPage, terms); got <= 0 {
		t.Errorf("TermOverlap rejected exact Hindi page: %.2f", got)
	}
	if got := TermOverlap(unrelatedPage, terms); got != 0 {
		t.Errorf("TermOverlap admitted unrelated Hindi page: %.2f", got)
	}
}
