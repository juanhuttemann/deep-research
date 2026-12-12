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

// linkLabels is t with each link written as its label.
func (t placed) linkLabels() placed {
	var edits []edit
	for _, m := range mdLink.FindAllStringSubmatchIndex(t.s, -1) {
		address, end := m[3]+len("]("), m[1]-1
		if title := strings.IndexAny(t.s[address:end], " \t\r\n\f\v"+codedSpaces); title >= 0 {
			end = address + title
		}
		edits = appendCut(edits, m[0], m[2])
		edits = append(edits, edit{from: m[3], to: address},
			edit{from: address, to: end, address: true}, edit{from: end, to: m[1]})
	}
	return t.edited(edits)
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
var entity = regexp.MustCompile(`&#?[a-zA-Z0-9]+;?`)

// decoded is the first step to visible text. Scraped text keeps HTML entities
// ("term &lt; currentTerm") and line breaks inside table cells ("<br>") that a
// quote writes as what they show.
func (t placed) decoded() placed {
	var edits []edit
	for _, m := range htmlBreak.FindAllStringIndex(t.s, -1) {
		edits = append(edits, edit{from: m[0], to: m[1], with: " "})
	}
	t = t.edited(edits)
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
	// NFKC also makes a PDF's ligature characters ("ﬁ") the letters they are.
	t = t.keep(mdEscape, 1).composedForm()
	t = t.edited(linkBreaks(t.s))
	t = t.linkLabels().keep(mdCite).keep(mdCode, 1)
	t, settled := t.stripEmphasis()
	if !settled {
		return placed{}
	}
	t = t.plainSpaces().replaced(func(_ int, r rune) (string, bool) {
		plain, ok := plainPunct[r]
		return plain, ok
	})
	return t.collapsed()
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
