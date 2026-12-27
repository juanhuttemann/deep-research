package kb

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math/bits"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Skip is a candidate file the knowledge base could not use, and why.
type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// SearchResult is the answer to a search, the JSON envelope as printed.
type SearchResult struct {
	KB      int     `json:"kb"`
	Query   string  `json:"query"`
	Root    string  `json:"root"`
	Results []Group `json:"results"`
	Skipped []Skip  `json:"skipped"`
	// Unread counts the skipped files that may be runs (see unread).
	Unread int    `json:"unread"`
	Error  *Error `json:"error"`
	// Notice is said on stderr, never in the envelope: the search went on
	// without its index file, and why.
	Notice string `json:"-"`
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
	ShortID     *string `json:"short_id"`
	URL         *string `json:"url"`
	Title       *string `json:"title"`
	SearchQuery *string `json:"search_query"`
	Status      *string `json:"status"`
	Cited       *bool   `json:"cited"`
	// TextKind is nil when the run saved no text for the source.
	TextKind *string `json:"text_kind"`
	Match    Match   `json:"match"`
	// Excerpt is the saved text's passage on the query, nil when the text
	// did not match. It is the page's text, not a fact-check quote.
	Excerpt *string `json:"excerpt"`
	Run     RunInfo `json:"run"`
}

// Match says what of a capture matched the query.
type Match struct {
	// Metadata: the title and URL together qualify.
	Metadata bool `json:"metadata"`
	// Page: the saved text qualifies.
	Page bool `json:"page"`
	// Coverage is the largest qualifying share.
	Coverage float64 `json:"coverage"`
	// Missing lists the query terms absent from the best qualifying group.
	Missing []string `json:"missing,omitempty"`
}

// Other is another capture of a group's URL, matching the query or not.
type Other struct {
	ID      string     `json:"id"`
	ShortID string     `json:"short_id"`
	Path    string     `json:"path"`
	RunDate *time.Time `json:"run_date"`
	Matched bool       `json:"matched"`
}

// maxOthers bounds a group's other captures: a page every run cites would
// otherwise list the whole knowledge base under one result.
const maxOthers = 5

// excerptRunes bounds a hit's excerpt; excerptTokens is what snippet() is
// asked for, its documented maximum being 64.
const (
	excerptRunes  = 600
	excerptTokens = 32
)

// rankWeights are bm25()'s column weights: title, URL, saved text. A title
// that says the query is the strongest sign the page is about it.
const rankWeights = "8.0, 4.0, 1.0"

// Search finds query in the saved runs, at most limit pages. A missing root
// is an empty knowledge base. A query that cannot be searched is a *QueryError.
func (a Base) Search(ctx context.Context, query string, limit int) (*SearchResult, error) {
	return a.SearchFiltered(ctx, query, limit, Filter{})
}

// SearchFiltered is Search over the captures that pass filter, so limit counts
// only their pages. A page's other captures are listed whether they pass or not.
func (a Base) SearchFiltered(ctx context.Context, query string, limit int, filter Filter) (*SearchResult, error) {
	res := &SearchResult{KB: Version, Query: query, Root: a.Root, Results: []Group{}, Skipped: []Skip{}}
	var terms []string
	if query != "" || filter.Run == "" {
		var err error
		terms, err = ParseQuery(ctx, query)
		if err != nil {
			return nil, err
		}
	}
	if filter.Run != "" {
		return a.searchRun(ctx, res, terms, limit, filter)
	}
	canonical, err := resolveRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	root, err := os.OpenRoot(canonical)
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
	var groups []Group
	var skips []Skip
	notice, err := a.withIndex(ctx, root, canonical, "searched", func(ctx context.Context, tx *sql.Tx, s []Skip) error {
		var err error
		groups, err = find(ctx, tx, terms, limit, filter)
		skips = s
		return err
	})
	if err != nil {
		return answer(res, err)
	}
	res.Skipped = append([]Skip{}, skips...)
	res.Unread = unread(res.Skipped)
	res.Results = groups
	res.Notice = notice
	return res, nil
}

// withIndex reconciles the root's index (on disk, falling back to an in-memory
// index on a cache failure) in one transaction and runs query inside it.
func (a Base) withIndex(ctx context.Context, root *os.Root, canonical, verb string, query func(context.Context, *sql.Tx, []Skip) error) (string, error) {
	err := a.runDisk(ctx, root, canonical, query)
	if ctx.Err() != nil {
		return "", ctx.Err() // a stop wins over whatever it interrupted
	}
	if err == nil || !cacheFailure(err) {
		return "", err
	}
	// The index file failed, wherever it did: once more with an index in
	// memory, built from the runs as they are now.
	db, merr := openMemory()
	if merr != nil {
		return "", merr
	}
	defer func() { _ = db.Close() }()
	if merr := a.runIn(ctx, db, root, "", "", query); merr != nil {
		return "", merr
	}
	return fallbackNotice(err, verb), nil
}

// fallbackNotice says why the index file was not used: the deletion advice
// only when there is a file to delete.
func fallbackNotice(err error, verb string) string {
	note := fmt.Sprintf("%v; %s without it (built in memory)", err, verb)
	var ce *cacheError
	var se *sqlite.Error
	busy := errors.As(err, &se) && (se.Code()&0xff == sqlite3.SQLITE_BUSY || se.Code()&0xff == sqlite3.SQLITE_LOCKED)
	// A file another command holds is not damaged, and deleting it under
	// that command would leave the two on different files.
	if errors.As(err, &ce) && ce.path != "" && !busy {
		note += ". The file only speeds searches up: delete it, while no drsh kb command is running, to have it rebuilt."
	}
	return note
}

// answer is res with err, as the caller wants them: a knowledge-base *Error
// travels in the envelope, anything else instead of it.
func answer(res *SearchResult, err error) (*SearchResult, error) {
	var ae *Error
	if err != nil && !errors.As(err, &ae) {
		return nil, err
	}
	return res, err
}

// runDisk runs query against the index file of the root.
func (a Base) runDisk(ctx context.Context, root *os.Root, canonical string, query func(context.Context, *sql.Tx, []Skip) error) error {
	db, path, err := openDisk(canonical)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := a.runIn(ctx, db, root, canonical, path, query); err != nil {
		if cacheFailure(err) {
			return &cacheError{path: path, err: err}
		}
		return err
	}
	return nil
}

// runIn reconciles the index and runs query in one transaction on db: the
// listing, bringing the index up to the files, and the query. On the index
// file the transaction is BEGIN IMMEDIATE (openDisk's _txlock), taken before
// the listing, so a second drsh waits for this one rather than writing between
// its listing and its query, and nothing is kept unless all of it committed.
// canonicalRoot is checked against the index's own; "" skips the check, for an
// index in memory.
func (a Base) runIn(ctx context.Context, db *sql.DB, root *os.Root, canonicalRoot, file string, query func(context.Context, *sql.Tx, []Skip) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// SQLite has created the file by now, under the private folder; it is
	// made private itself before any text is written to it.
	if file != "" {
		if err := makePrivate(file, 0o600); err != nil {
			return &cacheError{path: file, err: err}
		}
	}
	if err := prepare(ctx, tx, cmp.Or(canonicalRoot, "memory")); err != nil {
		return err
	}
	paths, skips, err := listRuns(root)
	if err != nil {
		return errorf(CodeRootUnreadable, "cannot list %s: %v", a.Root, err)
	}
	built, err := a.reconcile(ctx, tx, root, paths)
	if err != nil {
		return err
	}
	if err := query(ctx, tx, append(skips, built...)); err != nil {
		return err
	}
	return tx.Commit()
}

// unread counts the skips that may hide a run: all but the files that
// cannot be one, which made an answer of "none" uncertain for nothing.
func unread(skips []Skip) int {
	n := 0
	for _, s := range skips {
		if s.Reason != SkipNotARun {
			n++
		}
	}
	return n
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

// A bit per distinct query term keeps the two field groups separate, even
// when the same word appears in both the title and URL.
type matched struct {
	meta, body uint32
	Match
}

func eligibility(ctx context.Context, db querier, terms []string) (map[int64]*matched, error) {
	counts := map[int64]*matched{}
	for i, term := range terms {
		for _, group := range []string{"{title url}", "body"} {
			err := eachRow(ctx, db, `SELECT rowid FROM sources_fts WHERE sources_fts MATCH ?`,
				func(rows *sql.Rows) error {
					var id int64
					if err := rows.Scan(&id); err != nil {
						return err
					}
					m := counts[id]
					if m == nil {
						m = &matched{}
						counts[id] = m
					}
					if group == "body" {
						m.body |= 1 << i
					} else {
						m.meta |= 1 << i
					}
					return nil
				}, anyTerm([]string{term}, group))
			if err != nil {
				return nil, err
			}
		}
	}
	subjects := subjectMask(terms)
	need := min(len(terms), max(2, (len(terms)+1)/2))
	for _, m := range counts {
		m.Metadata = bits.OnesCount32(m.meta) >= need && m.meta&subjects != 0
		m.Page = len(terms) == 1 && m.body != 0
	}
	if len(terms) > 1 {
		if err := nearby(ctx, db, counts, terms, subjects, need); err != nil {
			return nil, err
		}
	}
	for id, m := range counts {
		if !m.Metadata && !m.Page {
			delete(counts, id)
			continue
		}
		m.score(terms)
	}
	return counts, nil
}

func subjectMask(terms []string) uint32 {
	var mask uint32
	for i, term := range terms {
		switch term {
		case "world", "best", "worst", "most", "least", "largest", "smallest", "biggest", "longest", "shortest",
			"tallest", "highest", "lowest", "oldest", "newest", "latest", "fastest", "slowest", "greatest",
			"strongest", "weakest", "richest", "poorest", "cheapest", "deepest", "widest", "heaviest",
			"lightest", "hottest", "coldest", "busiest", "deadliest", "safest", "top":
			continue
		}
		mask |= 1 << i
	}
	if mask == 0 {
		return ^uint32(0)
	}
	return mask
}

// FTS5 NEAR counts intervening tokens. Two single-word phrases with at
// most 30 between them fit in the same 32-token passage as an excerpt.
func nearby(ctx context.Context, db querier, counts map[int64]*matched, terms []string, subjects uint32, need int) error {
	var relevant uint32
	for _, m := range counts {
		if bits.OnesCount32(m.body) >= need && m.body&subjects != 0 {
			relevant |= m.body
		}
	}
	var pairs []string
	for i, a := range terms {
		for j, b := range terms[:i] {
			pair := uint32(1<<i | 1<<j)
			if relevant&pair == pair && subjects&pair != 0 {
				pairs = append(pairs, "NEAR("+ftsTerm(a)+" "+ftsTerm(b)+", 30)")
			}
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	return eachRow(ctx, db, `SELECT rowid FROM sources_fts WHERE sources_fts MATCH ?`, func(rows *sql.Rows) error {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		m := counts[id]
		m.Page = bits.OnesCount32(m.body) >= need
		return nil
	}, "body : ("+strings.Join(pairs, " OR ")+")")
}

func (m *matched) score(terms []string) {
	// Prefer metadata on a tie, as in the BM25 weights.
	mask := m.meta
	if !m.Metadata || m.Page && bits.OnesCount32(m.body) > bits.OnesCount32(mask) {
		mask = m.body
	}
	m.Coverage = float64(bits.OnesCount32(mask)) / float64(len(terms))
	for i, term := range terms {
		if mask&(1<<i) == 0 {
			m.Missing = append(m.Missing, term)
		}
	}
}

func eachRow(ctx context.Context, db querier, query string, f func(*sql.Rows) error, args ...any) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := f(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// candidate is one eligible source while the search ranks it.
type candidate struct {
	id       int64
	coverage float64
	bm25     float64
	group    string // canonical URL, or "#id" for a source without one
	runDate  time.Time
	path     string
	position int
}

// rank orders candidates best first: higher coverage, then lower bm25 (SQLite's is negative,
// lower is better), then the newer run with an undated one last, then path
// and position, so the order never depends on insertion.
func rank(a, b candidate) int {
	return cmp.Or(
		cmp.Compare(b.coverage, a.coverage),
		cmp.Compare(a.bm25, b.bm25),
		newerFirst(a.runDate, b.runDate),
		strings.Compare(a.path, b.path),
		cmp.Compare(a.position, b.position),
	)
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

// find ranks the eligible sources, groups them by page, cuts to limit
// pages and builds each page's result.
func find(ctx context.Context, db querier, terms []string, limit int, filter Filter) ([]Group, error) {
	counts, err := eligibility(ctx, db, terms)
	if err != nil {
		return nil, err
	}
	cands, err := candidates(ctx, db, terms, counts, filter)
	if err != nil {
		return nil, err
	}
	best := map[string]candidate{}
	for _, c := range cands {
		key := c.group
		if filter.Run != "" {
			// Distinct URLs in one run can share a canonical URL.
			key = strconv.FormatInt(c.id, 10)
		}
		if b, ok := best[key]; !ok || rank(c, b) < 0 {
			best[key] = c
		}
	}
	winners := make([]candidate, 0, len(best))
	for _, c := range best {
		winners = append(winners, c)
	}
	slices.SortFunc(winners, rank)
	out := []Group{}
	for _, w := range winners[:min(len(winners), limit)] {
		g, err := buildGroup(ctx, db, terms, counts, w, filter.Run != "")
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

// candidates are the eligible sources that pass filter, with their weighted
// bm25, which still weighs the terms over every source: one query
// for any term anywhere, filtered here, as a list of rowids could pass
// SQLite's limit on bound parameters.
func candidates(ctx context.Context, db querier, terms []string, counts map[int64]*matched, filter Filter) ([]candidate, error) {
	where, args := filter.where()
	query := `SELECT s.id, 0, s.canonical, a.run_date, s.path, s.position
		FROM sources s JOIN artifacts a ON a.path = s.path WHERE 1`
	if len(terms) > 0 {
		query = `SELECT f.rowid, bm25(sources_fts, ` + rankWeights + `), s.canonical, a.run_date, s.path, s.position
			FROM sources_fts f JOIN sources s ON s.id = f.rowid JOIN artifacts a ON a.path = s.path
			WHERE sources_fts MATCH ?`
		args = append([]any{anyTerm(terms, "")}, args...)
	}
	var out []candidate
	err := eachRow(ctx, db, query+where,
		func(rows *sql.Rows) error {
			var c candidate
			var canonical, date sql.NullString
			if err := rows.Scan(&c.id, &c.bm25, &canonical, &date, &c.path, &c.position); err != nil {
				return err
			}
			m := counts[c.id]
			if len(terms) > 0 && m == nil {
				return nil
			}
			if m != nil {
				c.coverage = m.Coverage
			}
			c.group = canonical.String
			if !canonical.Valid {
				c.group = "#" + strconv.FormatInt(c.id, 10)
			}
			c.runDate = parseDate(date)
			out = append(out, c)
			return nil
		}, args...)
	return out, err
}

func parseDate(s sql.NullString) time.Time {
	if !s.Valid {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, s.String)
	return t
}

// buildGroup is the result for w's page: w as the best capture, and every
// other capture of the same canonical URL, matching the query or not.
func buildGroup(ctx context.Context, db querier, terms []string, counts map[int64]*matched, w candidate, single bool) (Group, error) {
	hit, err := loadHit(ctx, db, w.id)
	if err != nil {
		return Group{}, err
	}
	if m := counts[w.id]; m != nil {
		hit.Match = m.Match
	}
	if hit.Match.Page {
		if hit.Excerpt, err = excerpt(ctx, db, terms, w.id); err != nil {
			return Group{}, err
		}
	}
	g := Group{Best: hit, Others: []Other{}, CapturesTotal: 1}
	if strings.HasPrefix(w.group, "#") {
		return g, nil
	}
	g.URL = &w.group
	if single {
		return g, nil
	}
	others, err := loadOthers(ctx, db, w.group, w.id)
	if err != nil {
		return Group{}, err
	}
	g.CapturesTotal += len(others)
	slices.SortFunc(others, func(a, b other) int {
		return cmp.Or(newerFirst(a.runDate, b.runDate), strings.Compare(a.path, b.path), cmp.Compare(a.position, b.position))
	})
	for _, o := range others[:min(len(others), maxOthers)] {
		om := counts[o.id]
		g.Others = append(g.Others, Other{ID: o.captureID, ShortID: o.shortID, Path: o.path, RunDate: datePtr(o.runDate),
			Matched: om != nil})
	}
	return g, nil
}

type other struct {
	id        int64
	captureID string
	shortID   string
	path      string
	position  int
	runDate   time.Time
}

func loadOthers(ctx context.Context, db querier, canonical string, except int64) ([]other, error) {
	var out []other
	err := eachRow(ctx, db, `SELECT s.id, s.capture_id, s.short_id, s.path, s.position, a.run_date
		FROM sources s JOIN artifacts a ON a.path = s.path WHERE s.canonical = ? AND s.id != ?`,
		func(rows *sql.Rows) error {
			var o other
			var date sql.NullString
			if err := rows.Scan(&o.id, &o.captureID, &o.shortID, &o.path, &o.position, &date); err != nil {
				return err
			}
			o.runDate = parseDate(date)
			out = append(out, o)
			return nil
		}, canonical, except)
	return out, err
}

// loadHit is source id's result fields and its run.
func loadHit(ctx context.Context, db querier, id int64) (Hit, error) {
	var h Hit
	var path, question string
	var url, title, query, status, kind, captureID, sid, runTitle, date sql.NullString
	var cited sql.NullBool
	var instant, factChecked bool
	err := db.QueryRowContext(ctx, `SELECT s.path, s.url, s.title, s.query, s.status, s.cited, s.text_kind, s.capture_id, s.short_id,
		a.question, a.title, a.run_date, a.instant, a.fact_checked
		FROM sources s JOIN artifacts a ON a.path = s.path WHERE s.id = ?`, id).
		Scan(&path, &url, &title, &query, &status, &cited, &kind, &captureID, &sid, &question, &runTitle, &date, &instant, &factChecked)
	if err != nil {
		return h, err
	}
	h = Hit{ID: str(captureID), ShortID: str(sid), URL: str(url), Title: str(title), SearchQuery: str(query), Status: str(status),
		TextKind: str(kind), Run: RunInfo{Path: path, Question: question, Title: str(runTitle),
			RunDate: datePtr(parseDate(date)), Instant: instant, FactChecked: factChecked}}
	if cited.Valid {
		h.Cited = &cited.Bool
	}
	return h, nil
}

// excerpt is the saved text's passage on the terms, from FTS5's snippet():
// the fragment holding the most of them.
func excerpt(ctx context.Context, db querier, terms []string, id int64) (*string, error) {
	var s string
	// The matches are marked (control characters no page text keeps) so a
	// long fragment can be cut around the first one, then unmarked.
	err := db.QueryRowContext(ctx, `SELECT snippet(sources_fts, 2, char(1), char(2), '…', `+strconv.Itoa(excerptTokens)+`)
		FROM sources_fts WHERE sources_fts MATCH ? AND rowid = ?`, anyTerm(terms, "body"), id).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s = clipAround(s)
	if !utf8.ValidString(s) {
		return nil, nil
	}
	return &s, nil
}

// clipAround cuts a marked snippet to excerptRunes, keeping its first match:
// a fragment of 32 tokens is short unless one of them is a huge run of
// text, which could push the match past a cut from the start.
func clipAround(marked string) string {
	r := []rune(marked)
	at := slices.Index(r, '\x01')
	strip := func(x []rune) string {
		return strings.NewReplacer("\x01", "", "\x02", "").Replace(string(x))
	}
	if len([]rune(strip(r))) <= excerptRunes {
		return strip(r)
	}
	from := max(0, at-excerptRunes/3)
	to := min(len(r), from+excerptRunes)
	out := strip(r[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(r) {
		out += "…"
	}
	return out
}

func str(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

func datePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
