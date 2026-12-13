// Package kb is the knowledge base of saved research. It searches, offline,
// the pages and citations each run's .json kept, found again by a query
// and shown with the evidence and verdicts recorded beside them. It reads files and
// nothing else: no model, no search engine, no network. The sidecar's schema
// is ui's, and the CLI hands in the decoder (see Decoder), so this package
// stays below ui and never pulls in the pipeline.
package kb

import (
	"errors"
	"fmt"
	"time"
)

// Version is the JSON envelope's "kb" field. A change that renames or
// retypes a field is a new version: the Pi extension reads this output.
const Version = 1

// Error codes, a closed set: a caller branches on them.
const (
	CodeRootUnreadable    = "root_unreadable"
	CodeNotFound          = "not_found"
	CodeStaleCapture      = "stale_capture"
	CodeCaptureUnreadable = "capture_unreadable"
	CodeInvalidID         = "invalid_id"
	CodeAmbiguousID       = "ambiguous_id"
)

// Skip reasons, a closed set.
const (
	SkipUnreadable  = "unreadable"
	SkipInvalidJSON = "invalid_json"
	// SkipNotARun is a file that cannot be a run: not an object, or
	// without a question or a report (and not a known drsh helper file).
	SkipNotARun = "not_a_run"
	// SkipUnsupported is a run this drsh cannot read: another version's, or
	// with a field missing or of the wrong type.
	SkipUnsupported = "unsupported_run"
	SkipErroredRun  = "errored_run"
	SkipTooLarge    = "too_large"
)

// Error is a failure the caller is told about by code.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

func errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ErrIgnored is returned by a Decoder or HeadReader for a known drsh helper
// JSON file (such as a saved plan, clarifying questions/answers, or settings)
// so Search caches it without reporting a skip and Check passes over it
// silently.
var ErrIgnored = errors.New("ignored helper file")

// Reject is a decoder's answer for bytes that are not an eligible run, with
// the skip reason (SkipInvalidJSON, SkipNotARun, SkipUnsupported,
// SkipErroredRun).
type Reject struct {
	Reason string
	Err    error
}

func (r *Reject) Error() string { return r.Reason + ": " + r.Err.Error() }

// Rejected is a Reject for reason.
func Rejected(reason string, err error) error { return &Reject{Reason: reason, Err: err} }

// Decoder turns a sidecar's bytes into a Record, or rejects them. It is the
// CLI's, which knows ui.Meta; this package knows only what it searches.
// Search calls it from several goroutines at once.
type Decoder func(data []byte) (Record, error)

// Record is what the knowledge base reads of one saved run.
type Record struct {
	Question string
	Title    string
	// RunDate is when the run finished; zero when the record has none.
	RunDate time.Time
	Instant bool
	// FactChecked is false for an instant run and one whose fact-check
	// never ran: its verdicts are absent, not negative.
	FactChecked bool
	Citations   []Citation
	// Pages are the saved texts keyed by the citation's exact URL.
	Pages map[string]string
	// HasPassages is false for a record written before passages were
	// exported: its quotes cannot be tied to a source.
	HasPassages bool
	Passages    []Passage
	Verdicts    []Verdict
	Claims      []Claim
	// Origin, when set, names the evidence the run shares with others: of
	// the runs on disk with one Origin, a search and a check count one.
	Origin string
}

// Citation is one source of a run.
type Citation struct {
	URL    string
	Title  string
	Query  string
	Status string
	// Cited is nil for a record that did not say whether the report cites
	// the source.
	Cited *bool
	// Reader names what produced the saved text, "" when the record does
	// not say (every run from before it was kept, and snippets).
	Reader string
}

// Passage is one fact-check quote, tied to its page and verdict.
type Passage struct {
	Verdict int
	Page    string
	Quote   string
	Located bool
}

// Verdict is the checker's judgement of one claim.
type Verdict struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// Claim is one analysis claim with the status the run governed it to.
type Claim struct {
	ID     string `json:"id"`
	Text   string `json:"claim"`
	Status string `json:"status"`
}

// Base is the saved runs under Root.
type Base struct {
	Root   string
	Decode Decoder
	// Head reads what Check needs of a file; only Check uses it.
	Head HeadReader
}

// RunInfo is the run a capture comes from.
type RunInfo struct {
	Path        string     `json:"path"`
	Question    string     `json:"question"`
	Title       *string    `json:"title"`
	RunDate     *time.Time `json:"run_date"`
	Instant     bool       `json:"instant"`
	FactChecked bool       `json:"fact_checked"`
}

func runInfo(path string, r *Record) RunInfo {
	info := RunInfo{Path: path, Question: r.Question, Instant: r.Instant, FactChecked: r.FactChecked}
	// A copy, not &r.Title: a pointer into the record kept its pages, the
	// whole run's text, alive for as long as the search held the hit.
	info.Title = optional(r.Title)
	if !r.RunDate.IsZero() {
		d := r.RunDate
		info.RunDate = &d
	}
	return info
}

// Text kinds: what a capture's saved text is. A degraded source's text is
// the search engine's snippet, kept when the page could not be read.
const (
	TextPage    = "page_text"
	TextSnippet = "search_snippet"
	TextUnknown = "unknown"
)

// textKind is the kind of c's saved text, "" when there is none. The status
// decides it because the Driver's mergeFindings upgrades a page's content
// and status together: the text and the status are the same finding's.
func textKind(status string, saved bool) string {
	if !saved {
		return ""
	}
	switch status {
	case "ok":
		return TextPage
	case "degraded":
		return TextSnippet
	}
	return TextUnknown
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
