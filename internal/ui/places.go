package ui

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// placed is a text on its way to visible text, with positions of it that are
// followed through every change. They are kept beside the text, never marked in
// it: a mark between a link and the line break after it kept the break from
// being dropped, and the position was judged in a text no reader sees.
type placed struct {
	s string
	// at are the positions, -1 for one a change fell on inside a word.
	at []int
}

// edit is a stretch of a text and what takes its place.
type edit struct {
	from, to int
	with     string
	// address marks a link's address, which no position inside has a place for.
	address bool
}

// edited is t with its edits made, which are in order and do not overlap. A
// position inside one goes to its start, as the markup or the spaces there are
// shown as nothing or as one space; inside a word or a number of it, or in a
// link's address, it has no place in what is shown. A link's title is read as
// words: on a paper's page it is the reference, which a quote can hold.
func (t placed) edited(edits []edit) placed {
	if len(edits) == 0 {
		return t
	}
	var sb strings.Builder
	sb.Grow(len(t.s))
	starts := make([]int, len(edits)) // of each edit, in the new text
	end := 0
	for i, e := range edits {
		sb.WriteString(t.s[end:e.from])
		starts[i] = sb.Len()
		sb.WriteString(e.with)
		end = e.to
	}
	sb.WriteString(t.s[end:])
	out := placed{s: sb.String(), at: slices.Clone(t.at)}
	for n, k := range t.at {
		// i is the first edit that ends after k.
		i, _ := slices.BinarySearchFunc(edits, k, func(e edit, k int) int {
			if e.to <= k {
				return -1
			}
			return 1
		})
		switch {
		case k < 0:
		case i < len(edits) && edits[i].from < k:
			out.at[n] = starts[i]
			if edits[i].address || !isEdge(t.s, k, false) {
				out.at[n] = -1
			}
		case i > 0:
			out.at[n] = starts[i-1] + len(edits[i-1].with) + k - edits[i-1].to
		}
	}
	return out
}

// keep is t with each match of re cut down to its groups.
func (t placed) keep(re *regexp.Regexp, groups ...int) placed {
	var edits []edit
	for _, m := range re.FindAllStringSubmatchIndex(t.s, -1) {
		end := m[0]
		for _, g := range groups {
			edits = appendCut(edits, end, m[2*g])
			end = m[2*g+1]
		}
		edits = appendCut(edits, end, m[1])
	}
	return t.edited(edits)
}

// linkLabels is t with each link written as its label. For Markdown images
// ("![alt](url)"), a space separates the image from directly abutting text so
// alt text never glues onto an adjacent word or number ("cheeseburger26").
func (t placed) linkLabels() placed {
	var edits []edit
	for _, m := range mdLink.FindAllStringSubmatchIndex(t.s, -1) {
		address, end := m[3]+len("]("), m[1]-1
		if title := strings.IndexAny(t.s[address:end], " \t\r\n\f\v"+codedSpaces); title >= 0 {
			end = address + title
		}
		isImage := t.s[m[0]] == '!'
		altEmpty := m[2] == m[3]
		openWith, closeWith := "", ""
		if isImage {
			if !altEmpty && hasAdjacentNonSpace(t.s, m[0], false) {
				openWith = " "
			}
			if hasAdjacentNonSpace(t.s, m[1], true) && (!altEmpty || hasAdjacentNonSpace(t.s, m[0], false)) {
				closeWith = " "
			}
		}
		edits = appendEdit(edits, m[0], m[2], openWith)
		edits = append(edits, edit{from: m[3], to: address},
			edit{from: address, to: end, address: true}, edit{from: end, to: m[1], with: closeWith})
	}
	return t.edited(edits)
}

func hasAdjacentNonSpace(s string, pos int, after bool) bool {
	if after {
		if pos >= len(s) {
			return false
		}
		r, _ := utf8.DecodeRuneInString(s[pos:])
		return !unicode.IsSpace(r)
	}
	if pos <= 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:pos])
	return !unicode.IsSpace(r)
}

func appendEdit(edits []edit, from, to int, with string) []edit {
	if from == to && with == "" {
		return edits
	}
	return append(edits, edit{from: from, to: to, with: with})
}

func appendCut(edits []edit, from, to int) []edit {
	if from == to {
		return edits
	}
	return append(edits, edit{from: from, to: to})
}

// replaced is t with each character that with changes written as it says.
func (t placed) replaced(with func(i int, r rune) (string, bool)) placed {
	var edits []edit
	for i, r := range t.s {
		if s, ok := with(i, r); ok {
			edits = append(edits, edit{from: i, to: i + runeLenAt(t.s, i), with: s})
		}
	}
	return t.edited(edits)
}

// entity is an HTML entity; html.UnescapeString knows which there are.
var (
	entity          = regexp.MustCompile(`&#?[a-zA-Z0-9]+;?`)
	htmlSupNum      = regexp.MustCompile(`(?i)<sup(?:\s[^>]*)?>([0-9+\-−n]+)</sup>`)
	htmlSubNum      = regexp.MustCompile(`(?i)<sub(?:\s[^>]*)?>([0-9+\-−]+)</sub>`)
	htmlInline      = regexp.MustCompile(`(?i)</?(?:sup|sub|em|strong|b|i|u|span|small|mark|cite|abbr|code|kbd|var|samp|time|a|wbr)(?:\s[^>]*)?/?>`)
	mdQuotePrefix   = regexp.MustCompile(`(?m)^[ \t]*(?:>[ \t]?)+`)
	gluedDateRead   = regexp.MustCompile(`((?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Sept|Oct|Nov|Dec)\.?\s+\d{1,2},\s+\d{4})(\d+\s+min(?:ute)?s?\s+read\b)`)
	gluedSemverWord = regexp.MustCompile(`(\bv?\d+\.\d+\.\d+)([A-Z][a-z]{2,}\b)`)
)

// stripInlineHTML removes inline HTML formatting tags ("Microsoft<sup>®</sup>"
// -> "Microsoft®") while rewriting numeric <sup>/<sub> spans as "^x"/"_x" so
// powers, footnotes and formulas stay distinct ("10<sup>6</sup>" becomes
// "10^6" and never matches "106" or a cut "10", and "2020<sup>1</sup>" never
// matches "20201").
func (t placed) stripInlineHTML() placed {
	if !strings.Contains(t.s, "<") {
		return t
	}
	t = t.prefixScriptTag(htmlSupNum, "^")
	t = t.prefixScriptTag(htmlSubNum, "_")
	var edits []edit
	for _, m := range htmlInline.FindAllStringIndex(t.s, -1) {
		edits = append(edits, edit{from: m[0], to: m[1]})
	}
	return t.edited(edits)
}

func (t placed) prefixScriptTag(re *regexp.Regexp, prefix string) placed {
	var edits []edit
	for _, m := range re.FindAllStringSubmatchIndex(t.s, -1) {
		edits = append(edits, edit{from: m[0], to: m[1], with: prefix + t.s[m[2]:m[3]]})
	}
	return t.edited(edits)
}

// decoded is the first step to visible text. Scraped text keeps HTML entities
// ("term &lt; currentTerm"), inline tags ("Microsoft<sup>®</sup>"), and line
// breaks inside table cells ("<br>") that a quote writes as what they show.
func (t placed) decoded() placed {
	var edits []edit
	for _, m := range htmlBreak.FindAllStringIndex(t.s, -1) {
		edits = append(edits, edit{from: m[0], to: m[1], with: " "})
	}
	t = t.edited(edits).stripInlineHTML()
	edits = nil
	for _, m := range entity.FindAllStringIndex(t.s, -1) {
		if plain := html.UnescapeString(t.s[m[0]:m[1]]); plain != t.s[m[0]:m[1]] {
			edits = append(edits, edit{from: m[0], to: m[1], with: plain})
		}
	}
	t = t.edited(edits)
	return t.edited(invisibles(t.s))
}

// shown is the rest of the way to visible text, of t decoded; empty when its
// emphasis does not settle (stripEmphasis).
func (t placed) shown() placed {
	// Strip Markdown blockquote prefixes at line starts before unescaping so
	// literal "\>" stays untouched while "> " continuations vanish.
	t = t.stripQuotePrefixes()
	// NFKC also makes a PDF's ligature characters ("ﬁ") the letters they are.
	t = t.keep(mdEscape, 1).composedForm()
	t = t.edited(linkBreaks(t.s))
	t = t.linkLabels().keep(mdCite).keep(mdCode, 1)
	t, settled := t.stripEmphasis()
	if !settled {
		return placed{}
	}
	t = t.separateGluedMetadata()
	t = t.plainSpaces().replaced(func(_ int, r rune) (string, bool) {
		plain, ok := plainPunct[r]
		return plain, ok
	})
	return t.collapsed()
}

func (t placed) stripQuotePrefixes() placed {
	if !strings.Contains(t.s, ">") {
		return t
	}
	var edits []edit
	for _, m := range mdQuotePrefix.FindAllStringIndex(t.s, -1) {
		edits = append(edits, edit{from: m[0], to: m[1]})
	}
	return t.edited(edits)
}

func (t placed) separateGluedMetadata() placed {
	t = t.insertSpaceBetween(gluedDateRead)
	return t.insertSpaceBetween(gluedSemverWord)
}

func (t placed) insertSpaceBetween(re *regexp.Regexp) placed {
	var edits []edit
	for _, m := range re.FindAllStringSubmatchIndex(t.s, -1) {
		edits = append(edits, edit{from: m[3], to: m[3], with: " "})
	}
	return t.edited(edits)
}

// composedForm is t in NFKC.
func (t placed) composedForm() placed {
	var edits []edit
	for i := 0; i < len(t.s); {
		if i += norm.NFKC.QuickSpanString(t.s[i:]); i == len(t.s) {
			break
		}
		n := norm.NFKC.NextBoundaryInString(t.s[i:], true)
		if n <= 0 {
			n = len(t.s) - i
		}
		if c := norm.NFKC.String(t.s[i : i+n]); c != t.s[i:i+n] {
			edits = append(edits, edit{from: i, to: i + n, with: c})
		}
		i += n
	}
	return t.edited(edits)
}

// collapsed is t with each run of spaces made one, and none at its ends.
func (t placed) collapsed() placed {
	var edits []edit
	for i := 0; i < len(t.s); {
		r, n := utf8.DecodeRuneInString(t.s[i:])
		if !unicode.IsSpace(r) {
			i += n
			continue
		}
		end := len(t.s) - len(strings.TrimLeftFunc(t.s[i:], unicode.IsSpace))
		with := " "
		if i == 0 || end == len(t.s) {
			with = ""
		}
		if t.s[i:end] != with {
			edits = append(edits, edit{from: i, to: end, with: with})
		}
		i = end
	}
	return t.edited(edits)
}
