package tools

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// buildTestPDF constructs a valid minimal PDF 1.4 document with optional
// /Info /Title and one content stream per page (or multiple streams when a
// page slice has more than one entry). If compress is true, content streams
// are FlateDecode-compressed.
func buildTestPDF(t *testing.T, title string, pages [][]string, compress bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")

	var offsets []int
	addObj := func(body string) int {
		offsets = append(offsets, buf.Len())
		id := len(offsets)
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", id, body)
		return id
	}

	// Reserve object IDs: 1 = Catalog, 2 = Pages, 3 = Font.
	// Write them after we know the page object IDs by pre-computing IDs.
	const catalogID, pagesID, fontID = 1, 2, 3
	nextID := 4
	var pageIDs []int
	type streamObj struct {
		id   int
		body string
	}
	var pageObjs []streamObj
	for _, streams := range pages {
		pageID := nextID
		nextID++
		pageIDs = append(pageIDs, pageID)
		var contentIDs []int
		for _, raw := range streams {
			sid := nextID
			nextID++
			contentIDs = append(contentIDs, sid)
			pageObjs = append(pageObjs, streamObj{id: sid, body: pdfStreamObj(t, raw, compress)})
		}
		var contentsRef string
		if len(contentIDs) == 1 {
			contentsRef = fmt.Sprintf("%d 0 R", contentIDs[0])
		} else {
			var refs []string
			for _, id := range contentIDs {
				refs = append(refs, fmt.Sprintf("%d 0 R", id))
			}
			contentsRef = "[" + strings.Join(refs, " ") + "]"
		}
		pageBody := fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 %d 0 R >> >> /Contents %s >>",
			pagesID, fontID, contentsRef)
		pageObjs = append(pageObjs, streamObj{id: pageID, body: pageBody})
	}
	infoID := 0
	if title != "" {
		infoID = nextID
		nextID++
	}

	var kids []string
	for _, id := range pageIDs {
		kids = append(kids, fmt.Sprintf("%d 0 R", id))
	}
	addObj(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesID))
	addObj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pageIDs)))
	addObj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	// Emit page and content objects in ID order so xref entries stay sequential.
	byID := make(map[int]string, len(pageObjs))
	for _, o := range pageObjs {
		byID[o.id] = o.body
	}
	for id := 4; id < nextID; id++ {
		if id == infoID {
			addObj(fmt.Sprintf("<< /Title (%s) >>", pdfEscape(title)))
			continue
		}
		addObj(byID[id])
	}
	_ = catalogID

	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	trailer := fmt.Sprintf("<< /Size %d /Root 1 0 R", len(offsets)+1)
	if infoID != 0 {
		trailer += fmt.Sprintf(" /Info %d 0 R", infoID)
	}
	trailer += " >>"
	fmt.Fprintf(&buf, "trailer\n%s\nstartxref\n%d\n%%%%EOF\n", trailer, xrefOff)
	return buf.Bytes()
}

func pdfStreamObj(t *testing.T, content string, compress bool) string {
	t.Helper()
	data := []byte(content)
	filter := ""
	if compress {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		data = z.Bytes()
		filter = " /Filter /FlateDecode"
	}
	return fmt.Sprintf("<< /Length %d%s >>\nstream\n%s\nendstream", len(data), filter, string(data))
}

func pdfEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`)
	return r.Replace(s)
}

func buildEncryptedTestPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	var offsets []int
	addObj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	addObj("<< /Type /Catalog /Pages 2 0 R >>")
	addObj("<< /Type /Pages /Kids [] /Count 0 >>")
	addObj("<< /Filter /Standard /V 1 /R 2 /O <000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f> /U <000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f> /P -4 >>")
	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Encrypt 3 0 R /ID [<0123456789abcdef> <0123456789abcdef>] >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOff)
	return buf.Bytes()
}

func publicDirectBuiltinPDF(server *httptest.Server, pdfParser *DirectPDF) *DirectClient {
	c := publicDirect(server, nil)
	c.BuiltinPDF = pdfParser
	return c
}

func TestDirectPDFExtractsPublicPDF(t *testing.T) {
	raw := buildTestPDF(t, "Invented Glacier Notes", [][]string{
		{
			"BT /F1 12 Tf 72 720 Td (Glacier Hydrology Summary) Tj 0 -30 Td (Glaciers move by internal deformation and basal sliding.) Tj ET",
		},
	}, false)
	server := newPDFServer(t, "application/pdf", raw)
	c := publicDirectBuiltinPDF(server.Server, DefaultDirectPDF())
	p, err := c.ScrapeURL(context.Background(), "http://public.example/glacier.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if p.Reader != ReaderDirectPDF {
		t.Errorf("reader = %q, want %q", p.Reader, ReaderDirectPDF)
	}
	if IsDirectReader(p.Reader) {
		t.Errorf("IsDirectReader(%q) = true, want false so revisit stays untouched", p.Reader)
	}
	if p.Title != "Invented Glacier Notes" || p.FinalURL != "http://public.example/glacier.pdf" {
		t.Errorf("page metadata = %+v", p)
	}
	for _, want := range []string{"Glacier Hydrology Summary", "internal deformation and basal sliding."} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("missing %q in %q", want, p.Content)
		}
	}
	if got := server.accept.Load(); got != "text/html,text/plain;q=0.9,application/pdf;q=0.8" {
		t.Errorf("Accept = %q", got)
	}
}

func TestDirectPDFCompressedArrayContentsAndTJSpacing(t *testing.T) {
	raw := buildTestPDF(t, "", [][]string{
		{
			"BT /F1 12 Tf 72 720 Td [(Alpine) -350 (Meltwater)] TJ ET",
			"BT /F1 12 Tf 72 690 Td (Second stream paragraph.) Tj ET",
		},
	}, true)
	server := newPDFServer(t, "application/pdf", raw)
	p, err := publicDirectBuiltinPDF(server.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/melt.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Alpine Meltwater", "Second stream paragraph."} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("missing %q in %q", want, p.Content)
		}
	}
	if strings.Index(p.Content, "Alpine Meltwater") > strings.Index(p.Content, "Second stream paragraph.") {
		t.Errorf("lines out of top-to-bottom order:\n%s", p.Content)
	}
}

func TestDirectPDFOctetStreamSniffing(t *testing.T) {
	raw := buildTestPDF(t, "", [][]string{
		{"BT /F1 12 Tf 72 720 Td (Sniffed PDF body text.) Tj ET"},
	}, false)
	pdfSrv := newPDFServer(t, "application/octet-stream", raw)
	p, err := publicDirectBuiltinPDF(pdfSrv.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/download")
	if err != nil || p.Reader != ReaderDirectPDF || !strings.Contains(p.Content, "Sniffed PDF body text.") {
		t.Fatalf("octet-stream PDF: page=%+v err=%v", p, err)
	}
	for name, tc := range map[string]struct {
		kind string
		body []byte
	}{
		"zip":       {"application/octet-stream", []byte("PK\x03\x04 invented archive")},
		"image":     {"image/png", raw},
		"lookalike": {"application/pdfx", raw},
	} {
		srv := newPDFServer(t, tc.kind, tc.body)
		if _, err := publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/x"); err == nil || !strings.Contains(err.Error(), "does not support") {
			t.Errorf("%s: err = %v, want unsupported", name, err)
		}
	}
}

func TestLiteParseTakesPrecedenceOverDirectPDF(t *testing.T) {
	raw := buildTestPDF(t, "Pure Go Title", [][]string{
		{"BT /F1 12 Tf 72 720 Td (Pure Go fallback text.) Tj ET"},
	}, false)
	server := newPDFServer(t, "application/pdf", raw)
	c := publicDirect(server.Server, fakeLitParser(t, "ok"))
	c.BuiltinPDF = DefaultDirectPDF()
	p, err := c.ScrapeURL(context.Background(), "http://public.example/spec.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if p.Reader != ReaderLiteParse || !strings.Contains(p.Content, "| M4 | 12 kN |") {
		t.Errorf("LiteParse did not win over BuiltinPDF: %+v", p)
	}
	// When LiteParse is configured and fails, its error surfaces rather than
	// silently masking a broken lit installation.
	failClient := publicDirect(server.Server, fakeLitParser(t, "fail"))
	failClient.BuiltinPDF = DefaultDirectPDF()
	if _, err := failClient.ScrapeURL(context.Background(), "http://public.example/spec.pdf"); err == nil || !strings.Contains(err.Error(), "invalid PDF format") {
		t.Errorf("LiteParse failure masked: %v", err)
	}
}

func TestDirectPDFPageCap(t *testing.T) {
	pages := make([][]string, 5)
	for i := range pages {
		pages[i] = []string{fmt.Sprintf("BT /F1 12 Tf 72 720 Td (Marker page %d content.) Tj ET", i+1)}
	}
	raw := buildTestPDF(t, "", pages, false)
	server := newPDFServer(t, "application/pdf", raw)
	p, err := publicDirectBuiltinPDF(server.Server, &DirectPDF{MaxPages: 2, Timeout: 5 * time.Second}).
		ScrapeURL(context.Background(), "http://public.example/long.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Marker page 1", "Marker page 2"} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("missing %q in %q", want, p.Content)
		}
	}
	for _, skip := range []string{"Marker page 3", "Marker page 4", "Marker page 5"} {
		if strings.Contains(p.Content, skip) {
			t.Errorf("exceeded page cap, included %q in %q", skip, p.Content)
		}
	}
}

func TestDirectPDFMalformedEncryptedOversizedAndPanicDegradeToSnippet(t *testing.T) {
	emptyPDF := buildTestPDF(t, "Blank Scan", [][]string{{"BT ET"}}, false)
	encryptedPDF := buildEncryptedTestPDF(t)
	oversized := append(append([]byte{}, inventedPDF...), make([]byte, docLimit)...)
	cases := map[string]struct {
		body    []byte
		parser  *DirectPDF
		wantErr string
	}{
		"truncated": {
			body:    inventedPDF,
			parser:  DefaultDirectPDF(),
			wantErr: "direct-pdf:",
		},
		"cr-tail-corrupt": {
			body:    append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("\r\n"), 60)...),
			parser:  DefaultDirectPDF(),
			wantErr: "direct-pdf:",
		},
		"encrypted": {
			body:    encryptedPDF,
			parser:  DefaultDirectPDF(),
			wantErr: "encrypted PDF",
		},
		"empty-scan": {
			body:    emptyPDF,
			parser:  DefaultDirectPDF(),
			wantErr: errEmptyScrape.Error(),
		},
		"oversized": {
			body:    oversized,
			parser:  DefaultDirectPDF(),
			wantErr: "exceeds extraction limit",
		},
		"panic-recovered": {
			body: inventedPDF,
			parser: &DirectPDF{
				Timeout: 5 * time.Second,
				extract: func(context.Context, []byte, int) (string, string, error) {
					panic("corrupt xref table")
				},
			},
			wantErr: "malformed PDF",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := newPDFServer(t, "application/pdf", tc.body)
			c := publicDirectBuiltinPDF(srv.Server, tc.parser)
			if _, err := c.ScrapeURL(context.Background(), "http://public.example/bad.pdf"); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ScrapeURL err = %v, want %q", err, tc.wantErr)
			}
			sx := newSearXNGServer(t, []map[string]any{{"title": "Spec", "url": "http://public.example/bad.pdf", "content": "Search snippet"}})
			defer sx.Close()
			st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: c, MaxURLsPerQuery: 3, ScrapeParallelism: 1}
			got, err := st.Search(context.Background(), "spec", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Reader != "" {
				t.Errorf("findings = %+v, want snippet fallback", got.Findings)
			}
		})
	}
}

func TestDirectPDFTimeoutAndCallerCancel(t *testing.T) {
	slow := &DirectPDF{
		Timeout: 80 * time.Millisecond,
		extract: func(ctx context.Context, _ []byte, _ int) (string, string, error) {
			<-ctx.Done()
			return "", "", ctx.Err()
		},
	}
	start := time.Now()
	_, _, err := slow.Parse(context.Background(), inventedPDF)
	if err == nil || !strings.Contains(err.Error(), "gave up after 80ms") {
		t.Fatalf("timeout err = %v, want gave up", err)
	}
	if stoppedErr(err) {
		t.Errorf("parser timeout should not be treated as a caller stop: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("slow parse took %s", took)
	}

	// Caller deadline returns context.DeadlineExceeded so a waiting search
	// retries in scrapeShared.
	var calls atomic.Int32
	slowOnce := &DirectPDF{
		Timeout: 5 * time.Second,
		extract: func(ctx context.Context, _ []byte, _ int) (string, string, error) {
			if calls.Add(1) == 1 {
				<-ctx.Done()
				return "", "", ctx.Err()
			}
			return "Retried Spec", "Recovered on retry.", nil
		},
	}
	srv := newPDFServer(t, "application/pdf", inventedPDF)
	st := &SearchTools{Scraper: publicDirectBuiltinPDF(srv.Server, slowOnce)}
	const target = "http://public.example/retry.pdf"
	lead, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	leadErr := make(chan error, 1)
	go func() {
		_, err := st.scrapeShared(lead, target)
		leadErr <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st.flightsMu.Lock()
		_, flying := st.flights[CanonicalURL(target)]
		st.flightsMu.Unlock()
		if flying || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	page, err := st.scrapeShared(context.Background(), target)
	if err != nil || page == nil || page.Reader != ReaderDirectPDF || !strings.Contains(page.Content, "Recovered on retry.") {
		t.Errorf("waiter: page=%+v err=%v", page, err)
	}
	if err := <-leadErr; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("leader err = %v, want DeadlineExceeded", err)
	}
}

func TestDirectPDFSSRFBlocksPrivateTargets(t *testing.T) {
	raw := buildTestPDF(t, "Scoped PDF", [][]string{
		{"BT /F1 12 Tf 72 720 Td (Scoped document content for testing SSRF rules.) Tj ET"},
	}, false)

	privateSrv := newPDFServer(t, "application/pdf", raw)
	direct := NewDirectClient(time.Second)
	direct.BuiltinPDF = DefaultDirectPDF()
	if _, err := direct.ScrapeURL(context.Background(), privateSrv.URL+"/x.pdf"); !errors.Is(err, errBlockedTarget) {
		t.Fatalf("private PDF URL accepted: %v", err)
	}
	if privateSrv.hits.Load() != 0 {
		t.Error("private server was requested")
	}
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, privateSrv.URL+"/x.pdf", http.StatusFound)
	}))
	defer redirectSrv.Close()
	rc := publicDirectBuiltinPDF(redirectSrv, DefaultDirectPDF())
	rc.HTTPClient.CheckRedirect = direct.HTTPClient.CheckRedirect
	if _, err := rc.ScrapeURL(context.Background(), "http://public.example/x.pdf"); !errors.Is(err, errBlockedTarget) {
		t.Fatalf("redirect to private PDF accepted: %v", err)
	}
	if privateSrv.hits.Load() != 0 {
		t.Error("private redirect target was requested")
	}
}

func newScopedPDFServer(t *testing.T, raw []byte) (*httptest.Server, map[string]*atomic.Int32) {
	t.Helper()
	hits := map[string]*atomic.Int32{"listed.example": {}, "unlisted.example": {}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		host = cmpOr(host, r.Host)
		if n := hits[host]; n != nil {
			n.Add(1)
		}
		switch {
		case host == "listed.example" && r.URL.Path == "/off":
			http.Redirect(w, r, "http://unlisted.example/doc.pdf", http.StatusFound)
		case host == "listed.example" && r.URL.Path == "/in":
			http.Redirect(w, r, "http://listed.example/doc.pdf", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(raw)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

func TestDirectPDFDomainScopeHoldsRedirects(t *testing.T) {
	raw := buildTestPDF(t, "Scoped PDF", [][]string{
		{"BT /F1 12 Tf 72 720 Td (" + strings.Repeat("Scoped glacier hydrology measurement text. ", 6) + ") Tj ET"},
	}, false)
	scopeSrv, hits := newScopedPDFServer(t, raw)

	for _, named := range []bool{false, true} {
		got := runScopedPDFQuery(t, scopeSrv, named)
		if n := hits["unlisted.example"].Load(); n != 0 {
			t.Errorf("named=%v: unlisted host requested %d times", named, n)
		}
		var read []string
		for _, f := range got.Findings {
			if f.Reader == ReaderDirectPDF {
				read = append(read, f.URL)
			}
		}
		if len(read) != 1 || read[0] != "http://listed.example/in" {
			t.Errorf("named=%v: read %v, want only in-list PDF", named, read)
		}
	}

	// CheckDomains also holds built-in PDF redirects to the checked list.
	saved := probeRetryWait
	probeRetryWait = 0
	t.Cleanup(func() { probeRetryWait = saved })
	hits["unlisted.example"].Store(0)
	checkTools := &SearchTools{
		Engine:            &recordingEngine{results: []SearchResult{{URL: "http://listed.example/off"}}},
		Scraper:           publicDirectBuiltinPDF(scopeSrv, DefaultDirectPDF()),
		ScrapeParallelism: 1,
	}
	if got := checkTools.CheckDomains(context.Background(), []string{"listed.example"}); got[0].Status == DomainOK {
		t.Errorf("CheckDomains passed on an off-list PDF redirect: %+v", got[0])
	}
	if n := hits["unlisted.example"].Load(); n != 0 {
		t.Errorf("CheckDomains requested unlisted host %d times", n)
	}
	checkTools = &SearchTools{
		Engine:            &recordingEngine{results: []SearchResult{{URL: "http://listed.example/in"}}},
		Scraper:           checkTools.Scraper,
		ScrapeParallelism: 1,
	}
	if got := checkTools.CheckDomains(context.Background(), []string{"listed.example"}); got[0].Status != DomainOK {
		t.Errorf("CheckDomains failed on an in-list PDF redirect: %+v", got[0])
	}
}

func runScopedPDFQuery(t *testing.T, scopeSrv *httptest.Server, named bool) *SearchResults {
	t.Helper()
	reader := publicDirectBuiltinPDF(scopeSrv, DefaultDirectPDF())
	st := &SearchTools{Domains: []string{"listed.example"}, MaxURLsPerQuery: 3, ScrapeParallelism: 1}
	if named {
		st.Named = reader
		return st.Read(context.Background(), "q", []SearchResult{
			{Title: "Off", URL: "http://listed.example/off"},
			{Title: "In", URL: "http://listed.example/in"},
		})
	}
	sx := newSearXNGServer(t, []map[string]any{
		{"title": "Off", "url": "http://listed.example/off", "content": "Off snippet"},
		{"title": "In", "url": "http://listed.example/in", "content": "In snippet"},
	})
	defer sx.Close()
	st.Engine, st.Scraper = NewSearXNGClient(sx.URL, time.Second), reader
	got, err := st.Search(context.Background(), "q", nil)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDirectPDFMediaTypeParameterAndLongTruncation(t *testing.T) {
	raw := buildTestPDF(t, "Param Spec", [][]string{
		{"BT /F1 12 Tf 72 720 Td (Media parameter PDF content.) Tj ET"},
	}, false)
	paramSrv := newPDFServer(t, `application/pdf; name="text/plain.pdf"`, raw)
	p, err := publicDirectBuiltinPDF(paramSrv.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/param")
	if err != nil || p.Reader != ReaderDirectPDF || !strings.Contains(p.Content, "Media parameter PDF content.") {
		t.Fatalf("PDF with text/plain parameter: page=%+v err=%v", p, err)
	}

	// Multi-page PDF exceeding hostedContentLimit stops cleanly and truncates
	// to hostedContentLimit.
	longLine := strings.Repeat("Glacier flow rate measurement record. ", 60)
	pages := make([][]string, 45)
	for i := range pages {
		pages[i] = []string{fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", longLine)}
	}
	bigRaw := buildTestPDF(t, "Long Spec", pages, true)
	bigSrv := newPDFServer(t, "application/pdf", bigRaw)
	longPage, err := publicDirectBuiltinPDF(bigSrv.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/big.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if longPage.Reader != ReaderDirectPDF || len(longPage.Content) == 0 || len(longPage.Content) > hostedContentLimit {
		t.Errorf("long PDF: reader=%q len=%d limit=%d", longPage.Reader, len(longPage.Content), hostedContentLimit)
	}
}

// buildRawObjectsPDF builds a minimal PDF from explicit object bodies and an
// optional extra trailer fragment (such as "/Prev <off>").
func buildRawObjectsPDF(objects []string, extraTrailer string) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for i, body := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	extra := strings.ReplaceAll(extraTrailer, "$XREF", fmt.Sprintf("%d", xrefOff))
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R%s >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, extra, xrefOff)
	return buf.Bytes()
}

func buildFlateBombPDF(t *testing.T) []byte {
	t.Helper()
	// Compress > 4 MiB (maxStreamBytes) of valid PDF text operators into a
	// tiny payload (< 30 KiB on the wire).
	var raw bytes.Buffer
	raw.WriteString("BT /F1 12 Tf 72 720 Td ")
	chunk := "(aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa) Tj "
	for raw.Len() < 6<<20 {
		raw.WriteString(chunk)
	}
	raw.WriteString("ET")
	pdfBytes := buildTestPDF(t, "Bomb", [][]string{{raw.String()}}, true)
	if len(pdfBytes) > 100<<10 {
		t.Fatalf("compressed bomb unexpectedly large: %d bytes", len(pdfBytes))
	}
	return pdfBytes
}

func buildPredictor15PDF(t *testing.T, onFont bool) []byte {
	t.Helper()
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write([]byte("BT /F1 12 Tf 72 720 Td (Should never print predictor.) Tj ET"))
	_ = w.Close()
	predStream := fmt.Sprintf("<< /Length %d /Filter /FlateDecode /DecodeParms << /Predictor 15 /Columns 4 >> >>\nstream\n%s\nendstream", z.Len(), z.String())
	if onFont {
		return buildRawObjectsPDF([]string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 6 0 R >>",
			"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 5 0 R >>",
			predStream,
			"<< /Length 42 >>\nstream\nBT /F1 12 Tf 72 720 Td (Font stream) Tj ET\nendstream",
		}, "")
	}
	return buildRawObjectsPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		predStream,
	}, "")
}

func TestDirectPDFCyclicTreesAndXRefDoNotHang(t *testing.T) {
	cases := map[string]struct {
		raw     []byte
		wantErr string
	}{
		"cyclic-pages-kids": {
			raw: buildRawObjectsPDF([]string{
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Kids [2 0 R] /Count 5 >>",
			}, ""),
			wantErr: "page tree exceeds safe depth",
		},
		"cyclic-parent": {
			raw: buildRawObjectsPDF([]string{
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
				"<< /Type /Page /Parent 3 0 R /Contents 4 0 R >>",
				"<< /Length 12 >>\nstream\nBT (Hi) Tj ET\nendstream",
			}, ""),
			wantErr: "cyclic or overly deep /Parent",
		},
		"cyclic-xref-prev": {
			raw: buildRawObjectsPDF([]string{
				"<< /Type /Catalog /Pages 2 0 R >>",
				"<< /Type /Pages /Kids [] /Count 0 >>",
			}, " /Prev $XREF"),
			wantErr: "cyclic xref Prev",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			// Call extractPDF directly to prove the parser itself returns
			// promptly instead of leaking a spinning goroutine behind a timeout.
			_, _, err := extractPDF(context.Background(), tc.raw, directPDFMaxPages)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("extractPDF err = %v, want %q", err, tc.wantErr)
			}
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("cyclic PDF took %s", took)
			}
			srv := newPDFServer(t, "application/pdf", tc.raw)
			sx := newSearXNGServer(t, []map[string]any{{"title": "Cyclic", "url": "http://public.example/cyclic.pdf", "content": "Search snippet"}})
			defer sx.Close()
			st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF()), MaxURLsPerQuery: 3, ScrapeParallelism: 1}
			got, err := st.Search(context.Background(), "cyclic", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Reader != "" {
				t.Errorf("findings = %+v, want snippet fallback", got.Findings)
			}
		})
	}
}

func buildFlateCommentBombPDF(t *testing.T) []byte {
	t.Helper()
	// Compress > 4 MiB (maxStreamBytes) of PDF comments so no glyphs are
	// emitted and the stream byte limit itself must stop decompression.
	var raw bytes.Buffer
	line := "%" + strings.Repeat("a", 998) + "\n"
	for raw.Len() < 6<<20 {
		raw.WriteString(line)
	}
	pdfBytes := buildTestPDF(t, "Comment Bomb", [][]string{{raw.String()}}, true)
	if len(pdfBytes) > 100<<10 {
		t.Fatalf("compressed comment bomb unexpectedly large: %d bytes", len(pdfBytes))
	}
	return pdfBytes
}

func TestDirectPDFFlateBombRejectedBeforeAllocation(t *testing.T) {
	cases := map[string]struct {
		raw     []byte
		wantErr string
	}{
		"text-bomb": {
			raw:     buildFlateBombPDF(t),
			wantErr: "page glyph count exceeds limit",
		},
		"stream-bytes-bomb": {
			raw:     buildFlateCommentBombPDF(t),
			wantErr: "exceeds decoded size limit",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			_, _, err := extractPDF(context.Background(), tc.raw, directPDFMaxPages)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("flate bomb err = %v, want %q", err, tc.wantErr)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("flate bomb took %s", took)
			}
			srv := newPDFServer(t, "application/pdf", tc.raw)
			sx := newSearXNGServer(t, []map[string]any{{"title": "Bomb", "url": "http://public.example/bomb.pdf", "content": "Search snippet"}})
			defer sx.Close()
			st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF()), MaxURLsPerQuery: 3, ScrapeParallelism: 1}
			got, err := st.Search(context.Background(), "bomb", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Reader != "" {
				t.Errorf("findings = %+v, want snippet fallback", got.Findings)
			}
		})
	}
}

// TestDirectPDFUnsupportedPredictorWritesNothingToStdout proves that a PDF
// with FlateDecode /Predictor 15 (on a content stream or a font /ToUnicode
// stream) never triggers dslipak/pdf's stdout print ("unknown predictor 15")
// and degrades cleanly to the search snippet.
func TestDirectPDFUnsupportedPredictorWritesNothingToStdout(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestDirectPDFNoStdoutHelper$")
	cmd.Env = append(os.Environ(), "DEEP_RESEARCH_PDF_STDOUT_PROBE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("stdout probe failed: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "PASS" {
		t.Errorf("unexpected stdout/stderr output during predictor-15 parse:\n%q", string(out))
	}
}

func buildPredictor15XRefStreamPDF(t *testing.T) []byte {
	t.Helper()
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write([]byte{0, 0, 0, 0, 0})
	_ = w.Close()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	off := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<< /Type /XRef /Size 1 /W [1 2 1] /Filter /FlateDecode /DecodeParms << /Predictor 15 /Columns 4 >> /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", z.Len(), z.String(), off)
	return buf.Bytes()
}

// buildInvalidXRefTypePDF matches round-2/3 finding #1: an XRef stream with
// /W [1 2 1] and type-9 entries (which upstream dslipak/pdf printed to stdout),
// optionally with a comment after startxref or a >4096-byte padded header.
func buildInvalidXRefTypePDF(commentAfterStartXRef, padHeader bool) []byte {
	entries := []byte{0x09, 0x00, 0x09, 0x00, 0x09, 0x00, 0x09, 0x00}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	off := buf.Len()
	pad := ""
	if padHeader {
		pad = " /Pad (" + strings.Repeat("a", 5000) + ")"
	}
	fmt.Fprintf(&buf, "1 0 obj\n<< /Type /XRef /Size 2 /W [1 2 1]%s /Length %d >>\nstream\n%s\nendstream\nendobj\n", pad, len(entries), string(entries))
	if commentAfterStartXRef {
		fmt.Fprintf(&buf, "startxref\n%%comment\n%d\n%%%%EOF\n", off)
	} else {
		fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", off)
	}
	return buf.Bytes()
}

// buildUnknownCMapOpPDF builds a PDF whose font /ToUnicode CMap contains an
// operator (usecmap) that upstream dslipak/pdf's readCmap printed to stderr.
func buildUnknownCMapOpPDF() []byte {
	cmap := "/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n/Adobe-Identity-UCS usecmap\nendcmap\nend\nend\n"
	return buildRawObjectsPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 6 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 5 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap),
		"<< /Length 42 >>\nstream\nBT /F1 12 Tf 72 720 Td (CMap test text) Tj ET\nendstream",
	}, "")
}

// buildObjStmExtendsCyclePDF matches round-2/3 ObjStm /Extends cycle repro,
// optionally with a >4096-byte padded ObjStm header.
func buildObjStmExtendsCyclePDF(padHeader bool) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	off1 := buf.Len()
	buf.WriteString("1 0 obj\n<< /Type /Catalog /Pages 3 0 R >>\nendobj\n")
	off2 := buf.Len()
	objStmData := "9 0 << >>"
	pad := ""
	if padHeader {
		pad = "/Pad (" + strings.Repeat("a", 5000) + ") "
	}
	fmt.Fprintf(&buf, "2 0 obj\n<< %s/Type /ObjStm /N 1 /First 4 /Extends 2 0 R /Length %d >>\nstream\n%s\nendstream\nendobj\n", pad, len(objStmData), objStmData)
	off4 := buf.Len()
	putOff := func(v int) [3]byte {
		return [3]byte{byte(v >> 16), byte(v >> 8), byte(v)}
	}
	o1, o2, o4 := putOff(off1), putOff(off2), putOff(off4)
	xrefData := []byte{
		0, 0, 0, 0, 0,
		1, o1[0], o1[1], o1[2], 0,
		1, o2[0], o2[1], o2[2], 0,
		2, 0, 0, 2, 0,
		1, o4[0], o4[1], o4[2], 0,
	}
	fmt.Fprintf(&buf, "4 0 obj\n<< /Type /XRef /Size 5 /Root 1 0 R /W [1 3 1] /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		len(xrefData), string(xrefData), off4)
	return buf.Bytes()
}

// buildHugeXRefIndexPDF matches round-2/3 OOM repro (which caused an
// unrecoverable OOM in upstream dslipak/pdf), optionally prefixing a decoy
// nested dictionary (/X << /Size 2 /W [1 2 1] /Index [0 1] >>) before the real
// top-level keys.
func buildHugeXRefIndexPDF(decoyNestedDict bool) []byte {
	entry := []byte{1, 0, 10, 0}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	off := buf.Len()
	decoy := ""
	if decoyNestedDict {
		decoy = "/X << /Size 2 /W [1 2 1] /Index [0 1] >> "
	}
	fmt.Fprintf(&buf, "1 0 obj\n<< %s/Type /XRef /Size 3 /Index [200000000 1] /W [1 2 1] /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		decoy, len(entry), string(entry), off)
	return buf.Bytes()
}

func TestDirectPDFNoStdoutHelper(t *testing.T) {
	if os.Getenv("DEEP_RESEARCH_PDF_STDOUT_PROBE") != "1" {
		return
	}
	degradePDFs := map[string][]byte{
		"content-pred15":     buildPredictor15PDF(t, false),
		"font-pred15":        buildPredictor15PDF(t, true),
		"xref-pred15":        buildPredictor15XRefStreamPDF(t),
		"xref-type9":         buildInvalidXRefTypePDF(false, false),
		"xref-type9-comment": buildInvalidXRefTypePDF(true, false),
		"xref-type9-padded":  buildInvalidXRefTypePDF(false, true),
	}
	for name, raw := range degradePDFs {
		srv := newPDFServer(t, "application/pdf", raw)
		sx := newSearXNGServer(t, []map[string]any{{"title": "Pred", "url": "http://public.example/pred.pdf", "content": "Search snippet"}})
		defer sx.Close()
		st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF()), MaxURLsPerQuery: 3, ScrapeParallelism: 1}
		got, err := st.Search(context.Background(), "pred", nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Reader != "" {
			t.Fatalf("%s: findings = %+v, want snippet fallback", name, got.Findings)
		}
	}
	// Unknown CMap operator (usecmap) must write nothing to stdout/stderr.
	cmapSrv := newPDFServer(t, "application/pdf", buildUnknownCMapOpPDF())
	_, _ = publicDirectBuiltinPDF(cmapSrv.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/cmap-unknown.pdf")
}

// buildObjStmSelfLengthCyclePDF matches round-4 finding #1: an ObjStm whose
// /Length is an indirect object stored inside that same ObjStm, which caused
// unbounded mutual recursion through Value.Key -> resolve -> resolveInStream.
func buildObjStmSelfLengthCyclePDF() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	off1 := buf.Len()
	buf.WriteString("1 0 obj\n<< /Type /Catalog /Pages 3 0 R >>\nendobj\n")
	off2 := buf.Len()
	data := "3 0 5 5 << >> 14"
	fmt.Fprintf(&buf, "2 0 obj\n<< /Type /ObjStm /N 2 /First 9 /Length 5 0 R >>\nstream\n%s\nendstream\nendobj\n", data)
	off4 := buf.Len()
	xrefData := []byte{
		0, 0, 0, 0, // 0: free
		1, byte(off1 >> 8), byte(off1), 0, // 1: catalog
		1, byte(off2 >> 8), byte(off2), 0, // 2: ObjStm
		2, 0, 2, 0, // 3: in ObjStm 2
		1, byte(off4 >> 8), byte(off4), 0, // 4: XRef
		2, 0, 2, 1, // 5: /Length stored in ObjStm 2 itself
	}
	fmt.Fprintf(&buf, "4 0 obj\n<< /Type /XRef /Size 6 /Root 1 0 R /W [1 2 1] /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		len(xrefData), string(xrefData), off4)
	return buf.Bytes()
}

// buildObjStmMutualLengthCyclePDF builds two ObjStms whose /Length indirect
// references live inside each other (ObjStm 2 -> obj 6 in ObjStm 5 -> obj 3 in
// ObjStm 2).
func buildObjStmMutualLengthCyclePDF() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	off1 := buf.Len()
	buf.WriteString("1 0 obj\n<< /Type /Catalog /Pages 3 0 R >>\nendobj\n")
	off2 := buf.Len()
	data2 := "3 0 << >>"
	fmt.Fprintf(&buf, "2 0 obj\n<< /Type /ObjStm /N 1 /First 4 /Length 6 0 R >>\nstream\n%s\nendstream\nendobj\n", data2)
	off5 := buf.Len()
	data5 := "6 0 10"
	fmt.Fprintf(&buf, "5 0 obj\n<< /Type /ObjStm /N 1 /First 4 /Length 3 0 R >>\nstream\n%s\nendstream\nendobj\n", data5)
	off4 := buf.Len()
	xrefData := []byte{
		0, 0, 0, 0, // 0: free
		1, byte(off1 >> 8), byte(off1), 0, // 1: catalog
		1, byte(off2 >> 8), byte(off2), 0, // 2: ObjStm A
		2, 0, 2, 0, // 3: in ObjStm A
		1, byte(off4 >> 8), byte(off4), 0, // 4: XRef
		1, byte(off5 >> 8), byte(off5), 0, // 5: ObjStm B
		2, 0, 5, 0, // 6: in ObjStm B
	}
	fmt.Fprintf(&buf, "4 0 obj\n<< /Type /XRef /Size 7 /Root 1 0 R /W [1 2 1] /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		len(xrefData), string(xrefData), off4)
	return buf.Bytes()
}

func TestDirectPDFObjStmCycleAndXRefIndexOOM(t *testing.T) {
	var classicBuf bytes.Buffer
	classicBuf.WriteString("%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	classicOff := classicBuf.Len()
	fmt.Fprintf(&classicBuf, "xref\n200000000 1\n0000000000 65535 f \ntrailer\n<< /Size 3 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", classicOff)
	classicHuge := classicBuf.Bytes()

	var nestedBuf bytes.Buffer
	nestedBuf.WriteString("%PDF-1.5\n")
	nestedOff := nestedBuf.Len()
	// Catalog points to object 1, which is type-2 inside object 1 (self-referential).
	nestedEntries := []byte{0, 0, 0, 0, 2, 0, 1, 0}
	fmt.Fprintf(&nestedBuf, "2 0 obj\n<< /Type /XRef /Size 2 /Root 1 0 R /W [1 2 1] /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		len(nestedEntries), string(nestedEntries), nestedOff)

	// Unclosed array/literal string inside a content stream must terminate at
	// EOF rather than looping forever.
	unclosedArray := buildTestPDF(t, "Truncated", [][]string{{"BT [(unclosed"}}, false)

	cases := map[string]struct {
		raw     []byte
		wantErr string
	}{
		"objstm-extends-cycle": {
			raw:     buildObjStmExtendsCyclePDF(false),
			wantErr: "cyclic ObjStm /Extends",
		},
		"objstm-extends-cycle-padded": {
			raw:     buildObjStmExtendsCyclePDF(true),
			wantErr: "cyclic ObjStm /Extends",
		},
		"objstm-self-length-cycle": {
			raw:     buildObjStmSelfLengthCyclePDF(),
			wantErr: "cyclic indirect object reference",
		},
		"objstm-mutual-length-cycle": {
			raw:     buildObjStmMutualLengthCyclePDF(),
			wantErr: "cyclic indirect object reference",
		},
		"xref-stream-huge-index": {
			raw:     buildHugeXRefIndexPDF(false),
			wantErr: "xref Index out of bounds",
		},
		"xref-stream-decoy-nested-dict": {
			raw:     buildHugeXRefIndexPDF(true),
			wantErr: "xref Index out of bounds",
		},
		"xref-table-huge-start": {
			raw:     classicHuge,
			wantErr: "oversized xref table",
		},
		"xref-nested-type2": {
			raw:     nestedBuf.Bytes(),
			wantErr: "cyclic indirect object reference",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			beforeG := runtime.NumGoroutine()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			start := time.Now()
			_, _, err := DefaultDirectPDF().Parse(ctx, tc.raw)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Parse err = %v, want %q", err, tc.wantErr)
			}
			if took := time.Since(start); took > time.Second {
				t.Errorf("%s took %s", name, took)
			}
			if afterG := runtime.NumGoroutine(); afterG > beforeG {
				t.Errorf("%s leaked goroutines: before=%d after=%d", name, beforeG, afterG)
			}
			srv := newPDFServer(t, "application/pdf", tc.raw)
			sx := newSearXNGServer(t, []map[string]any{{"title": "Hostile", "url": "http://public.example/hostile.pdf", "content": "Search snippet"}})
			defer sx.Close()
			st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF()), MaxURLsPerQuery: 3, ScrapeParallelism: 1}
			got, err := st.Search(ctx, "hostile", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Reader != "" {
				t.Errorf("%s: findings = %+v, want snippet fallback", name, got.Findings)
			}
		})
	}
	// Unclosed array/string content stream finishes cleanly without hanging.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, _ = DefaultDirectPDF().Parse(ctx, unclosedArray)
}

func TestDirectPDFValidToUnicodeCMapStillExtracts(t *testing.T) {
	cmap := "/CIDInit /ProcSet findresource begin\n" +
		"12 dict begin\nbegincmap\n" +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n" +
		"/CMapType 2 def\n" +
		"1 begincodespacerange\n<00> <FF>\nendcodespacerange\n" +
		"2 beginbfchar\n<41> <0041>\n<42> <0042>\nendbfchar\n" +
		"endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n"
	raw := buildRawObjectsPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 6 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 5 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap),
		"<< /Length 36 >>\nstream\nBT /F1 12 Tf 72 720 Td (AB) Tj ET\nendstream",
	}, "")
	srv := newPDFServer(t, "application/pdf", raw)
	p, err := publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/cmap.pdf")
	if err != nil {
		t.Fatalf("valid ToUnicode CMap failed: %v", err)
	}
	if p.Reader != ReaderDirectPDF || !strings.Contains(p.Content, "AB") {
		t.Errorf("page = %+v, want extracted AB", p)
	}
}

func TestDirectPDFValidPDF15XRefStreamWithPredictor12(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	offs := make([]int, 6)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Length 51 >>\nstream\nBT /F1 12 Tf 72 720 Td (PDF 1.5 XRef stream.) Tj ET\nendstream",
	}
	for i, body := range objs {
		offs[i+1] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xrefOff := buf.Len()
	// Build 7 rows (/Size 7, objects 0..6) of /W [1 2 1] (4 columns) encoded
	// with PNG-Up predictor 12.
	rows := [][4]byte{
		{0, 0, 0, 0},
		{1, byte(offs[1] >> 8), byte(offs[1]), 0},
		{1, byte(offs[2] >> 8), byte(offs[2]), 0},
		{1, byte(offs[3] >> 8), byte(offs[3]), 0},
		{1, byte(offs[4] >> 8), byte(offs[4]), 0},
		{1, byte(offs[5] >> 8), byte(offs[5]), 0},
		{1, byte(xrefOff >> 8), byte(xrefOff), 0},
	}
	var pngUp bytes.Buffer
	var prev [4]byte
	for _, row := range rows {
		pngUp.WriteByte(2) // PNG Up filter byte
		for j := range 4 {
			pngUp.WriteByte(row[j] - prev[j])
		}
		prev = row
	}
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write(pngUp.Bytes())
	_ = w.Close()
	fmt.Fprintf(&buf, "6 0 obj\n<< /Type /XRef /Size 7 /Root 1 0 R /W [1 2 1] /Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 4 >> /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		z.Len(), z.String(), xrefOff)

	srv := newPDFServer(t, "application/pdf", buf.Bytes())
	p, err := publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF()).ScrapeURL(context.Background(), "http://public.example/pdf15.pdf")
	if err != nil {
		t.Fatalf("valid PDF 1.5 XRef stream failed: %v", err)
	}
	if p.Reader != ReaderDirectPDF || !strings.Contains(p.Content, "PDF 1.5 XRef stream.") {
		t.Errorf("page = %+v, want extracted PDF 1.5 text", p)
	}
}

func TestDirectPDFWiringIncludesRevisit(t *testing.T) {
	st, err := NewSearchToolsFrom(Options{SearXNGURL: "http://127.0.0.1:1", Scraper: ScraperDirect}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := st.Scraper.(*DirectClient)
	if !ok {
		t.Fatalf("default direct scraper = %#v, want *DirectClient", st.Scraper)
	}
	assertDirectPDFWiring(t, "scraper", d, false)
	if st.Direct != nil {
		t.Errorf("without liteparse_path Direct was made up front: %#v", st.Direct)
	}
	assertDirectPDFWiring(t, "revisit", st.directReader(), false)

	plain, err := NewReader(Options{Scraper: ScraperNone})
	if err != nil {
		t.Fatal(err)
	}
	nd, ok := plain.namedReader().(*DirectClient)
	if !ok {
		t.Fatalf("namedReader = %#v, want *DirectClient", plain.namedReader())
	}
	assertDirectPDFWiring(t, "named", nd, false)
}

func TestRevisitReadsPDFWithBuiltinDirectPDF(t *testing.T) {
	// Revisit reads a valid PDF with direct-pdf/1, leaving DirectReader HTML
	// comparisons untouched (IsDirectReader is false for direct-pdf/1).
	raw := buildTestPDF(t, "Spec", [][]string{
		{"BT /F1 12 Tf 72 720 Td (Valid PDF content.) Tj ET"},
	}, false)
	srv := newPDFServer(t, "application/pdf", raw)
	revClient := publicDirectBuiltinPDF(srv.Server, DefaultDirectPDF())
	revTools := &SearchTools{Direct: revClient}
	f, sig := revTools.Revisit(context.Background(), "http://public.example/spec.pdf")
	if f == nil || sig.Status != "ok" || f.Reader != ReaderDirectPDF || f.Engine != EngineRevisit || !strings.Contains(f.Content, "Valid PDF content.") {
		t.Fatalf("PDF revisit: finding=%+v signal=%+v", f, sig)
	}
	if IsDirectReader(f.Reader) {
		t.Errorf("IsDirectReader(%q) = true, want false so revisit reports not_comparable", f.Reader)
	}
}
