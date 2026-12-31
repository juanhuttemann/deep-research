package tools

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// Relevance ranking for search results.
//
// A metasearch engine answers the query it was given with whatever its
// backends return, and those backends disagree wildly on a long technical
// question: a real run asking about two Go locking primitives came back with
// wholesale plant listings, a video channel and a trade-mark registry notice
// ranked *above* the articles that answered it. Trusting that ranking
// meant the per-query budget was spent before the useful pages were reached,
// and the noise was then scraped, counted as evidence and cited.
//
// Ranking here is deliberately lexical and local: no extra model call on a
// pipeline that already pays for several, and no dependency on an engine
// being configured well. What it matches is not taken from the query: the
// planner names, per sub-topic and in the question's language, the terms a
// relevant page must mention. Guessing them from the query's own words took
// English stopword lists that grew with every noisy run, and on any other
// language they kept function words and split accented ones apart.

// minRelevance is the floor a result must clear to be worth fetching. With the
// planner's two to five terms it rejects exactly the pages that mention none
// of them. The terms are distinctive by instruction, so one is already a real
// link to the question, and noiseCorpus in the tests holds that calibration.
// ponytail: one term in five clears it; raise it if a broad term such as a
// country name starts admitting noise.
const minRelevance = 0.2

// minDistinctiveTerms is the least a result set must be judged against. The
// terms come from the planner; a plan without them (its fallback, or a model
// that skipped the field) leaves the engine order standing rather than
// judging every page on one word. Note this is the *only* abstain: once a
// query is judgeable, rejecting every result is a real verdict, and reporting
// no evidence beats citing whatever ranked first.
const minDistinctiveTerms = 2

// fold lower-cases s and strips its combining marks, so "energía" matches the
// "Energia" a page title spelled without accents. It is the folding search
// analyzers apply, and like theirs it runs on both sides of a match: a script
// it alters (Japanese voiced kana lose their marks too) still matches itself.
func fold(s string) string {
	// Checked before newFolder, whose buffers are the cost asciiFold avoids.
	lower, ok := asciiFold(s)
	if ok {
		return lower
	}
	return transformFold(newFolder(), lower)
}

// newFolder is the transformer fold applies. Building one allocates its
// buffers, which costs more than folding a paragraph, so a caller folding a
// whole page builds one and passes it to foldWith for every block. It is not
// safe for concurrent use.
func newFolder() transform.Transformer {
	return transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
}

// foldWith is fold with the transformer t, which transform.String resets.
func foldWith(t transform.Transformer, s string) string {
	lower, ok := asciiFold(s)
	if ok {
		return lower
	}
	return transformFold(t, lower)
}

// transformFold strips the combining marks from lower, already lower-cased.
func transformFold(t transform.Transformer, lower string) string {
	if out, _, err := transform.String(t, lower); err == nil {
		return out
	}
	return lower
}

// asciiFold is s lower-cased, and whether that is already its fold. ASCII has
// no combining marks, so the transform would hand it back unchanged: most
// terms, snippets and English paragraphs skip it. Folding an eight-letter
// word through it cost 8 KB in seven allocations.
func asciiFold(s string) (string, bool) {
	lower := strings.ToLower(s)
	for i := range len(lower) {
		if lower[i] >= utf8.RuneSelf {
			return lower, false
		}
	}
	return lower, true
}

// ScoredResult pairs a search result with its relevance to the query, so the
// caller can report why a result was dropped rather than silently losing it.
type ScoredResult struct {
	SearchResult
	Score float64
}

// relevance is the share of the terms that the result's title and snippet
// mention. Substring matching is intentional: it costs nothing, absorbs
// morphology ("mutexes", "read-heavy") and needs no word boundaries, which
// CJK text does not mark.
//
// The terms come folded (see foldAll): a query's terms are folded once for
// all of its results, and folding them again for every result was most of
// ranking's cost.
func relevance(terms []string, title, snippet string) float64 {
	if len(terms) == 0 {
		return 1 // nothing to judge against: keep the result
	}
	return mentionedShare(terms, fold(title+" "+snippet))
}

// mentionedShare is the share of terms that folded text mentions.
func mentionedShare(terms []string, text string) float64 {
	matched := 0
	for _, t := range terms {
		if mentions(text, t) {
			matched++
		}
	}
	return float64(matched) / float64(len(terms))
}

func foldAll(terms []string) []string {
	out := make([]string, len(terms))
	for i, t := range terms {
		out[i] = fold(t)
	}
	return out
}

// PageScorer judges pages against one query as a search result is judged:
// the share of the query's words a page mentions. The words are folded once
// (queryWords), and every page with one transformer: asked page by page, a
// run's fifty pages built fifty transformers on every search of them. It is
// not safe for concurrent use.
type PageScorer struct {
	terms []string
	t     transform.Transformer
}

// NewPageScorer is a PageScorer for query.
func NewPageScorer(query string) *PageScorer {
	t := newFolder()
	return &PageScorer{terms: queryWords(t, query), t: t}
}

// Score is the share of the query's words that page mentions.
func (s *PageScorer) Score(page string) float64 {
	if len(s.terms) == 0 {
		return 1
	}
	return mentionedShare(s.terms, foldWith(s.t, " "+page))
}

// questionStopwords are English function words, interrogatives and common
// question-framing words of three or more bytes. Filtered when deriving
// relevance terms directly from a question (instant mode) so off-topic pages
// mentioning only generic words do not clear lexical overlap checks;
// non-English scripts are left untouched because they never match these keys.
var questionStopwords = map[string]bool{
	"what": true, "which": true, "who": true, "whom": true, "whose": true,
	"where": true, "when": true, "why": true, "how": true,
	"the": true, "this": true, "that": true, "these": true, "those": true,
	"some": true, "any": true, "all": true, "both": true, "each": true,
	"every": true, "few": true, "more": true, "most": true, "other": true,
	"such": true, "much": true, "many": true, "several": true,
	"you": true, "your": true, "yours": true, "she": true, "her": true,
	"hers": true, "him": true, "his": true, "its": true, "our": true,
	"ours": true, "they": true, "them": true, "their": true, "theirs": true,
	"myself": true, "yourself": true, "itself": true, "ourselves": true,
	"themselves": true, "someone": true, "anyone": true, "everyone": true,
	"something": true, "anything": true, "everything": true, "nothing": true,
	"are": true, "was": true, "were": true, "been": true, "being": true,
	"have": true, "has": true, "had": true, "having": true,
	"does": true, "did": true, "doing": true, "done": true,
	"can": true, "could": true, "will": true, "would": true,
	"shall": true, "should": true, "may": true, "might": true, "must": true,
	"don": true, "doesn": true, "didn": true, "isn": true, "aren": true,
	"wasn": true, "weren": true, "won": true, "haven": true, "hasn": true,
	"hadn": true, "couldn": true, "shouldn": true, "wouldn": true,
	"and": true, "but": true, "nor": true, "yet": true, "for": true,
	"not": true, "with": true, "from": true, "into": true, "onto": true,
	"upon": true, "about": true, "above": true, "after": true, "again": true,
	"against": true, "between": true, "through": true, "during": true,
	"before": true, "under": true, "over": true, "out": true, "off": true,
	"then": true, "than": true, "there": true, "here": true, "very": true,
	"just": true, "only": true, "also": true, "even": true, "still": true,
	"too": true, "because": true, "until": true, "while": true, "whether": true,
	"either": true, "neither": true, "though": true, "although": true,
	"since": true, "without": true, "within": true, "across": true, "among": true,
	"around": true, "behind": true, "below": true, "beside": true, "beyond": true,
	"near": true, "toward": true, "towards": true, "via": true, "per": true,
	"etc": true, "e.g": true, "i.e": true, "one": true, "own": true,
	"now": true, "new": true, "way": true, "use": true, "used": true,
	"using": true, "get": true, "got": true, "see": true, "say": true,
	"said": true, "make": true, "made": true, "take": true, "give": true,
	"tell": true, "explain": true, "describe": true, "please": true,
}

// unsegmentedScripts are writing systems that do not separate words with
// spaces. Without a morphological segmenter, splitting on punctuation turns
// whole clauses into "terms" that almost never appear verbatim in relevant
// pages, so QuestionTerms skips tokens in these scripts and lets relevance
// abstain unless at least two reliably segmented terms exist.
var unsegmentedScripts = []*unicode.RangeTable{
	unicode.Han,
	unicode.Hiragana,
	unicode.Katakana,
	unicode.Thai,
	unicode.Lao,
	unicode.Khmer,
	unicode.Myanmar,
	unicode.Tibetan,
}

func hasUnsegmentedRune(s string) bool {
	for _, r := range s {
		if unicode.In(r, unsegmentedScripts...) {
			return true
		}
	}
	return false
}

// isWordRune reports whether r belongs inside a word token (letters, marks
// including spacing combining marks such as Devanagari vowel signs, and
// digits). Shared by QuestionTerms and instant matching so extraction and
// word-boundary scanning never disagree on scripts with spacing marks.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r)
}

// QuestionTerms extracts distinctive lexical tokens from a question for
// relevance ranking and post-fetch overlap checks when no planner ran
// (instant mode). Normalizes to NFC before tokenizing and keeps combining
// marks attached so canonically equivalent spellings yield identical terms,
// skips unsegmented-script clauses that cannot be split into words locally,
// and preserves accents and symbol/qualified identifiers (e.g. ".NET", "C++",
// "C#", "sync.RWMutex") while deduplicating by folded form.
func QuestionTerms(question string) []string {
	t := newFolder()
	seen := map[string]bool{}
	var out []string
	for _, raw := range strings.FieldsFunc(norm.NFC.String(question), func(r rune) bool {
		return !isWordRune(r) && r != '.' && r != '_' && r != '+' && r != '#'
	}) {
		tok := cleanInstantToken(raw)
		if tok == "" || hasUnsegmentedRune(tok) {
			continue
		}
		f := foldWith(t, tok)
		if !isInstantTerm(f) || questionStopwords[f] || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, tok)
	}
	return out
}

// cleanInstantToken strips sentence-boundary punctuation while preserving
// significant identifier punctuation: a single leading dot (".NET", ".env"),
// underscores ("__init__", "foo_bar"), internal dots ("sync.RWMutex"), and
// trailing '+'/'#' ("C++", "C#").
func cleanInstantToken(raw string) string {
	tok := strings.TrimLeft(raw, "+#")
	if strings.HasPrefix(tok, "..") {
		tok = strings.TrimLeft(tok, ".")
	}
	tok = strings.TrimRight(tok, ".")
	for _, r := range tok {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return tok
		}
	}
	return ""
}

// isInstantTerm reports whether folded token f is distinctive enough for
// instant-mode matching: at least three bytes (matching judgeable), or a
// two-byte hash-suffixed identifier such as "c#" or "f#" that cannot match
// inside ordinary words.
func isInstantTerm(f string) bool {
	return len(f) >= 3 || (len(f) == 2 && strings.HasSuffix(f, "#"))
}

// judgeableInstant keeps terms usable by instant-mode ranking and page
// overlap, preserving distinctive symbol-bearing identifiers such as "C#"
// alongside standard >=3-byte terms without altering checked-mode judgeable.
func judgeableInstant(terms []string) []string {
	var out []string
	for _, t := range terms {
		if isInstantTerm(fold(t)) {
			out = append(out, t)
		}
	}
	return out
}

// TermOverlap is the share of distinctive terms that content mentions.
// Like rankByRelevance, it abstains (returns 1) when fewer than
// minDistinctiveTerms judgeable terms are available.
func TermOverlap(content string, terms []string) float64 {
	terms = judgeableInstant(terms)
	if len(terms) < minDistinctiveTerms {
		return 1
	}
	return mentionedShareWith(foldAll(terms), fold(content), containsInstantWord)
}

// mentions reports whether folded text contains the folded term. A phrase
// counts when every one of its words does, in any order — a search engine's
// AND query: planners write "ventajas energía nuclear" and pages say
// "ventajas de la energía nuclear". Requiring more words can only reject, so
// a common one inside a phrase never admits a page.
func mentions(text, term string) bool {
	return mentionsWith(text, term, containsWord)
}

func mentionsWith(text, term string, match func(text, w string) bool) bool {
	for _, w := range strings.Fields(term) {
		if !match(text, w) {
			return false
		}
	}
	return true
}

func mentionedShareWith(terms []string, text string, match func(text, w string) bool) float64 {
	matched := 0
	for _, t := range terms {
		if mentionsWith(text, t, match) {
			matched++
		}
	}
	return float64(matched) / float64(len(terms))
}

// containsWord is a substring match that also lets a qualified identifier
// count by its last segment: the planner writes "sync.RWMutex", and the
// package's own documentation says "RWMutex.RLock". A segment under four
// characters is too common to stand alone ("com", "js").
func containsWord(text, w string) bool {
	if strings.Contains(text, w) {
		return true
	}
	i := strings.LastIndexAny(w, "._:/")
	return i >= 0 && utf8.RuneCountInString(w[i+1:]) >= 4 && strings.Contains(text, w[i+1:])
}

// containsInstantWord matches complete words or recognized inflections in
// either direction so instant mode does not admit unrelated words sharing a
// prefix or inner substring ("bat" vs "batch", "bats" vs "acrobats") while
// keeping singular/plural and verb inflections ("bat" <-> "bats", "mutex" <->
// "mutexes") and qualified-name suffix matching ("sync.RWMutex" -> "RWMutex",
// i > 0). Standalone dot-prefixed identifiers (".local", ".NET") match at
// their dot — including inside hostnames such as "printer.local" — and require
// an end boundary so ".local" does not match ".localization" or bare "local".
func containsInstantWord(text, w string) bool {
	if strings.HasPrefix(w, ".") {
		return containsDotPrefixed(text, w)
	}
	if strings.ContainsAny(w, "+#") {
		return containsSymbolWord(text, w)
	}
	if strings.ContainsAny(w, "._") {
		if containsExactBounded(text, w) {
			return true
		}
		i := strings.LastIndexAny(w, "._:/")
		return i > 0 && utf8.RuneCountInString(w[i+1:]) >= 4 && containsInflectedWord(text, w[i+1:])
	}
	return containsInflectedWord(text, w)
}

// containsSymbolWord matches a symbol-bearing identifier ("c++", "c#") at a
// word start boundary and non-letter/non-mark end boundary (so "c++20" still
// matches).
func containsSymbolWord(text, w string) bool {
	for off := 0; off < len(text); {
		idx := strings.Index(text[off:], w)
		if idx < 0 {
			return false
		}
		pos := off + idx
		end := pos + len(w)
		endOK := end == len(text)
		if !endOK {
			next, _ := utf8.DecodeRuneInString(text[end:])
			endOK = !unicode.IsLetter(next) && !unicode.IsMark(next)
		}
		if isStartBoundary(text, pos) && endOK {
			return true
		}
		off = pos + 1
	}
	return false
}

// containsExactBounded reports whether text contains w bounded on both sides
// by non-word runes.
func containsExactBounded(text, w string) bool {
	for off := 0; off < len(text); {
		idx := strings.Index(text[off:], w)
		if idx < 0 {
			return false
		}
		pos := off + idx
		end := pos + len(w)
		if isStartBoundary(text, pos) && isEndBoundary(text, end) {
			return true
		}
		off = pos + 1
	}
	return false
}

func isStartBoundary(text string, pos int) bool {
	if pos == 0 {
		return true
	}
	prev, _ := utf8.DecodeLastRuneInString(text[:pos])
	return !isWordRune(prev)
}

func isEndBoundary(text string, end int) bool {
	if end == len(text) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(text[end:])
	return !isWordRune(next)
}

// containsInflectedWord scans word tokens (letters, marks, digits) in text and
// reports whether any matches w exactly or as a recognized inflection in
// either direction.
func containsInflectedWord(text, w string) bool {
	for i := 0; i < len(text); {
		r, sz := utf8.DecodeRuneInString(text[i:])
		if !isWordRune(r) {
			i += sz
			continue
		}
		start := i
		for i < len(text) {
			r, sz = utf8.DecodeRuneInString(text[i:])
			if !isWordRune(r) {
				break
			}
			i += sz
		}
		if inflectionMatch(w, text[start:i]) {
			return true
		}
	}
	return false
}

// inflectionMatch reports whether folded words a and b are identical or
// regular inflections of each other (s, es, ed, d after e, ing with optional
// dropped silent e, and y <-> ies/ied).
func inflectionMatch(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if strings.HasPrefix(b, a) {
		switch b[len(a):] {
		case "s", "es", "ed", "ing":
			return true
		case "d":
			return strings.HasSuffix(a, "e")
		}
	}
	if strings.HasSuffix(a, "e") && b == a[:len(a)-1]+"ing" {
		return true
	}
	if strings.HasSuffix(a, "y") && (b == a[:len(a)-1]+"ies" || b == a[:len(a)-1]+"ied") {
		return true
	}
	return false
}

// containsDotPrefixed reports whether text contains dot-prefixed w ending at a
// non-letter/non-digit boundary.
func containsDotPrefixed(text, w string) bool {
	for off := 0; off < len(text); {
		idx := strings.Index(text[off:], w)
		if idx < 0 {
			return false
		}
		if isEndBoundary(text, off+idx+len(w)) {
			return true
		}
		off = off + idx + 1
	}
	return false
}

// judgeable drops the terms substring matching cannot judge. Under three
// bytes a term is one or two ASCII characters ("Go", "AI") or a single letter
// of another alphabet, and it sits inside so many words ("good", "said") that
// every page would mention it.
func judgeable(terms []string) []string {
	var out []string
	for _, t := range terms {
		if len(fold(t)) >= 3 {
			out = append(out, t)
		}
	}
	return out
}

// rankByRelevance orders results by how well they answer the query and splits
// off the ones that do not clear the floor. Ranking matters more than the
// floor: the genuine sources are usually present but buried, so reordering
// alone is what puts them inside the per-query budget. Ties keep the engines'
// own order, which is still the best tiebreak available.
func rankByRelevance(in []SearchResult, terms []string) (kept, skipped []ScoredResult) {
	return rankByRelevanceMode(in, terms, false)
}

// rankByRelevanceAny orders results by share of matched terms and keeps any
// positive match (> 0), used by instant mode where raw question terms can
// exceed the planner's two-to-five term calibration.
func rankByRelevanceAny(in []SearchResult, terms []string) (kept, skipped []ScoredResult) {
	return rankByRelevanceMode(in, terms, true)
}

// rankByRelevanceMode orders results by share of matched terms and splits off
// those below the cutoff. Checked mode (anyPositive=false) applies minRelevance
// (0.2), calibrated for the planner's two to five terms. Instant mode
// (anyPositive=true) keeps any positive match (> 0) so extracting six or more
// question terms does not drop a sparse relevant hit while still rejecting
// zero-overlap noise and ranking multi-term hits higher.
func rankByRelevanceMode(in []SearchResult, terms []string, anyPositive bool) (kept, skipped []ScoredResult) {
	if anyPositive {
		terms = judgeableInstant(terms)
	} else {
		terms = judgeable(terms)
	}
	if len(terms) < minDistinctiveTerms {
		for _, r := range in {
			kept = append(kept, ScoredResult{SearchResult: r, Score: 1})
		}
		return kept, nil
	}
	folded := foldAll(terms)
	scored := make([]ScoredResult, len(in))
	scoreOf := func(r SearchResult) float64 {
		if anyPositive {
			return mentionedShareWith(folded, fold(r.Title+" "+r.Content), containsInstantWord)
		}
		return relevance(folded, r.Title, r.Content)
	}
	for i, r := range in {
		score := scoreOf(r)
		// Engines describe one page each in its own words: judged by the
		// first's alone, a page the second showed to be relevant was dropped.
		// The words that won stay, as they are its text if no read succeeds;
		// the others are kept beside them, for a winner without a snippet.
		if r.other != nil {
			if s := scoreOf(*r.other); s > score {
				other := *r.other
				score = s
				r.Title, other.Title = other.Title, r.Title
				r.Content, other.Content = other.Content, r.Content
				r.other = &other
			}
		}
		scored[i] = ScoredResult{SearchResult: r, Score: score}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	for _, r := range scored {
		keep := r.Score >= minRelevance
		if anyPositive {
			keep = r.Score > 0
		}
		if keep {
			kept = append(kept, r)
		} else {
			skipped = append(skipped, r)
		}
	}
	return kept, skipped
}

// ExcerptFor returns the passages of content that bear most on the queries,
// in page order and within limit bytes. A scraped page opens with whatever its site
// puts first, and documentation sites routinely spend their first kilobytes on
// a cookie dialog and navigation: a prefix cut handed the model those and cut
// off the section that answered the query.
//
// Passages are the page's blank-line-separated blocks, scored by the query
// words they contain, each weighted by how rare it is on this page. A word
// every block repeats (the product's name, a function word) weighs nothing, so
// no stopword list is needed. A query that matches no block gets the prefix.
// ponytail: lexical; a query in an unspaced script (Japanese, Chinese) is one
// word that rarely matches, and falls back to the prefix as it did before.
//
// The queries come in two tiers. Each query's best passage comes first, the
// first tier's before the second's, then every block by its best score
// against any one query. The fact-check excerpts each page by the claims it
// checks: those that cite the page first, then the others, since a page a
// claim does not cite can still contradict it. Chosen by the search that
// found it, a vendor's pricing page showed its node prices and left out the
// paragraph that contradicted the claim under check; with every claim in one
// tier, thirty-six claims' weak matches filled a page's excerpt and pushed
// out the passage the page was cited for.
//
// A share of limit goes to the page's corrections and limitations, which the
// queries seldom name (see pickWithCaveats).
func ExcerptFor(content string, first, second []string, limit int) string {
	if len(content) <= limit {
		return content
	}
	blocks := splitLeads(blockBreak.Split(content, -1))
	// Each block's heading kind is worked out once: every passage looks back
	// for its section's heading, and on a page with none that walk reached
	// the first block each time, splitting every block on the way again.
	kinds := make([]int, len(blocks))
	for i, b := range blocks {
		kinds[i] = headingKind(b)
	}
	scores := bestScores(blocks, first, second, limit)
	headedTables(blocks, kinds, scores)
	headedBodies(blocks, kinds, scores)
	visible := slices.Clone(blocks)
	for i, b := range blocks {
		if len(b) > limit {
			visible[i] = lineExcerpt(b, first, second, limit, true)
		}
	}
	compactTables(blocks, visible, append(slices.Clone(first), second...))
	keep := pickWithCaveats(blocks, kinds, scores, limit, visible)
	if keep == nil {
		if len(blocks) == 1 {
			return excerptLines(content, first, second, limit)
		}
		return truncateUTF8Bare(content, limit)
	}
	rendered := selectedText(visible, keep)
	if len(rendered) > limit {
		primary := 0
		for i, v := range scores {
			if v > scores[primary] {
				primary = i
			}
		}
		// Context stays verbatim. Trim within the selected passage only, so
		// overflow cannot silently remove a scope qualifier above it.
		available := limit - (len(rendered) - len(visible[primary]))
		if available > 0 {
			visible[primary] = excerptLines(blocks[primary], first, second, available)
			rendered = selectedText(visible, keep)
		}
	}
	rendered = expandSelectedLines(blocks, visible, keep, first, second, rendered, limit)
	return truncateUTF8Bare(rendered, limit)
}

func selectedText(blocks []string, keep []bool) string {
	var sb strings.Builder
	last := -1
	for i, b := range blocks {
		if !keep[i] {
			continue
		}
		switch {
		case last >= 0 && i == last+1:
			sb.WriteString("\n\n")
		case i > 0:
			sb.WriteString(elision)
		}
		sb.WriteString(b)
		last = i
	}
	return sb.String()
}

// excerptLines retains a block's opening line (table columns, for example)
// and selects matching whole lines in the remaining space. A single long
// line still uses the conservative prefix; no words are stitched together.
func excerptLines(content string, first, second []string, limit int) string {
	return lineExcerpt(content, first, second, limit, false)
}

func lineExcerpt(content string, first, second []string, limit int, core bool) string {
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if len(lines) < 2 || len(lines[0])+1 >= limit {
		return truncateUTF8Bare(content, limit)
	}
	prefix := lines[0] + "\n"
	kinds := make([]int, len(lines))
	for i, line := range lines {
		kinds[i] = headingKind(line)
	}
	scores := bestScores(lines, first, second, limit-len(prefix))
	if core {
		for i, v := range scores {
			if v <= 1 {
				scores[i] = 0
			}
		}
	}
	keep := pickBlocks(lines, kinds, scores, limit-len(prefix), lines)
	if keep == nil {
		return truncateUTF8Bare(content, limit)
	}
	// The opening line is already reserved; retain any other selected scope.
	return truncateUTF8Bare(prefix+selectedText(lines[1:], keep[1:]), limit)
}

// First reserve each query's best lines so one large block cannot crowd out
// another claim's passage. Fill spare space only without losing that core.
func expandSelectedLines(blocks, visible []string, keep []bool, first, second []string, rendered string, limit int) string {
	for i, b := range blocks {
		if !keep[i] || len(b) <= limit || len(rendered) >= limit {
			continue
		}
		available := limit - (len(rendered) - len(visible[i]))
		expanded := excerptLines(b, first, second, available)
		if len(expanded) > len(visible[i]) && keepsCoreLines(expanded, visible[i]) {
			visible[i] = expanded
			rendered = selectedText(visible, keep)
		}
	}
	return rendered
}

func keepsCoreLines(expanded, core string) bool {
	for _, line := range strings.Split(core, "\n") {
		if strings.TrimSpace(line) == "" || strings.TrimSpace(line) == "[…]" {
			continue
		}
		if !strings.Contains(expanded, line) {
			return false
		}
	}
	return true
}

// blockBreak separates passages: a blank line, which in scraped Markdown often
// holds the indentation of the list around it. Splitting on "\n\n" alone left
// a whole numbered list as one block that matched every query by its size.
var blockBreak = regexp.MustCompile(`\n[ \t]*\n`)

// elision marks text left out between two excerpted passages.
const elision = "\n[…]\n"

// queryWords are the distinct folded words of a query worth matching; under
// three bytes a word sits inside too many others (see judgeable). Snake-case
// identifiers (e.g. "shared_buffers") are kept whole alongside their parts so
// rare config/API names do not dissolve into generic words. f folds them.
func queryWords(f transform.Transformer, query string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(w string) {
		if len(w) >= 3 && !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	for _, tok := range strings.FieldsFunc(foldWith(f, query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}) {
		whole := strings.Trim(tok, "_")
		add(whole)
		if strings.Contains(whole, "_") {
			for _, part := range strings.Split(whole, "_") {
				add(part)
			}
		}
	}
	return out
}

// blockScores weighs each block by the query words it mentions, a word
// counting log((n+1)/(df+1)): nothing when every block has it. The sum is
// divided by the block's length relative to the page's average, as BM25 does:
// otherwise a long block (a JSON sample, a table) wins by mentioning every
// word once somewhere in its bulk. Unlike BM25 a block shorter than average is
// not boosted: a navigation item that is one query word ("*   Memcached")
// outscored every paragraph that answered the query. folded is blocks
// already folded: folding is the costly part, and the same page is scored
// against every claim of a fact-check.
func blockScores(blocks, folded, words []string, limit int) []float64 {
	total := 0
	for _, b := range blocks {
		total += len(b)
	}
	avg := float64(total) / float64(max(len(blocks), 1))
	scores := make([]float64, len(blocks))
	in := make([]int, 0, len(blocks))
	weights := make([]float64, len(words))
	for wordIndex, w := range words {
		in = in[:0]
		for i, b := range folded {
			if strings.Contains(b, w) {
				in = append(in, i)
			}
		}
		idf := math.Log(float64(len(blocks)+1) / float64(len(in)+1))
		weights[wordIndex] = idf
		for _, i := range in {
			scores[i] += idf
		}
	}
	for i, b := range blocks {
		scores[i] /= 0.25 + 0.75*max(float64(len(b)), avg)/max(avg, 1)
		if len(b) > limit && strings.Contains(b, "\n") {
			scores[i] = max(scores[i], bestLineScore(folded[i], words, weights, avg))
		}
		if isTable(b) {
			scores[i] = max(scores[i], tableScore(folded[i], words, weights, avg))
		}
	}
	return scores
}

// isTable reports whether a block is a Markdown table: two or more lines
// that are rows ("| … |").
func isTable(block string) bool {
	rows := 0
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "|") {
			rows++
		}
	}
	return rows >= 2
}

// tableScore is a table scored as the excerpt would show it: its header and
// the rows that answer (answers), with the length penalty charged on those
// lines alone. Scored whole, a table naming every subject a query asks for,
// a row each, was four times the page's average block and lost to a
// sentence naming three of them: a run's excerpt of the Census Bureau's
// release left out the table of the cities' populations it had been
// searched for. The header counts only beside an answering row, since
// column names alone answer nothing.
func tableScore(folded string, words []string, weights []float64, avg float64) float64 {
	lines := strings.Split(strings.TrimSpace(folded), "\n")
	head := tableHead(lines)
	answering := answers(lines[head:], words, weights)
	found := make([]bool, len(words))
	shown := 0
	for k, line := range lines[head:] {
		if answering[k] {
			shown += len(line) + 1
			matchWeight(line, words, weights, found)
		}
	}
	if shown == 0 {
		return 0
	}
	header := strings.Join(lines[:head], "\n")
	matchWeight(header, words, weights, found)
	score := 0.0
	for i := range words {
		if found[i] {
			score += weights[i]
		}
	}
	shown += len(header)
	return score / (0.25 + 0.75*max(float64(shown), avg)/max(avg, 1))
}

// answers marks the rows that answer a query: those holding one of its words
// that tells rows apart, in no more than half the table's rows, weighted
// at least half as much as the weightiest such word. A word every row
// shares ("city", in "New York city" and "Dallas city" alike) answers
// nothing, however rare it is on the rest of the page: counted, it made all
// fifteen rows of a cities table the answer to a claim about one. A subject
// named in one word ("Chicago") answers as one named in two ("New York"),
// which a rule on a row's total weight had dropped.
func answers(rows, words []string, weights []float64) []bool {
	out := make([]bool, len(rows))
	in := make([]int, len(words))
	for _, row := range rows {
		for i, w := range words {
			if weights[i] > 0 && strings.Contains(row, w) {
				in[i]++
			}
		}
	}
	selective := func(i int) bool { return in[i] > 0 && in[i] <= max(1, len(rows)/2) }
	top := 0.0
	for i := range words {
		if selective(i) {
			top = max(top, weights[i])
		}
	}
	if top == 0 {
		return out
	}
	for k, row := range rows {
		for i, w := range words {
			if selective(i) && weights[i] >= top/2 && strings.Contains(row, w) {
				out[k] = true
				break
			}
		}
	}
	return out
}

// A matching row must compete on its own evidence, not the total size of an
// unsendable table. Keep the original page-level term weights and average so
// rows do not change document frequencies or penalize unrelated paragraphs.
func bestLineScore(content string, words []string, weights []float64, avg float64) float64 {
	best := 0.0
	for _, line := range strings.Split(content, "\n") {
		score := 0.0
		for i, w := range words {
			if strings.Contains(line, w) {
				score += weights[i]
			}
		}
		score /= 0.25 + 0.75*max(float64(len(line)), avg)/max(avg, 1)
		best = max(best, score)
	}
	return best
}

// bestScores is each block's best score against any one query, each query's
// scores scaled so that its own best block scores 1, and that one block (the
// first, on a tie) raised above every other, a first-tier query's highest:
// on a page of near-identical paragraphs thirty blocks tied at the top for
// one query and filled the budget before another query's best block was
// reached. Equal-tier winners favor the passage answering more queries in
// that tier; second-tier matches cannot change first-tier priorities.
// With one query the order is blockScores's own.
//
// The blocks are folded once here, not once per query: a fact-check scores
// each page against all of its claims, and folding every block again for
// each of thirty-six claims made one prompt cost twelve seconds of CPU.
func bestScores(blocks, first, second []string, limit int) []float64 {
	folded, f := make([]string, len(blocks)), newFolder()
	for i, b := range blocks {
		folded[i] = foldWith(f, b)
	}
	best := make([]float64, len(blocks))
	wins := make([]int, len(blocks))
	for tier, queries := range [][]string{first, second} {
		lift := 3.0 - float64(tier) // 3 for the first tier, 2 for the second
		for _, q := range queries {
			s := blockScores(blocks, folded, queryWords(f, q), limit)
			top, at := 0.0, -1
			for i, v := range s {
				if v > top {
					top, at = v, i
				}
			}
			if at < 0 {
				continue
			}
			for i, v := range s {
				best[i] = max(best[i], v/top)
			}
			if best[at] < lift {
				wins[at] = 1
			} else if best[at] == lift {
				wins[at]++
			}
			best[at] = max(best[at], lift)
		}
	}
	// Break equal-tier ties by how many queries a passage answers. A table
	// answering many claims must not lose to an earlier metadata paragraph.
	for i := range best {
		if best[i] > 1 {
			best[i] += float64(wins[i]) / float64(len(first)+len(second)+1) / 2
		}
	}
	return best
}

// pickBlocks takes the best-scoring blocks that fit in limit, best first,
// each with its section context (see sectionContext), which counts against
// the limit like the block itself, charged at its rendered size in visible.
// The first selected block may exceed the budget and is clipped by the caller.
// It returns nil when no block scores.
func pickBlocks(blocks []string, kinds []int, scores []float64, limit int, visible []string) []bool {
	order := make([]int, len(blocks))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return scores[order[a]] > scores[order[b]] })
	if len(order) == 0 || scores[order[0]] <= 0 {
		return nil
	}
	keep := make([]bool, len(blocks))
	used := 0
	for _, i := range order {
		if scores[i] <= 0 || keep[i] {
			continue
		}
		add := append([]int{i}, sectionContext(blocks, kinds, i)...)
		n := 0
		for _, j := range add {
			if !keep[j] {
				n += len(visible[j]) + len(elision)
			}
		}
		if used > 0 && used+n > limit {
			continue
		}
		for _, j := range add {
			keep[j] = true
		}
		used += n
	}
	return keep
}

// sectionContext is what a passage needs from its section to keep its scope:
// the nearest heading above it and the paragraph that opens that section,
// when short; and when that heading is only a bold sub-heading ("**Serverless
// option**"), the section heading above it too ("### Example 3: ... a
// Memcached cache"). A price quoted from a pricing page's durability section
// read as a price for any engine, because the heading ("Durability") and the
// sentence under it ("a feature available with Valkey 9.0") were cut away.
// kinds is each block's headingKind.
func sectionContext(blocks []string, kinds []int, i int) []int {
	var ctx []int
	if i > 0 && kinds[i] == notHeading && isTermHeading(blocks[i-1]) {
		ctx = append(ctx, i-1)
		i--
	}
	for h := i - 1; h >= 0; h-- {
		kind := kinds[h]
		if kind == notHeading || (len(ctx) > 0 && kind == subHeading) {
			continue
		}
		ctx = append(ctx, h)
		if lead := h + 1; lead < i && kinds[lead] == notHeading && len(blocks[lead]) <= maxLeadBytes {
			ctx = append(ctx, lead)
		}
		if kind == sectionHeading {
			return ctx
		}
		i = h
	}
	return ctx
}

// maxLeadBytes bounds the opening paragraph kept as a section's context: a
// sentence or two that scope the section, not a second passage.
const maxLeadBytes = 300

// splitLeads splits a section's opening paragraph that is too long to be its
// context after its first sentence, which is where a section says what it is
// about ("Durability is a feature available with Valkey 9.0, ..."). Both
// halves stay verbatim text of the page, so a quote from either is located.
func splitLeads(blocks []string) []string {
	out := make([]string, 0, len(blocks))
	for i, b := range blocks {
		if i > 0 && headingKind(blocks[i-1]) != notHeading && headingKind(b) == notHeading && len(b) > maxLeadBytes {
			if cut := strings.Index(b, ". "); cut > 0 && cut < maxLeadBytes {
				out = append(out, b[:cut+1], strings.TrimLeft(b[cut+1:], " "))
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

var (
	setextRule = regexp.MustCompile(`^[-=]{3,}\s*$`)
	boldLine   = regexp.MustCompile(`^\*\*[^*]+\*\*:?$`)
)

// Heading kinds: a section heading is an ATX "#" line or a setext heading (a
// line underlined with --- or ===); a sub-heading is a line that is bold and
// nothing else, which scraped pages use under a section.
const (
	notHeading = iota
	sectionHeading
	subHeading
)

func headingKind(block string) int {
	lines := strings.Split(strings.TrimSpace(block), "\n")
	switch {
	case strings.HasPrefix(lines[0], "#"),
		len(lines) == 2 && setextRule.MatchString(strings.TrimSpace(lines[1])):
		return sectionHeading
	case len(lines) == 1 && boldLine.MatchString(strings.TrimSpace(lines[0])):
		return subHeading
	}
	return notHeading
}

// truncateUTF8Bare cuts s to at most limit bytes on a rune boundary, with no
// marker: the prompt builder that calls ExcerptFor marks the cut itself.
func truncateUTF8Bare(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// matchWeight is the weight of the query words line holds, marking each in
// found when found is given.
func matchWeight(line string, words []string, weights []float64, found []bool) float64 {
	w := 0.0
	for i, word := range words {
		if weights[i] > 0 && strings.Contains(line, word) {
			w += weights[i]
			if found != nil {
				found[i] = true
			}
		}
	}
	return w
}

// compactTables shows each table that fits the budget as it is scored
// (tableScore): its header and the rows that answer some query, with "| … |"
// where rows were left out. Shown whole, a page's two tables of the same
// cities could not both fit: the second was cut to its heading, and the
// claim that it ranked them was judged on a table whose rows were missing.
// A table no query's rows answer, or every row of which answers, is shown
// as it is.
func compactTables(blocks, visible []string, queries []string) {
	var tables []int
	for i, b := range blocks {
		if visible[i] == b && isTable(b) {
			tables = append(tables, i)
		}
	}
	if len(tables) == 0 || len(queries) == 0 {
		return
	}
	f := newFolder()
	folded := make([]string, len(blocks))
	for i, b := range blocks {
		folded[i] = foldWith(f, b)
	}
	// Each table's lines are folded one by one, so they stay the raw
	// table's lines: folded whole, a line folding to nothing (a lone
	// combining mark) was trimmed away and every row after it shifted.
	foldedLines := map[int][]string{}
	for _, i := range tables {
		for _, line := range strings.Split(strings.TrimSpace(blocks[i]), "\n") {
			foldedLines[i] = append(foldedLines[i], foldWith(f, line))
		}
	}
	keep := map[int][]bool{}
	for _, q := range queries {
		words := queryWords(f, q)
		weights := pageWeights(folded, words)
		for _, i := range tables {
			if keep[i] == nil {
				keep[i] = make([]bool, len(foldedLines[i]))
			}
			markAnswering(foldedLines[i], words, weights, keep[i])
		}
	}
	for _, i := range tables {
		visible[i] = compactTable(blocks[i], keep[i])
	}
}

// pageWeights are the words' weights on the page, as blockScores weighs them.
func pageWeights(folded, words []string) []float64 {
	weights := make([]float64, len(words))
	for k, w := range words {
		df := 0
		for _, b := range folded {
			if strings.Contains(b, w) {
				df++
			}
		}
		weights[k] = math.Log(float64(len(folded)+1) / float64(df+1))
	}
	return weights
}

// markAnswering marks the rows of a folded table that answer a query, by
// tableScore's rule (answers).
func markAnswering(lines, words []string, weights []float64, keep []bool) {
	head := tableHead(lines)
	for k, ok := range answers(lines[head:], words, weights) {
		if ok {
			keep[head+k] = true
		}
	}
}

// tableHead is how many lines head a table: through its first separator
// row ("| --- |"), or its first line when it has none.
func tableHead(lines []string) int {
	for i, line := range lines {
		if strings.Contains(line, "---") {
			return min(i+1, len(lines))
		}
	}
	return min(1, len(lines))
}

// compactTable is a table's header and the rows keep marks, "| … |" standing
// for each run of rows left out. With no row or every row marked it is the
// table as it is.
func compactTable(block string, keep []bool) string {
	lines := strings.Split(strings.TrimSpace(block), "\n")
	head := tableHead(lines)
	marked := 0
	for k := head; k < len(lines) && k < len(keep); k++ {
		if keep[k] {
			marked++
		}
	}
	if marked == 0 || marked == len(lines)-head {
		return block
	}
	out := slices.Clone(lines[:head])
	gap := false
	for k := head; k < len(lines); k++ {
		// A header part-way down ("| City | Area |" over its own "| --- |")
		// says what the rows under it mean, and stays with them.
		subHeader := isSeparator(lines[k]) || k+1 < len(lines) && isSeparator(lines[k+1])
		if subHeader || k < len(keep) && keep[k] {
			out = append(out, lines[k])
			gap = false
		} else if !gap {
			out = append(out, "| … |")
			gap = true
		}
	}
	return strings.Join(out, "\n")
}

// headedTables gives a table its heading's score, just above it, when that
// is higher: a
// claim naming "Table 3" matched the short heading "Table 3. The 15 Most
// Populous Cities" best, and the heading was kept without the rows it
// heads, which are what the claim is about.
func headedTables(blocks []string, kinds []int, scores []float64) {
	for i := 1; i < len(blocks); i++ {
		// Just above the heading: chosen first, the table brings its heading
		// as its section context; tied, the heading won and the table might
		// not fit after it.
		if kinds[i-1] != notHeading && isTable(blocks[i]) && scores[i-1] > 0 {
			scores[i] = max(scores[i], math.Nextafter(scores[i-1], math.Inf(1)))
		}
	}
}

// isTermHeading reports whether block is a short single-line definition or
// parameter term (such as "`shared_buffers` (`integer`) #" in PostgreSQL docs)
// whose following paragraph states its value without repeating the identifier.
func isTermHeading(block string) bool {
	t := strings.TrimSpace(block)
	if len(t) == 0 || len(t) > 140 || strings.Contains(t, "\n") {
		return false
	}
	last := t[len(t)-1]
	if last == '.' || last == '?' || last == '!' {
		return false
	}
	return strings.HasPrefix(t, "`") || strings.HasSuffix(t, " #") || strings.HasSuffix(t, `\#`) || strings.HasSuffix(t, " ¶")
}

// headedBodies lifts the body paragraph immediately following a matching
// heading or definition-term line just above that line's score, so selecting
// the paragraph brings its heading along as section context instead of keeping
// an orphaned parameter name without its default value or description.
func headedBodies(blocks []string, kinds []int, scores []float64) {
	for i := 1; i < len(blocks); i++ {
		if scores[i-1] <= 0 || kinds[i] != notHeading || isTermHeading(blocks[i]) {
			continue
		}
		if kinds[i-1] != notHeading || isTermHeading(blocks[i-1]) {
			scores[i] = max(scores[i], math.Nextafter(scores[i-1], math.Inf(1)))
		}
	}
}

// isSeparator reports whether a line is a table's header separator, "| --- |".
func isSeparator(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "|") && strings.Contains(t, "---") && strings.Trim(t, "|-: ") == ""
}

// HasQueryMatch reports whether content shares at least two distinct query
// words (or one when a query has fewer than two) with at least one query.
func HasQueryMatch(content string, queries []string) bool {
	if len(queries) == 0 {
		return true
	}
	f := newFolder()
	folded := foldWith(f, content)
	for _, q := range queries {
		if queryMatchesFolded(folded, queryWords(f, q)) {
			return true
		}
	}
	return false
}

func queryMatchesFolded(folded string, words []string) bool {
	if len(words) == 0 {
		return false
	}
	need := min(2, len(words))
	hits := 0
	for _, w := range words {
		if strings.Contains(folded, w) {
			hits++
			if hits >= need {
				return true
			}
		}
	}
	return false
}

// ExcerptNumbered excerpts content as ExcerptFor does, prefixing each kept
// block with its 1-indexed full-page block tag "[<sourceNum>.<blockIdx>]" so
// the analyzer can reference the exact block(s) a claim came from.
func ExcerptNumbered(content string, first, second []string, limit, sourceNum int) string {
	blocks := splitLeads(blockBreak.Split(content, -1))
	if len(blocks) == 0 {
		return content
	}
	if len(content) <= limit {
		return joinTaggedBlocks(blocks, sourceNum)
	}
	kinds := blockKinds(blocks)
	scores := bestScores(blocks, first, second, limit)
	headedTables(blocks, kinds, scores)
	headedBodies(blocks, kinds, scores)
	visible := visibleBlocks(blocks, first, second, limit)
	compactTables(blocks, visible, append(slices.Clone(first), second...))
	keep := pickWithCaveats(blocks, kinds, scores, limit, visible)
	if keep == nil {
		return taggedPrefix(blocks, limit, sourceNum)
	}
	tagged := make([]string, len(visible))
	for i, v := range visible {
		if keep[i] {
			tagged[i] = fmt.Sprintf("[%d.%d] %s", sourceNum, i+1, v)
		}
	}
	return truncateUTF8Bare(selectedText(tagged, keep), limit+len(blocks)*8)
}

// taggedPrefix is the start of a page no block of which scored, each block
// under its own tag. Under one tag for the whole prefix, a claim taken from
// its second paragraph named the first block, and the conclusion check was
// given the page's heading as the claim's source. The tags count against
// limit, since a page's opening can be menu entries shorter than their tags;
// the last block is clipped to what is left, and never its tag.
func taggedPrefix(blocks []string, limit, sourceNum int) string {
	var sb strings.Builder
	for i, b := range blocks {
		if strings.TrimSpace(b) == "" {
			continue
		}
		tag := fmt.Sprintf("[%d.%d] ", sourceNum, i+1)
		if sb.Len() > 0 {
			tag = "\n\n" + tag
		}
		text := truncateUTF8Bare(b, limit-sb.Len()-len(tag))
		if strings.TrimSpace(text) == "" {
			break
		}
		sb.WriteString(tag)
		sb.WriteString(text)
		if len(text) < len(b) {
			break
		}
	}
	return sb.String()
}

func joinTaggedBlocks(blocks []string, sourceNum int) string {
	var sb strings.Builder
	for i, b := range blocks {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		fmt.Fprintf(&sb, "[%d.%d] %s", sourceNum, i+1, b)
	}
	return sb.String()
}

// ExcerptWithRefs excerpts a cited page for high-resolution verification,
// pinning analyzer-cited full-page block indices (1-indexed) and their
// immediate neighboring blocks (to preserve adjacent caveats/scope) above
// lexical claim matches and analyzer-shown blocks.
func ExcerptWithRefs(content, analyzerQuery string, analyzerBudget int, citing []string, pinnedBlocks []int, limit int) string {
	if len(content) <= limit {
		return content
	}
	blocks := splitLeads(blockBreak.Split(content, -1))
	kinds := blockKinds(blocks)
	analyzerKeep := analyzerKeptBlocks(blocks, kinds, analyzerQuery, analyzerBudget)
	scores := citingScores(blocks, analyzerKeep, citing, limit)
	pinBlocks(scores, pinnedBlocks)
	headedTables(blocks, kinds, scores)
	headedBodies(blocks, kinds, scores)
	visible := visibleBlocks(blocks, citing, nil, limit)
	compactTables(blocks, visible, citing)
	keep := pickWithCaveats(blocks, kinds, scores, limit, visible)
	if keep == nil {
		if len(blocks) == 1 {
			return excerptLines(content, citing, nil, limit)
		}
		return truncateUTF8Bare(content, limit)
	}
	return renderWithOverflow(blocks, visible, keep, scores, citing, limit)
}

func blockKinds(blocks []string) []int {
	kinds := make([]int, len(blocks))
	for i, b := range blocks {
		kinds[i] = headingKind(b)
	}
	return kinds
}

func visibleBlocks(blocks, first, second []string, limit int) []string {
	visible := slices.Clone(blocks)
	for i, b := range blocks {
		if len(b) > limit {
			visible[i] = lineExcerpt(b, first, second, limit, true)
		}
	}
	return visible
}

func analyzerKeptBlocks(blocks []string, kinds []int, query string, budget int) []bool {
	if query == "" || budget <= 0 {
		return nil
	}
	qs := []string{query}
	scores := bestScores(blocks, qs, nil, budget)
	headedTables(blocks, kinds, scores)
	headedBodies(blocks, kinds, scores)
	visible := visibleBlocks(blocks, qs, nil, budget)
	compactTables(blocks, visible, qs)
	return pickWithCaveats(blocks, kinds, scores, budget, visible)
}

func pinBlocks(scores []float64, pinnedBlocks []int) {
	for _, b1 := range pinnedBlocks {
		idx := b1 - 1
		if idx < 0 || idx >= len(scores) {
			continue
		}
		scores[idx] = max(scores[idx], 5.5)
		if idx-1 >= 0 {
			scores[idx-1] = max(scores[idx-1], 4.5)
		}
		if idx+1 < len(scores) {
			scores[idx+1] = max(scores[idx+1], 4.5)
		}
	}
}

func citingScores(blocks []string, analyzerKeep []bool, citing []string, limit int) []float64 {
	folded, f := make([]string, len(blocks)), newFolder()
	for i, b := range blocks {
		folded[i] = foldWith(f, b)
	}
	best := make([]float64, len(blocks))
	wins := make([]int, len(blocks))
	for _, q := range citing {
		s := blockScores(blocks, folded, queryWords(f, q), limit)
		applyCitingLift(s, analyzerKeep, best, wins)
	}
	for i := range best {
		if best[i] > 1 {
			best[i] += float64(wins[i]) / float64(len(citing)+1) / 2
		}
	}
	return best
}

func applyCitingLift(s []float64, analyzerKeep []bool, best []float64, wins []int) {
	at1, at2, atA := topCitingIndices(s, analyzerKeep)
	if at1 < 0 {
		return
	}
	top1 := s[at1]
	for i, v := range s {
		best[i] = max(best[i], v/top1)
	}
	liftBlock(best, wins, at1, 4.0)
	if atA >= 0 && atA != at1 {
		liftBlock(best, wins, atA, 3.8)
	}
	if at2 >= 0 && s[at2] >= top1*0.35 {
		liftBlock(best, wins, at2, 3.2)
	}
}

func topCitingIndices(s []float64, analyzerKeep []bool) (at1, at2, atA int) {
	at1, at2, atA = -1, -1, -1
	top1, top2, topA := 0.0, 0.0, 0.0
	for i, v := range s {
		if v > top1 {
			top2, at2 = top1, at1
			top1, at1 = v, i
		} else if v > top2 {
			top2, at2 = v, i
		}
		if i < len(analyzerKeep) && analyzerKeep[i] && v > topA {
			topA, atA = v, i
		}
	}
	return at1, at2, atA
}

func liftBlock(best []float64, wins []int, idx int, level float64) {
	if best[idx] < level {
		best[idx] = level
		wins[idx] = 1
	} else if best[idx] == level {
		wins[idx]++
	}
}

func renderWithOverflow(blocks, visible []string, keep []bool, scores []float64, citing []string, limit int) string {
	rendered := selectedText(visible, keep)
	if len(rendered) > limit {
		primary := 0
		for i, v := range scores {
			if v > scores[primary] {
				primary = i
			}
		}
		available := limit - (len(rendered) - len(visible[primary]))
		if available > 0 {
			visible[primary] = excerptLines(blocks[primary], citing, nil, available)
			rendered = selectedText(visible, keep)
		}
	}
	rendered = expandSelectedLines(blocks, visible, keep, citing, nil, rendered, limit)
	return truncateUTF8Bare(rendered, limit)
}

// Words are the distinct folded words of s that scoring counts: three bytes
// or longer.
func Words(s string) []string { return queryWords(newFolder(), s) }

// Fold is s lower-cased and without accents, the form names are compared in:
// a page writes "Martinez" where another writes "Martínez".
func Fold(s string) string { return fold(s) }

// BlockPassage is the text of a page's block (1-indexed, as ExcerptNumbered
// tags them), at most limit bytes of it, or "" when the page has no such
// block. A longer block gives its lines or sentences nearest to query.
func BlockPassage(content string, block int, query string, limit int) string {
	blocks := splitLeads(blockBreak.Split(content, -1))
	if block < 1 || block > len(blocks) {
		return ""
	}
	b := strings.TrimSpace(blocks[block-1])
	switch {
	case len(b) <= limit:
		return b
	case strings.Contains(b, "\n"):
		return excerptLines(b, []string{query}, nil, limit)
	}
	return truncateUTF8Bare(sentencesAround(b, query, limit), limit)
}

// sentenceEnd is where a paragraph's sentences part.
var sentenceEnd = regexp.MustCompile(`[.!?]["”’)]?\s+`)

// sentencesAround is the contiguous run of a paragraph's sentences around the
// one that answers query best, as many as fit limit, earlier ones first: a
// sentence's "it" and "this claim" are named before it.
func sentencesAround(paragraph, query string, limit int) string {
	starts := []int{0}
	for _, m := range sentenceEnd.FindAllStringIndex(paragraph, -1) {
		if m[1] < len(paragraph) {
			starts = append(starts, m[1])
		}
	}
	starts = append(starts, len(paragraph))
	n := len(starts) - 1
	sentences := make([]string, n)
	for i := range n {
		sentences[i] = paragraph[starts[i]:starts[i+1]]
	}
	at := 0
	scores := bestScores(sentences, []string{query}, nil, limit)
	for i, v := range scores {
		if v > scores[at] {
			at = i
		}
	}
	from, to := at, at+1
	for from > 0 && starts[to]-starts[from-1] <= limit {
		from--
	}
	for to < n && starts[to+1]-starts[from] <= limit {
		to++
	}
	return strings.TrimSpace(paragraph[starts[from]:starts[to]])
}
