package archive

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Skip is a candidate file the archive could not use, and why.
type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// SearchResult is the answer to a search, the JSON envelope as printed.
type SearchResult struct {
	Archive int     `json:"archive"`
	Query   string  `json:"query"`
	Root    string  `json:"root"`
	Results []Group `json:"results"`
	Skipped []Skip  `json:"skipped"`
	Error   *Error  `json:"error"`
}

// Group is one page found in one or more runs: its best capture and the
// others of the same canonical URL.
type Group struct {
	// URL is the canonical URL; nil for a source without a web URL, which
	// is a group of its own.
	URL           *string `json:"url"`
	Best          Hit     `json:"best"`
	Others        []Other `json:"other_captures"`
	CapturesTotal int     `json:"captures_total"`
}

// Hit is one capture that matched.
type Hit struct {
	// ID is nil for a source without a web URL: it can be found, not shown.
	ID          *string `json:"id"`
	URL         *string `json:"url"`
	Title       *string `json:"title"`
	SearchQuery *string `json:"search_query"`
	Status      *string `json:"status"`
	Cited       *bool   `json:"cited"`
	// TextKind is nil when the run saved no text for the source.
	TextKind *string `json:"text_kind"`
	Match    Match   `json:"match"`
	// Excerpt is the saved text's passage on the query, nil for a match on
	// the title or URL alone. It is the page's text, not a fact-check quote.
	Excerpt *string `json:"excerpt"`
	Run     RunInfo `json:"run"`
}

// Match says what of a capture matched the query.
type Match struct {
	Metadata bool    `json:"metadata"`
	Page     bool    `json:"page"`
	Coverage float64 `json:"coverage"`
}

// Other is another capture of a group's URL, matching the query or not.
type Other struct {
	ID      string     `json:"id"`
	Path    string     `json:"path"`
	RunDate *time.Time `json:"run_date"`
	Matched bool       `json:"matched"`
}

// maxOthers bounds a group's other captures: a page every run cites would
// otherwise list the whole archive under one result.
const maxOthers = 5

// excerptChars bounds a hit's excerpt.
const excerptChars = 600

// capture is one source of one run while a search ranks it.
type capture struct {
	hit      Hit
	key      string // the group: canonical URL, or unique for a URL-less one
	matched  bool
	score    float64
	context  float64 // the run's question and the source's query: ties only
	runDate  time.Time
	path     string
	position int
}

// Search finds query in the saved runs, at most limit pages. A missing root
// is an empty archive. The query must have terms (see Terms): the caller
// checks that, as a usage error, before calling.
func (a Archive) Search(ctx context.Context, query string, limit int) (*SearchResult, error) {
	res := &SearchResult{Archive: Version, Query: query, Root: a.Root, Results: []Group{}, Skipped: []Skip{}}
	root, err := os.OpenRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
	paths, skips, err := listRuns(root)
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot list %s: %v", a.Root, err)
	}
	res.Skipped = append(res.Skipped, skips...)
	m := matcher{terms: Terms(query)}
	var all []capture
	for _, s := range a.scan(ctx, root, m, paths) {
		if s.skip != nil {
			res.Skipped = append(res.Skipped, *s.skip)
		}
		all = append(all, s.captures...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res.Results = group(all, limit)
	return res, nil
}

// scanned is one file's part of a search: its captures, or why it was
// skipped.
type scanned struct {
	captures []capture
	skip     *Skip
}

// scanWorkers bounds the files read and scored at once: each holds one
// decoded run, up to a few megabytes.
var scanWorkers = min(runtime.GOMAXPROCS(0), 8)

// scan reads and scores paths in parallel, each file on its own: decoding
// and folding a run's pages is the whole cost, and 300 runs took two
// seconds one at a time. The results come back in paths' order, so the
// output never depends on which worker finished first.
func (a Archive) scan(ctx context.Context, root *os.Root, m matcher, paths []string) []scanned {
	out := make([]scanned, len(paths))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(scanWorkers, len(paths)) {
		wg.Go(func() {
			for i := range next {
				out[i] = a.scanOne(root, m, paths[i])
			}
		})
	}
dispatch:
	for i := range paths {
		select {
		case next <- i:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(next)
	wg.Wait()
	return out
}

func (a Archive) scanOne(root *os.Root, m matcher, path string) scanned {
	data, err := readPath(root, path)
	if err != nil {
		return scanned{skip: &Skip{Path: path, Reason: skipReason(err)}}
	}
	rec, err := a.Decode(data)
	if err != nil {
		return scanned{skip: &Skip{Path: path, Reason: rejectReason(err)}}
	}
	return scanned{captures: captures(m, path, digest(data), &rec)}
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func rejectReason(err error) string {
	var r *Reject
	if errors.As(err, &r) {
		return r.Reason
	}
	return SkipNotARun
}

// captures are rec's sources scored against m, each exact URL once: the
// first citation of a URL is the one kept, as the exporter keeps it.
func captures(m matcher, path, sum string, rec *Record) []capture {
	r := scoring{m: m, path: path, sum: sum, rec: rec, run: runInfo(path, rec),
		question: m.coverage(tools.Fold(rec.Question))}
	seen := map[string]bool{}
	var out []capture
	for i, c := range rec.Citations {
		if c.URL != "" && seen[c.URL] {
			continue
		}
		seen[c.URL] = true
		out = append(out, r.score(i, c))
	}
	return out
}

// scoring is one run's sources being scored.
type scoring struct {
	m         matcher
	path, sum string
	rec       *Record
	run       RunInfo
	question  float64 // the run's question's coverage
}

func (r scoring) score(i int, c Citation) capture {
	m := r.m
	text, saved := r.rec.Pages[c.URL]
	if c.URL == "" {
		saved = false
	}
	meta := m.coverage(tools.Fold(c.Title + " " + c.URL))
	page := 0.0
	if saved {
		page = m.coverage(tools.Fold(text))
	}
	h := Hit{URL: optional(c.URL), Title: optional(c.Title), SearchQuery: optional(c.Query),
		Status: optional(c.Status), Cited: c.Cited, TextKind: optional(textKind(c.Status, saved)), Run: r.run,
		Match: Match{Metadata: meta >= minCoverage, Page: page >= minCoverage, Coverage: max(meta, page)}}
	cp := capture{hit: h, key: "#" + r.path + "#" + strconv.Itoa(i), score: h.Match.Coverage,
		context: max(r.question, m.coverage(tools.Fold(c.Query))), runDate: r.rec.RunDate, path: r.path, position: i}
	if webURL(c.URL) {
		id := captureID(r.path, r.sum, c.URL)
		cp.hit.ID, cp.key = &id, tools.CanonicalURL(c.URL)
	}
	cp.matched = h.Match.Metadata || h.Match.Page
	if h.Match.Page {
		e := excerpt(text, m)
		cp.hit.Excerpt = &e
	}
	return cp
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// rank orders captures best first: the better coverage, a title or URL
// match before a match in the text alone, the run whose question matches
// better, the newer run (an undated one last), then path and position, so
// the order never depends on the scan's.
func rank(a, b capture) int {
	return cmp.Or(
		cmp.Compare(b.score, a.score),
		boolFirst(a.hit.Match.Metadata, b.hit.Match.Metadata),
		cmp.Compare(b.context, a.context),
		newerFirst(a.runDate, b.runDate),
		strings.Compare(a.path, b.path),
		cmp.Compare(a.position, b.position),
	)
}

func boolFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func newerFirst(a, b time.Time) int {
	switch {
	case a.IsZero() && b.IsZero():
		return 0
	case a.IsZero():
		return 1
	case b.IsZero():
		return -1
	}
	return b.Compare(a)
}

// group gathers the captures by page, keeps the pages with a match, ranks
// them by their best match and cuts to limit. The limit counts pages, not
// captures: ten captures of one page are one result.
func group(all []capture, limit int) []Group {
	byKey := map[string][]capture{}
	var keys []string
	for _, c := range all {
		if _, ok := byKey[c.key]; !ok {
			keys = append(keys, c.key)
		}
		byKey[c.key] = append(byKey[c.key], c)
	}
	type ranked struct {
		best capture
		g    Group
	}
	var gs []ranked
	for _, k := range keys {
		cs := byKey[k]
		best, ok := bestMatch(cs)
		if !ok {
			continue
		}
		gs = append(gs, ranked{best, buildGroup(k, best, cs)})
	}
	slices.SortFunc(gs, func(a, b ranked) int { return rank(a.best, b.best) })
	out := []Group{}
	for _, r := range gs[:min(len(gs), limit)] {
		out = append(out, r.g)
	}
	return out
}

func bestMatch(cs []capture) (capture, bool) {
	var best capture
	found := false
	for _, c := range cs {
		if c.matched && (!found || rank(c, best) < 0) {
			best, found = c, true
		}
	}
	return best, found
}

func buildGroup(key string, best capture, cs []capture) Group {
	g := Group{Best: best.hit, Others: []Other{}, CapturesTotal: len(cs)}
	if !strings.HasPrefix(key, "#") {
		g.URL = &key
	}
	var others []capture
	for _, c := range cs {
		if c.path != best.path || c.position != best.position {
			others = append(others, c)
		}
	}
	slices.SortFunc(others, func(a, b capture) int {
		return cmp.Or(newerFirst(a.runDate, b.runDate), strings.Compare(a.path, b.path), cmp.Compare(a.position, b.position))
	})
	for _, c := range others[:min(len(others), maxOthers)] {
		if c.hit.ID == nil {
			continue
		}
		g.Others = append(g.Others, Other{ID: *c.hit.ID, Path: c.path, RunDate: c.hit.Run.RunDate, Matched: c.matched})
	}
	return g
}

// excerpt is text's passage on m's terms. tools.ExcerptFor picks it, but
// its scorer drops words under three bytes, so for a query of only such
// words ("AI") it would show the page's opening, which may not say them:
// the block that says the most of them is picked here instead.
func excerpt(text string, m matcher) string {
	if slices.ContainsFunc(m.terms, func(t string) bool { return len(t) >= 3 }) {
		return tools.ExcerptFor(text, []string{strings.Join(m.terms, " ")}, nil, excerptChars)
	}
	if len(text) <= excerptChars {
		return text
	}
	best, most := "", -1.0
	for _, b := range strings.Split(text, "\n\n") {
		if c := m.coverage(tools.Fold(b)); c > most {
			best, most = b, c
		}
	}
	best = strings.TrimSpace(best)
	// A long block is cut around its first matching word, not from its
	// start, which can be past the word.
	if at := firstWord(best, m.terms); at > 0 && utf8.RuneCountInString(best) > excerptChars {
		lead := []rune(best[:at])
		from := max(0, len(lead)-excerptChars/3)
		return "…" + clipRunes(string(lead[from:])+best[at:], excerptChars)
	}
	return clipRunes(best, excerptChars)
}

// firstWord is the byte offset in text of the first whole word that folds
// to one of terms, or -1. Short terms match only whole words (contains),
// so a word-by-word scan finds the same match in the unfolded text.
func firstWord(text string, terms []string) int {
	start := -1
	for i, r := range text + " " {
		// A combining accent is part of its word: folding drops it, so
		// "a\u0301i" is the word "ai" that coverage matched.
		if !notWord(r) || unicode.Is(unicode.Mn, r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && slices.Contains(terms, tools.Fold(text[start:i])) {
			return start
		}
		start = -1
	}
	return -1
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
