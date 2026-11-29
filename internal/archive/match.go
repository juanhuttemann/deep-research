package archive

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// stopWords are dropped from a query: on their own they match nearly every
// page. English only, as the planner's queries mostly are; a query in
// another language keeps all its words, which can only make it stricter.
var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"by": true, "did": true, "do": true, "does": true, "for": true, "from": true, "how": true,
	"in": true, "is": true, "it": true, "of": true, "on": true, "or": true, "that": true,
	"the": true, "this": true, "to": true, "was": true, "what": true, "when": true,
	"where": true, "which": true, "who": true, "why": true, "with": true,
}

// Terms is query split into the words the archive matches, folded, each
// once, stop words dropped. tools.NewPageScorer drops every word under
// three bytes, which left "AI" scoring every page; here a short word is
// kept and matched whole instead (see contains).
func Terms(query string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range strings.FieldsFunc(tools.Fold(query), notWord) {
		if !stopWords[w] && !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

func notWord(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }

// matcher scores folded text against a query's terms.
type matcher struct{ terms []string }

// coverage is the share of the terms folded mentions.
func (m matcher) coverage(folded string) float64 {
	if len(m.terms) == 0 {
		return 0
	}
	n := 0
	for _, t := range m.terms {
		if contains(folded, t) {
			n++
		}
	}
	return float64(n) / float64(len(m.terms))
}

// minCoverage is the share of a query's terms a text must mention to
// count as a match: half, so one term of two matches and two of three.
// tools.PageScorer counts any one term, and one word of a two-word query
// matched most pages of a real archive.
const minCoverage = 0.5

// contains reports whether folded mentions term. A term of one or two
// runes must stand as its own word: "ai" is inside "said" and "again".
// Longer terms match inside words, as the live relevance checks do, so
// "glacier" finds "glaciers".
func contains(folded, term string) bool {
	if utf8.RuneCountInString(term) > 2 {
		return strings.Contains(folded, term)
	}
	for i := 0; ; {
		j := strings.Index(folded[i:], term)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(term)
		if boundaryBefore(folded, start) && boundaryAfter(folded, end) {
			return true
		}
		i = start + 1
	}
}

func boundaryBefore(s string, i int) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return notWord(r)
}

func boundaryAfter(s string, i int) bool {
	if i >= len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return notWord(r)
}
