package archive

import (
	"context"
	"database/sql"
	"os"
	"runtime"
	"slices"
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
var schema = []string{
	`CREATE TABLE artifacts(path TEXT PRIMARY KEY, sha256 TEXT NOT NULL, question TEXT NOT NULL,
		title TEXT, run_date TEXT, instant INTEGER NOT NULL, fact_checked INTEGER NOT NULL)`,
	`CREATE TABLE sources(id INTEGER PRIMARY KEY, path TEXT NOT NULL, position INTEGER NOT NULL,
		url TEXT, canonical TEXT, title TEXT, query TEXT, status TEXT, cited INTEGER,
		text_kind TEXT, capture_id TEXT)`,
	`CREATE INDEX sources_canonical ON sources(canonical)`,
	`CREATE VIRTUAL TABLE sources_fts USING fts5(title, url, body, tokenize='` + tokenizer + `')`,
}

// openMemory is an in-memory database on one connection: each connection
// to ":memory:" is a database of its own, so the pool must never open a
// second or close the first.
func openMemory() (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	return db, nil
}

// scanWorkers bounds the files read and decoded at once: each holds one
// decoded run, up to a few megabytes.
var scanWorkers = min(runtime.GOMAXPROCS(0), 8)

// decoded is one file read and decoded, or why it was skipped.
type decoded struct {
	path string
	sum  string
	rec  *Record
	skip *Skip
}

// build indexes paths into db: files are read and decoded in parallel and
// written by this goroutine alone, in one transaction. Skips come back in
// path order, whatever order the workers finished in.
func (a Archive) build(ctx context.Context, db *sql.DB, root *os.Root, paths []string) ([]Skip, error) {
	// Cancelled on return, so an error mid-build stops the decoders rather
	// than leaving them blocked on a channel nobody reads.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for _, s := range schema {
		if _, err := db.ExecContext(ctx, s); err != nil {
			return nil, err
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	w, err := newWriter(ctx, tx)
	if err != nil {
		return nil, err
	}
	defer w.close()
	var skips []Skip
	for d := range a.decodeAll(ctx, root, paths) {
		if d.skip != nil {
			skips = append(skips, *d.skip)
			continue
		}
		if err := w.add(ctx, d); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(skips, func(x, y Skip) int { return strings.Compare(x.Path, y.Path) })
	return skips, tx.Commit()
}

// decodeAll reads and decodes paths on scanWorkers goroutines. The channel
// is closed when all are done or ctx is cancelled.
func (a Archive) decodeAll(ctx context.Context, root *os.Root, paths []string) <-chan decoded {
	next, out := make(chan string), make(chan decoded, scanWorkers)
	var wg sync.WaitGroup
	for range min(scanWorkers, max(len(paths), 1)) {
		wg.Go(func() {
			for p := range next {
				select {
				case out <- a.decodeOne(root, p):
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

func (a Archive) decodeOne(root *os.Root, path string) decoded {
	data, err := readPath(root, path)
	if err != nil {
		return decoded{path: path, skip: &Skip{Path: path, Reason: skipReason(err)}}
	}
	rec, err := a.Decode(data)
	if err != nil {
		return decoded{path: path, skip: &Skip{Path: path, Reason: rejectReason(err)}}
	}
	return decoded{path: path, sum: digest(data), rec: &rec}
}

// writer inserts runs through prepared statements.
type writer struct {
	artifact, source, text *sql.Stmt
}

func newWriter(ctx context.Context, tx *sql.Tx) (*writer, error) {
	var w writer
	var err error
	if w.artifact, err = tx.PrepareContext(ctx, `INSERT INTO artifacts VALUES (?,?,?,?,?,?,?)`); err != nil {
		return nil, err
	}
	if w.source, err = tx.PrepareContext(ctx, `INSERT INTO sources(path, position, url, canonical, title, query,
		status, cited, text_kind, capture_id) VALUES (?,?,?,?,?,?,?,?,?,?)`); err != nil {
		return nil, err
	}
	if w.text, err = tx.PrepareContext(ctx, `INSERT INTO sources_fts(rowid, title, url, body) VALUES (?,?,?,?)`); err != nil {
		return nil, err
	}
	return &w, nil
}

func (w *writer) close() {
	for _, s := range []*sql.Stmt{w.artifact, w.source, w.text} {
		if s != nil {
			_ = s.Close()
		}
	}
}

// add writes one run: its row, then each source once per exact URL (the
// first citation of a URL is the one kept, as the exporter keeps it).
func (w *writer) add(ctx context.Context, d decoded) error {
	r := d.rec
	var date any
	if !r.RunDate.IsZero() {
		// As written, offset kept: the JSON shows the run's own date.
		date = r.RunDate.Format(time.RFC3339Nano)
	}
	if _, err := w.artifact.ExecContext(ctx, d.path, d.sum, r.Question, nullable(r.Title), date, r.Instant, r.FactChecked); err != nil {
		return err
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
	var canonical, id, cited any
	if webURL(c.URL) {
		canonical, id = tools.CanonicalURL(c.URL), captureID(d.path, d.sum, c.URL)
	}
	if c.Cited != nil {
		cited = *c.Cited
	}
	res, err := w.source.ExecContext(ctx, d.path, position, nullable(c.URL), canonical, nullable(c.Title), nullable(c.Query),
		nullable(c.Status), cited, nullable(textKind(c.Status, saved)), id)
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
	_, err = w.text.ExecContext(ctx, rowid, c.Title, c.URL, text)
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
