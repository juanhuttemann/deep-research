package kb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// ShowResult is the answer to show, the JSON envelope as printed.
type ShowResult struct {
	KB      int      `json:"kb"`
	Capture *Capture `json:"capture"`
	Error   *Error   `json:"error"`
	// Notice is said on stderr, never in the envelope: short-ID resolution
	// went on without its index file, and why.
	Notice string `json:"-"`
}

// Capture is one source of one saved run, with all the run kept of it.
type Capture struct {
	ID             string  `json:"id"`
	ShortID        string  `json:"short_id"`
	Path           string  `json:"path"`
	ArtifactSHA256 string  `json:"artifact_sha256"`
	URL            string  `json:"url"`
	CanonicalURL   string  `json:"canonical_url"`
	Title          *string `json:"title"`
	SearchQuery    *string `json:"search_query"`
	Status         *string `json:"status"`
	Cited          *bool   `json:"cited"`
	// TextKind, Text and TextSHA256 are nil when the run saved no text.
	TextKind   *string `json:"text_kind"`
	Text       *string `json:"text"`
	TextSHA256 *string `json:"text_sha256"`
	// Reader is what extracted the text (drsh's reader names, the built-in
	// one versioned: "direct/1"); null when the run did not record it,
	// which every run from before 0.44 did not, and for no text.
	Reader *string `json:"reader"`
	Run    RunInfo `json:"run"`
	// PassagesAvailable is false for a run written before the fact-check's
	// quotes were tied to their pages.
	PassagesAvailable bool           `json:"passages_available"`
	Passages          []ShownPassage `json:"passages"`
}

// ShownPassage is one fact-check quote from the capture's page, with the
// verdict it was evidence for and the claim the verdict judged. Located is
// whether the quote was found in the page; the verdict is the checker's
// judgement; the claim's status is what the run concluded. Three things.
type ShownPassage struct {
	Quote   string   `json:"quote"`
	Located bool     `json:"located"`
	Verdict *Verdict `json:"verdict"`
	Claim   *Claim   `json:"claim"`
}

// Show resolves id against the knowledge base as it is now. Full a1.* IDs
// read the single run file directly without touching the index; 8-12 char hex
// short IDs or prefixes resolve through the index first, then read and verify
// the run file the same way.
func (a Base) Show(ctx context.Context, id string) (*ShowResult, error) {
	res := &ShowResult{KB: Version}
	if p, ok := parseID(id); ok {
		return a.showFull(ctx, id, p, res)
	}
	prefix, ok := parseShortIDPrefix(id)
	if !ok {
		return res, errorf(CodeInvalidID, "%q is not a capture ID (expected an a1.* ID or an 8-12 hex character short ID)", id)
	}
	return a.showShort(ctx, id, prefix, res)
}

func (a Base) showFull(ctx context.Context, id string, p parsedID, res *ShowResult) (*ShowResult, error) {
	root, err := os.OpenRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return res, errorf(CodeNotFound, "no saved runs at %s", a.Root)
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
	return a.showFromRoot(ctx, root, id, p, res)
}

type shortMatch struct{ fullID, shortID string }

func (a Base) showShort(ctx context.Context, rawID, prefix string, res *ShowResult) (*ShowResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	canonical, err := resolveRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return res, errorf(CodeNotFound, "no saved runs at %s", a.Root)
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	root, err := os.OpenRoot(canonical)
	if errors.Is(err, fs.ErrNotExist) {
		return res, errorf(CodeNotFound, "no saved runs at %s", a.Root)
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()

	matches, notice, err := a.lookupShortID(ctx, root, canonical, prefix)
	if err != nil {
		var ae *Error
		if errors.As(err, &ae) {
			return res, err
		}
		return nil, err
	}
	res.Notice = notice
	fullID, err := pickShortMatch(rawID, a.Root, matches)
	if err != nil {
		return res, err
	}
	p, ok := parseID(fullID)
	if !ok {
		return res, errorf(CodeCaptureUnreadable, "indexed capture for %q has invalid ID", rawID)
	}
	return a.showFromRoot(ctx, root, fullID, p, res)
}

func (a Base) lookupShortID(ctx context.Context, root *os.Root, canonical, prefix string) ([]shortMatch, string, error) {
	var matches []shortMatch
	notice, err := a.withIndex(ctx, root, canonical, "resolved", func(ctx context.Context, tx *sql.Tx, _ []Skip) error {
		matches = nil
		// Range bounds use the sources_short_id B-tree index (unlike LIKE,
		// which is case-insensitive in SQLite by default). Every short_id is
		// lowercase hex [0-9a-f], all strictly less than 'g'.
		return eachRow(ctx, tx,
			`SELECT capture_id, short_id FROM sources WHERE short_id >= ? AND short_id < ? ORDER BY short_id, path, position LIMIT 3`,
			func(rows *sql.Rows) error {
				var m shortMatch
				if err := rows.Scan(&m.fullID, &m.shortID); err != nil {
					return err
				}
				matches = append(matches, m)
				return nil
			}, prefix, prefix+"g")
	})
	return matches, notice, err
}

func pickShortMatch(rawID, root string, matches []shortMatch) (string, error) {
	switch len(matches) {
	case 0:
		return "", errorf(CodeNotFound, "no capture matches %q in %s", rawID, root)
	case 1:
		return matches[0].fullID, nil
	}
	if matches[0].shortID == matches[1].shortID {
		return "", errorf(CodeAmbiguousID, "short ID %q matches multiple captures; use the full a1.* ID", rawID)
	}
	more := ""
	if len(matches) > 2 {
		more = ", …"
	}
	return "", errorf(CodeAmbiguousID, "short ID prefix %q matches multiple captures (%s, %s%s); use a longer prefix or the full a1.* ID",
		rawID, matches[0].shortID, matches[1].shortID, more)
}

func (a Base) showFromRoot(ctx context.Context, root *os.Root, id string, p parsedID, res *ShowResult) (*ShowResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := readPath(root, p.path)
	if errors.Is(err, fs.ErrNotExist) {
		return res, errorf(CodeNotFound, "%s is no longer in %s", p.path, a.Root)
	}
	if err != nil {
		return res, errorf(CodeCaptureUnreadable, "cannot read %s: %v", p.path, err)
	}
	if digest(data) != p.digest {
		return res, errorf(CodeStaleCapture, "%s has changed since this capture was found; search again", p.path)
	}
	rec, err := a.Decode(data)
	if err != nil {
		return res, errorf(CodeCaptureUnreadable, "%s is not a usable run: %v", p.path, err)
	}
	c, ok := findCitation(&rec, p.url)
	if !ok {
		return res, errorf(CodeNotFound, "%s has no source %s", p.path, p.url)
	}
	res.Capture = buildCapture(id, p, &rec, c)
	return res, nil
}

// CaptureRef is the IDs of one source of one saved run.
type CaptureRef struct {
	ID      string `json:"id"`
	ShortID string `json:"short_id"`
}

// Find is the capture of the source url, as the run saved it, in the run at
// path: the ID a search of the runs as they are now gives it. It reads that
// one file and no index. A path no search covers, a file that is not a usable
// run and a source without a web address have no capture: CodeNotFound.
func (a Base) Find(path, url string) (*CaptureRef, error) {
	none := errorf(CodeNotFound, "the knowledge base has no source %s in %s", url, path)
	if !validPath(path) || !webURL(url) {
		return nil, none
	}
	root, err := os.OpenRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, none
	}
	if err != nil {
		return nil, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
	data, err := readPath(root, path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errWrongType) || errors.Is(err, errTooLarge) {
		return nil, none
	}
	if err != nil {
		return nil, errorf(CodeCaptureUnreadable, "cannot read %s: %v", path, err)
	}
	rec, err := a.Decode(data)
	if err != nil {
		return nil, none
	}
	if _, ok := findCitation(&rec, url); !ok {
		return nil, none
	}
	id := captureID(path, digest(data), url)
	return &CaptureRef{ID: id, ShortID: shortID(id)}, nil
}

// findCitation is the first citation of url, as search keeps it.
func findCitation(rec *Record, url string) (Citation, bool) {
	for _, c := range rec.Citations {
		if c.URL == url {
			return c, true
		}
	}
	return Citation{}, false
}

func buildCapture(id string, p parsedID, rec *Record, c Citation) *Capture {
	text, saved := rec.Pages[c.URL]
	out := &Capture{
		ID: id, ShortID: shortID(id), Path: p.path, ArtifactSHA256: p.digest, URL: c.URL, CanonicalURL: tools.CanonicalURL(c.URL),
		Title: optional(c.Title), SearchQuery: optional(c.Query), Status: optional(c.Status), Cited: c.Cited,
		TextKind: optional(textKind(c.Status, saved)), Run: runInfo(p.path, rec),
		PassagesAvailable: rec.HasPassages, Passages: []ShownPassage{},
	}
	if saved {
		sum := sha256.Sum256([]byte(text))
		h := hex.EncodeToString(sum[:])
		out.Text, out.TextSHA256 = &text, &h
		out.Reader = optional(c.Reader)
	}
	for _, ps := range rec.Passages {
		if ps.Page == c.URL {
			out.Passages = append(out.Passages, shownPassage(rec, ps))
		}
	}
	return out
}

// shownPassage ties a quote to its verdict by index, bounds-checked, and
// the verdict to its claim by ID. Either is nil when the link is missing.
func shownPassage(rec *Record, ps Passage) ShownPassage {
	sp := ShownPassage{Quote: ps.Quote, Located: ps.Located}
	if ps.Verdict < 0 || ps.Verdict >= len(rec.Verdicts) {
		return sp
	}
	v := rec.Verdicts[ps.Verdict]
	sp.Verdict = &v
	for _, cl := range rec.Claims {
		if cl.ID != "" && cl.ID == v.ID {
			sp.Claim = &cl
			break
		}
	}
	return sp
}
