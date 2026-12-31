package ui

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// The citation linter. The report call is told to cite by linking its sources,
// and the program lists them. What it writes besides points at nothing the
// reader has: a number with no list behind it, a claim or passage ID, a link
// to a page the run never read. They are taken out in code, and recorded.

// The kinds of CitationRepair.
const (
	repairMarker = "marker"
	repairLink   = "link"
	// repairAddress is a link sent to the page the run read.
	repairAddress = "address"
)

var (
	// citeMarker is a bracketed citation: the prompts' own references
	// (answerInternalRef), numbers ("[3]", "[1, 4]", "[2-5]", "[^1]") and the
	// "【3†source】" some models are trained on.
	citeMarker = regexp.MustCompile(answerInternalRef.String() +
		`|\[\^?\d{1,3}(?:[ \t]*[,;–-][ \t]*\^?\d{1,3})*\]|【[^】\n]{1,40}】`)
	// numberMarker is the kind of citeMarker that can also be prose.
	numberMarker = regexp.MustCompile(`^\[\^?\d{1,3}(?:[ \t]*[,;–-][ \t]*\^?\d{1,3})*\]$`)
	markerNumber = regexp.MustCompile(`\d+`)
	// beforeInterval is what comes before a pair of numbers that is a range
	// of values, not two citations: "a score in [1, 5]".
	beforeInterval = regexp.MustCompile(`(?i)(?:\b(?:in|range|interval|between|from|within|of|over|scale|∈)|[=∈])[ \t]*$`)
	// listedNumber is a line of a source list the report wrote itself, which
	// its markers do name: "[3] Title, https://…" or "[^3]: Title".
	listedNumber = regexp.MustCompile(`(?m)^[ \t]*(?:[-*][ \t]+)?\[\^?(\d{1,3})\](?::|[^\n]*https?://)`)
	// webScheme is what makes an address written out a link.
	webScheme = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?`)
)

// knownSources gives the address a link to one of the run's sources should
// have: its own, or that of the page the run read when it names the same page
// without its tracking parameters or the same paper elsewhere (a DOI, the
// publisher's page). "" for a link to none, or to what could be two of them. A
// source nothing was fetched from counts only in a run that fetched nothing at
// all, as for a claim's sources: there every link is to one, and the report
// says so.
func knownSources(findings []agent.Finding) func(url string) string {
	retrieved := sourcesRetrieved(findings)
	pages, papers := map[string]string{}, map[string][]string{}
	for _, f := range findings {
		key := tools.CanonicalURL(f.URL)
		if key == "" || retrieved && !fetched(f) {
			continue
		}
		pages[key] = cmp.Or(pages[key], f.URL)
		if f.Paper != nil {
			for _, k := range f.Paper.Keys(f.Title) {
				papers[k] = appendNew(papers[k], pages[key])
			}
		}
	}
	return func(url string) string {
		key := tools.CanonicalURL(url)
		if key == "" {
			return ""
		}
		if _, ok := pages[key]; ok {
			return url
		}
		if to, ok := lookupPage(key, pages); ok {
			return to
		}
		p, _ := tools.PaperOf(url)
		var same []string
		for _, k := range p.Keys("") {
			same = appendNew(same, papers[k]...)
		}
		if len(same) != 1 {
			return ""
		}
		return same[0]
	}
}

// lintCitations is md without the markers and links that cite none of the
// run's sources, its other links to the pages the run read, and what was
// changed. Code is left as it is.
func lintCitations(md string, known func(string) string) (string, []agent.CitationRepair) {
	var out []agent.CitationRepair
	before := md
	// A linked image is a link inside a link: the outer goes first.
	for range 3 {
		next, links := repairLinks(md, known)
		if len(links) == 0 {
			break
		}
		md, out = next, append(out, links...)
	}
	md, markers := dropMarkers(md, listedNumbers(before, md))
	return md, append(out, markers...)
}

// lintSummary lints what the model wrote of a report: all of it but head, the
// answer section the program put on top. An opening cut from the report is
// linted as the report is, and not counted twice.
func lintSummary(sum *agent.Summary, head string, findings []agent.Finding) {
	known := knownSources(findings)
	if !strings.HasPrefix(sum.Report, head) {
		head = ""
	}
	raw := sum.Report
	body, repairs := lintCitations(raw[len(head):], known)
	sum.Report, sum.Repairs = head+body, repairs
	switch {
	case head != "" || sum.Executive == "":
	case sum.Executive == agent.ExtractExecutive(raw):
		sum.Executive = agent.ExtractExecutive(sum.Report)
	default:
		sum.Executive, _ = lintCitations(sum.Executive, known)
	}
}

// listedNumbers are the numbers md lists a source under. One whose line had an
// address before the stray links went, and has none now, listed no source.
func listedNumbers(before, md string) map[string]bool {
	listed, linked := map[string]bool{}, map[string]bool{}
	lines := func(md string, each func(number string, address bool)) {
		for _, loc := range listedNumber.FindAllStringSubmatchIndex(md, -1) {
			line, _, _ := strings.Cut(md[loc[2]:], "\n")
			each(md[loc[2]:loc[3]], strings.Contains(line, "://"))
		}
	}
	lines(before, func(n string, address bool) { linked[n] = linked[n] || address })
	lines(md, func(n string, address bool) { listed[n] = listed[n] || address || !linked[n] })
	return listed
}

// dropMarkers removes the citation markers that name no citation. listed are
// the numbers the report lists a source under.
func dropMarkers(md string, listed map[string]bool) (string, []agent.CitationRepair) {
	pctx := parser.NewContext()
	info := proseWithLabels([]byte(md), pctx)
	quotes := quoteSpans(proseMask(md))
	var locs [][]int
	var out []agent.CitationRepair
	for _, loc := range citeMarker.FindAllIndex(info.masked, -1) {
		if keepsMarker(md, loc, listed, quotes) {
			continue
		}
		out = append(out, agent.CitationRepair{Kind: repairMarker, Text: md[loc[0]:loc[1]]})
		// The colon of a footnote's own line goes with its number.
		line := md[strings.LastIndexByte(md[:loc[0]], '\n')+1 : loc[0]]
		if strings.Trim(line, " \t-*") == "" && strings.HasPrefix(md[loc[1]:], ":") {
			loc = []int{loc[0], loc[1] + 1}
		}
		locs = append(locs, loc)
	}
	return cutProse(md, info, locs), out
}

// keepsMarker reports whether a bracketed number is not a dangling citation:
// one the report lists a source under, an edit inside a quotation, an index
// from zero or a range of values.
func keepsMarker(md string, loc []int, listed map[string]bool, quotes [][]int) bool {
	marker := md[loc[0]:loc[1]]
	if !numberMarker.MatchString(marker) {
		return false
	}
	if slices.ContainsFunc(quotes, func(q []int) bool { return q[0] < loc[0] && loc[1] < q[1] }) {
		return true
	}
	ns := markerNumber.FindAllString(marker, -1)
	if slices.Contains(ns, "0") || !slices.ContainsFunc(ns, func(n string) bool { return !listed[n] }) {
		return true
	}
	return len(ns) == 2 && beforeInterval.MatchString(md[strings.LastIndexByte(md[:loc[0]], '\n')+1:loc[0]])
}

// proseWithLabels is answerProseMask with the words of links in it too: a
// claim ID in one shows to the reader as any other does.
func proseWithLabels(src []byte, pctx parser.Context) proseMaskInfo {
	info := answerProseMask(src, pctx)
	_ = ast.Walk(markdownParser.Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch t := n.(type) {
		case *ast.CodeSpan, *ast.Image, *ast.AutoLink, *ast.RawHTML:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			if entering {
				copy(info.masked[t.Segment.Start:t.Segment.Stop], t.Segment.Value(src))
			}
		}
		return ast.WalkContinue, nil
	})
	return info
}

// linkEdit replaces src[from:to] with text.
type linkEdit struct {
	from, to int
	text     string
}

// repairLinks makes each link to a page that is none of the sources the words
// it was on, and sends one to another address of a source to the page the run
// read: the citation list and drsh verify know no other. An address written out
// that goes loses its scheme, or every reader would link it again.
func repairLinks(md string, known func(string) string) (string, []agent.CitationRepair) {
	src := []byte(md)
	r := &linkRepairs{md: md, known: known}
	_ = ast.Walk(markdownParser.Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := n.(type) {
		case *ast.Link:
			return r.link(t), nil
		case *ast.Image:
			if url := string(t.Destination); sourceTarget(url, known) != url {
				e, ok := unlinked(md, t.Pos()+1)
				e.from--
				r.add(e, ok, agent.CitationRepair{Kind: repairLink, URL: url})
			}
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink:
			if t.AutoLinkType == ast.AutoLinkURL {
				r.address(t.Pos(), string(t.URL(src)), string(t.Label(src)))
			}
		}
		return ast.WalkContinue, nil
	})
	return applyEdits(md, r.edits), r.out
}

// linkRepairs gathers repairLinks' edits of md.
type linkRepairs struct {
	md    string
	known func(string) string
	edits []linkEdit
	out   []agent.CitationRepair
}

func (r *linkRepairs) add(e linkEdit, ok bool, done agent.CitationRepair) {
	if !ok {
		return
	}
	done.Text = OneLine(cmp.Or(done.Text, e.text, r.md[e.from:e.to]))
	r.edits, r.out = append(r.edits, e), append(r.out, done)
}

func (r *linkRepairs) link(t *ast.Link) ast.WalkStatus {
	url, raw := footnoteTarget(linkDestination(t)), footnoteTarget(string(t.Destination))
	to := sourceTarget(url, r.known)
	if to == url {
		return ast.WalkContinue
	}
	words, ok := unlinked(r.md, t.Pos())
	if !ok {
		return ast.WalkSkipChildren
	}
	whole := r.md[words.from:words.to]
	if e, found := readdressed(r.md, words, raw, to); found {
		r.add(e, true, agent.CitationRepair{Kind: repairAddress, Text: cmp.Or(words.text, whole), URL: url, To: to})
		return ast.WalkContinue
	}
	r.add(words, true, agent.CitationRepair{Kind: repairLink, URL: url})
	// The line that gave a reference its address goes too: a reader that knows
	// footnotes prints it.
	if def := definitionOf(r.md, raw); def != nil && !strings.HasSuffix(whole, ")") {
		r.edits = append(r.edits, linkEdit{from: def[0], to: def[1]})
	}
	return ast.WalkSkipChildren
}

// address repairs an address written out, label as it stands at pos.
func (r *linkRepairs) address(pos int, url, label string) {
	to := sourceTarget(url, r.known)
	if to == url {
		return
	}
	e, ok := bareAddress(r.md, pos, label)
	if to == "" {
		r.add(e, ok, agent.CitationRepair{Kind: repairLink, URL: url})
		return
	}
	e.text = "<" + citeTarget.Replace(to) + ">"
	r.add(e, ok, agent.CitationRepair{Kind: repairAddress, Text: label, URL: url, To: to})
}

// readdressed is the edit that puts the address to in place of raw, a link's
// as written: in the link itself, whose span is link's, or in the definition
// it refers to. False when there is no address to put there.
func readdressed(md string, link linkEdit, raw, to string) (linkEdit, bool) {
	if raw == "" || to == "" {
		return linkEdit{}, false
	}
	e := linkEdit{text: citeTarget.Replace(to)}
	if i := strings.LastIndex(md[link.from:link.to], raw); i >= 0 && strings.HasSuffix(md[link.from:link.to], ")") {
		e.from, e.to = link.from+i, link.from+i+len(raw)
		return e, true
	}
	def := definitionOf(md, raw)
	if def == nil {
		return linkEdit{}, false
	}
	e.from, e.to = def[2], def[3]
	return e, true
}

// definitionOf is where md gives a reference its address raw, "[1]: address" or
// a footnote's "[^1]: [Title](address)": the start and end of the lines, then
// of the address. Nil when it does not.
func definitionOf(md, raw string) []int {
	if raw == "" {
		return nil
	}
	return regexp.MustCompile(`(?m)^ {0,3}\[[^\]\n]+\]:[ \t]*\n?[ \t]*(?:<|\[[^\]\n]*\]\()?(` + regexp.QuoteMeta(raw) + `)[>)]*(?:[ \t][^\n]*)?(?:\n|\z)`).FindStringSubmatchIndex(md)
}

// footnoteTarget is a link's address, or the one inside it: the parser knows no
// footnotes, and reads "[^1]: [Title](https://…)" as [^1] being a link to all
// of "[Title](https://…)".
func footnoteTarget(url string) string {
	if _, inner, ok := strings.Cut(url, "]("); ok && strings.HasPrefix(url, "[") {
		return strings.TrimSuffix(inner, ")")
	}
	return url
}

// sourceTarget is the address a link should have, "" for one to none of the
// sources. A place in the report itself and a mail address cite nothing.
func sourceTarget(url string, known func(string) string) string {
	if strings.HasPrefix(url, "#") || strings.HasPrefix(strings.ToLower(url), "mailto:") {
		return url
	}
	return known(url)
}

func applyEdits(md string, edits []linkEdit) string {
	slices.SortFunc(edits, func(a, b linkEdit) int { return a.from - b.from })
	var sb strings.Builder
	at := 0
	for _, e := range edits {
		if e.from < at {
			continue
		}
		sb.WriteString(md[at:e.from])
		sb.WriteString(e.text)
		at = e.to
	}
	sb.WriteString(md[at:])
	return sb.String()
}

// bareAddress is the edit that unlinks an address written out, alone or in
// "<…>". The parser's position for one is its own or that of the character
// before it.
func bareAddress(md string, pos int, label string) (linkEdit, bool) {
	if pos < 0 || pos >= len(md) || label == "" {
		return linkEdit{}, false
	}
	i := strings.Index(md[pos:min(len(md), pos+len(label)+1)], label)
	if i < 0 {
		return linkEdit{}, false
	}
	e := linkEdit{from: pos + i, to: pos + i + len(label), text: webScheme.ReplaceAllString(label, "")}
	if e.from > 0 && md[e.from-1] == '<' && e.to < len(md) && md[e.to] == '>' {
		e.from, e.to = e.from-1, e.to+1
	}
	return e, true
}

// unlinked is the edit that leaves a link's words, for the link whose "[" is
// at pos: inline, by reference or by its own name. A link whose words are only
// a number was a marker, and leaves nothing.
func unlinked(md string, pos int) (linkEdit, bool) {
	if pos < 0 || pos >= len(md) || md[pos] != '[' {
		return linkEdit{}, false
	}
	closing := closingAt(md, pos, '[', ']')
	if closing < 0 {
		return linkEdit{}, false
	}
	e := linkEdit{from: pos, to: closing + 1, text: md[pos+1 : closing]}
	if e.to < len(md) {
		switch md[e.to] {
		case '(':
			if end := targetEnd(md, e.to); end > 0 {
				e.to = end
			}
		case '[':
			if end := closingAt(md, e.to, '[', ']'); end > 0 {
				e.to = end + 1
			}
		}
	}
	if numberMarker.MatchString("[" + strings.Trim(e.text, "[]\\ ") + "]") {
		e.text = ""
	}
	return e, true
}

// closingAt is the index of the bracket that closes the one at pos, past
// escapes and code spans, or -1.
func closingAt(md string, pos int, open, end byte) int {
	depth := 0
	for i := pos; i < len(md); i++ {
		switch md[i] {
		case '\\':
			i++
		case '`':
			run := len(md[i:]) - len(strings.TrimLeft(md[i:], "`"))
			if j := strings.Index(md[i+run:], strings.Repeat("`", run)); j >= 0 {
				i += run + j + run - 1
			} else {
				i += run - 1
			}
		case open:
			depth++
		case end:
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// targetEnd is where an inline link's "(address "title")" at pos ends.
func targetEnd(md string, pos int) int {
	depth, quote := 0, byte(0)
	for i := pos; i < len(md); i++ {
		c := md[i]
		switch {
		case c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '<':
			if j := strings.IndexByte(md[i:], '>'); j >= 0 {
				i += j
			}
		case (c == '"' || c == '\'') && isSpace(md[i-1]):
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}
