package ui

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"golang.org/x/text/unicode/norm"
)

// Where a fact-check quote may begin and end on a page. A quote cut inside a
// word or a number says what the page does not: "size is 10" is in a page's
// "size is 100". The report's quotes keep a looser rule (keepsEdges): wrongly
// removing a quote's marks is the risk there, and a claim resting on a figure
// the page does not give is the risk here, so a doubtful edge is refused and
// the checker can quote the whole number.

// Making a page visible text loses what some edges depend on: "10⁶" becomes
// "106", "2020¹" becomes "20201", and the break in "in-\nsecure" a space. Each
// such character is swapped for a code before that and back after it. A code
// takes the place of one character and the rules of visibleText treat it as
// that character (the classes below), so the text comes out as it does without
// them: TestCodesLeaveVisibleTextAlone holds every code to that.

// codeBase is added to a character to make its code, in a private use plane.
const codeBase = 0x100000

const (
	// brokenHyphen is the code of the hyphen of a word the page breaks across
	// two lines.
	brokenHyphen = codeBase + '-'
	// groupSpaces are the spaces typography writes between thousands, and
	// codedSpaces their codes.
	groupSpaces = "\u00a0\u2007\u2009\u202f"
	codedSpaces = "\U001000a0\U00102007\U00102009\U0010202f"
)

// codedDigits and codedWords are the codes whose character visible text writes
// as a digit, and as a letter or a number, for the classes of a pattern.
var (
	codedDigits = codesOf(func(r rune) bool { return r >= '0' && r <= '9' })
	codedWords  = codesOf(func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
)

// codesOf are the codes of the script characters that visible text writes as
// one of class.
func codesOf(class func(rune) bool) string {
	var sb strings.Builder
	for c := rune(0x80); c < 0x3000; c++ {
		if r, _ := utf8.DecodeRuneInString(norm.NFKC.String(string(c))); scripted(c) && class(r) {
			sb.WriteRune(codeBase + c)
		}
	}
	return sb.String()
}

// scripted reports whether r is a raised or lowered character that gets a
// code. Brackets do not: visible text makes them markup.
func scripted(r rune) bool { return footnoteMark(r) && !strings.ContainsRune("⁽⁾₍₎", r) }

// uncoded is the character r is the code of, as visible text writes it.
func uncoded(r rune) (string, bool) {
	c := r - codeBase
	if c == '-' || c > 0 && (scripted(c) || strings.ContainsRune(groupSpaces, c)) {
		return norm.NFKC.String(string(c)), true
	}
	return "", false
}

var (
	// noteLink is a footnote marker written as a link after what it notes,
	// emphasis that ends there between them ("**2020**[1](#fn1)").
	noteLink = regexp.MustCompile(`[^\s!\[\\*_][*_]*\[(\d{1,3})\]\(`)
	// grouped is a number with spaces between its thousands, coded.
	grouped = regexp.MustCompile(`\p{Nd}{1,3}(?:[` + codedSpaces + `]\p{Nd}{3})+`)
)

// coded is t, decoded, with the characters that get a code swapped for it.
func (t placed) coded() placed {
	s := t.s
	var out []edit
	code := func(from, to int, r rune) { out = append(out, edit{from: from, to: to, with: string(r)}) }
	for i, r := range s {
		if scripted(r) || strings.ContainsRune(groupSpaces, r) {
			code(i, i+utf8.RuneLen(r), codeBase+r)
		}
	}
	if strings.Contains(s, "](") {
		raised := []rune("⁰¹²³⁴⁵⁶⁷⁸⁹")
		for _, m := range noteLink.FindAllStringSubmatchIndex(s, -1) {
			for i := m[2]; i < m[3]; i++ {
				code(i, i+1, codeBase+raised[s[i]-'0'])
			}
		}
	}
	if strings.Contains(s, "-\n") {
		for _, m := range lineHyphen.FindAllStringSubmatchIndex(s, -1) {
			code(m[3], m[3]+1, brokenHyphen)
		}
	}
	slices.SortFunc(out, func(a, b edit) int { return cmp.Compare(a.from, b.from) })
	return t.edited(out)
}

// plainSpaces is t, with its markup gone, with its coded spaces made plain but
// for those between a number's thousands.
func (t placed) plainSpaces() placed {
	if !strings.ContainsAny(t.s, codedSpaces) {
		return t
	}
	keep := map[int]bool{}
	for _, m := range grouped.FindAllStringIndex(t.s, -1) {
		before, _ := runesAt(t.s, m[0])
		_, after := runesAt(t.s, m[1])
		for i, r := range t.s[m[0]:m[1]] {
			keep[m[0]+i] = !unicode.IsDigit(r) && !unicode.IsDigit(before) && !unicode.IsDigit(after)
		}
	}
	return t.replaced(func(i int, r rune) (string, bool) {
		return " ", strings.ContainsRune(codedSpaces, r) && !keep[i]
	})
}

// textForm is a visible text of the page, with its codes and without.
type textForm struct {
	text, coded string
	// shifts are, for each code, where its character ends in text and how much
	// further on that is in coded.
	shifts [][2]int
}

// newTextForm is visibleText of s, as a textForm.
func newTextForm(s string) textForm { return decodedForm(placed{s: s}.decoded().s) }

// decodedForm is newTextForm of a text already decoded.
func decodedForm(s string) textForm {
	f := textForm{coded: placed{s: s}.coded().shown().s}
	var sb strings.Builder
	for i, r := range f.coded {
		if plain, ok := uncoded(r); ok {
			sb.WriteString(plain)
			f.shifts = append(f.shifts, [2]int{sb.Len(), i + utf8.RuneLen(r) - sb.Len()})
			continue
		}
		sb.WriteString(f.coded[i : i+runeLenAt(f.coded, i)])
	}
	f.text = sb.String()
	return f
}

// runeLenAt is the length of the character at i of s, 1 for a stray byte.
func runeLenAt(s string, i int) int {
	_, n := utf8.DecodeRuneInString(s[i:])
	return n
}

// holdsWhole reports whether the form holds sub with no word or number cut at
// either end.
func (f textForm) holdsWhole(sub string) bool { return f.wholeAt(sub) >= 0 }

// wholeAt is where in the form's text the first sub holdsWhole accepts
// starts, or -1.
func (f textForm) wholeAt(sub string) int {
	return whereHeld(f.text, sub, func(k int, repeats bool) bool {
		at := k
		i, found := slices.BinarySearchFunc(f.shifts, k, func(s [2]int, k int) int { return cmp.Compare(s[0], k) })
		if found {
			i++
		}
		if i > 0 {
			at += f.shifts[i-1][1]
		}
		return isEdge(f.coded, at, repeats)
	})
}

// whereHeld is the first place s holds sub where edge accepts both its ends,
// or -1.
//
// A scraper can lose the break between two copies of a line ("returned
// falsepanic: ... returned false"), and the words it ran together are no word
// of the page: edge is told where a passage of several words meets another
// copy of itself.
func whereHeld(s, sub string, edge func(k int, repeats bool) bool) int {
	return indexWhere(s, sub, 0, len(s), func(i, j int) bool {
		before, after := repeatsAt(s, sub, i)
		return edge(i, before) && edge(j, after)
	})
}

// repeatsAt reports whether sub, of several words and at i of s, has another
// copy of itself right before it and right after it.
func repeatsAt(s, sub string, i int) (before, after bool) {
	several := strings.ContainsFunc(sub, unicode.IsSpace)
	return several && strings.HasSuffix(s[:i], sub), several && strings.HasPrefix(s[i+len(sub):], sub)
}

// holdsRaw is holdsWhole in the page as written, its edges judged where they
// are in the visible text. Markup and unusual characters hide a cut: "costs
// **1**" ends at an asterisk on a page that shows "costs 1,000", and "[2](url)"
// at a space where "2 × 10⁶" goes on.
//
// Every place the page holds q is judged, however many come before one that
// does not cut it, and the page is made visible text once for them all.
func (p *pageText) holdsRaw(q string) bool {
	var ends []int // where q starts and stops, in turn
	indexWhere(p.text, q, 0, len(p.text), func(i, j int) bool {
		ends = append(ends, i, j)
		return false
	})
	if ends == nil {
		return false
	}
	t := placed{s: p.text, at: ends}.decoded().coded()
	if shown := t.shown(); shown.s != "" {
		t = shown
	}
	edge := func(n int, repeats bool) bool { return t.at[n] >= 0 && isEdge(t.s, t.at[n], repeats) }
	for n := 0; n < len(ends); n += 2 {
		if before, after := repeatsAt(p.text, q, ends[n]); edge(n, before) && edge(n+1, after) {
			return true
		}
	}
	return false
}

// invisible are the characters that only say where a line may break. A joiner
// is not one: "👩‍💻" is another character without it, and Persian another word.
const invisible = "\u00ad\u200b\u2060\ufeff"

// invisibles are the invisible characters of s to drop: those outside code,
// whose characters all count. A soft hyphen at a line's end is shown: it is the
// hyphen of a broken word.
func invisibles(s string) []edit {
	if !strings.ContainsAny(s, invisible) {
		return nil
	}
	var out []edit
	code := codeSegments([]byte(s))
	for i, r := range s {
		for len(code) > 0 && code[0].Stop <= i {
			code = code[1:]
		}
		if !strings.ContainsRune(invisible, r) || len(code) > 0 && code[0].Start <= i {
			continue
		}
		e := edit{from: i, to: i + utf8.RuneLen(r)}
		if r == '\u00ad' && strings.HasPrefix(s[e.to:], "\n") {
			e.with = "-"
		}
		out = append(out, e)
	}
	return out
}

// codeSegments is where the Markdown src has code, spans and blocks, in order.
func codeSegments(src []byte) []text.Segment {
	var segs []text.Segment
	_ = ast.Walk(markdownParser.Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.(type) {
		case *ast.CodeSpan:
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					segs = append(segs, t.Segment)
				}
			}
			return ast.WalkSkipChildren, nil
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			segs = append(segs, n.Lines().Sliced(0, n.Lines().Len())...)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	// invisibles walks these beside s, so their order must be the source's.
	slices.SortFunc(segs, func(a, b text.Segment) int { return a.Start - b.Start })
	return segs
}

// plainChars is s with what is written in several ways written in one: an
// accented letter can be one code point or two, a line can end in CRLF, and a
// word can have a break marked in it that is not shown. A quote copied from a
// page may differ from the stored text in each.
func plainChars(s string) string {
	s = composed(s)
	return placed{s: s}.edited(invisibles(s)).s
}

// composed is plainChars with the invisible characters left in.
func composed(s string) string { return strings.ReplaceAll(norm.NFC.String(s), "\r\n", "\n") }

// isEdge reports whether a word or number may begin or end at position k of
// s, a visible text with its codes.
//
// A letter and a digit side by side are one word ("IPv6", "0xFF", "10MB"),
// unlike in the report's quotes: a raised footnote marker is a code here, and
// no digit. Digits side by side are one number in every script, the
// space-less ones included, and between two copies of a passage.
func isEdge(s string, k int, repeats bool) bool {
	const reach = 256 // bytes, more than a number or a formula takes
	from := max(0, k-reach)
	s, k = s[from:min(len(s), k+reach)], k-from
	if cutsNumber(s, k) || cutsToken(s, k) || cutsBrokenWord(s, k) || cutsJoined(s, k) {
		return false
	}
	before, after := runesAt(s, k)
	mixed := letter(before) && unicode.IsDigit(after) || unicode.IsDigit(before) && letter(after)
	return repeats || !joinedAt(s, k) && (!mixed || spaceless(before) || spaceless(after))
}

// cutsJoined reports whether position k of s is beside a zero-width joiner or
// non-joiner inside a word or an emoji, or an invisible character that code
// keeps. One beside a space is a stray of the
// page's editor and joins nothing.
func cutsJoined(s string, k int) bool {
	const joiners = "\u200c\u200d" + invisible
	head, tail := strings.TrimRight(s[:k], joiners), strings.TrimLeft(s[k:], joiners)
	if len(head)+len(tail) == len(s) {
		return false
	}
	before, _ := utf8.DecodeLastRuneInString(head)
	after, _ := utf8.DecodeRuneInString(tail)
	joins := func(r rune) bool { return r != utf8.RuneError && (wordRune(r) || unicode.IsSymbol(r)) }
	return joins(before) && joins(after)
}

// cutsBrokenWord reports whether position k of s is at the hyphen of a word
// the page breaks across two lines: "in-\nsecure" reads "in- secure" or
// "in-secure", and "secure" began a word in each. A real hyphen at a line's
// end ("well-\nknown") looks the same, and is refused too.
func cutsBrokenWord(s string, k int) bool {
	_, after := runesAt(s, k)
	before, _ := utf8.DecodeLastRuneInString(strings.TrimRightFunc(s[:k], unicode.IsSpace))
	return after == brokenHyphen || before == brokenHyphen
}

// numberMarks are the marks written inside a number: decimal points and the
// separators of thousands ("1.5", "1,000", "1'000"), Arabic ones included, and
// the bar of a fraction: "½" is "1⁄2" in visible text.
const numberMarks = ",.'’·٫٬⁄" + codedSpaces

// cutsNumber reports whether position k of s is inside a number: between two
// digits, beside one of its numberMarks with a digit on both sides, or after
// the point that starts ".5".
func cutsNumber(s string, k int) bool {
	before, after := runesAt(s, k)
	if strings.ContainsRune(numberMarks, after) {
		_, after = runesAt(s, k+utf8.RuneLen(after))
	} else if strings.ContainsRune(numberMarks, before) {
		mark, at := before, k-utf8.RuneLen(before)
		if (mark == '.' || mark == '٫') && unicode.IsDigit(after) && opensNumber(s[:at]) {
			return true
		}
		before, _ = runesAt(s, at)
	}
	return unicode.IsDigit(before) && unicode.IsDigit(after)
}

// opensNumber reports whether a number written without its zero can follow s:
// after a space, an opening bracket or quote, a dash, a sign or a colon. After
// a word or what closes one, the point ends a sentence ("grew.5" is a
// footnote), so a straight quotation mark counts by what is before it.
func opensNumber(s string) bool {
	s = strings.TrimRight(s, `"'`)
	r, n := utf8.DecodeLastRuneInString(s)
	return n == 0 || unicode.IsSpace(r) || strings.ContainsRune(":;,/", r) ||
		unicode.In(r, unicode.Ps, unicode.Pi, unicode.Pd, unicode.Sc, unicode.Sm)
}

const (
	raised  = `[\x{1000B2}\x{1000B3}\x{1000B9}\x{102070}\x{102074}-\x{102079}]`
	raised1 = `[\x{1000B2}\x{1000B3}\x{102070}\x{102074}-\x{102079}]` // but ¹
	sign    = `[\x{10207A}\x{10207B}]`
	lowered = `[\x{102080}-\x{10209F}]`
	charge  = raised + `*` + sign + raised + `*`
	// element is what a chemical formula is written with, and group a part of
	// one in brackets, with at most one more inside: "(CN)", "[Fe(CN)₆]".
	element = `[\p{Latin}\p{Greek}\p{Nd}·]`
	inGroup = `(?:` + element + `|` + lowered + `|` + raised + `|` + sign + `)*`
	// compound is a group that is itself a formula: "[Fe(CN)₆]", not "(g)".
	compound = `[(\[](?:` + inGroup + `|[(\[]` + inGroup + `[)\]])*` + lowered + inGroup + `[)\]]`
	group    = `[(\[]` + inGroup + `(?:[(\[]` + inGroup + `[)\]]` + inGroup + `)*[)\]]`
)

// wholeToken is what no quote may cut though its parts look like words: a
// number with an exponent ("1e-3", "10^6", "2 × 10⁶", a lone "10⁶"), the raised
// unit of a measure (the "m²" of "5 m²"), what has a raised sign ("2⁻³", "s⁻¹",
// "Ca²⁺") or power ("2ⁿ"), a fraction ("¹⁄₂"), a formula with its brackets and
// its charge ("CO₂", "Ca₃(PO₄)₂", "K₄[Fe(CN)₆]", "[Fe(CN)₆]⁴⁻"). A raised number
// after anything else is a footnote marker, and so is "10¹".
//
// plainToken is the part written without codes. Most text has none, and is
// spared the rest.
var (
	plainToken = regexp.MustCompile(`\p{Nd}(?:[eE]|\^)[-+−]?\p{Nd}+|\p{Nd} ?[×x·*] ?10\^[-+−]?\p{Nd}+`)
	wholeToken = regexp.MustCompile(`\p{Nd} ?[×x·*] ?10` + sign + `?` + raised + `+` +
		`|(?:^|[^\p{Nd}.,])(10(?:` + sign + raised + `+|` + raised + `{2,}|` + raised1 + `))` +
		`|(?:^|[^\p{L}\p{Nd}])((?:[A-Z][a-z]?\p{Nd}*)+(?:` + compound + `)+)` +
		`|\p{Nd} ?((?:[kcdmµμn]?m|ft|in|mi|yd)[\x{1000B2}\x{1000B3}])` +
		`|` + raised + `+⁄` + lowered + `+` +
		`|\p{Nd}\x{10207F}` +
		`|(?:(?:` + element + `|` + group + `)*(?:` + charge + `|` + lowered + `+)(?:` + compound + `)*)+\p{Latin}*` +
		`|[\p{L}\p{Nd})\]][)\]]*(?:` + charge + `|` + lowered + `+)`)
)

// cutsToken reports whether position k of s is inside a wholeToken.
func cutsToken(s string, k int) bool {
	for _, m := range plainToken.FindAllStringIndex(s, -1) {
		if m[0] < k && k < m[1] {
			return true
		}
	}
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= codeBase }) {
		return false
	}
	for _, m := range wholeToken.FindAllStringSubmatchIndex(s, -1) {
		// A group is the token, where what is before it only tells what it is.
		from := max(m[0], m[2], m[4], m[6])
		if from < k && k < m[1] {
			return true
		}
	}
	return false
}

// runesAt are the characters before and after position k of s.
func runesAt(s string, k int) (before, after rune) {
	before, _ = utf8.DecodeLastRuneInString(s[:k])
	after, _ = utf8.DecodeRuneInString(s[k:])
	return before, after
}
