package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// liveSite serves each path's HTML as public pages, through the built-in
// reader with only its dialer replaced: its target and redirect checks stay.
func liveSite(t *testing.T, pages map[string]string) (*tools.DirectClient, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Host+r.URL.Path)
		mu.Unlock()
		body, ok := pages[r.URL.Path]
		if to, moved := strings.CutPrefix(body, "-> "); moved {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	c := tools.NewDirectClient(5 * time.Second)
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	return c, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), asked...) }
}

const teaQuote = "Green tea steeps for two minutes."

func teaPage(before string) string {
	return "<title>Tea</title><body><p>" + before + "</p><p>" + teaQuote + "</p><p>Serve it warm in a small cup.</p></body>"
}

// teaRun is a run that quotes page of tea.example, saved with text by reader.
func teaRun(page, text, reader string) *Meta {
	url := "http://tea.example" + page
	return &Meta{Question: "How long does green tea steep?", Timestamp: time.Unix(1700000000, 0).UTC(),
		Report:    "Two minutes ([Tea](" + url + ")).",
		Citations: []MetaCitation{{URL: url, Title: "Tea", Status: "ok", Reader: reader}},
		Pages:     map[string]string{url: text},
		FactCheck: &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: "supported"}}},
		Passages:  []MetaPassage{{Page: url, Quote: teaQuote, Located: true}}}
}

func verified(t *testing.T, m *Meta, o VerifyOptions) *Receipt {
	t.Helper()
	r, err := VerifyRun(context.Background(), "/runs/tea.json", []byte("{}"), m, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Offline, a quote once found and no longer in the saved text is the only
// mismatch: one the run never found, or whose text it did not keep, is skipped.
func TestVerifySavedText(t *testing.T) {
	const saved = "# Tea\n\nGreen tea **steeps** for two minutes."
	for name, tc := range map[string]struct {
		change         func(*Meta)
		status, reason string
	}{
		"held":          {func(*Meta) {}, CheckVerified, ""},
		"altered":       {func(m *Meta) { m.Pages["http://tea.example/a"] = "Black tea." }, CheckMismatch, ReasonNotInSaved},
		"never found":   {func(m *Meta) { m.Passages[0].Quote, m.Passages[0].Located = "Invented words.", false }, CheckSkipped, ReasonNotLocated},
		"no page":       {func(m *Meta) { m.Passages[0].Page, m.Passages[0].Located = "", false }, CheckSkipped, ReasonNotLocated},
		"text left out": {func(m *Meta) { m.Pages = nil }, CheckSkipped, ReasonNoSavedText},
		"bad verdict":   {func(m *Meta) { m.Passages[0].Verdict = 9 }, CheckVerified, ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := teaRun("/a", saved, tools.DirectReader())
			tc.change(m)
			q := verified(t, m, VerifyOptions{}).Quotes[0]
			if q.Status != tc.status || q.Reason != tc.reason {
				t.Errorf("got %s (%s), want %s (%s)", q.Status, q.Reason, tc.status, tc.reason)
			}
		})
	}
	r := verified(t, teaRun("/a", saved, tools.DirectReader()), VerifyOptions{})
	if q := r.Quotes[0]; q.Claim != "c1" || q.SavedOffset == nil || r.Mode != "saved" {
		t.Errorf("quote %+v, mode %s", q, r.Mode)
	}
	if c := r.Citations; len(c) != 1 || c[0].Status != CheckVerified {
		t.Errorf("citations %+v", c)
	}
}

// savedAs is what the built-in reader makes of html, as a run saves it.
func savedAs(t *testing.T, html string) string {
	t.Helper()
	c, _ := liveSite(t, map[string]string{"/": html})
	p, err := c.ScrapeURL(context.Background(), "http://tea.example/")
	if err != nil {
		t.Fatal(err)
	}
	return p.Content
}

func TestVerifyLiveStatuses(t *testing.T) {
	saved := savedAs(t, teaPage("About tea."))
	direct := tools.DirectReader()
	long := strings.Repeat("Tea words fill this page. ", 2000)
	pages := map[string]string{
		"/same":  teaPage("About tea."),
		"/moved": teaPage("About tea, and rather more of it."),
		"/gone":  "<title>Tea</title><body><p>Green tea steeps for three minutes now.</p></body>",
		"/empty": `<title>Tea</title><body><div id="root"></div></body>`,
		"/cut":   "<title>Tea</title><body><p>" + long + "</p><p>" + teaQuote + "</p></body>",
		"/cutin": "<title>Tea</title><body><p>" + teaQuote + "</p><p>" + long + "</p></body>",
		"/redir": "-> /same",
		"/away":  "-> http://other.example/same",
		"/priv":  "-> http://127.0.0.1/same",
	}
	unlocated := func(m *Meta) {
		m.Pages[m.Citations[0].URL] = "Green tea."
		m.Passages[0].Located = false
	}
	for _, tc := range []struct {
		name, page, reader string
		change             func(*Meta)
		status, reason     string
		code, text         string
	}{
		{"same", "/same", direct, nil, CheckVerified, "", "", TextSame},
		{"shifted", "/moved", direct, nil, CheckOffsetChanged, "", "", TextDiffers},
		{"changed", "/gone", direct, nil, CheckMismatch, ReasonNotOnPage, "", TextDiffers},
		{"404", "/missing", direct, nil, CheckUnreachable, "", "404", ""},
		{"no text", "/empty", direct, nil, CheckNotComparable, ReasonNoLiveText, "empty", ""},
		{"other reader, found", "/moved", "firecrawl", nil, CheckVerified, ReasonReaderUnknown, "", TextNotComparable},
		{"other reader, missing", "/gone", "firecrawl", nil, CheckNotComparable, ReasonReaderUnknown, "", TextNotComparable},
		{"older reader, missing", "/gone", "direct/1", nil, CheckNotComparable, ReasonReaderDiffers, "", TextNotComparable},
		{"snippet, missing", "/gone", "", func(m *Meta) { m.Citations[0].Status = "degraded" }, CheckNotComparable, ReasonSavedSnippet, "", TextNotComparable},
		{"no saved text, found", "/same", direct, func(m *Meta) { m.Pages = nil }, CheckVerified, ReasonNoSavedText, "", TextNotComparable},
		{"cut before the quote", "/cut", direct, nil, CheckNotComparable, ReasonLiveTextCut, "", TextDiffers},
		{"cut after the quote", "/cutin", direct, nil, CheckVerified, ReasonLiveTextCut, "", TextDiffers},
		{"never located, found now", "/same", direct, unlocated, CheckVerified, ReasonNotLocated, "", TextDiffers},
		{"never located in a snippet, found now", "/same", "", func(m *Meta) { unlocated(m); m.Citations[0].Status = "degraded" }, CheckVerified, ReasonNotLocated, "", TextNotComparable},
		{"never located, still absent", "/gone", direct, unlocated, CheckSkipped, ReasonNotLocated, "", TextDiffers},
		{"never located, page gone", "/missing", direct, unlocated, CheckSkipped, ReasonNotLocated, "404", ""},
		{"redirected", "/redir", direct, nil, CheckVerified, "", "", TextSame},
		{"redirected off the domains", "/away", direct, func(m *Meta) { m.Domains = []string{"tea.example"} }, CheckSkipped, tools.CodeOffScope, "", ""},
		{"redirected to a private address", "/priv", direct, nil, CheckSkipped, tools.CodeTargetRejected, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, asked := liveSite(t, pages)
			m := teaRun(tc.page, saved, tc.reader)
			if tc.change != nil {
				tc.change(m)
			}
			r := verified(t, m, VerifyOptions{Live: true, direct: client})
			q, c := r.Quotes[0], r.Citations[0]
			if q.Status != tc.status || q.Reason != tc.reason || q.Code != tc.code || c.Text != tc.text {
				t.Errorf("got %s (%s) code %q text %q, want %s (%s) code %q text %q", q.Status, q.Reason, q.Code, c.Text, tc.status, tc.reason, tc.code, tc.text)
			}
			for _, a := range asked() {
				if !strings.HasPrefix(a, "tea.example/") {
					t.Errorf("asked %s", a)
				}
			}
		})
	}
}

// A page is read once however many quotes and links name it. A quote the run
// never found has its page read; one that already failed offline does not, nor
// does a link to a page that is none of the run's sources.
func TestVerifyLiveReadsOnlyWhatItNeeds(t *testing.T) {
	client, asked := liveSite(t, map[string]string{"/a": teaPage("About tea.")})
	m := teaRun("/a", savedAs(t, teaPage("About tea.")), tools.DirectReader())
	m.Pages["http://tea.example/b"], m.Pages["http://tea.example/c"] = "Another page.", "A third page."
	m.Report += " See [more](http://stray.example/x)."
	m.Citations = append(m.Citations, MetaCitation{URL: "http://tea.example/b", Status: "ok"}, MetaCitation{URL: "http://tea.example/uncited", Status: "ok"})
	m.Passages = append(m.Passages, m.Passages[0],
		MetaPassage{Page: "http://tea.example/b", Quote: "Never there.", Located: false},
		MetaPassage{Page: "http://tea.example/c", Quote: "Once there.", Located: true})
	announced := 0
	r := verified(t, m, VerifyOptions{Live: true, direct: client, Reading: func(n int) { announced = n }})
	got := asked()
	slices.Sort(got)
	if !slices.Equal(got, []string{"tea.example/a", "tea.example/b"}) || announced != 2 {
		t.Errorf("asked %v, announced %d", got, announced)
	}
	if want := (CheckCounts{Verified: 2, Mismatch: 1, Skipped: 1}); r.Counts.Quotes != want {
		t.Errorf("counts %+v, want %+v", r.Counts.Quotes, want)
	}
}

// A stopped live check gives no receipt: its unread pages would pass for
// unreachable ones.
func TestVerifyLiveStopped(t *testing.T) {
	client, _ := liveSite(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := VerifyRun(ctx, "tea.json", nil, teaRun("/a", teaQuote, ""), VerifyOptions{Live: true, direct: client})
	if r != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("receipt %v, error %v", r, err)
	}
}

// A report's link to a page the run never had is in the receipt, once and
// with no evidence claimed for it: left out, the report read as fully backed.
// A link to a source at its other scheme is that source.
func TestVerifyNamesLinksToNoSource(t *testing.T) {
	m := teaRun("/a", teaQuote, "")
	m.Report = "[Tea](https://tea.example/a), [more](http://stray.example/x), [again](http://stray.example/x), " +
		"[below](#notes), [write](mailto:tea@tea.example), [chart](chart.svg)."
	got := verified(t, m, VerifyOptions{}).Citations
	if len(got) != 2 || got[0].URL != "http://tea.example/a" || got[0].Status != CheckVerified ||
		got[1].URL != "http://stray.example/x" || got[1].Status != CheckSkipped || got[1].Reason != ReasonNotSource {
		t.Errorf("citations %+v", got)
	}
}

func TestReceiptIsDeterministicAndNoRun(t *testing.T) {
	m := teaRun("/a", teaQuote, "")
	o := VerifyOptions{Version: "v1", Now: time.Unix(1700000000, 5)}
	a, err := verified(t, m, o).JSON()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := verified(t, m, o).JSON()
	if !bytes.Equal(a, b) {
		t.Errorf("two receipts of one run differ:\n%s\n%s", a, b)
	}
	if _, err := DecodeMeta(a, "x"); !errors.Is(err, ErrNotARun) {
		t.Errorf("a receipt reads as a run: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(a, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"receipt_version": "1", "drsh_version": "v1", "reader": tools.DirectReader(), "mode": "saved", "checked_at": "2023-11-14T22:13:20Z"} {
		if got[key] != want {
			t.Errorf("%s = %v, want %v", key, got[key], want)
		}
	}
	// Nothing to check is an empty list, not null.
	empty, _ := verified(t, &Meta{Question: "q"}, o).JSON()
	if strings.Contains(string(empty), "null") {
		t.Errorf("empty receipt:\n%s", empty)
	}
}

func TestReceiptFailed(t *testing.T) {
	for _, tc := range []struct {
		counts ReceiptCounts
		fails  bool
	}{
		{ReceiptCounts{Quotes: CheckCounts{Verified: 1, Skipped: 2, NotComparable: 1}}, false},
		{ReceiptCounts{Quotes: CheckCounts{OffsetChanged: 1}}, false},
		{ReceiptCounts{Quotes: CheckCounts{Verified: 5, Mismatch: 1}}, true},
		{ReceiptCounts{Quotes: CheckCounts{Verified: 5}, Citations: CheckCounts{Unreachable: 1}}, true},
		{ReceiptCounts{Quotes: CheckCounts{Skipped: 3, NotComparable: 1}}, true},
		{ReceiptCounts{}, true},
	} {
		if err := (&Receipt{Counts: tc.counts}).Failed(); (err != nil) != tc.fails {
			t.Errorf("%+v: %v", tc.counts, err)
		}
	}
}

// The terminal lists what did not plainly verify, and lets no escape from a
// saved file through.
func TestVerifyText(t *testing.T) {
	m := teaRun("/a", "Black tea.", "")
	m.Passages[0].Quote = "Green\x1b[2J tea."
	got := VerifyText(m, verified(t, m, VerifyOptions{}), AuditOptions{})
	for _, want := range []string{"QUOTES (1)", "1 mismatch", "✗ mismatch (not in saved text) · http://tea.example/a", "CITED SOURCES (1)", "1 verified"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("has an escape: %q", got)
	}
	client, _ := liveSite(t, map[string]string{"/a": teaPage("About tea, and rather more of it.")})
	m = teaRun("/a", savedAs(t, teaPage("About tea.")), tools.DirectReader())
	got = VerifyText(m, verified(t, m, VerifyOptions{Live: true, direct: client}), AuditOptions{})
	if !strings.Contains(got, "~ offset changed · http://tea.example/a: from character ") || !strings.Contains(got, "the extracted text differs from the saved capture") {
		t.Errorf("live text:\n%s", got)
	}
}

// A receipt beside a run is the run's file, never a run of its own: listed,
// it would be a second run, and left by a delete it would outlive the first.
func TestReceiptBelongsToItsRun(t *testing.T) {
	dir := t.TempDir()
	run := filepath.Join(dir, "tea.json")
	m := teaRun("/a", teaQuote, "")
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(run, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := SaveReceipt(run, verified(t, m, VerifyOptions{}))
	if err != nil || file != filepath.Join(dir, "tea.verify.json") {
		t.Fatalf("saved %q, %v", file, err)
	}
	if after, _ := os.ReadFile(run); !bytes.Equal(after, raw) {
		t.Error("the run's .json changed")
	}
	runs, err := Sessions(dir, nil)
	if err != nil || len(runs) != 1 || runs[0].Path != run {
		t.Errorf("runs %+v, %v", runs, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	owned, err := ownedFiles(root, "tea.json")
	if err != nil || !strings.Contains(strings.Join(owned, " "), "tea.verify.json") {
		t.Errorf("a delete takes %v, %v", owned, err)
	}
	if taken, err := stemTaken(filepath.Join(dir, "tea")); err != nil || !taken {
		t.Errorf("stem taken: %v, %v", taken, err)
	}
}
