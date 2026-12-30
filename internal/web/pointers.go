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
// we see [c2].", and stays. One that points at text too keeps that, without the
// conjunction between (dropPointedJoins).
func dropPointers(rendered string) string {
	return dropPointedJoins(inProse(rendered, dropBlockPointers))
}

// inProse is rendered without the parts that mark marks in drop, called for each
// block, parts[from:to], that is not code.
func inProse(rendered string, mark func(parts []string, pair []int, drop []bool, from, to int)) string {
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
			mark(parts, pair, drop, from, i)
		}
		from = i + 1
	}
	return without(parts, drop)
}

// dropPointedJoins drops the conjunctions after the claim IDs a pointing word
// points at, "see [c2] and steam": "and" joined the ID to "steam", so "see
// steam" is left, not "see and steam". Where the word is no pointer
// (pointerAt), "As we see [c2] and steam rises", the conjunction joins what is
// around the ID, and stays, as it does after any other word, "ice [c1] and
// steam". It goes over what the pointers' own pass left, which may have brought
// the word to other IDs: "(see [c2], [c3] and steam)" is "(see [c3] and steam)"
// by then.
func dropPointedJoins(rendered string) string {
	return inProse(rendered, func(parts []string, pair []int, drop []bool, from, to int) {
		for open := from; open < to; open++ {
			if pair[open] > 0 {
				markPointedJoins(parts, pair, drop, open+1, pair[open])
			}
		}
		markPointedJoins(parts, pair, drop, from, to)
	})
}

// markPointedJoins is dropPointedJoins for parts[from:to], a block or the inside
// of brackets.
func markPointedJoins(parts []string, pair []int, drop []bool, from, to int) {
	for start := from; start < to; {
		stop := sentenceStop(parts, pair, start, to)
		for i, p := range phrases(parts, pair, start, stop) {
			words := phraseWords(parts, p.parts)
			_, last := pointerAt(parts, p, words, i > 0 || start == from)
			if last < 0 {
				continue
			}
			for n := last + 1; n < len(words) && (isBracketedID(parts[words[n]]) || joinPart.MatchString(parts[words[n]])); n++ {
				if isBracketedID(parts[words[n]]) {
					last = n
				}
			}
			if n := conjunctions(parts, words, last+1); n > last+1 && n < len(words) {
				markBetween(parts, drop, words[last]+1, words[n])
			}
		}
		start = stop + 1
	}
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
		list := unchain(parts, drop, phrases(parts, pair, start, stop), !kept)
		sentence := !bracketed || start > from
		gone, whole := pointers(parts, pair, drop, list, !kept, sentence)
		words := phraseWords(parts, list[0].parts)
		switch {
		case whole:
			found = true
			markSentence(parts, drop, start, words[0], stop, to, kept)
		case slices.Contains(gone, true):
			markPhrases(drop, parts, list, gone)
			markHead(parts, drop, list, gone, sentence)
			kept = true
		case len(words) > 0 || len(list) > 1 || stop < to:
			kept = true
		}
		start = stop + 1
	}
	return found && !kept
}

// unchain drops a pointing word and its claim IDs where a conjunction joins them
// to another pointing word, with a comma or not, "see [c2] and see ice" or "see
// [c2], [c3], and cf. ice": with the IDs alone gone it read "see see ice", or
// "see, and see ice". A comma alone joins it to the same word again, "see [c2],
// see ice", but not to another, which may be prose, "see [c2], per capita".
// What joins the two goes too, and the second word takes the first's place and
// its capital, "See [c2] and see ice." reading "See ice.". Markup stays, so
// that what it wraps still pairs up. The phrases it spans become one, which
// pointers then judges as if it were written so: "see [c2], and see [c3]" is
// "see [c3]", and goes whole. opens is as for pointers.
func unchain(parts []string, drop []bool, list []phrase, opens bool) []phrase {
	for i := 0; i < len(list); {
		last, word, next := chained(parts, list, i, i > 0 || opens)
		if word < 0 {
			i++
			continue
		}
		for at := word; at < next; at++ {
			drop[at] = drop[at] || !markupTag.MatchString(parts[at])
		}
		if first, _ := utf8.DecodeRuneInString(parts[word]); unicode.IsUpper(first) {
			parts[next] = capitalized(parts[next])
		}
		before := slices.DeleteFunc(slices.Clone(list[i].parts), func(at int) bool { return at >= word })
		after := slices.DeleteFunc(slices.Clone(list[last].parts), func(at int) bool { return at < next })
		list[i].parts = append(before, after...)
		// The joined phrase may start another such chain, "see [c2] and see
		// [c3] and see ice", so it is looked at again.
		list = slices.Delete(list, i+1, last+1)
	}
	return list
}

// chained is where the pointing word of phrase i, word, is joined by a
// conjunction to another, or by a comma to the same one, next, both as indexes
// of parts, and the phrase that one is in, last; word is -1 where there is
// none. Between the two are only the first word's claim IDs, what joins them
// and, across phrases, commas.
func chained(parts []string, list []phrase, i int, opens bool) (last, word, next int) {
	words := phraseWords(parts, list[i].parts)
	at, ids := pointerAt(parts, list[i], words, opens)
	if at < 0 {
		return i, -1, -1
	}
	if n := chainedIn(parts, words, ids); n >= 0 {
		return i, words[at], words[n]
	}
	if !onlyIDs(parts, words[ids:]) {
		return i, -1, -1
	}
	for last = i + 1; last < len(list) && parts[list[last].sep[len(list[last].sep)-1]] == ","; last++ {
		rest := phraseWords(parts, list[last].parts)
		if listsIDs(parts, rest) {
			continue
		}
		if n := conjunctions(parts, rest, 0); n < len(rest) && pointsOn(parts[rest[n]]) &&
			(n > 0 || strings.EqualFold(parts[rest[n]], parts[words[at]])) {
			return last, words[at], rest[n]
		}
		// The list may end in the phrase that joins it on, "see [c2], [c3] and
		// see ice", with no comma before the conjunction.
		ids := 0
		for ids < len(rest) && joinPart.MatchString(parts[rest[ids]]) {
			ids++
		}
		if n := chainedIn(parts, rest, ids); n >= 0 {
			return last, words[at], rest[n]
		}
		break
	}
	return i, -1, -1
}

// opening is where the word that may point is among a phrase's words: past any
// claim IDs that cite what is before it, and after a semicolon past the
// conjunctions too, "; and see [c3]". After a comma a conjunction may join two
// verbs, "They melt ice, and see [c2]", and stays the phrase's first word.
func (p phrase) opening(parts []string, words []int) int {
	if len(p.sep) > 0 && parts[p.sep[len(p.sep)-1]] == ";" {
		return headText(parts, words)
	}
	n := 0
	for n < len(words) && isBracketedID(parts[words[n]]) {
		n++
	}
	return n
}

// pointerAt is where the pointing word of phrase p, whose words are given, is
// (opening), and where the IDs it points at start, as isPointer has them; at is
// -1 where the phrase opens on no such word and an ID.
func pointerAt(parts []string, p phrase, words []int, opens bool) (at, ids int) {
	n := p.opening(parts, words)
	if n == len(words) {
		return -1, -1
	}
	word := parts[words[n]]
	if first, _ := utf8.DecodeRuneInString(word); word == "CF" || !opens && !unicode.IsUpper(first) {
		return -1, -1
	}
	ids = n + 1
	if strings.EqualFold(word, "cf") && ids < len(words) {
		ids++
	}
	if !pointing(parts, words, ids-1) || ids >= len(words) || !isBracketedID(parts[words[ids]]) {
		return -1, -1
	}
	return n, ids
}

// chainedIn is where, within one phrase, the claim IDs from ids on are joined by
// a conjunction to another pointing word, "[c2] and [c3] and see ice", or -1.
func chainedIn(parts []string, words []int, ids int) int {
	for p := ids; p < len(words) && isBracketedID(parts[words[p]]); {
		n := conjunctions(parts, words, p+1)
		if n > p+1 && n < len(words) && pointsOn(parts[words[n]]) {
			return n
		}
		for p++; p < len(words) && joinPart.MatchString(parts[words[p]]); p++ {
		}
	}
	return -1
}

// pointsOn is whether a word after a conjunction is another pointing word.
// "cf" alone counts, as the full stop of a "cf." before text may end the
// sentence here (sentenceStop); "CF" is an abbreviation (isPointer).
func pointsOn(word string) bool {
	return strings.EqualFold(word, "see") || strings.EqualFold(word, "per") || word != "CF" && strings.EqualFold(word, "cf")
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
		if !isPointer(parts, pair, list[i], i > 0 || opens) {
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
		points := next == len(list) || !comma(next) || isPointer(parts, pair, list[next], true)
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
// that "see steam" is left, as with no comma (dropPointedJoins), not "see, and steam".
// With no conjunction the comma goes too, "(see [c2], steam)" "(see steam)",
// unless the word opens a sentence (opens): there the comma is the sentence's,
// "Per [c2], steam rises", and "Per steam rises" would say something else, so
// the word goes with its IDs (markOpening). Another pointing word after a
// conjunction, "see [c2], and see ice", or the same one after the comma, takes
// the first's place before this (unchain); any other after the comma may be
// prose, "(see [c2], per capita)", and is text as any.
func markJoined(parts []string, drop []bool, list []phrase, opens bool) {
	words, rest := phraseWords(parts, list[0].parts), phraseWords(parts, list[len(list)-1].parts)
	word := list[0].opening(parts, words)
	n := conjunctions(parts, rest, 0)
	if word == len(words) || n == len(rest) {
		return
	}
	if n == 0 && opens {
		markOpening(parts, drop, list[0].parts, rest[0])
		return
	}
	if strings.EqualFold(parts[words[word]], "cf") {
		word++
	}
	markBetween(parts, drop, words[word]+1, rest[n])
}

// markBetween marks parts[from:to], what is between two words, but for one
// space, a hard line break before any other.
func markBetween(parts []string, drop []bool, from, to int) {
	space := -1
	for i := from; i < to; i++ {
		if isSpace(parts[i]) && (space < 0 || strings.Contains(parts[i], "<br>") && !strings.Contains(parts[space], "<br>")) {
			space = i
		}
	}
	for i := from; i < to; i++ {
		drop[i] = i != space
	}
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
// past what may come before the word, "[c1] See [c2]" (opening). In small
// letters after a full stop it opens no sentence, so that "Smith et al. see
// [c2]" keeps its verb; and "CF." in capitals is an abbreviation at the end of a
// sentence. Brackets that had only that are one too, "ice. (see [c2]). Steam".
func isPointer(parts []string, pair []int, p phrase, opens bool) bool {
	words := phraseWords(parts, p.parts)
	n := p.opening(parts, words)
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

// markHead marks the conjunctions that open the first text left of a sentence,
// where a phrase gone was before it: with nothing left for them to join,
// "(see [c2]; and steam)" read "(and steam)". After other text they stay, "(ice;
// see [c2]; or steam)" reading "(ice; or steam)". Claim IDs are no text, as the
// passes after this one drop them, and those before that text go here. A
// sentence, not the start of brackets, gives the text its capital: "See [c2];
// and steam rises" reads "Steam rises". Markup stays, so that what it wraps
// still pairs up.
func markHead(parts []string, drop []bool, list []phrase, gone []bool, sentence bool) {
	after := false
	for i, p := range list {
		words := phraseWords(parts, p.parts)
		if gone[i] || len(words) == 0 || listsIDs(parts, words) {
			after = after || gone[i]
			continue
		}
		n := headText(parts, words)
		if !after || n == len(words) {
			return
		}
		for at := words[0]; at < words[n]; at++ {
			drop[at] = drop[at] || !markupTag.MatchString(parts[at])
		}
		if sentence {
			parts[words[n]] = capitalized(parts[words[n]])
		}
		return
	}
}

// headText is where a phrase's text starts, past its conjunctions and claim IDs,
// "and [c3] or steam", with any joiner between two IDs, "[c3] to [c4]".
func headText(parts []string, words []int) int {
	n := 0
	for n < len(words) {
		joinsIDs := n > 0 && n+1 < len(words) && isBracketedID(parts[words[n-1]]) &&
			joinPart.MatchString(parts[words[n]]) && isBracketedID(parts[words[n+1]])
		if isBracketedID(parts[words[n]]) || joinsIDs {
			n++
			continue
		}
		next := conjunctions(parts, words, n)
		if next == n {
			break
		}
		n = next
	}
	return n
}
