package tools

import (
	"fmt"
	"strings"
	"testing"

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
