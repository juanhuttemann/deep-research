package kb

import (
	"context"
	"crypto/sha256"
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
}

// Capture is one source of one saved run, with all the run kept of it.
type Capture struct {
	ID             string  `json:"id"`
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

// Show resolves id against the knowledge base as it is now.
func (a Base) Show(ctx context.Context, id string) (*ShowResult, error) {
	res := &ShowResult{KB: Version}
	p, ok := parseID(id)
	if !ok {
		return res, errorf(CodeInvalidID, "%q is not a capture ID", id)
	}
	root, err := os.OpenRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return res, errorf(CodeNotFound, "no saved runs at %s", a.Root)
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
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
		ID: id, Path: p.path, ArtifactSHA256: p.digest, URL: c.URL, CanonicalURL: tools.CanonicalURL(c.URL),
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
