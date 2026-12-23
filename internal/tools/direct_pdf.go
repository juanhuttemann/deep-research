package tools

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/juanhuttemann/deep-research/internal/tools/pdf"
)

// ReaderDirectPDF names a PDF's text read by the built-in pure-Go parser when
// LiteParse is not configured or did not start. It is distinct from DirectReader and
// ReaderLiteParse ("liteparse"): IsDirectReader is false for it, so
// --revisit never compares it and TestDirectReaderOutputIsPinned is untouched.
const ReaderDirectPDF = "direct-pdf/1"

// Built-in pure-Go PDF extraction bounds.
const (
	directPDFMaxPages = 50
	directPDFTimeout  = 30 * time.Second
	// directPDFStopBytes stops reading further pages once enough raw text is
	// gathered to fill hostedContentLimit after cleaning, so a long valid PDF
	// does not spend time parsing pages that truncation would discard.
	directPDFStopBytes = hostedContentLimit * 2
)

// DirectPDF reads text from a PDF in memory using the hardened pure-Go parser
// in internal/tools/pdf, with no external binary or third-party dependency.
// It is the built-in fallback on DirectClient when LiteParse (Docs) is not
// configured or did not start.
type DirectPDF struct {
	MaxPages int
	Timeout  time.Duration
	// extract overrides extractPDF in tests to exercise timeout and cancel
	// coordination deterministically.
	extract func(ctx context.Context, raw []byte, maxPages int) (title, text string, err error)
}

// DefaultDirectPDF returns the built-in PDF parser with its default page cap
// and timeout.
func DefaultDirectPDF() *DirectPDF {
	return &DirectPDF{MaxPages: directPDFMaxPages, Timeout: directPDFTimeout}
}

// Parse extracts the document's optional title and text under p's timeout and
// page cap. Because internal/tools/pdf checks ctx cooperatively throughout
// lexing, stream decoding, and page traversal, Parse runs synchronously with
// no background goroutine to leak on timeout.
func (p *DirectPDF) Parse(parent context.Context, raw []byte) (title, text string, err error) {
	if perr := parent.Err(); perr != nil {
		return "", "", perr
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = directPDFTimeout
	}
	maxPages := p.MaxPages
	if maxPages <= 0 {
		maxPages = directPDFMaxPages
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	fn := p.extract
	if fn == nil {
		fn = extractPDF
	}
	defer func() {
		if r := recover(); r != nil {
			title, text = "", ""
			err = fmt.Errorf("direct-pdf: malformed PDF (%v)", r)
		}
	}()
	title, text, err = fn(ctx, raw, maxPages)
	// Return the caller's stop as it is so scrapeShared retries for waiting
	// searches, matching LiteParse.Parse.
	if perr := parent.Err(); perr != nil {
		return "", "", perr
	}
	// The parser's own timeout is the PDF's failure, not a caller stop:
	// retrying it would take as long again.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", "", fmt.Errorf("direct-pdf: gave up after %s", timeout)
	}
	return title, text, err
}

func extractPDF(ctx context.Context, raw []byte, maxPages int) (string, string, error) {
	if len(raw) == 0 {
		return "", "", errEmptyScrape
	}
	r, err := pdf.NewReaderContext(ctx, bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", "", fmt.Errorf("direct-pdf: %w", err)
	}
	pages, err := r.CollectPages(maxPages)
	if err != nil {
		return "", "", fmt.Errorf("direct-pdf: %w", err)
	}
	if len(pages) == 0 {
		return "", "", errEmptyScrape
	}
	title := pdfInfoTitle(r)
	var b strings.Builder
	for _, page := range pages {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		texts, err := page.Content()
		if err != nil {
			return "", "", fmt.Errorf("direct-pdf: %w", err)
		}
		text := formatPDFPageText(texts)
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(text)
		if b.Len() >= directPDFStopBytes {
			break
		}
	}
	return title, b.String(), nil
}

// pdfInfoTitle reads /Info /Title from the PDF trailer, ignoring malformed
// metadata so a broken Info dictionary does not spoil readable pages.
func pdfInfoTitle(r *pdf.Reader) (title string) {
	defer func() {
		if recover() != nil {
			title = ""
		}
	}()
	t := r.Trailer().Key("Info").Key("Title")
	if t.Kind() != pdf.String {
		return ""
	}
	s := strings.Join(strings.Fields(strings.ToValidUTF8(t.Text(), "")), " ")
	if len(s) > 200 {
		return ""
	}
	return s
}

type pdfLine struct {
	y        float64
	fontSize float64
	glyphs   []pdf.Text
}

func formatPDFPageText(texts []pdf.Text) string {
	lines := groupPDFTextLines(texts)
	if len(lines) == 0 {
		return ""
	}
	return renderPDFLines(lines)
}

// groupPDFTextLines clusters glyphs into visual lines by Y coordinate and
// orders lines top-to-bottom (PDF Y increases bottom-to-top).
func groupPDFTextLines(texts []pdf.Text) []pdfLine {
	var lines []pdfLine
	for _, g := range texts {
		s := sanitizePDFGlyph(g.S)
		if s == "" {
			continue
		}
		g.S = s
		fs := math.Abs(g.FontSize)
		tol := max(2.0, fs*0.35)
		idx := findPDFLine(lines, g.Y, tol)
		if idx < 0 {
			lines = append(lines, pdfLine{y: g.Y, fontSize: fs, glyphs: []pdf.Text{g}})
			continue
		}
		lines[idx].glyphs = append(lines[idx].glyphs, g)
		if fs > lines[idx].fontSize {
			lines[idx].fontSize = fs
		}
	}
	slices.SortStableFunc(lines, func(a, b pdfLine) int {
		return cmp.Compare(b.y, a.y)
	})
	return lines
}

// findPDFLine checks the last line first because PDF content streams usually
// emit characters sequentially along the same baseline.
func findPDFLine(lines []pdfLine, y, tol float64) int {
	if n := len(lines); n > 0 && math.Abs(lines[n-1].y-y) <= tol {
		return n - 1
	}
	for i := len(lines) - 2; i >= 0; i-- {
		if math.Abs(lines[i].y-y) <= tol {
			return i
		}
	}
	return -1
}

func renderPDFLines(lines []pdfLine) string {
	var b strings.Builder
	var prevY, prevFS float64
	wrote := false
	for _, line := range lines {
		text := renderPDFLine(line)
		if text == "" {
			continue
		}
		if wrote {
			gap := prevY - line.y
			lh := max(prevFS, line.fontSize, 10.0)
			if gap > lh*1.6 {
				b.WriteString("\n\n")
			} else {
				b.WriteByte('\n')
			}
		}
		b.WriteString(text)
		prevY, prevFS, wrote = line.y, line.fontSize, true
	}
	return b.String()
}

// renderPDFLine orders glyphs left-to-right with a stable sort so standard
// fonts without /Widths (whose glyphs share one X coordinate) keep stream
// order, inserting spaces where horizontal gaps exceed the word threshold.
func renderPDFLine(line pdfLine) string {
	slices.SortStableFunc(line.glyphs, func(a, b pdf.Text) int {
		return cmp.Compare(a.X, b.X)
	})
	fontSize := line.fontSize
	if fontSize <= 0 {
		fontSize = 10.0
	}
	spaceGap := max(1.5, fontSize*0.2)

	var b strings.Builder
	var prevEnd float64
	prevSpace := true
	for i, g := range line.glyphs {
		if i > 0 && !prevSpace && !strings.HasPrefix(g.S, " ") && g.X-prevEnd > spaceGap {
			b.WriteByte(' ')
		}
		b.WriteString(g.S)
		end := g.X + max(g.W, 0)
		if i == 0 || end > prevEnd {
			prevEnd = end
		}
		prevSpace = strings.HasSuffix(g.S, " ")
	}
	return strings.TrimSpace(b.String())
}

// sanitizePDFGlyph removes NULs and non-whitespace control characters from a
// decoded glyph string while normalizing tabs and line breaks to spaces.
func sanitizePDFGlyph(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ToValidUTF8(s, "")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteByte(' ')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
