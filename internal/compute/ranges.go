package compute

import (
	"math/big"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// figureTokens parts a sentence for Compatible: a number, a word, or any other
// mark on its own.
var figureTokens = regexp.MustCompile(`\d+(?:[.,]\d+)*|\p{L}[\p{L}\p{M}]*(?:'\p{L}+)*|[^\s\p{L}\p{M}\d]`)

// fillerWords say nothing a figure's comparison turns on. A word that could
// (by, to, of, over, up, not) is not one, and leaves two sentences different.
var fillerWords = map[string]bool{"a": true, "an": true, "the": true, "about": true, "around": true,
	"approximately": true, "roughly": true, "circa": true, "some": true, "~": true, "≈": true}

// figureMarks are punctuation, which no comparison turns on either.
const figureMarks = ".,;:!?()[]{}*_"

// quoteMarks are punctuation too, but only before the figure: after it they
// may be its unit (15' and 15" are feet and inches).
const quoteMarks = "\"'“”‘«»`"

// figureText is a sentence with its one figure or range taken out: the words
// around it, where it stood marked by a "#", and the values it spans.
type figureText struct {
	words  []string
	lo, hi *big.Rat
}

// Compatible reports whether two sentences say the same of overlapping
// figures: each states exactly one, a number or a range, of the same unit, the
// two share a value, and every other word is the same but for articles and
// words like "about". Anything it cannot read for certain (a second number, a
// year, a bound, a sign, another unit) is not compatible: it is used to set a
// contradiction aside, which must never be done on a guess.
func Compatible(a, b string) bool {
	x, okX := readFigure(a)
	y, okY := readFigure(b)
	return okX && okY && slices.Equal(x.words, y.words) && x.lo.Cmp(y.hi) <= 0 && y.lo.Cmp(x.hi) <= 0
}

func readFigure(s string) (figureText, bool) {
	toks, ok := figureWords(strings.ReplaceAll(s, "’", "'"))
	if !ok {
		return figureText{}, false
	}
	var at []int
	for i, t := range toks {
		if isDigit(rune(t[0])) {
			at = append(at, i)
		}
	}
	if len(at) == 0 || len(at) > 2 || signedAt(toks, at[0]) {
		return figureText{}, false
	}
	lo, ok := plainFigure(toks[at[0]])
	if !ok {
		return figureText{}, false
	}
	if len(at) == 1 {
		return figureText{words: outside(toks, at[0], at[0]+1), lo: lo, hi: lo}, true
	}
	hi, ok := plainFigure(toks[at[1]])
	from, isRange := rangeStart(toks, at[0], at[1])
	if !ok || !isRange || lo.Cmp(hi) >= 0 {
		return figureText{}, false
	}
	return figureText{words: outside(toks, from, at[1]+1), lo: lo, hi: hi}, true
}

// figureWords is s in tokens, without filler and punctuation. From the first
// number on, a token may be its unit, and keeps its case and its quote marks.
// ok is false when a number is joined to something it cannot be read without.
func figureWords(s string) (toks []string, ok bool) {
	seen := false
	for _, at := range figureTokens.FindAllStringIndex(s, -1) {
		t := s[at[0]:at[1]]
		if isDigit(rune(t[0])) {
			if !standsAlone(s[:at[0]]) {
				return nil, false
			}
			seen = true
		}
		if !seen {
			t = plainCase(t, at[0] == 0)
		}
		if strings.Contains(figureMarks, t) || !seen && strings.Contains(quoteMarks, t) {
			continue
		}
		toks = append(toks, t)
	}
	return slices.DeleteFunc(joinPercent(toks), func(t string) bool { return fillerWords[t] }), true
}

// standsAlone reports whether a number after before starts there. One that
// touches a point or comma (".5"), a letter ("B12"), a quote mark ("'20") or a
// bracket ("(25)", a loss in accounts) is part of something else. A dash or a
// sign is left to signedAt and rangeStart.
func standsAlone(before string) bool {
	last, n := utf8.DecodeLastRuneInString(before)
	if n > 0 && isCurrency(string(last)) {
		return !strings.HasSuffix(before[:len(before)-n], "(")
	}
	return n == 0 || unicode.IsSpace(last) || isDash(string(last)) || strings.ContainsRune("+±~≈*_", last)
}

// plainCase lowers a word's capital when it is only a sentence's or a name's.
// A unit's case is its meaning (MB and Mb, MW and mW), so a word with a capital
// past its first letter keeps it, and so does a short one inside the sentence.
func plainCase(t string, opens bool) string {
	rs := []rune(t)
	if (opens || len(rs) > 3) && !slices.ContainsFunc(rs[1:], unicode.IsUpper) {
		return strings.ToLower(t)
	}
	return t
}

// outside is toks with [from, to) as "#".
func outside(toks []string, from, to int) []string {
	return slices.Concat(toks[:from], []string{"#"}, toks[to:])
}

// joinPercent writes "percent" and "per cent" as "%".
func joinPercent(toks []string) []string {
	var out []string
	for i := 0; i < len(toks); i++ {
		switch {
		case toks[i] == "percent":
			out = append(out, "%")
		case toks[i] == "per" && i+1 < len(toks) && toks[i+1] == "cent":
			out = append(out, "%")
			i++
		default:
			out = append(out, toks[i])
		}
	}
	return out
}

func isDash(t string) bool { return t == "-" || t == "–" || t == "—" || t == "−" }

// signedAt reports whether the first number has a sign, or is joined to a name
// ("covid-19"): either way it is not read as a plain figure.
func signedAt(toks []string, i int) bool {
	if i > 0 && isCurrency(toks[i-1]) {
		i--
	}
	return i > 0 && (isDash(toks[i-1]) || toks[i-1] == "+" || toks[i-1] == "±")
}

func isCurrency(t string) bool { return currencies[[]rune(t)[0]] != "" }

// rangeStart is where the range of the numbers at i and j starts in toks, with
// the "between" of "between 20 and 30". A unit or currency written on both
// ends must be the same one. "20% to 30%" and "from 20 to 30" are as often a
// change as a range, and are not read.
func rangeStart(toks []string, i, j int) (int, bool) {
	word, cur := leadIn(toks, i)
	sep, repeated, ok := joining(toks, i, j, cur)
	switch {
	case !ok || word == "from":
		return 0, false
	case isDash(sep) && word != "between":
		return i, true
	case sep == "to" && !repeated && cur == "" && word != "between" && j+1 < len(toks):
		return i, true
	case sep == "and" && word == "between":
		if cur != "" { // stays before the range, where a lone figure has it
			toks[i-2], toks[i-1] = cur, word
		}
		return i - 1, true
	}
	return 0, false
}

// leadIn is the word before the number at i, and the currency between them.
func leadIn(toks []string, i int) (word, cur string) {
	if i > 0 && isCurrency(toks[i-1]) {
		i--
		cur = toks[i]
	}
	if i > 0 {
		word = toks[i-1]
	}
	return word, cur
}

// joining is the mark or word between the numbers at i and j, and whether the
// first has a unit of its own. ok is false when the two ends' units differ.
func joining(toks []string, i, j int, cur string) (sep string, repeated, ok bool) {
	mid := toks[i+1 : j]
	if n := len(mid); n > 0 && isCurrency(mid[n-1]) {
		if mid[n-1] != cur {
			return "", false, false
		}
		mid = mid[:n-1]
	}
	if len(mid) == 0 {
		return "", false, false
	}
	unit, after := mid[:len(mid)-1], toks[j+1:]
	same := len(unit) <= len(after) && slices.Equal(unit, after[:min(len(unit), len(after))])
	return mid[len(mid)-1], len(unit) > 0, same
}

// plainFigure reads a number written one way only: digits with a decimal
// point, or thousands grouped by commas. "1.234" and "1,5" depend on the
// convention, and a year is no quantity.
func plainFigure(t string) (*big.Rat, bool) {
	n, ok := ParseValue(t)
	if _, frac, dotted := strings.Cut(t, "."); !ok || dotted && len(frac) == 3 && !strings.Contains(t, ",") {
		return nil, false
	}
	return n.Rat(), !isYear(token{text: t, readings: []*big.Rat{n.Rat()}})
}
