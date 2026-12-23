package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrNotPDF is a URL drsh downloaded itself and found to serve something
// other than a PDF. An external scraper does not say what it read.
var ErrNotPDF = errors.New("not a PDF: the URL serves a web page or another kind of file")

// errEmptyPDF is an errEmptyScrape of a PDF, told apart from a web page that
// came out empty because a script builds it.
var errEmptyPDF = fmt.Errorf("%w: the PDF holds no text, as a scan holds none", errEmptyScrape)

// litSkippedKey carries the function told why a PDF LiteParse was asked for
// first went to the scraper or the built-in parser.
type litSkippedKey struct{}

// PDFRead is one PDF's read by CheckPDF.
type PDFRead struct {
	Page *ScrapedContent
	// LiteParse is why LiteParse, asked first, left the PDF to the scraper
	// or, when it did not start, to the built-in parser;
	// nil when it was not asked or read it.
	LiteParse error
}

// CheckPDF reads the PDF at url as a run reads a page a model named: through
// the scraper, with LiteParse ahead of it when it is set, or with no scraper
// through the built-in reader. The target and redirect checks are the run's.
func (s *SearchTools) CheckPDF(ctx context.Context, url string) (PDFRead, error) {
	var read PDFRead
	if err := checkScrapeTarget(url); err != nil {
		return read, err
	}
	ctx = context.WithValue(ctx, litSkippedKey{}, func(err error) { read.LiteParse = err })
	page, err := s.body(ctx, SearchResult{URL: url, Engine: EngineModel})
	if err == nil && strings.TrimSpace(page.Content) == "" {
		err = errEmptyScrape
	}
	if s.readsDirectly() && !fromPDF(page, err) {
		err = ErrNotPDF
	}
	if err != nil {
		return read, err
	}
	read.Page = page
	return read, nil
}

// readsDirectly reports whether drsh downloads the pages a model names.
func (s *SearchTools) readsDirectly() bool {
	reader := s.Scraper
	if reader == nil {
		reader = s.namedReader()
	}
	_, direct := reader.(*DirectClient)
	return direct
}

// fromPDF reports whether the built-in reader's answer is a PDF's, or a
// failure that says nothing of what the URL serves.
func fromPDF(page *ScrapedContent, err error) bool {
	if err != nil {
		web := errors.Is(err, errEmptyScrape) && !errors.Is(err, errEmptyPDF)
		return !web && !errors.Is(err, errUnsupportedContentType)
	}
	return page.Reader == ReaderDirectPDF || page.Reader == ReaderLiteParse
}

// reportLitSkipped tells a CheckPDF waiting on ctx why LiteParse did not read
// the PDF. A run asks for no reason, since the page is read either way; it
// says only that lit did not start (noteLitDown).
func reportLitSkipped(ctx context.Context, err error) {
	report, ok := ctx.Value(litSkippedKey{}).(func(error))
	if !ok {
		return
	}
	if err == nil || errors.Is(err, errUnsupportedContentType) || errors.Is(err, errEmptyScrape) && !errors.Is(err, errEmptyPDF) {
		err = errors.New("the direct download was not a PDF")
	}
	report(err)
}
