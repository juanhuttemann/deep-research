package kb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	// The pure-Go SQLite: FTS5 with no cgo, so every release target still
	// cross-compiles.
	_ "modernc.org/sqlite"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// schema is the index's tables. sources_fts holds the text searched, rowid
// equal to sources.id; the run's question and the citation's search query
// are not in it: copied into every source of a run, a question that
// matched made every one of them look relevant. Title, URL and body are
// weighted in that order (see rankWeights).
// An artifact whose state is "skipped" was read and rejected by the
// decoder; one whose state is "ignored" was silently passed over as a known
// helper file. Either keeps its digest so the same bytes are not decoded
// again. meta holds the root the index is of.
var schema = []string{
	`CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS artifacts(path TEXT PRIMARY KEY, sha256 TEXT NOT NULL, state TEXT NOT NULL,
		reason TEXT, question TEXT, title TEXT, run_date TEXT, instant INTEGER, fact_checked INTEGER, origin TEXT)`,
	`CREATE INDEX IF NOT EXISTS artifacts_origin ON artifacts(origin)`,
	`CREATE TABLE IF NOT EXISTS sources(id INTEGER PRIMARY KEY, path TEXT NOT NULL, position INTEGER NOT NULL,
		url TEXT, canonical TEXT, title TEXT, query TEXT, status TEXT, cited INTEGER,
		text_kind TEXT, capture_id TEXT, short_id TEXT)`,
	`CREATE INDEX IF NOT EXISTS sources_canonical ON sources(canonical)`,
	`CREATE INDEX IF NOT EXISTS sources_path ON sources(path)`,
	`CREATE INDEX IF NOT EXISTS sources_short_id ON sources(short_id)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS sources_fts USING fts5(title, url, body, tokenize='` + tokenizer + `')`,
}

const (
	stateIndexed = "indexed"
	stateSkipped = "skipped"
	stateIgnored = "ignored"
	// stateTwin is a run whose Origin another indexed run has: its sources
	// are not in the index, where a second copy of each would also weigh in
	// the ranking of every other page (bm25 counts all the rows).
	stateTwin = "twin"
)

// openMemory is an in-memory database on one connection: each connection
// to ":memory:" is a database of its own, so the pool must never open a
// second or close the first.
func openMemory() (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	pin(db)
	return db, nil
}

// querier is what the search reads through: the transaction that
// reconciled the index, so the answer is of that index and no other.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// prepare creates the tables if they are missing and checks that the index
// is of root: the file is named by the root's hash, and a file of another
// root is someone else's.
func prepare(ctx context.Context, tx *sql.Tx, root string) error {
	for _, s := range schema {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	meta := map[string]string{}
	err := eachRow(ctx, tx, `SELECT key, value FROM meta`, func(rows *sql.Rows) error {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		meta[k] = v
		return nil
	})
	if err != nil {
		return err
	}
	if len(meta) == 0 {
		return initMeta(ctx, tx, root)
	}
	// The file name carries both; a file whose own record disagrees was
	// written by something else, and is not read.
	if meta["schema"] != strconv.Itoa(schemaVersion) || meta["root"] != root {
		return &cacheError{err: fmt.Errorf("its record (schema %q, root %q) is not this index's", meta["schema"], meta["root"])}
	}
	return nil
}

// initMeta records what a new index is of, refusing a file that has rows
// but no record: not one this code wrote.
func initMeta(ctx context.Context, tx *sql.Tx, root string) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM artifacts) + (SELECT count(*) FROM sources) +
		(SELECT count(*) FROM sources_fts)`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return &cacheError{err: errors.New("it has rows but no record of what it indexes")}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO meta VALUES ('root', ?), ('schema', ?)`, root, strconv.Itoa(schemaVersion))
	return err
}

// scanWorkers bounds the files read and decoded at once: each holds one
// decoded run, up to a few megabytes.
var scanWorkers = min(runtime.GOMAXPROCS(0), 8)

// decoded is one file read and decoded, ignored, or why it was skipped.
type decoded struct {
	path string
	sum  string
	rec  *Record
	skip *Skip
	// ignored: the decoder recognized a known helper file to skip silently.
	ignored bool
	// readErr: the file could not be read, so nothing of it is current.
	readErr bool
	// unchanged: the index has this digest; nothing was decoded.
	unchanged bool
}

// known is what the index holds of one file.
type known struct{ sha, state, reason string }

// reconcile brings the index in tx up to the files in paths: every file is
// read and hashed, as size and mtime can stay the same across a rewrite;
// one whose digest the index has is reused, decode and all, and the rest
// are decoded in parallel and written by this goroutine alone. Files no
// longer listed, or no longer readable, leave the index. Skips come back
// in path order, whatever order the workers finished in.
func (a Base) reconcile(ctx context.Context, tx *sql.Tx, root *os.Root, paths []string) ([]Skip, error) {
	// Cancelled on return, so an error mid-way stops the decoders rather
	// than leaving them blocked on a channel nobody reads.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	have, err := loadKnown(ctx, tx)
	if err != nil {
		return nil, err
	}
	w, err := newWriter(ctx, tx)
	if err != nil {
		return nil, err
	}
	defer w.close()
	listed := map[string]bool{}
	for _, p := range paths {
		listed[p] = true
	}
	for p := range have {
		if !listed[p] {
			if err := w.remove(ctx, p); err != nil {
				return nil, err
			}
		}
	}
	var skips []Skip
	files := a.decodeAll(ctx, root, paths, have)
	// Drained on every return, after the cancel above: the channel closes
	// once every worker has stopped, so no worker outlives the search.
	defer func() {
		cancel()
		for range files {
		}
	}()
	for d := range files {
		skip, err := w.apply(ctx, d, have)
		if err != nil {
			return nil, err
		}
		if skip != nil {
			skips = append(skips, *skip)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	more, err := a.promote(ctx, tx, w, root)
	if err != nil {
		return nil, err
	}
	skips = append(skips, more...)
	slices.SortFunc(skips, func(x, y Skip) int { return strings.Compare(x.Path, y.Path) })
	return skips, nil
}

// promote indexes one run of each origin that has none indexed, the first by
// path: at first sight of it, and again when the one indexed is deleted. The
// index alone says which it is. The files cannot: of two written at once,
// neither knows of the other.
func (a Base) promote(ctx context.Context, tx *sql.Tx, w *writer, root *os.Root) ([]Skip, error) {
	var skips []Skip
	for {
		var path string
		err := tx.QueryRowContext(ctx, `SELECT path FROM artifacts t WHERE state = ? AND NOT EXISTS
			(SELECT 1 FROM artifacts i WHERE i.origin = t.origin AND i.state = ?) ORDER BY path LIMIT 1`,
			stateTwin, stateIndexed).Scan(&path)
		if errors.Is(err, sql.ErrNoRows) {
			return skips, nil
		}
		if err != nil {
			return nil, err
		}
		if err := w.remove(ctx, path); err != nil {
			return nil, err
		}
		// Read again: its text was dropped when it was a twin.
		d := a.decodeOne(root, path, known{})
		if d.rec != nil {
			if err := w.add(ctx, d, stateIndexed); err != nil {
				return nil, err
			}
			continue
		}
		skip, err := w.apply(ctx, d, nil)
		if err != nil {
			return nil, err
		}
		if skip != nil {
			skips = append(skips, *skip)
		}
	}
}

func loadKnown(ctx context.Context, tx *sql.Tx) (map[string]known, error) {
	have := map[string]known{}
	err := eachRow(ctx, tx, `SELECT path, sha256, state, reason FROM artifacts`, func(rows *sql.Rows) error {
		var p string
		var k known
		var reason sql.NullString
		if err := rows.Scan(&p, &k.sha, &k.state, &reason); err != nil {
			return err
		}
		k.reason = reason.String
		have[p] = k
		return nil
	})
	return have, err
}

// apply writes what reading one file found, and reports it skipped when it
// was: unreadable (its old rows go), rejected (kept by digest), or a digest
// the index already has as rejected.
func (w *writer) apply(ctx context.Context, d decoded, have map[string]known) (*Skip, error) {
	k, indexed := have[d.path]
	switch {
	case d.unchanged && k.state == stateSkipped:
		return &Skip{Path: d.path, Reason: k.reason}, nil
	case d.unchanged:
		return nil, nil
	}
	if indexed {
		if err := w.remove(ctx, d.path); err != nil {
			return nil, err
		}
	}
	switch {
	case d.readErr:
		return d.skip, nil
	case d.ignored:
		_, err := w.artifact.ExecContext(ctx, d.path, d.sum, stateIgnored, nil, nil, nil, nil, nil, nil, nil)
		return nil, err
	case d.skip != nil:
		_, err := w.artifact.ExecContext(ctx, d.path, d.sum, stateSkipped, d.skip.Reason, nil, nil, nil, nil, nil, nil)
		return d.skip, err
	}
	state := stateIndexed
	if d.rec.Origin != "" {
		state = stateTwin // until promote chooses
	}
	err := w.add(ctx, d, state)
	if err == nil && afterWrite != nil {
		afterWrite(d.path)
	}
	return nil, err
}

// afterWrite, when set, is called with each file's path once its rows are
// written; tests use it to stop a search mid-transaction.
var afterWrite func(path string)

// decodeAll reads, hashes and, where the index lacks the digest, decodes
// paths on scanWorkers goroutines. The channel is closed when all are done
// or ctx is cancelled.
func (a Base) decodeAll(ctx context.Context, root *os.Root, paths []string, have map[string]known) <-chan decoded {
	next, out := make(chan string), make(chan decoded, scanWorkers)
	var wg sync.WaitGroup
	for range min(scanWorkers, max(len(paths), 1)) {
		wg.Go(func() {
			for p := range next {
				select {
				case out <- a.decodeOne(root, p, have[p]):
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() {
	dispatch:
		for _, p := range paths {
			select {
			case next <- p:
			case <-ctx.Done():
				break dispatch
			}
		}
		close(next)
		wg.Wait()
		close(out)
	}()
	return out
}

// afterRead, when set, is called with each file's path once it is read;
// tests use it to change files while a search holds its transaction.
var afterRead func(path string)

func (a Base) decodeOne(root *os.Root, path string, k known) decoded {
	data, err := readPath(root, path)
	if afterRead != nil {
		afterRead(path)
	}
	if err != nil {
		return decoded{path: path, readErr: true, skip: &Skip{Path: path, Reason: skipReason(err)}}
	}
	sum := digest(data)
	if sum == k.sha {
		return decoded{path: path, sum: sum, unchanged: true}
	}
	rec, err := a.Decode(data)
	if errors.Is(err, ErrIgnored) {
		return decoded{path: path, sum: sum, ignored: true}
	}
	if err != nil {
		return decoded{path: path, sum: sum, skip: &Skip{Path: path, Reason: rejectReason(err)}}
	}
	return decoded{path: path, sum: sum, rec: &rec}
}

// writer inserts runs through prepared statements.
type writer struct {
	artifact, source, text, delText, delSources, delArtifact *sql.Stmt
}

func newWriter(ctx context.Context, tx *sql.Tx) (*writer, error) {
	var w writer
	var err error
	if w.artifact, err = tx.PrepareContext(ctx, `INSERT INTO artifacts(path, sha256, state, reason, question,
		title, run_date, instant, fact_checked, origin) VALUES (?,?,?,?,?,?,?,?,?,?)`); err != nil {
		return nil, err
	}
	// A file's rows go in this order, its text first: the FTS rows are
	// found through sources, and an FTS row left behind could later be read
	// as another source's text.
	if w.delText, err = tx.PrepareContext(ctx, `DELETE FROM sources_fts WHERE rowid IN (SELECT id FROM sources WHERE path = ?)`); err != nil {
		return nil, err
	}
	if w.delSources, err = tx.PrepareContext(ctx, `DELETE FROM sources WHERE path = ?`); err != nil {
		return nil, err
	}
	if w.delArtifact, err = tx.PrepareContext(ctx, `DELETE FROM artifacts WHERE path = ?`); err != nil {
		return nil, err
	}
	if w.source, err = tx.PrepareContext(ctx, `INSERT INTO sources(path, position, url, canonical, title, query,
		status, cited, text_kind, capture_id, short_id) VALUES (?,?,?,?,?,?,?,?,?,?,?)`); err != nil {
		return nil, err
	}
	if w.text, err = tx.PrepareContext(ctx, `INSERT INTO sources_fts(rowid, title, url, body) VALUES (?,?,?,?)`); err != nil {
		return nil, err
	}
	return &w, nil
}

func (w *writer) close() {
	for _, s := range []*sql.Stmt{w.artifact, w.source, w.text, w.delText, w.delSources, w.delArtifact} {
		if s != nil {
			_ = s.Close()
		}
	}
}

// add writes one run: its row, then each source once per exact URL (the
// first citation of a URL is the one kept, as the exporter keeps it). A twin
// is its row alone.
func (w *writer) add(ctx context.Context, d decoded, state string) error {
	r := d.rec
	var date any
	if !r.RunDate.IsZero() {
		// As written, offset kept: the JSON shows the run's own date.
		date = r.RunDate.Format(time.RFC3339Nano)
	}
	if _, err := w.artifact.ExecContext(ctx, d.path, d.sum, state, nil, r.Question, nullable(r.Title), date, r.Instant, r.FactChecked, nullable(r.Origin)); err != nil {
		return err
	}
	if state == stateTwin {
		return nil
	}
	seen := map[string]bool{}
	for i, c := range r.Citations {
		if c.URL != "" && seen[c.URL] {
			continue
		}
		seen[c.URL] = true
		if err := w.addSource(ctx, d, i, c); err != nil {
			return err
		}
	}
	return nil
}

func (w *writer) addSource(ctx context.Context, d decoded, position int, c Citation) error {
	text, saved := d.rec.Pages[c.URL]
	saved = saved && c.URL != ""
	var canonical, id, sid, cited any
	if webURL(c.URL) {
		full := captureID(d.path, d.sum, c.URL)
		canonical, id, sid = tools.CanonicalURL(c.URL), full, shortID(full)
	}
	if c.Cited != nil {
		cited = *c.Cited
	}
	res, err := w.source.ExecContext(ctx, d.path, position, nullable(c.URL), canonical, nullable(c.Title), nullable(c.Query),
		nullable(c.Status), cited, nullable(textKind(c.Status, saved)), id, sid)
	if err != nil {
		return err
	}
	rowid, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if !saved {
		text = ""
	}
	// The excerpt marks matches with these two (see excerpt): kept in the
	// text, one would pass for a match.
	text = strings.NewReplacer("\x01", "", "\x02", "").Replace(text)
	_, err = w.text.ExecContext(ctx, rowid, c.Title, c.URL, searchableText(text))
	return err
}

// remove deletes everything the index holds of path.
func (w *writer) remove(ctx context.Context, path string) error {
	for _, s := range []*sql.Stmt{w.delText, w.delSources, w.delArtifact} {
		if _, err := s.ExecContext(ctx, path); err != nil {
			return err
		}
	}
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Keep visible link labels and image alt text. Destinations in the saved
// Markdown are navigation, not evidence that the page discusses a subject.
var destinations = regexp.MustCompile(`(?im)\]\(\s*(?:[^()\n]|\([^()\n]*\))*\)|^\s*\[[^]\n]+\]:[ \t]*[^\n]+|(?:https?://|www\.)[^\s<>]+`)

func searchableText(text string) string {
	return destinations.ReplaceAllString(text, " ")
}
