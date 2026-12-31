package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// ReceiptSuffix ends the name of a run's saved verification receipt.
const ReceiptSuffix = ".verify.json"

// receiptVersion numbers the receipt's format.
const receiptVersion = "1"

// verifyReads is how many pages a live check reads at once.
const verifyReads = 4

// What a check can come to, a closed set: callers branch on them.
const (
	CheckVerified      = "verified"
	CheckOffsetChanged = "offset_changed"
	CheckMismatch      = "mismatch"
	CheckUnreachable   = "unreachable"
	CheckNotComparable = "not_comparable"
	CheckSkipped       = "skipped"
)

// Why a check came to its status, beside the Reason constants a revisit
// shares. On a verified quote the reason is why its position was not
// compared.
const (
	ReasonNotLocated  = "not_located_in_run"
	ReasonNotSource   = "not_a_run_source"
	ReasonNotInSaved  = "not_in_saved_text"
	ReasonNotOnPage   = "not_on_live_page"
	ReasonLiveTextCut = "live_text_cut"
	ReasonNoLiveText  = "no_live_text"
	ReasonPosition    = "position_unknown"
)

// Receipt is what drsh verify found, the same whether printed or saved. Two
// checks of the same texts differ only in CheckedAt. It names no question:
// a file with one would read as a run's.
type Receipt struct {
	ReceiptVersion string    `json:"receipt_version"`
	CheckedAt      time.Time `json:"checked_at"`
	DrshVersion    string    `json:"drsh_version"`
	// Reader is the built-in page reader's name at this drsh's version.
	Reader string `json:"reader"`
	// Mode is "saved" for a check against the run's own texts alone, "live"
	// when the pages were read again.
	Mode      string          `json:"mode"`
	Run       ReceiptRun      `json:"run"`
	Counts    ReceiptCounts   `json:"counts"`
	Quotes    []QuoteCheck    `json:"quotes"`
	Citations []CitationCheck `json:"citations"`
}

// ReceiptRun is the run checked. The digest is of its .json as read, so a
// receipt says which file it vouches for.
type ReceiptRun struct {
	File      string    `json:"file"`
	SHA256    string    `json:"sha256"`
	Timestamp time.Time `json:"timestamp"`
}

// ReceiptCounts counts the quotes and the citations by status.
type ReceiptCounts struct {
	Quotes    CheckCounts `json:"quotes"`
	Citations CheckCounts `json:"citations"`
}

// CheckCounts is how many checks came to each status.
type CheckCounts struct {
	Verified      int `json:"verified"`
	OffsetChanged int `json:"offset_changed"`
	Mismatch      int `json:"mismatch"`
	Unreachable   int `json:"unreachable"`
	NotComparable int `json:"not_comparable"`
	Skipped       int `json:"skipped"`
}

// CheckResult is a check's status and why, and for a page read again how
// that read went.
type CheckResult struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Code is the reader's signal for a page not read (a 404, a challenge).
	Code string `json:"code,omitempty"`
	// ReadURL is where a redirect moved the page to.
	ReadURL     string `json:"read_url,omitempty"`
	Reader      string `json:"reader,omitempty"`
	SavedReader string `json:"saved_reader,omitempty"`
}

// QuoteCheck is one of the fact-check's quotes, in the .json's order.
type QuoteCheck struct {
	// Verdict indexes the run's fact_check.verdicts; Claim is its claim.
	Verdict int    `json:"verdict"`
	Claim   string `json:"claim,omitempty"`
	Page    string `json:"page,omitempty"`
	Quote   string `json:"quote"`
	CheckResult
	// SavedOffset and LiveOffset are the characters before the quote in the
	// page's visible text (visibleText), absent when not known.
	SavedOffset *int `json:"saved_offset,omitempty"`
	LiveOffset  *int `json:"live_offset,omitempty"`
}

// CitationCheck is one page the report links to: verified says that the
// run saved its text, or in a live check that the page can still be read.
// A link to a page that is none of the run's sources is skipped.
type CitationCheck struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	CheckResult
	// Text compares the page's text now with the saved one, as a revisit
	// does (TextSame…); absent for a page not read again.
	Text       string `json:"text,omitempty"`
	TextReason string `json:"text_reason,omitempty"`
}

// VerifyOptions are how a run is checked. Live reads the pages again.
type VerifyOptions struct {
	Live    bool
	Version string
	Now     time.Time
	// Reading, if set, is told how many pages a live check is about to read.
	Reading func(pages int)
	// RespectRobots has a live check keep to each site's robots.txt.
	RespectRobots bool
	// direct stands in for the built-in reader in tests.
	direct *tools.DirectClient
}

// VerifyRun checks the quotes and citations of the run m, whose .json at
// path holds data. It asks no model, and without Live reaches no network.
func VerifyRun(ctx context.Context, path string, data []byte, m *Meta, o VerifyOptions) (*Receipt, error) {
	sum := sha256.Sum256(data)
	r := &Receipt{ReceiptVersion: receiptVersion, CheckedAt: o.Now.UTC().Truncate(time.Second), DrshVersion: o.Version,
		Reader: tools.DirectReader(), Mode: "saved",
		Run: ReceiptRun{File: filepath.Base(path), SHA256: hex.EncodeToString(sum[:]), Timestamp: m.Timestamp}}
	v := newVerifier(m)
	r.Quotes, r.Citations = v.savedQuotes(), v.savedCitations()
	if o.Live {
		r.Mode = "live"
		if err := v.readPages(ctx, r, o); err != nil {
			return nil, err
		}
		for i := range r.Quotes {
			v.liveQuote(&r.Quotes[i])
		}
		for i := range r.Citations {
			v.liveCitation(&r.Citations[i])
		}
	}
	for _, q := range r.Quotes {
		r.Counts.Quotes.add(q.Status)
	}
	for _, c := range r.Citations {
		r.Counts.Citations.add(c.Status)
	}
	return r, nil
}

func (c *CheckCounts) add(status string) {
	switch status {
	case CheckVerified:
		c.Verified++
	case CheckOffsetChanged:
		c.OffsetChanged++
	case CheckMismatch:
		c.Mismatch++
	case CheckUnreachable:
		c.Unreachable++
	case CheckNotComparable:
		c.NotComparable++
	default:
		c.Skipped++
	}
}

// Failed is why the run does not pass a strict check, nil when it does. A
// run where nothing was found does not pass: a script would read its exit
// as the quotes having held.
func (r *Receipt) Failed() error {
	q, c := r.Counts.Quotes, r.Counts.Citations
	if bad, gone := q.Mismatch+c.Mismatch, q.Unreachable+c.Unreachable; bad+gone > 0 {
		return fmt.Errorf("verification failed: %d mismatch, %d unreachable", bad, gone)
	}
	if q.Verified+q.OffsetChanged+c.Verified == 0 {
		return errors.New("verification failed: nothing in this run could be verified")
	}
	return nil
}

// JSON is the receipt as printed and saved.
func (r *Receipt) JSON() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(r)
	return b.Bytes(), err
}

// SaveReceipt writes r beside the run at path, over an earlier receipt, and
// returns the file's path.
func SaveReceipt(path string, r *Receipt) (string, error) {
	data, err := r.JSON()
	if err != nil {
		return "", err
	}
	file := strings.TrimSuffix(path, ".json") + ReceiptSuffix
	return file, writeAtomic(file, data)
}

// verifier holds a run's saved texts and the pages read again.
type verifier struct {
	m *Meta
	// saved are the texts the quotes name, each normalised once.
	saved map[string]*pageText
	cites map[string]MetaCitation
	live  map[string]*livePage
}

// livePage is a page as read now, or the signal that says why it was not.
type livePage struct {
	url, reader string
	content     string
	text        *pageText
	cut         bool
	sig         tools.SourceSignal
}

func newVerifier(m *Meta) *verifier {
	v := &verifier{m: m, saved: map[string]*pageText{}, cites: map[string]MetaCitation{}, live: map[string]*livePage{}}
	for _, c := range m.Citations {
		v.cites[c.URL] = c
	}
	return v
}

// savedText is page's text in the run, nil when it holds none.
func (v *verifier) savedText(page string) *pageText {
	if page == "" || strings.TrimSpace(v.m.Pages[page]) == "" {
		return nil
	}
	if v.saved[page] == nil {
		v.saved[page] = newPageText(v.m.Pages[page])
	}
	return v.saved[page]
}

// savedQuotes checks each quote against the text the run saved, by the rule
// that located it (locate). A quote the run never found is no news, so only
// one it did find can be a mismatch.
func (v *verifier) savedQuotes() []QuoteCheck {
	out := make([]QuoteCheck, 0, len(v.m.Passages))
	for _, p := range v.m.Passages {
		q := QuoteCheck{Verdict: p.Verdict, Page: p.Page, Quote: p.Quote}
		if fc := v.m.FactCheck; fc != nil && p.Verdict >= 0 && p.Verdict < len(fc.Verdicts) {
			q.Claim = fc.Verdicts[p.Verdict].ID
		}
		text := v.savedText(p.Page)
		switch {
		case text != nil && text.locate(p.Quote):
			q.Status, q.SavedOffset = CheckVerified, text.offsetOf(p.Quote)
		case !p.Located:
			q.Status, q.Reason = CheckSkipped, ReasonNotLocated
		case text == nil:
			q.Status, q.Reason = CheckSkipped, ReasonNoSavedText
		default:
			q.Status, q.Reason = CheckMismatch, ReasonNotInSaved
		}
		out = append(out, q)
	}
	return out
}

// offsetOf is how many characters of the page's visible text come before
// the first place it holds quote, nil when it holds it only in another form
// (a word broken across lines, the page as written).
func (p *pageText) offsetOf(quote string) *int {
	form := p.visibleForm()
	at := form.wholeAt(visibleText(strings.TrimSpace(plainChars(quote))))
	if at < 0 {
		return nil
	}
	n := utf8.RuneCountInString(form.text[:at])
	return &n
}

// savedCitations is each source the report links to, by the report's own
// links rather than the .json's cited flags, then the links to no source.
func (v *verifier) savedCitations() []CitationCheck {
	cits := append([]MetaCitation(nil), v.m.Citations...)
	markCited(cits, v.m.Report)
	out := []CitationCheck{}
	for _, c := range cits {
		if !c.Cited {
			continue
		}
		k := CitationCheck{URL: c.URL, Title: c.Title}
		switch {
		case v.savedText(c.URL) == nil:
			k.Status, k.Reason = CheckSkipped, ReasonNoSavedText
		case c.Status == "degraded":
			k.Status, k.Reason = CheckVerified, ReasonSavedSnippet
		default:
			k.Status = CheckVerified
		}
		out = append(out, k)
	}
	return append(out, v.strayLinks()...)
}

// strayLinks is each web page the report links to that is none of the run's
// sources, once, in the report's order. The run holds nothing to back it, so
// it is said, and never read: it is no source to check.
func (v *verifier) strayLinks() []CitationCheck {
	known := map[string]bool{}
	for _, c := range v.m.Citations {
		known[tools.CanonicalURL(c.URL)] = true
	}
	var out []CitationCheck
	for _, link := range linkTargets(v.m.Report) {
		key := tools.CanonicalURL(link)
		if s := schemeOf(link); s != "http" && s != "https" || key == "" || known[key] {
			continue
		}
		known[key] = true
		out = append(out, CitationCheck{URL: link, CheckResult: CheckResult{Status: CheckSkipped, Reason: ReasonNotSource}})
	}
	return out
}

// wantsLive reports a quote a live read can say more of: any that names a
// page, but one already found missing from the text that once held it.
func wantsLive(q QuoteCheck) bool { return q.Page != "" && q.Status != CheckMismatch }

// readPages reads each page the checks name once, a few at a time, with the
// built-in reader alone: it refuses private addresses at every connection,
// and holds each redirect to the run's own domain list.
func (v *verifier) readPages(ctx context.Context, r *Receipt, o VerifyOptions) error {
	var urls []string
	want := func(url string) {
		if _, seen := v.live[url]; !seen {
			v.live[url] = nil
			urls = append(urls, url)
		}
	}
	for _, q := range r.Quotes {
		if wantsLive(q) {
			want(q.Page)
		}
	}
	for _, c := range r.Citations {
		if c.Reason != ReasonNotSource {
			want(c.URL)
		}
	}
	if o.Reading != nil && len(urls) > 0 {
		o.Reading(len(urls))
	}
	reader := &tools.SearchTools{Domains: v.m.Domains, Direct: o.direct}
	if o.RespectRobots && reader.Direct == nil {
		reader.Direct = tools.NewDirectReader()
		reader.Direct.RespectRobots = true
	}
	pages := make([]*livePage, len(urls))
	sem := make(chan struct{}, verifyReads)
	var wg sync.WaitGroup
	for i, url := range urls {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			if ctx.Err() == nil {
				pages[i] = readLive(ctx, reader, url)
			}
		})
	}
	wg.Wait()
	for i, url := range urls {
		v.live[url] = pages[i]
	}
	// A stopped check vouches for nothing.
	return ctx.Err()
}

func readLive(ctx context.Context, reader *tools.SearchTools, url string) *livePage {
	f, sig := reader.Revisit(ctx, url)
	p := &livePage{sig: sig}
	if f == nil {
		return p
	}
	p.reader, p.cut, p.content = f.Reader, tools.AtReadCap(f.Content), asSaved(f.Content)
	p.text = newPageText(p.content)
	if tools.CanonicalURL(f.URL) != tools.CanonicalURL(url) {
		p.url = f.URL
	}
	return p
}

// unread sets c from a page that was not read and says whether it was not.
// A page the reader may not fetch was never asked, and one that answered
// with nothing the reader can read may still show the passage in a browser:
// neither says the page is gone.
func (p *livePage) unread(c *CheckResult) bool {
	if p.text != nil {
		c.ReadURL, c.Reader = p.url, p.reader
		return false
	}
	c.Reason, c.Code = "", p.sig.Code
	switch p.sig.Code {
	case tools.CodeOffScope, tools.CodeTargetRejected:
		c.Status, c.Reason, c.Code = CheckSkipped, p.sig.Code, ""
	case "empty":
		c.Status, c.Reason = CheckNotComparable, ReasonNoLiveText
	default:
		c.Status = CheckUnreachable
	}
	return true
}

// incomparable is why page's saved text and the one read now cannot be
// compared by position, or by a passage's absence; "" when they can.
func (v *verifier) incomparable(page string, now *livePage) string {
	cite := v.cites[page]
	switch {
	case v.savedText(page) == nil:
		return ReasonNoSavedText
	case cite.Status == "degraded":
		return ReasonSavedSnippet
	}
	if why := readersReason(cite.Reader, now.reader); why != "" {
		return why
	}
	if now.cut {
		return ReasonLiveTextCut
	}
	return ""
}

// liveQuote checks q against its page as read now. Words found are found
// whoever read them; words missing count only where the two texts compare.
func (v *verifier) liveQuote(q *QuoteCheck) {
	if !wantsLive(*q) {
		return
	}
	p := v.live[q.Page]
	q.SavedReader = readerName(v.cites[q.Page].Reader)
	if q.Reason == ReasonNotLocated {
		liveUnlocated(q, p)
		return
	}
	if p.unread(&q.CheckResult) {
		return
	}
	why := v.incomparable(q.Page, p)
	if !p.text.locate(q.Quote) {
		q.Status, q.Reason = CheckMismatch, ReasonNotOnPage
		if why != "" {
			q.Status, q.Reason = CheckNotComparable, why
		}
		return
	}
	q.Status, q.Reason, q.LiveOffset = CheckVerified, why, p.text.offsetOf(q.Quote)
	switch {
	case why != "":
	case q.SavedOffset == nil || q.LiveOffset == nil:
		if v.m.Pages[q.Page] != p.content {
			q.Reason = ReasonPosition
		}
	case *q.SavedOffset != *q.LiveOffset:
		q.Status = CheckOffsetChanged
	}
}

// liveUnlocated checks a quote the run never found against its page as read
// now. Found, it has no saved position to compare. Still not found, or its
// page not read, it stays skipped: nothing that once held has failed.
func liveUnlocated(q *QuoteCheck, p *livePage) {
	var read CheckResult
	unread := p.unread(&read)
	q.Code, q.ReadURL, q.Reader = read.Code, read.ReadURL, read.Reader
	if !unread && p.text.locate(q.Quote) {
		q.Status, q.LiveOffset = CheckVerified, p.text.offsetOf(q.Quote)
	}
}

func (v *verifier) liveCitation(c *CitationCheck) {
	if c.Reason == ReasonNotSource {
		return
	}
	p := v.live[c.URL]
	c.SavedReader = readerName(v.cites[c.URL].Reader)
	if p.unread(&c.CheckResult) {
		return
	}
	c.Status, c.Reason = CheckVerified, ""
	// Two texts cut at the cap still compare up to it, as a revisit's do.
	if why := v.incomparable(c.URL, p); why != "" && why != ReasonLiveTextCut {
		c.Text, c.TextReason = TextNotComparable, why
		return
	}
	c.Text = TextDiffers
	if v.m.Pages[c.URL] == p.content {
		c.Text = TextSame
	}
}
