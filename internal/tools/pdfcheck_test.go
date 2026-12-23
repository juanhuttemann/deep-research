package tools

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const checkedPDF = "http://public.example/widget.pdf"

// CheckPDF reads through the run's own readers, so what it names is what a
// run's .json would.
func TestCheckPDFReadsAsARunDoes(t *testing.T) {
	raw := buildTestPDF(t, "Widget", [][]string{{"BT /F1 12 Tf 72 720 Td (Widget output reached 412 units.) Tj ET"}}, false)
	server := newPDFServer(t, "application/pdf", raw)
	builtin := publicDirectBuiltinPDF(server.Server, DefaultDirectPDF())
	lit := publicDirect(server.Server, fakeLitParser(t, "ok"))
	for name, c := range map[string]struct {
		st   *SearchTools
		want string
	}{
		"built-in reader":        {&SearchTools{Scraper: builtin}, ReaderDirectPDF},
		"no scraper":             {&SearchTools{Named: builtin}, ReaderDirectPDF},
		"no scraper, LiteParse":  {&SearchTools{Named: lit}, ReaderLiteParse},
		"LiteParse":              {&SearchTools{Scraper: lit}, ReaderLiteParse},
		"LiteParse and scraper":  {&SearchTools{Scraper: &scrapeRecorder{}, PDFs: lit}, ReaderLiteParse},
		"external scraper alone": {&SearchTools{Scraper: &scrapeRecorder{}}, ReaderFirecrawl},
	} {
		read, err := c.st.CheckPDF(context.Background(), checkedPDF)
		if err != nil || read.LiteParse != nil || read.Page.Reader != c.want {
			t.Errorf("%s: read %+v, err %v; want reader %s", name, read, err, c.want)
		}
	}
}

// A PDF LiteParse leaves to the scraper is read, with the reason kept: a run
// drops it, and a broken lit then looks like one that is never asked.
func TestCheckPDFSaysWhyLiteParseDidNotRead(t *testing.T) {
	pdf := newPDFServer(t, "application/pdf", inventedPDF)
	html := newPDFServer(t, "text/html", []byte("<html><body><p>A landing page about the widget.</p></body></html>"))
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer refusing.Close()
	for _, c := range []struct {
		mode   string
		server *httptest.Server
		want   string
	}{
		{"fail", pdf.Server, "liteparse:"},
		{"empty", pdf.Server, "holds no text"},
		{"ok", html.Server, "was not a PDF"},
		{"ok", refusing, "403"},
	} {
		st := &SearchTools{Scraper: &scrapeRecorder{}, PDFs: publicDirect(c.server, fakeLitParser(t, c.mode))}
		read, err := st.CheckPDF(context.Background(), checkedPDF)
		if err != nil || read.Page.Reader != ReaderFirecrawl || read.LiteParse == nil || !strings.Contains(read.LiteParse.Error(), c.want) {
			t.Errorf("want %q: read %+v, err %v", c.want, read, err)
		}
	}
}

// The built-in reader reads web pages too: a landing page in a PDF's place
// passed as a PDF read, and an empty one as a scan.
func TestCheckPDFRefusesWhatIsNoPDF(t *testing.T) {
	for name, c := range map[string]struct {
		kind, body string
		notPDF     bool
	}{
		"page":       {"text/html", "<html><body><main><p>" + strings.Repeat("A landing page about the widget. ", 20) + "</p></main></body></html>", true},
		"script app": {"text/html", `<html><body><div id="root"></div><script src="/a.js"></script></body></html>`, true},
		"text":       {"text/plain", "plain words", true},
		"image":      {"image/png", "png", true},
		"challenge":  {"text/html", "<html><head><title>Just a moment...</title></head><body></body></html>", false},
		"scan":       {"application/pdf", string(buildTestPDF(t, "", [][]string{{}}, false)), false},
	} {
		server := newPDFServer(t, c.kind, []byte(c.body))
		st := &SearchTools{Scraper: publicDirectBuiltinPDF(server.Server, DefaultDirectPDF())}
		if read, err := st.CheckPDF(context.Background(), checkedPDF); err == nil || errors.Is(err, ErrNotPDF) != c.notPDF {
			t.Errorf("%s: read %+v, err %v; want not a PDF: %v", name, read, err, c.notPDF)
		}
	}
}

// The target is checked before any reader is asked, an external one included.
func TestCheckPDFKeepsTheAddressChecks(t *testing.T) {
	sc := &scrapeRecorder{}
	st := &SearchTools{Scraper: sc}
	for _, u := range []string{"http://127.0.0.1/x.pdf", "http://169.254.169.254/x.pdf", "file:///x.pdf"} {
		if _, err := st.CheckPDF(context.Background(), u); !errors.Is(err, errBlockedTarget) {
			t.Errorf("%s: err %v", u, err)
		}
	}
	if len(sc.urls) != 0 {
		t.Errorf("scraper asked for %v", sc.urls)
	}
}
