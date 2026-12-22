package web

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// dropPointers drops a pointing word (pointing) that points at nothing but
// claim IDs in brackets of their own, and the IDs with it: "x (see [c2])."
// reads "x." and "Ice melts. See [c3]." "Ice melts.". The passes after it took
// the ID alone and left "x (see)." and "See.". The word has to open its
// brackets, sentence or list item: after other text it may be the verb, "What
// we see [c2].", and stays.
func dropPointers(rendered string) string {
	parts := groupPart.FindAllString(rendered, -1)
	pair := pairBrackets(parts)
	drop := make([]bool, len(parts))
	from := 0
	for i := 0; i <= len(parts); i++ {
		if i < len(parts) && !blockTag.MatchString(parts[i]) {
			continue
		}
		// A code block is no prose; inline code is a part of its own.
		if !slices.ContainsFunc(parts[from:i], func(part string) bool {
			return strings.HasPrefix(part, "<code") && !strings.HasSuffix(part, "</code>")
		}) {
			dropBlockPointers(parts, pair, drop, from, i)
		}
		from = i + 1
	}
	return without(parts, drop)
}

// dropBlockPointers is dropPointers for one block, parts[from:to]: each pair of
// brackets in it, inner ones first, then what is outside them. Brackets with
// nothing else in them become one ID, "(see [c2])" "[c1]", which the passes
// after this one drop as they do any other. It takes the place of the opening
// one, whose pair tells it from the report's own IDs (isPointer).
func dropBlockPointers(parts []string, pair []int, drop []bool, from, to int) {
	for open := to - 1; open >= from; open-- {
		end := pair[open]
		if end == 0 || !markPointers(parts, pair, drop, open+1, end, true) {
			continue
		}
		parts[open] = "[c1]"
		for i := open + 1; i <= end; i++ {
			drop[i] = true
		}
	}
	markPointers(parts, pair, drop, from, to, false)
}

// markPointers marks in drop the pointing words to leave out of parts[from:to],
// a block or the inside of brackets (bracketed), with their IDs, and is whether
// nothing else is there. The first sentence inside brackets is no sentence of
// its own, "x (see [c2], steam)", for markJoined.
func markPointers(parts []string, pair []int, drop []bool, from, to int, bracketed bool) bool {
	kept, found := false, false
	for start := from; start < to; {
		stop := sentenceStop(parts, pair, start, to)
		list := phrases(parts, pair, start, stop)
		gone, whole := pointers(parts, pair, drop, list, !kept, !bracketed || start > from)
		words := phraseWords(parts, list[0].parts)
		switch {
		case whole:
			found = true
			markSentence(parts, drop, start, words[0], stop, to, kept)
		case slices.Contains(gone, true):
			markPhrases(drop, parts, list, gone)
			kept = true
		case len(words) > 0 || len(list) > 1 || stop < to:
			kept = true
		}
		start = stop + 1
	}
	return found && !kept
}

// sentenceStop is where the sentence at from ends: its full stop, question or
// exclamation mark, or to. The full stop of "cf." before a claim ID is the
// word's.
func sentenceStop(parts []string, pair []int, from, to int) int {
	for i := from; i < to; i = max(i, pair[i]) + 1 {
		if part := parts[i]; part != "." && part != "?" && part != "!" {
			continue
		}
		if pastMarkup(parts, i+1, false) >= to {
			return i
		}
		next := pastMarkup(parts, i+1, true)
		ofWord := i > from && strings.EqualFold(parts[i-1], "cf") && next < to && isBracketedID(parts[next])
		if !ofWord && endsSentence(parts, i) {
			return i
		}
	}
	return to
}

// pointers is which phrases of a sentence are a pointing word and its IDs, those
// listed after it by commas included, "see [c2], [c3]", and whether the sentence
// has only those and other claim IDs. A comma and another such word, "see [c2],
// cf. [c3]", end what the first points at. Before a comma and anything else,
// "see [c2], and steam", the word may point at that too, and stays; what joins
// the two is marked in drop (markJoined). opens is whether no text is before the
// sentence, and sentence whether it is one, not the start of brackets.
func pointers(parts []string, pair []int, drop []bool, list []phrase, opens, sentence bool) (gone []bool, whole bool) {
	gone = make([]bool, len(list))
	whole = true
	for i := 0; i < len(list); {
		words := phraseWords(parts, list[i].parts)
		if !isPointer(parts, pair, words, i > 0 || opens) {
			whole = whole && onlyIDs(parts, words)
			i++
			continue
		}
		comma := func(next int) bool {
			sep := list[next].sep
			return parts[sep[len(sep)-1]] == ","
		}
		next := i + 1
		for next < len(list) && comma(next) && listsIDs(parts, phraseWords(parts, list[next].parts)) {
			next++
		}
		points := next == len(list) || !comma(next) || isPointer(parts, pair, phraseWords(parts, list[next].parts), true)
		whole = whole && points
		if !points {
			markJoined(parts, drop, list[i:next+1], sentence && i == 0)
		}
		for ; i < next; i++ {
			gone[i] = points
		}
	}
	return gone, whole && slices.Contains(gone, true)
}

// markJoined marks what is between a pointing word and the text it points at
// besides its claim IDs, "see [c2], and steam", where list is the word's
// phrases and then that text's: the IDs, the comma and the conjunctions, so
// that "see steam" is left, as with no comma (pointed), not "see, and steam".
// With no conjunction the comma goes too, "(see [c2], steam)" "(see steam)",
// unless the word opens a sentence (opens): there the comma is the sentence's,
// "Per [c2], steam rises", and "Per steam rises" would say something else, so
// the word goes with its IDs (markOpening). All of it stays before another
// pointing word after a conjunction, "see [c2], and see ice", or "see see ice"
// was left, and before the same word with none, "see [c2], see ice".
func markJoined(parts []string, drop []bool, list []phrase, opens bool) {
	words, rest := phraseWords(parts, list[0].parts), phraseWords(parts, list[len(list)-1].parts)
	word := slices.IndexFunc(words, func(i int) bool { return !isBracketedID(parts[i]) })
	n := conjunctions(parts, rest, 0)
	if word < 0 || n == len(rest) {
		return
	}
	if n == 0 && opens {
		markOpening(parts, drop, list[0].parts, rest[0])
		return
	}
	if doubles(parts, rest, n, parts[words[word]]) {
		return
	}
	if strings.EqualFold(parts[words[word]], "cf") {
		word++
	}
	// One space stays between the two, a hard line break before any other.
	from, to, space := words[word]+1, rest[n], -1
	for i := from; i < to; i++ {
		if isSpace(parts[i]) && (space < 0 || strings.Contains(parts[i], "<br>") && !strings.Contains(parts[space], "<br>")) {
			space = i
		}
	}
	for i := from; i < to; i++ {
		drop[i] = i != space
	}
}

// doubles is whether dropping what joins a pointing word, word, to the text
// rest after it would leave two pointing words side by side, n being where
// rest's conjunctions end. The full stop of a "cf." before text ends the
// sentence here (sentenceStop), so the word alone tells it; "CF" is an
// abbreviation (isPointer). With no conjunction the word after may be prose,
// "(see [c2], per capita)", and only the same word again counts.
func doubles(parts []string, rest []int, n int, word string) bool {
	next := parts[rest[n]]
	if n == 0 {
		return strings.EqualFold(next, word)
	}
	return pointing(parts, rest, n) || next != "CF" && strings.EqualFold(next, "cf")
}

// markOpening marks a sentence's opening pointing word, its IDs and the comma
// after them, from the first of first, the word's phrase, to the text at next,
// and gives that text the sentence's capital: "Per [c2], steam rises" reads
// "Steam rises". Markup stays, so that what it wraps still pairs up; dropHollow
// drops it if left empty.
func markOpening(parts []string, drop []bool, first []int, next int) {
	at := slices.IndexFunc(first, func(i int) bool { return !isSpace(parts[i]) })
	for i := first[at]; i < next; i++ {
		drop[i] = drop[i] || !markupTag.MatchString(parts[i])
	}
	parts[next] = capitalized(parts[next])
}

// capitalized is a part with its first letter in capitals, a link's in its
// label. Code is as written, and so are a bare claim ID, which may be math, an
// entity and a link labelled only with claim IDs, which dropIDs names by its
// site and would no longer know as one in capitals.
func capitalized(part string) string {
	at := 0
	if unnamedLink.MatchString(part) {
		return part
	}
	if isLink(part) {
		for at < len(part) && part[at] == '<' && !strings.HasPrefix(part[at:], "<code") {
			at += strings.IndexByte(part[at:], '>') + 1
		}
	} else if strings.HasPrefix(part, "<") || strings.HasPrefix(part, "&") || claimID.MatchString(part) {
		return part
	}
	r, size := utf8.DecodeRuneInString(part[at:])
	if at < len(part) && part[at] == '<' || !unicode.IsLower(r) {
		return part
	}
	return part[:at] + string(unicode.ToUpper(r)) + part[at+size:]
}

// isPointer is whether a phrase is a pointing word and claim IDs in brackets,
// past any that cite what is before it, "[c1] See [c2]". In small letters after
// a full stop it opens no sentence, so that "Smith et al. see [c2]" keeps its
// verb; and "CF." in capitals is an abbreviation at the end of a sentence.
// Brackets that had only that are one too, "ice. (see [c2]). Steam".
func isPointer(parts []string, pair []int, words []int, opens bool) bool {
	n := 0
	for n < len(words) && isBracketedID(parts[words[n]]) {
		n++
	}
	if n == len(words) {
		return slices.ContainsFunc(words, func(i int) bool { return pair[i] > 0 })
	}
	word := parts[words[n]]
	if first, _ := utf8.DecodeRuneInString(word); word == "CF" || !opens && !unicode.IsUpper(first) {
		return false
	}
	if strings.EqualFold(word, "cf") && n+1 < len(words) {
		n++
	}
	return pointing(parts, words, n) && onlyIDs(parts, words[n+1:])
}

// onlyIDs is whether words are claim IDs in brackets of their own and what joins
// them, "[c2] and [c3]".
func onlyIDs(parts []string, words []int) bool {
	return len(words) > 0 && isBracketedID(parts[words[0]]) && isBracketedID(parts[words[len(words)-1]]) &&
		!slices.ContainsFunc(words, func(i int) bool { return !isBracketedID(parts[i]) && !joinPart.MatchString(parts[i]) })
}

// listsIDs is onlyIDs past what joins them to the phrase before, ", and [c3]".
func listsIDs(parts []string, words []int) bool {
	n := 0
	for n < len(words) && joinPart.MatchString(parts[words[n]]) {
		n++
	}
	return onlyIDs(parts, words[n:])
}

// markSentence marks a whole sentence, from its first word to its stop, and the
// space on one side of it: that before, unless nothing is there (kept false) or
// only it has a hard line break, which is of the prose.
func markSentence(parts []string, drop []bool, start, first, stop, to int, kept bool) {
	for i := first; i <= stop && i < to; i++ {
		drop[i] = true
	}
	after := min(stop+1, to)
	next := min(pastMarkup(parts, after, true), to)
	broken := func(from, to int) bool {
		return slices.ContainsFunc(parts[from:to], func(part string) bool { return strings.Contains(part, "<br>") })
	}
	keepBefore := kept && after < next && broken(start, first) && !broken(after, next)
	if !kept || keepBefore {
		markSpaces(parts, drop, after, next)
	}
	if !keepBefore {
		markSpaces(parts, drop, start, first)
	}
}

// markSpaces marks the space in parts[from:to].
func markSpaces(parts []string, drop []bool, from, to int) {
	for i := from; i < to; i++ {
		drop[i] = drop[i] || isSpace(parts[i])
	}
}

// markPhrases marks the phrases gone from a sentence that keeps others, each
// with the separator before it, or after it when no other is before.
func markPhrases(drop []bool, parts []string, list []phrase, gone []bool) {
	kept := false
	for i, p := range list {
		if gone[i] || !kept {
			for _, at := range p.sep {
				drop[at] = true
			}
		}
		if gone[i] {
			// The space before the sentence stays, for what is left of it.
			for n, at := range p.parts {
				drop[at] = i > 0 || n > 0 || !isSpace(parts[at])
			}
			continue
		}
		if !kept && i > 0 && len(p.parts) > 0 && isSpace(parts[p.parts[0]]) {
			drop[p.parts[0]] = true
		}
		kept = true
	}
}
