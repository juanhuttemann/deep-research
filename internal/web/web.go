// Package web serves one local page that launches a run, streams its events
// and shows what the fact-check decided. It knows nothing of the pipeline:
// the run is a function the cli injects, and the events are the raw --jsonl
// lines that run writes, passed through unparsed. If the page needs
// something, the event stream or the .json sidecar is missing it.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

//go:embed index.html
var page []byte

// Request is what the page launches: the question and the settings a
// --jsonl run takes, with --plan-only to make the plan the page then edits,
// or the edited plan itself (--plan). The plan passes through as the page
// wrote it; the run checks it.
type Request struct {
	// Launch names this launch, for a cancel to say which it means; the
	// server makes one up when the client sends none.
	Launch   string `json:"launch,omitempty"`
	Question string `json:"question,omitempty"`
	// Settings are the page's choices by setting key, drawn from the list
	// /api/info serves; the cli turns each into its flag.
	Settings map[string]string `json:"settings,omitempty"`
	PlanOnly bool              `json:"plan_only,omitempty"`
	// ClarifyOnly asks the clarifying questions and stops (--clarify-only);
	// Answers are the page's answers to them (--answers), passed through as
	// written, so that answers to nothing still say the questions were
	// asked.
	ClarifyOnly bool            `json:"clarify_only,omitempty"`
	Answers     json.RawMessage `json:"answers,omitempty"`
	Plan        json.RawMessage `json:"plan,omitempty"`
	// Refine is a change to make to Plan, in words (--refine), with
	// PlanOnly: the run ends with the changed plan.
	Refine string `json:"refine,omitempty"`
	// Reviewed is the start time of the run whose plan was under review when
	// this was launched from it (the plan, a change to it, new answers), or
	// of the clarify step whose questions had the model checked for images:
	// the launch takes what that review or check has spent from the server.
	Reviewed string `json:"reviewed,omitempty"`
	// Resume names an interrupted run's checkpoint in the reports
	// directory (--resume).
	Resume string `json:"resume,omitempty"`
	// Domains confines the run to these sites (--domains). The run checks
	// them; a bad one ends it with the reason in its done event.
	Domains []string `json:"domains,omitempty"`
	// Revisit names saved captures to read again live (--revisit). Carried on
	// the start event through clarify_only so the page's plan_only launch
	// passes them to the planner.
	Revisit []string `json:"revisit,omitempty"`
	// Reshape names a finished run in the reports directory whose report is
	// written again in the shape Settings give (drsh reshape).
	Reshape string `json:"reshape,omitempty"`
	Caps
}

// Caps are the spending caps typed on the page (--max-tokens,
// --max-cost-usd), 0 for one left empty, which keeps the cap in force. A
// plan does not carry them, so every step of a launch sends them again, and
// its start event gives them to the next step.
type Caps struct {
	MaxTokens  int64   `json:"max_tokens,omitempty"`
	MaxCostUSD float64 `json:"max_cost_usd,omitempty"`
}

// check refuses a cap no run can take.
func (c Caps) check() error {
	if c.MaxTokens < 0 {
		return fmt.Errorf("max_tokens %d: want 0 or more", c.MaxTokens)
	}
	if c.MaxCostUSD < 0 {
		return fmt.Errorf("max_cost_usd %g: want 0 or more", c.MaxCostUSD)
	}
	return nil
}

// checkpointSuffix ends the file an interrupted run left in the reports
// directory, the one Resume names.
const checkpointSuffix = ".partial.json"

// receiptSuffix ends the name of a drsh verify receipt, which is no run.
const receiptSuffix = ".verify.json"

// isCheckpoint reports whether name is a checkpoint directly in the reports
// directory: a bare file name, so a request cannot name a path elsewhere.
func isCheckpoint(name string) bool {
	return strings.HasSuffix(name, checkpointSuffix) && path.Base(name) == name && !strings.ContainsAny(name, `/\`)
}

// isRunName reports whether name is a finished run's .json in the reports
// directory: in the run's own folder, "<stem>/<stem>.json", as ui saves one,
// or a bare file name, as runs were once saved; never a checkpoint or a
// trace, which hold no report. One validated level, never a path.
func isRunName(name string) bool {
	if dir, file, nested := strings.Cut(name, "/"); nested {
		if !isRunFolder(dir) || file != dir+".json" {
			return false
		}
		name = file
	}
	return strings.HasSuffix(name, ".json") && path.Base(name) == name && !strings.ContainsAny(name, `/\`) &&
		!isCheckpoint(name) && !strings.HasSuffix(name, ".trace.json") && !strings.HasSuffix(name, receiptSuffix)
}

// isRunFolder reports whether dir can be a run's folder in the reports
// directory: one plain name, not a replay's directory, a watched run's
// prefix or a hidden one.
func isRunFolder(dir string) bool {
	return dir != "" && dir != "." && dir != ".." && path.Base(dir) == dir && !strings.ContainsAny(dir, `/\`) &&
		dir != replayDir && dir+"/" != watchPrefix && !strings.HasPrefix(dir, ".")
}

// runInFolder is the name of the run saved in the reports directory's
// folder e, "<dir>/<dir>.json", or "" when it holds none. A link is not
// taken for a run's folder or for the run in it: the application never
// writes one there.
func runInFolder(fsys fs.FS, e fs.DirEntry) string {
	if !e.IsDir() || !isRunFolder(e.Name()) {
		return ""
	}
	name := e.Name() + "/" + e.Name() + ".json"
	if fi, err := fs.Lstat(fsys, name); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return name
}

// RunFunc runs one request and writes its JSONL events to w, ending with the
// done line on every outcome.
type RunFunc func(ctx context.Context, r Request, w io.Writer)

// Turn is one question about a run and the answer it got, as the page shows
// the conversation.
type Turn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Edit is what the turn did to the report, in the application's words.
	Edit string `json:"edit,omitempty"`
}

// AskFunc answers question about the run whose .json is named run in the
// reports directory, after the conversation so far. It returns Markdown,
// and what the question did to the report (the edit proposed or saved, any
// JSON value), nil when it left the report alone.
//
// shown names the edit pending in the page's conversation, the last
// outcome's "proposal", empty for none: the run's other conversations, in
// other tabs, may have proposed since, and only this one's may be saved.
//
// before is what the page's conversation saw done to the report that is on
// none of its turns yet, or was not said to be in the run's saved
// conversation. waiting are the IDs of those the saved one still does not
// have, with that of what this question did.
type AskFunc func(ctx context.Context, run string, turns []Turn, before []Before, shown, question string) (answer string, edit any, waiting []string, err error)

// Before is an edit of the report, proposed, applied, discarded or undone,
// that waits for a turn to be noted on.
type Before struct {
	// ID is the outcome's "noteId", by which the saved conversation is
	// searched for it: whether that has it is never the page's to say.
	ID   string `json:"id,omitempty"`
	Edit string `json:"edit"`
	// Told is set when a turn of the page's conversation has it.
	Told bool `json:"told,omitempty"`
	// Later is set when the page has older ones it did not send, which are to
	// be saved first: this one is only for the model to be told.
	Later bool `json:"later,omitempty"`
}

// EditFunc does what the page's Apply, Discard or Undo asks of the run's
// report edit, action "save", "discard" or "undo", and returns its outcome
// as AskFunc does. before and waiting are AskFunc's too.
//
// proposal names the edit the button was shown with, the outcome's
// "proposal"; a save or discard of any other is refused.
//
// ctx carries the reports directory (ServedRoot), as an AskFunc's does.
type EditFunc func(ctx context.Context, run string, before []Before, action, proposal string) (edit any, waiting []string, err error)

// ChatFunc is the conversation saved with the run, oldest question first,
// from every place it was asked in, and that run by RunIDFunc. root is as for
// ActiveFunc.
type ChatFunc func(root *os.Root, run string) (turns []Turn, id string, err error)

// LastAskedFunc is when the run was last asked about, zero for never. root
// is as for ActiveFunc.
type LastAskedFunc func(root *os.Root, run string) time.Time

// ActiveFunc is the report in effect for the run, an edit of it once one is
// saved: its Markdown, and what the page shows of the revision (its number
// and downloads), any JSON value. id is the run by RunIDFunc. root is the server's open reports directory
// when backed by a directory (nil in in-memory tests).
type ActiveFunc func(root *os.Root, run string) (md string, info any, id string, err error)

// DeleteFunc deletes the finished run named run in root, the server's open
// reports directory, with every file that is its alone. loaded is the run the page shows, by
// RunIDFunc, and written the modification time its .json was listed with,
// each zero when the page did not say: another run saved under the name since
// is refused. A StatusError says how to answer a refusal.
type DeleteFunc func(root *os.Root, run, loaded string, written time.Time) error

type checkpointLockKey struct{}

// CheckpointLock returns the pre-acquired checkpoint lock attached to ctx by
// Server.begin for a resumed run, or nil.
func CheckpointLock(ctx context.Context) any {
	if ctx == nil {
		return nil
	}
	return ctx.Value(checkpointLockKey{})
}

type servedRootKey struct{}

// ServedRoot is the open reports directory attached to ctx for a launch
// that is not a resume (Server.claim), a question or an edit, which save
// there, or nil: the
// directory's path can come to name another one while the call is under way.
func ServedRoot(ctx context.Context) *os.Root {
	if ctx == nil {
		return nil
	}
	root, _ := ctx.Value(servedRootKey{}).(*os.Root)
	return root
}

// RunIDFunc names the run whose .json data is, in a few bytes, "" when it is
// none: another run can be written over one, and has its file's name.
type RunIDFunc func(data []byte) string

type loadedRunKey struct{}

// Loaded is the run, by RunIDFunc, shown by the page that asks a question or
// for an edit, as attached to the ctx of an AskFunc or EditFunc, or "" when
// the page did not say.
func Loaded(ctx context.Context) string {
	id, _ := ctx.Value(loadedRunKey{}).(string)
	return id
}

// Hooks are the functions the cli gives the server beside the run. A nil
// one refuses what it would serve.
type Hooks struct {
	Ask       AskFunc
	Chat      ChatFunc
	LastAsked LastAskedFunc
	// RunFilters are the depth tiers and confidence levels runs filter by.
	RunFilters RunFilters
	RunID      RunIDFunc
	Info       InfoFunc
	Plan       PlanFunc
	Vision     func(context.Context) error
	Edit       EditFunc
	Active     ActiveFunc
	Delete     DeleteFunc
	KBSearch   KBSearchFunc
	KBShow     KBShowFunc
	KBCheck    KBCheckFunc
	KBCapture  KBCaptureFunc
	Revisit    RevisitFunc
	Models     ModelsFunc
	SetModel   SetModelFunc
	// Pin returns a run's context with the configuration it will use in it.
	// It is called before the run is announced, and may take its time: from
	// then on the page says that a change is for the next run. A run cancelled
	// meanwhile is dropped without waiting for it.
	Pin func(ctx context.Context) context.Context
	// Locked reports whether a checkpoint in root is owned by an active run
	// (in this process or another).
	Locked func(root *os.Root, name string) bool
	// Lock takes the checkpoint's OS lock in root without blocking, returning
	// an opaque lock handle (carried into RunFunc's context on resume), an
	// idempotent release function (removeLock=true unlinks the companion lock
	// file under the OS lock on Unix before releasing), and busy when another
	// active run holds it.
	Lock func(root *os.Root, name string) (held any, release func(removeLock bool), busy bool, err error)
	// LiveDir is the live spool (package live) whose runs the page can
	// watch, "" when live_runs is off.
	LiveDir string
	// Open shows a page of this server in the user's browser, for
	// POST /api/open, and reports whether there was one to open.
	Open func(url string) (bool, error)
}

// KBFilter narrows a knowledge base search as `drsh kb search`'s flags do.
type KBFilter struct {
	// Domains are the sites as asked for, not yet parsed; nil when the
	// request names none, not nil but blank when it gives an empty list.
	Domains  []string
	Cited    bool
	FullText bool
	// Since and Until bound the date of the source's run, both included; zero
	// is none.
	Since, Until time.Time
	// Latest keeps the search to the newest finished run.
	Latest bool
}

// KBSearchFunc searches the saved captures in the reports directory that pass
// filter. An empty query, which only filter.Latest allows, lists the run's.
type KBSearchFunc func(ctx context.Context, query string, limit int, filter KBFilter) (any, error)

// KBShowFunc resolves one saved capture by full or short ID.
type KBShowFunc func(ctx context.Context, id string) (any, error)

// KBCheckFunc lists exact and related earlier runs for a question.
type KBCheckFunc func(ctx context.Context, question string, limit int) (any, error)

// KBCaptureFunc names the saved capture of the source url in the finished run
// whose .json is run, a path in the reports directory.
type KBCaptureFunc func(ctx context.Context, run, url string) (any, error)

// RevisitFunc looks up the saved captures a launch is to read again
// (Request.Revisit). Its error, which refuses the launch, names the pages that
// cannot be, in words for the start screen.
type RevisitFunc func(ctx context.Context, ids []string) error

// StatusError attaches an HTTP status code to a hook error so handlers can
// map domain errors without web importing kb.
type StatusError struct {
	Code int
	Err  error
}

func (e *StatusError) Error() string { return e.Err.Error() }
func (e *StatusError) Unwrap() error { return e.Err }

// InfoFunc says what a run launched from the page uses: model, provider,
// search engine and page source. Any JSON-encodable value; nil serves an
// empty object.
type InfoFunc func() (any, error)

// ModelsFunc lists the models the page may switch to. Any JSON-encodable
// value.
type ModelsFunc func() (any, error)

// SetModelFunc saves the listed model id names for the runs launched from
// now on, and returns the list after it. A run already going keeps its own.
type SetModelFunc func(id string) (any, error)

// PlanFunc re-derives a plan the page's review edited, and applies the
// review setting key to value when key is set: the budget and what a
// setting changes are worked out where the terminal brief works them out,
// not again in the page. Any JSON-encodable value, or a PlanSpent. An error
// with a value too is a check that failed after spending (the image check's
// probe): the page is answered 422 with {"error", "plan"}, and keeps that
// plan's cost. An image check's refusal is an ImageCheckError, spent or not.
// caps are the page's for the run the plan was made for, which the check
// runs under.
type PlanFunc func(ctx context.Context, plan json.RawMessage, key, value string, caps Caps) (any, error)

// PlanSpent is a PlanFunc's answer when its check made model calls (the
// image check's probe): Plan is answered as any value is, and Cost, the
// plan's cost after the check, goes into the stream after the run that made
// the plan as a review_cost event. Every tab showing that plan, and every
// reload of it, takes the cost from there: kept by the tab that asked, it
// was lost to a reload or another tab, whose check of the model then found
// the vision cached and spent nothing to bring it back.
type PlanSpent struct {
	Plan any
	Cost any
}

// ImageCheckError is a PlanFunc's refusal by the image check. Any setting's
// edit makes that check while images are on, and one that spent nothing is
// answered as every other refusal is: the page is told which it was
// (imageCheckHeader), to remove the error once a check passes or images go
// off, and no other message.
type ImageCheckError struct{ Err error }

func (e ImageCheckError) Error() string { return e.Err.Error() }
func (e ImageCheckError) Unwrap() error { return e.Err }

const imageCheckHeader = "X-Drsh-Image-Check"

// maxLines bounds the replay buffer by line count, not bytes. Events are
// short (a status line, a URL); the longest is the plan event, a few KB, so
// the count bounds the memory too.
const maxLines = 10000

// Server holds one run at a time and the lines it has written so far.
//
// One run, not a run per id: a personal CLI writes every run to the same
// reports directory, and two at once would only race for it.
type Server struct {
	run        RunFunc
	reports    fs.FS
	root       *os.Root
	reportsDir string
	// Ask answers questions about a finished run; nil refuses them.
	Ask AskFunc
	// Chat is a run's saved conversation; nil refuses it.
	Chat ChatFunc
	// LastAsked dates a run in the list; nil leaves it its file's time.
	LastAsked LastAskedFunc
	// RunFilters are the values GET /api/runs filters by; one it does not
	// name is refused.
	RunFilters RunFilters
	// RunID goes with each .json served; nil leaves it out.
	RunID RunIDFunc
	// Info describes the configured setup; nil serves an empty object.
	Info InfoFunc
	// Plan re-derives an edited plan; nil refuses.
	Plan PlanFunc
	// Vision checks vision capability when enabling images; nil allows.
	Vision func(context.Context) error
	// Edit applies the page's edit buttons; nil refuses them.
	Edit EditFunc
	// Active is the report in effect; nil serves the run's own.
	Active ActiveFunc
	// Delete deletes a finished run; nil refuses.
	Delete DeleteFunc
	// KBSearch, KBShow, KBCheck and KBCapture back /api/kb/*; nil refuses each.
	KBSearch  KBSearchFunc
	KBShow    KBShowFunc
	KBCheck   KBCheckFunc
	KBCapture KBCaptureFunc
	// Revisit checks a launch's pages to revisit; nil leaves them to the run.
	Revisit RevisitFunc
	// Models and SetModel back the model menu; nil refuses each.
	Models   ModelsFunc
	SetModel SetModelFunc
	// Pin is Hooks.Pin; nil leaves the context as it is.
	Pin func(ctx context.Context) context.Context
	// Locked probes whether a checkpoint in root is owned by an active run.
	Locked func(root *os.Root, name string) bool
	// Lock acquires a checkpoint's OS lock in root for resume or discard.
	Lock func(root *os.Root, name string) (held any, release func(removeLock bool), busy bool, err error)
	// Open is Hooks.Open; nil opens nothing.
	Open func(url string) (bool, error)
	// remove deletes a file in the reports directory: a discarded
	// checkpoint. Nil refuses every discard.
	remove func(name string) error
	ctx    context.Context
	max    int
	// liveDir is Hooks.LiveDir; subs are the read-only servers on watched
	// runs' reports folders (liveServer), under subMu.
	liveDir string
	subMu   sync.Mutex
	subs    map[string]*Server

	mu     sync.Mutex
	cancel context.CancelFunc // nil when no run is active
	// preparing is whether the active run waits for Pin, not yet announced.
	preparing bool
	launchID  string // the active run's Request.Launch
	// watching is the spool id of the run in the slot when it is one serve
	// watches rather than runs (watch.go), and seen every id watched or left
	// since serve started, which it never attaches to again by itself.
	watching string
	seen     map[string]bool
	// deleting is whether a finished run is being deleted, which holds off a
	// launch: a reshape of that run, or a run that draws a chart it shares.
	deleting bool
	// cancelled are the last launches a cancel named that were not active: a
	// cancel can arrive before its launch, which is then refused.
	cancelled []string
	// Ids are one counter across runs, seeded from the clock: a browser
	// holding an id from the previous run, or from before a restart, must
	// never be ahead of the run now streaming, or it would skip all of it.
	start   int64 // id of the current run's first line
	base    int64 // id of lines[0]
	lines   [][]byte
	partial []byte
	// stamp is the start time of the run lines hold, as its start line says
	// it, "" for a watched one: what the page names the plan it made by.
	// reviewCost is that plan's cost after the last check of its review that
	// spent, nil before one.
	stamp      string
	reviewCost json.RawMessage
	// reviewing is held by the check of a review, and by a launch from one:
	// two at once each started from the same cost, and one was lost.
	reviewing chan struct{}
	// changed is closed and replaced on every append: each stream waits on
	// it and then reads the buffer at its own pace, so a slow tab can fall
	// behind (and get a gap) but never holds up the run.
	changed chan struct{}
}

// New returns a server whose runs live as long as ctx, not as long as the
// request that launched them: a reload or a closed tab is not a decision to
// stop a run already paid for.
func New(ctx context.Context, reports fs.FS, run RunFunc) *Server {
	seed := time.Now().UnixMicro()
	return &Server{run: run, reports: reports, ctx: ctx, max: maxLines,
		start: seed, base: seed, changed: make(chan struct{}), reviewing: make(chan struct{}, 1)}
}

// Handler routes the page, the stream and the two controls.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	mux.Handle("GET /static/", staticFiles())
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /api/runs", s.runs)
	mux.HandleFunc("GET /api/run-filters", s.runFilters)
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/models", s.models)
	mux.HandleFunc("POST /api/model", s.setModel)
	mux.HandleFunc("DELETE /api/runs/{name}", s.remover)
	mux.HandleFunc("POST /api/run", s.launch)
	mux.HandleFunc("POST /api/cancel", s.stop)
	mux.HandleFunc("GET /api/report/{name}", s.onLive((*Server).report))
	mux.HandleFunc("GET /api/compare/{name}", s.compare)
	mux.HandleFunc("POST /api/ask", s.ask)
	mux.HandleFunc("GET /api/chat/{name}", s.chat)
	mux.HandleFunc("POST /api/edit", s.edit)
	mux.HandleFunc("GET /api/revision/{name}", s.onLive((*Server).revision))
	mux.HandleFunc("POST /api/plan", s.plan)
	mux.HandleFunc("POST /api/vision", s.vision)
	mux.HandleFunc("GET /api/kb/search", s.kbSearch)
	mux.HandleFunc("GET /api/kb/show", s.kbShow)
	mux.HandleFunc("GET /api/kb/check", s.kbCheck)
	mux.HandleFunc("GET /api/kb/capture", s.kbCapture)
	mux.HandleFunc("GET /reports/{name}", s.onLive((*Server).runFile))
	mux.HandleFunc("GET /api/live", s.liveRuns)
	mux.HandleFunc("POST /api/watch", s.watch)
	mux.HandleFunc("POST /api/open", s.openRun)
	mux.Handle("GET /reports/", s.reportFiles())
	// Cross-origin protection refuses another site's POST (a cancel is a
	// simple request); the Host check refuses a page that rebound its own
	// name to 127.0.0.1, which is same-origin to the browser.
	return localOnly(http.NewCrossOriginProtection().Handler(mux))
}

// NewDir opens reports as an os.Root and returns a Server wired to it along
// with a close function that releases the directory handle.
func NewDir(ctx context.Context, reports string, run RunFunc, h Hooks) (*Server, func() error, error) {
	if err := os.MkdirAll(reports, 0o755); err != nil {
		return nil, nil, err
	}
	// os.Root, not http.Dir: http.Dir follows a symlink out of the directory.
	root, err := os.OpenRoot(reports)
	if err != nil {
		return nil, nil, err
	}
	s := New(ctx, servedFS{root}, run)
	s.root = root
	s.reportsDir = reports
	s.remove = root.Remove
	s.RunID, s.RunFilters = h.RunID, h.RunFilters
	s.Ask, s.Chat, s.LastAsked, s.Info, s.Plan, s.Vision, s.Edit, s.Active = h.Ask, h.Chat, h.LastAsked, h.Info, h.Plan, h.Vision, h.Edit, h.Active
	s.Delete = h.Delete
	s.KBSearch, s.KBShow, s.KBCheck, s.KBCapture = h.KBSearch, h.KBShow, h.KBCheck, h.KBCapture
	s.Revisit = h.Revisit
	s.Models, s.SetModel = h.Models, h.SetModel
	s.Pin, s.Locked, s.Lock = h.Pin, h.Locked, h.Lock
	s.liveDir, s.Open = h.LiveDir, h.Open
	return s, root.Close, nil
}

// Serve listens on addr and serves the reports directory read-only. It
// returns only when the listener fails: ctx bounds the runs, not the server,
// which stops with the process. ready, when set, is given the page's URL
// once the listener is bound, so a browser opened on it finds the server;
// saying where it is is the caller's, which knows the terminal it is on.
func Serve(ctx context.Context, addr, reports string, run RunFunc, h Hooks, ready func(url string)) error {
	s, closeRoot, err := NewDir(ctx, reports, run, h)
	if err != nil {
		return err
	}
	defer func() { _ = closeRoot() }()
	ln, err := listen(addr)
	if err != nil {
		return err
	}
	// Serve below closes it, but a ready that panics never gets there.
	defer func() { _ = ln.Close() }()
	go s.followSpool(ctx)
	// localhost, whatever the bind: localOnly refuses any other name or peer.
	url := fmt.Sprintf("http://localhost:%d", ln.Addr().(*net.TCPAddr).Port)
	// No ReadTimeout or WriteTimeout: a question and the event stream run
	// for minutes, and either one cancels a request that outlives it. Bodies
	// are read under a deadline of their own (decodeBody), the stream writes
	// under one per write (events), and an idle keep-alive is closed.
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	// Only a serve another program runs has a ctx that ends (--managed).
	defer context.AfterFunc(ctx, func() { _ = srv.Close() })()
	if ready != nil {
		ready(url)
	}
	if err := srv.Serve(ln); ctx.Err() == nil {
		return err
	}
	return nil
}

func listen(addr string) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if addrInUse(err) {
			return nil, fmt.Errorf("%s is already in use, perhaps by another drsh serve: stop it, or use --addr 127.0.0.1:0 for any free port", addr)
		}
		return nil, err
	}
	return ln, nil
}

// bodyTimeout bounds reading a request's body: a client that sent its
// headers and stalled on the body held the handler for good.
const bodyTimeout = 30 * time.Second

// decodeBody reads r's JSON body into v, at most limit bytes and within
// bodyTimeout. The deadline is lifted after, for a handler that runs long.
func decodeBody(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyTimeout))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v)
}

// sseWriteTimeout bounds one write to the event stream, and ssePing is how
// often an idle stream is written to: a client that stopped reading (a
// suspended laptop, a dropped network) held its handler and the buffers it
// copied for as long as the process ran.
const (
	sseWriteTimeout = 30 * time.Second
	ssePing         = 30 * time.Second
)

// localOnly answers a request only from this machine and addressed to it.
// The Host header alone was the guard, and any client can send Host:
// localhost: with --addr off loopback, another machine could launch runs on
// these credentials and read every report. The peer is checked as well.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if h := strings.Trim(host, "[]"); (h != "localhost" && h != "127.0.0.1" && h != "::1") || !loopbackPeer(r.RemoteAddr) {
			http.Error(w, "serve answers only to localhost", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loopbackPeer reports whether the connection came from this machine.
func loopbackPeer(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// info serves the setup a run started now would use.
func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	var v any = struct{}{}
	if s.Info != nil {
		got, err := s.Info()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		v = got
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// models serves the models the page may switch to.
func (s *Server) models(w http.ResponseWriter, _ *http.Request) {
	if s.Models == nil {
		http.Error(w, "switching models is not available", http.StatusNotImplemented)
		return
	}
	got, err := s.Models()
	writeResult(w, got, err)
}

// setModel switches the model runs launched from now on use.
func (s *Server) setModel(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "model takes application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeBody(w, r, 4<<10, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.SetModel == nil {
		http.Error(w, "switching models is not available", http.StatusNotImplemented)
		return
	}
	got, err := s.SetModel(req.ID)
	writeResult(w, got, err)
}

// run is one past run's .json artifact, or an interrupted run's checkpoint,
// as the start screen lists it.
type run struct {
	Name     string    `json:"name"`
	Modified time.Time `json:"modified"`
	// Written is when a finished run's .json was, where Modified can be its
	// last question's: a delete names the run listed by it.
	Written     time.Time `json:"written,omitzero"`
	Interrupted bool      `json:"interrupted,omitempty"`
	// Title is the report's headline, "" for a run with none (older and
	// instant runs, checkpoints): the page reads the file name back then.
	Title string `json:"title,omitempty"`
	// Number is the run's among the runs of its question, when there are
	// several: 1 for "<slug>.json", N for a rerun's "<slug>-N.json". It is
	// counted over the whole directory, before the listing is cut to 50.
	Number int `json:"number,omitempty"`
	// Replay marks a replay: one in the replay directory, which only compare
	// lists, or one listed with the others, which the page does not delete.
	Replay bool `json:"replay,omitempty"`
	// Model is the model recorded by the finished run, if any.
	Model string `json:"model,omitempty"`
	// Confidence and Blocked are a finished run's confidence and the count
	// of its conclusions and recommendations the fact-check blocked; absent
	// where its .json does not say (instant runs, older runs, checkpoints).
	Confidence string `json:"confidence,omitempty"`
	Blocked    *int   `json:"blocked,omitempty"`
	// question is what the run was asked, for a search; not sent.
	question string
	// quality is what rate read of the run, nil before; not sent.
	quality *quality
}

// slugRun matches a run's .json as ui's claimStem names it: the slug,
// ending in a 32-digit hash, and a rerun's "-N". ui.Sessions numbers
// /resume's runs by the same rule; this package imports nothing of ui.
var slugRun = regexp.MustCompile(`^(.*-[0-9a-f]{32})(?:-([0-9]+))?\.json$`)

// numberRuns sets each finished run's Number where its question has more
// than one run.
func numberRuns(out []run) {
	bases := map[string]int{}
	parts := make([][]string, len(out))
	for i, r := range out {
		if !r.Interrupted {
			if parts[i] = slugRun.FindStringSubmatch(path.Base(r.Name)); parts[i] != nil {
				bases[parts[i][1]]++
			}
		}
	}
	for i, p := range parts {
		if p == nil || bases[p[1]] < 2 {
			continue
		}
		out[i].Number = 1
		if p[2] != "" {
			out[i].Number, _ = strconv.Atoi(p[2])
		}
	}
}

// runs lists the .json artifacts in the reports directory, newest first: the
// reports are the run history the page can open, so it keeps none of its own.
// With q it lists only the finished runs holding every word of q, as
// /resume's picker keeps them, searched over the whole directory before the
// cut to 50: a filter in the page would never see a run past the cut. model, mode,
// confidence, blocked, incomplete, since and until filter the same way
// (runFilter). The body stays the bare array; what the cut leaves out is
// told in headers (setRunTotals).
func (s *Server) runs(w http.ResponseWriter, r *http.Request) {
	filter, err := parseRunFilter(r.URL.Query(), s.RunFilters, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	out, err := s.listRuns()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if words := strings.Fields(strings.ToLower(r.URL.Query().Get("q"))); len(words) > 0 {
		out = s.searchRuns(out, words)
	}
	// Only when asked, and of those sent below: it takes reading each one's
	// report.
	if filter != (runFilter{}) {
		out = s.filterRuns(out, filter)
	}
	s.setRunTotals(w.Header(), out)
	w.Header().Set("Content-Type", "application/json")
	out = out[:min(len(out), 50)]
	for i := range out {
		out[i].Replay = !out[i].Interrupted && s.replays(out[i].Name)
		s.rate(&out[i])
	}
	_ = json.NewEncoder(w).Encode(out)
}

// listRuns is every run in the reports directory, newest first and numbered.
func (s *Server) listRuns() ([]run, error) {
	entries, err := fs.ReadDir(s.reports, ".")
	if err != nil {
		return nil, err
	}
	// While a run is active its checkpoint is not an interrupted run, and
	// no other can be resumed until it ends.
	s.mu.Lock()
	active := s.cancel != nil && s.watching == ""
	s.mu.Unlock()
	out := []run{}
	for _, e := range entries {
		if r, ok := s.listedRun(e, active); ok {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b run) int { return b.Modified.Compare(a.Modified) })
	// Numbered before any search or cut, so a run keeps its number in both.
	numberRuns(out)
	return out, nil
}

// listedRun is the run the reports directory's entry e is, and whether it is
// one Recent runs lists: a finished run's .json, saved flat or in its folder
// (runInFolder), or a checkpoint no run holds, unless one is active.
func (s *Server) listedRun(e fs.DirEntry, active bool) (run, bool) {
	name := e.Name()
	info, err := e.Info()
	if e.IsDir() {
		name = runInFolder(s.reports, e)
		info, err = fs.Stat(s.reports, name)
	}
	interrupted := isCheckpoint(name)
	if err != nil || name == "" || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".trace.json") || strings.HasSuffix(name, receiptSuffix) ||
		(interrupted && (!e.Type().IsRegular() || active || s.checkpointLocked(name))) {
		return run{}, false
	}
	r := run{Name: name, Modified: info.ModTime(), Interrupted: interrupted}
	if interrupted {
		return r, s.validCheckpoint(name)
	}
	h, ok := s.runHead(name)
	if !ok {
		return run{}, false
	}
	r.Title, r.question, r.Written = h.title, h.question, r.Modified
	r.Modified = s.lastAsked(name, r.Modified)
	return r, true
}

// lastAsked is when the run written at written was last asked about, if it
// has been since: it is listed by that, as /resume lists it.
func (s *Server) lastAsked(name string, written time.Time) time.Time {
	if s.LastAsked != nil {
		if at := s.LastAsked(s.root, name); at.After(written) {
			return at
		}
	}
	return written
}

// searchRuns keeps the finished runs whose headline, question or name read
// back holds every word. The question is what /resume's picker shows and
// filters on, and a run listed under its headline is still found by the
// words it was asked in. Interrupted runs have their own list, which a
// search leaves alone.
func (s *Server) searchRuns(all []run, words []string) []run {
	out := []run{}
	for _, r := range all {
		if r.Interrupted {
			continue
		}
		text := strings.ToLower(r.Title + " " + r.question + " " + nameWords(r.Name))
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			out = append(out, r)
		}
	}
	return out
}

// possessive is a slug's "s" standing alone after a word, where the
// question had "'s".
var possessive = regexp.MustCompile(`(\w) s\b`)

// nameWords is a run's file name read back as the page's runTitle shows a
// run with no headline: without its hash, rerun number and extension, its
// dashes as spaces and "word s" also as "word's". A run whose head records
// no question is found by the words the list shows for it.
func nameWords(name string) string {
	name = path.Base(name)
	if p := slugRun.FindStringSubmatch(name); p != nil {
		name = p[1][:len(p[1])-33]
	}
	words := strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimSuffix(name, ".json"), "-", " ")), " ")
	if shown := possessive.ReplaceAllString(words, "${1}'s"); shown != words {
		return words + " " + shown
	}
	return words
}

// launch starts a run. It insists on a JSON body: a form or text/plain POST
// is a request another site can send without a preflight, and a run spends
// API credits.
func (s *Server) launch(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "launch takes application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req Request
	if err := decodeBody(w, r, 64<<10, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := checkLaunch(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Reshape != "" {
		if code, msg := s.checkReshape(req); code != 0 {
			http.Error(w, msg, code)
			return
		}
	}
	// Before the run: the clarifying step takes no --revisit, so a page whose
	// run was deleted was found missing only by the planning step, after the
	// questions had been paid for. Not a 409, which the page's follow-on
	// launches try again.
	if s.Revisit != nil && len(req.Revisit) > 0 {
		if err := s.Revisit(r.Context(), req.Revisit); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
	}
	// A change to a plan ends at the plan; the page reads which step it is
	// from the start line.
	req.PlanOnly = req.PlanOnly || req.Refine != ""
	if req.Launch == "" {
		req.Launch = rand.Text()
	}
	if code, msg := s.beginReviewed(r.Context(), req); code != 0 {
		http.Error(w, msg, code)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// checkLaunch refuses a request whose fields no run takes together.
func checkLaunch(req Request) error {
	switch {
	case req.Resume != "" && !isCheckpoint(req.Resume):
		return errors.New("resume takes a checkpoint name from the reports directory")
	case req.Resume != "" && req.Refine != "":
		return errors.New("refine changes a plan: a resumed run has its own")
	case len(req.Revisit) > 0 && (req.Resume != "" || len(req.Plan) > 0):
		return errors.New("revisit chooses pages for a new plan; a plan or checkpoint carries its own")
	}
	return req.check()
}

// beginReviewed is begin, for a launch from a review with what that review
// has spent. A check still out is billed whatever is launched meanwhile: its
// cost is waited for, until ctx ends, and goes with the launch.
func (s *Server) beginReviewed(ctx context.Context, req Request) (int, string) {
	if req.Reviewed == "" {
		return s.begin(req)
	}
	release, err := s.holdReview(ctx)
	if err != nil {
		return http.StatusServiceUnavailable, cancelledMsg
	}
	defer release()
	cost := s.reviewSpending(req.Reviewed)
	req.Plan, req.Answers = withCost(req.Plan, cost), withCost(req.Answers, cost)
	return s.begin(req)
}

// checkReshape refuses a reshape that names no finished run here, or that
// asks for a run of its own as well. The command opens the reports directory
// by path, as Ask and Edit do, so it must still be the one served.
func (s *Server) checkReshape(req Request) (int, string) {
	if !isRunName(req.Reshape) {
		return http.StatusBadRequest, "reshape takes a run's .json name from the reports directory"
	}
	if req.Question != "" || req.Resume != "" || req.Refine != "" || len(req.Plan) > 0 || len(req.Revisit) > 0 ||
		req.PlanOnly || req.ClarifyOnly {
		return http.StatusBadRequest, "reshape writes a finished run's report again: it takes no question, plan or checkpoint"
	}
	if req.Caps != (Caps{}) {
		return http.StatusBadRequest, "reshape takes no spending cap"
	}
	if code, msg := s.checkRun(req.Reshape); code != 0 {
		return code, msg
	}
	if !s.sameServedRun(req.Reshape) {
		return http.StatusConflict, "reports directory was moved or replaced; restart drsh serve to reshape"
	}
	return 0, ""
}

// lockResume acquires the checkpoint's OS lock synchronously before a resumed
// run is accepted, revalidating that the checkpoint still exists in the open
// root while holding the lock so a concurrent discard cannot leave POST
// returning 202 for a removed checkpoint.
func (s *Server) lockResume(name string) (held any, release func(bool), code int, msg string) {
	switch {
	case s.Lock != nil:
		if code, msg := s.statCheckpoint(name); code != 0 {
			return nil, nil, code, msg
		}
		h, rel, busy, err := s.Lock(s.root, name)
		if busy {
			return nil, nil, http.StatusConflict, "checkpoint is in use by an active run"
		}
		if err != nil {
			return nil, nil, http.StatusInternalServerError, err.Error()
		}
		if code, msg := s.statCheckpoint(name); code != 0 {
			rel(code == http.StatusNotFound)
			return nil, nil, code, msg
		}
		return h, rel, 0, ""
	case s.root != nil:
		return nil, nil, http.StatusInternalServerError, "checkpoint locking is not configured"
	case s.checkpointLocked(name):
		return nil, nil, http.StatusConflict, "checkpoint is in use by an active run"
	}
	return nil, nil, 0, ""
}

func (s *Server) statCheckpoint(name string) (int, string) {
	var fi fs.FileInfo
	var err error
	if s.root != nil {
		fi, err = s.root.Lstat(name)
	} else {
		fi, err = fs.Stat(s.reports, name)
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return http.StatusNotFound, err.Error()
		}
		return http.StatusInternalServerError, err.Error()
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return http.StatusBadRequest, "checkpoint must be a regular file, not a symlink"
	}
	return 0, ""
}

// begin claims the run slot and starts the run, or reports an HTTP error when
// a run is already active or the requested checkpoint is locked. The slot is
// held until the run function returns, which is after its artifacts, its
// history record and its done line are written.
func (s *Server) begin(req Request) (int, string) {
	runCtx, release, code, msg := s.claim(req)
	if code != 0 {
		return code, msg
	}
	// With the slot claimed but s.mu let go: loading the configuration can
	// wait on a password manager, and the streams must not wait with it.
	if runCtx = s.pin(runCtx); runCtx == nil {
		release()
		return http.StatusServiceUnavailable, cancelledMsg
	}
	s.announce(req)
	go func() {
		defer release()
		s.run(runCtx, req, s)
	}()
	return 0, ""
}

// pin is s.Pin, or nil when ctx is cancelled first.
func (s *Server) pin(ctx context.Context) context.Context {
	if s.Pin == nil {
		return ctx
	}
	s.mu.Lock()
	s.preparing = true
	s.signalLocked()
	s.mu.Unlock()
	done := make(chan context.Context, 1)
	go func() { done <- s.Pin(ctx) }()
	select {
	case pinned := <-done:
		if ctx.Err() == nil {
			return pinned
		}
	case <-ctx.Done():
	}
	return nil
}

// cancelledMsg goes with a 503, not a conflict, which the page's follow-on
// launches try again.
const cancelledMsg = "The run was cancelled before it started."

// maxCancelled bounds Server.cancelled: a launch follows its cancel at once.
const maxCancelled = 32

// claim takes the run slot, and a resumed run's checkpoint. release lets go
// of both.
func (s *Server) claim(req Request) (runCtx context.Context, release func(), code int, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Contains(s.cancelled, req.Launch) {
		return nil, nil, http.StatusServiceUnavailable, cancelledMsg
	}
	if s.watching != "" {
		return nil, nil, http.StatusConflict, "watching a run started elsewhere: stop watching to launch one"
	}
	if s.cancel != nil {
		return nil, nil, http.StatusConflict, "a run is already active"
	}
	if s.deleting {
		return nil, nil, http.StatusConflict, "a run is being deleted; try again"
	}
	var held any
	var unlock func(bool)
	if req.Resume != "" {
		if held, unlock, code, msg = s.lockResume(req.Resume); code != 0 {
			return nil, nil, code, msg
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	runCtx = ctx
	if held != nil {
		runCtx = context.WithValue(ctx, checkpointLockKey{}, held)
	}
	// Every launch but a resume, whose checkpoint lock holds the directory
	// already: a run keeps its checkpoint and its report there, a reshape
	// saves there, and a planning launch saves the reader's answers there
	// when the plan fails. Held by path, those could land in a directory
	// moved in under the reports path meanwhile.
	if req.Resume == "" && s.root != nil {
		runCtx = context.WithValue(runCtx, servedRootKey{}, s.root)
	}
	s.cancel, s.launchID = cancel, req.Launch
	return runCtx, func() {
		if unlock != nil {
			defer unlock(false)
		}
		s.mu.Lock()
		s.cancel, s.preparing = nil, false
		s.signalLocked()
		s.mu.Unlock()
		cancel()
	}, 0, ""
}

// announce clears the last run's events and writes the new one's start line.
func (s *Server) announce(req Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.preparing = false // told with the start line, so no tab looks idle between
	s.start = s.base + int64(len(s.lines))
	s.base, s.lines, s.partial = s.start, nil, nil
	now, spent := time.Now(), json.RawMessage(nil)
	if req.Refine != "" && req.Reviewed == s.stamp {
		spent = s.reviewCost
	}
	s.stamp, s.reviewCost = now.Format(time.RFC3339Nano), nil
	// The first line of every run, so a tab showing the last one knows to
	// clear it; it carries what was asked, which no ui event repeats. Not an
	// edited plan: the run's plan event carries that, and a 64 KB request
	// body would make this the longest line the buffer keeps.
	shown := req
	shown.Plan, shown.Reviewed = nil, ""
	start, _ := json.Marshal(struct {
		Type string    `json:"type"`
		Time time.Time `json:"time"`
		Request
	}{"start", now, shown})
	s.appendLocked(start)
	// A change that fails puts the plan it was asked of back, by this run's
	// name now: what its review spent goes on with it.
	if spent != nil {
		s.appendReviewCostLocked(spent)
	}
}

// remover deletes what the start screen lists: an interrupted run's
// checkpoint (discard) or a finished run (deleteRun).
func (s *Server) remover(w http.ResponseWriter, r *http.Request) {
	if isRunName(r.PathValue("name")) {
		s.deleteRun(w, r)
		return
	}
	s.discard(w, r)
}

// deleteRun deletes a finished run and its files, not while a run is active,
// which may be writing beside it or reading it for a reshape.
func (s *Server) deleteRun(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.Delete == nil {
		http.Error(w, "deleting runs is not available", http.StatusNotImplemented)
		return
	}
	var written time.Time
	if at := r.URL.Query().Get("written"); at != "" {
		var err error
		if written, err = time.Parse(time.RFC3339Nano, at); err != nil {
			http.Error(w, "written takes the time the run was listed with", http.StatusBadRequest)
			return
		}
	}
	if code, msg := s.checkRun(name); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if s.replays(name) {
		http.Error(w, "a replay is not deleted from the page", http.StatusBadRequest)
		return
	}
	// Marked, not held: the delete can wait on another session's lock and
	// read every other run, and the streams must not wait with it.
	s.mu.Lock()
	busy := s.cancel != nil || s.deleting
	s.deleting = s.deleting || !busy
	s.mu.Unlock()
	if busy {
		http.Error(w, "a run is active or being deleted; try again when it is done", http.StatusConflict)
		return
	}
	defer func() {
		s.mu.Lock()
		s.deleting = false
		s.mu.Unlock()
	}()
	if err := s.Delete(s.root, name, r.URL.Query().Get("loaded"), written); err != nil {
		writeResult(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// discard deletes an interrupted run's checkpoint: the work it saved is given
// up. Only a checkpoint, and not while a run is active, which may be the one
// writing it.
func (s *Server) discard(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !isCheckpoint(name) || s.remove == nil {
		http.Error(w, "only a finished run or an interrupted run's checkpoint can be deleted", http.StatusBadRequest)
		return
	}
	// Held across the removal, as begin takes it: checked and then removed
	// with the lock let go between, a run launched in that gap, resuming
	// this very checkpoint, lost it under its feet. Removing one local file
	// holds it for no time.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		http.Error(w, "a run is active", http.StatusConflict)
		return
	}
	if code, err := s.removeCheckpoint(name); err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) checkpointLocked(name string) bool {
	return s.Locked != nil && s.Locked(s.root, name)
}

// removeCheckpoint deletes an idle checkpoint and its companion lock file.
func (s *Server) removeCheckpoint(name string) (int, error) {
	release := func(bool) {}
	switch {
	case s.Lock != nil:
		if code, msg := s.statCheckpoint(name); code != 0 {
			return code, errors.New(msg)
		}
		_, rel, busy, err := s.Lock(s.root, name)
		if busy {
			return http.StatusConflict, errors.New("checkpoint is in use by an active run")
		}
		if err != nil {
			return http.StatusInternalServerError, err
		}
		release = rel
	case s.checkpointLocked(name):
		return http.StatusConflict, errors.New("checkpoint is in use by an active run")
	}
	// Remove the checkpoint while holding its OS lock so a concurrent resume
	// cannot race it, then unlink the companion lock while still holding the
	// OS lock before releasing it.
	err := s.remove(name)
	release(err == nil || errors.Is(err, fs.ErrNotExist))
	if err != nil {
		return http.StatusNotFound, err
	}
	return http.StatusNoContent, nil
}

// inlineTags is any run of the inline markup goldmark writes inside a phrase.
const inlineTags = `(?:</?(?:strong|em|del)>)*`

// What a cited report can have around and between its claim IDs, in brackets of
// their own, as a link's label or beside a link.
const (
	// blank is one space of any kind, those of no width included.
	blank = `[\s\p{Z}\x{200B}\x{2060}\x{FEFF}]`
	// space is that or a hard line break. Before the brackets of a citation it
	// is blank alone that goes with them: a break there is of the prose.
	space = `(?:` + blank + `|<br>)`
	// gap is any space and inline markup.
	gap = `(?:` + space + `|</?(?:strong|em|del)>)*`
	// joiner is what separates citations, "c1, c2", "c1/c2", "c1–c3", "c1 to c4".
	// What math is written with stays out: "(c1 * c2)" is no list.
	joiner = `(?:` + space + `|[,;/\p{Pd}]|&amp;|\b(?:and|or|to|through)\b)`
	idList = `c\d+(?:(?:` + joiner + `|</?(?:strong|em|del)>)+c\d+)*`
)

// inBrackets is brackets with nothing but claim IDs.
const inBrackets = `[\[(]` + gap + idList + gap + `[,;.]?` + gap + `[\])]`

// whole is a link or a piece of code in rendered HTML.
const whole = `<a\b[^>]*>(?:[^<]|<[^/]|</[^a])*</a>|<code>[^<]*</code>`

// The report view is for reading; the audit beside it keeps every source. So
// citations come out unless the reader asks for them, and out of the rendered
// HTML, not the Markdown: there a link's destination is an attribute and "<"
// and ">" are escaped everywhere else, so a pattern can only match what the
// reader sees. Rewriting the Markdown cut "(c1)" out of a URL and a code
// sample.
var (
	// bracketedIDs are the claim IDs the summarizer left in: any list of them
	// alone in brackets, "[c4, c6]", "(c1)", "[<strong>c1</strong>]".
	bracketedIDs = regexp.MustCompile(blank + `*` + inBrackets)
	inlineTag    = regexp.MustCompile(inlineTags[:len(inlineTags)-1])
	// htmlToken is a tag, or the text between two. Every byte is in some
	// token, an unclosed "<" included, so joining them loses nothing.
	htmlToken = regexp.MustCompile(`<[^>]*>?|[^<]+`)
	// unnamedLink is a link whose label, its markup aside, is empty or only
	// claim IDs, and its destination.
	unnamedLink = regexp.MustCompile(`(<a href="([^"]*)"[^>]*>)` + gap + `(?:` + idList + `)?` + gap + `</a>`)
	// href is a link's destination.
	href = regexp.MustCompile(`<a href="([^"]*)"`)
	// webAddress is an http(s) address with something where its host goes, as
	// webURL in static/js/util.js asks of one first; what is there is the group.
	webAddress = regexp.MustCompile(`^\s*(?i:https?)://([^/\\?#\s]+)`)
	// sourceGroup is parentheses holding only links: "(<a>a</a>, <a>b</a>)",
	// joined by ",", ";" or "and" as prose joins them, labels with markup or
	// not, with a gap (space, a hard line break, inline markup) anywhere
	// between its parts. The "<" that opens a link cannot occur in an
	// attribute or in code. A label is anything but "</a": a lazy .*? ran on
	// to a later link and took the prose between, "(A argues this, while B)",
	// with it.
	// ponytail: a group joined by any other word ("or", "see") stays in; add
	// it here if reports write it.
	sourceGroup = regexp.MustCompile(strings.ReplaceAll(blank+`*\(~(?:(?:and\b~)?<a\b[^>]*>(?:[^<]|<[^/]|</[^a])*</a>~[,;]?~)+\)`, "~", gap))
	// groupPart is a part of rendered text: a link or code, a claim ID or
	// brackets of them, a word that can join two or point at one (pointing),
	// an entity, whose ";" separates nothing, space, or the next tag or
	// character.
	groupPart = regexp.MustCompile(whole + `|` + inBrackets + `|\b(?:c\d+|and|or|to|through|(?i:see|cf|per))\b|&#?\w+;|` + space + `+|<[^>]*>|.`)
	spacePart = regexp.MustCompile(`^` + space + `*$`)
	joinPart  = regexp.MustCompile(`^` + joiner + `$`)
	// blockTag is a tag that no pair of brackets goes across.
	blockTag = regexp.MustCompile(`^</?(?:p|h[1-6]|li|ul|ol|t[dhr]|table|thead|tbody|blockquote|pre|hr)\b`)
	claimID  = regexp.MustCompile(`^(?:c\d+|` + inBrackets + `)$`)
	// markupTag is a part that is one tag of inline markup, not a link with
	// some in its label.
	markupTag = regexp.MustCompile(`^</?(?:strong|em|del)>$`)
	// markdown is shared by every request: goldmark sets its parsers up once
	// and keeps each conversion's state to the call.
	markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))
)

// Markdown is md rendered as the report and the answers are, for the page
// to parse inert as it does them.
func Markdown(md string) (string, error) {
	var out bytes.Buffer
	err := markdown.Convert([]byte(md), &out)
	return out.String(), err
}

// uncite drops the citations from rendered report HTML: the claim IDs as the
// cited report drops them, then the source groups the cited report keeps or
// marks, by the same grammar, so that a group with a hard line break or
// markup in it goes from both views. The IDs go first, so that
// "(<a>A</a>, c1)" is a group of links only, as with citations.
func uncite(rendered string) string {
	return editSources(dropIDs(rendered), func(string) string { return "" })
}

// dropIDs is rendered report HTML without its claim IDs, outside code. A link
// whose whole label was one, "[[c1]](https://...)", is named by its site
// instead: with no label there would be nothing to see or click. The plain and
// the cited report both take it, so that one shows an ID only where the other
// does.
func dropIDs(rendered string) string {
	// The pointing words first, while the IDs they point at are there, and then
	// the lists: "[c1]" goes with its "and" or comma.
	rendered = dropHollow(dropClaimIDs(dropListedIDs(dropPointers(rendered))))
	return unnamedLink.ReplaceAllStringFunc(rendered, func(link string) string {
		m := unnamedLink.FindStringSubmatch(link)
		return m[1] + html.EscapeString(strings.TrimPrefix(webHost(m[2]), "www.")) + "</a>"
	})
}

// dropClaimIDs drops the claim IDs from text outside code, and keeps the
// source links: an ID names nothing a reader can open, a link does. Any list of
// IDs alone goes, also with space or markup in it, "[<strong>c1</strong>]",
// whose tags stay so that they still pair up; dropIDs drops those left empty.
func dropClaimIDs(rendered string) string {
	var out, text strings.Builder
	flush := func() {
		out.WriteString(bracketedIDs.ReplaceAllStringFunc(text.String(), func(found string) string {
			return strings.Join(inlineTag.FindAllString(found, -1), "")
		}))
		text.Reset()
	}
	code := 0
	for _, tok := range htmlToken.FindAllString(rendered, -1) {
		if code == 0 && (tok[0] != '<' || tok == "<br>" || inlineTag.MatchString(tok)) {
			text.WriteString(tok)
			continue
		}
		flush()
		switch {
		case strings.HasPrefix(tok, "<code") || strings.HasPrefix(tok, "<pre"):
			code++
		case tok == "</code>" || tok == "</pre>":
			code--
		}
		out.WriteString(tok)
	}
	flush()
	return out.String()
}

// dropListedIDs drops the claim IDs listed beside a link in the same brackets,
// "(<a>Ice</a>, c1)", at any depth of them, and those in brackets of their own
// within a list with no link, "(ice, [c1], steam)", each with what joins it:
// dropClaimIDs alone took "[c1]" and left "(ice,, steam)". With no link to
// tell a citation from prose, a bare ID there is of the text, "(see c1, the
// first)". It marks the parts to leave out and copies the rest once: a report
// is cleaned on every load, and text copied again for each bracket around it,
// or each part of an item, adds up.
func dropListedIDs(rendered string) string {
	parts := groupPart.FindAllString(rendered, -1)
	pair := pairBrackets(parts)
	drop := make([]bool, len(parts))
	// links[i] is how many links come before part i, and cited[i] how many
	// claim IDs in brackets of their own outside code: a code block's
	// "<code class=...>" is no whole part, and "f([c1])" in it is code. Code
	// that closes in its own part, "<code>x</code>", opens nothing.
	links := make([]int, len(parts)+1)
	cited := make([]int, len(parts)+1)
	code := 0
	for i, part := range parts {
		links[i+1], cited[i+1] = links[i], cited[i]
		switch {
		case isLink(part):
			links[i+1]++
		case strings.HasPrefix(part, "<code") && !strings.HasSuffix(part, "</code>"):
			code++
		case part == "</code>":
			code--
		case code == 0 && isBracketedID(part):
			cited[i+1]++
		}
	}
	for open, end := range pair {
		if end == 0 {
			continue
		}
		if linked := links[end] > links[open]; linked || cited[end] > cited[open] {
			markListedIDs(parts, pair, drop, open+1, end, linked)
		}
	}
	markSentences(parts, pair, drop)
	return without(parts, drop)
}

// without is parts joined, those marked in drop left out.
func without(parts []string, drop []bool) string {
	var out strings.Builder
	for i, part := range parts {
		if drop[i] {
			// Its markup stays, for the tags to pair up.
			part = strings.Join(inlineTag.FindAllString(part, -1), "")
		}
		out.WriteString(part)
	}
	return out.String()
}

// markSentences marks in drop the claim IDs in brackets of their own listed in
// a sentence outside any brackets, "ice, [c1], steam.", with what joins them,
// as markListedIDs does in brackets with no link: dropClaimIDs alone left
// "ice,, steam.". A sentence with no such ID at its own level, or with code in
// it, is left as it is, so that prose with no citation in it never changes.
// It ends at a full stop before space, outside code, or a block's end: "e.g.,
// [c1]" and "3.5" go on, and the full stop stays out, or runAt took it with
// the ID.
func markSentences(parts []string, pair []int, drop []bool) {
	start, cited, touched, code := 0, false, false, 0
	end := func(at, next int) {
		for start < at && isSpace(parts[start]) {
			start++
		}
		if cited && !touched {
			markListedIDs(parts, pair, drop, start, at, false)
			keepBreaks(parts, pair, drop, start, at)
		}
		start, cited, touched = next, false, false
	}
	for i := 0; i < len(parts); i = max(i, pair[i]) + 1 {
		switch part := parts[i]; {
		case blockTag.MatchString(part):
			end(i, i+1)
			code = 0
		case strings.HasPrefix(part, "<code") && !strings.HasSuffix(part, "</code>"):
			code++
			touched = true
		case part == "</code>":
			code--
		case code > 0:
		case part == "." && endsSentence(parts, i):
			end(i, i+1)
		case isBracketedID(part):
			cited = true
		}
	}
	end(len(parts), len(parts))
}

// keepBreaks keeps the hard line breaks of the space marked in parts[from:to],
// past the brackets in it, whose own pass has its rules: in a sentence a break
// is of the prose, as dropClaimIDs has it, and "x  \n[c1] y" reads "x<br> y".
func keepBreaks(parts []string, pair []int, drop []bool, from, to int) {
	for i := from; i < to; i = max(i, pair[i]) + 1 {
		if n := strings.Count(parts[i], "<br>"); drop[i] && n > 0 && isSpace(parts[i]) {
			parts[i], drop[i] = strings.Repeat("<br>", n), false
		}
	}
}

// endsSentence is whether the full stop at part i ends a sentence: space, a
// block's end or the text's comes after it, past any markup. Not when a claim
// ID in brackets and a word that joins it follow: that full stop is more
// likely an abbreviation's, "the U.S. [c1] and Europe", and a sentence opening
// on the ID would lose its "and" with it.
func endsSentence(parts []string, i int) bool {
	i = pastMarkup(parts, i+1, false)
	if i == len(parts) || blockTag.MatchString(parts[i]) {
		return true
	}
	if !isSpace(parts[i]) {
		return false
	}
	if i = pastMarkup(parts, i, true); i == len(parts) || !isBracketedID(parts[i]) {
		return true
	}
	i = pastMarkup(parts, i+1, true)
	return i == len(parts) || !isConjunction(parts[i]) && parts[i] != "to" && parts[i] != "through"
}

// pastMarkup is the first part from i on that is not markup, nor space when
// spaces is true.
func pastMarkup(parts []string, i int, spaces bool) int {
	for i < len(parts) && (markupTag.MatchString(parts[i]) || spaces && isSpace(parts[i])) {
		i++
	}
	return i
}

// pairBrackets is, for each part that opens a bracket, the one that closes it,
// and 0 for the rest. A bracket left open by the end of its paragraph, or by
// that of the brackets around it, is text, and so is a closing one alone.
func pairBrackets(parts []string) []int {
	pair := make([]int, len(parts))
	var open []int
	// waiting counts the open ones of each kind, so that a closing one with
	// nothing to close does not look through them all.
	waiting := map[string]int{}
	for i, part := range parts {
		switch {
		case part == "(" || part == "[":
			open = append(open, i)
			waiting[part]++
		case part == ")" || part == "]":
			opener := "("
			if part == "]" {
				opener = "["
			}
			for found := waiting[opener] == 0; !found; {
				last := open[len(open)-1]
				open = open[:len(open)-1]
				waiting[parts[last]]--
				if found = parts[last] == opener; found {
					pair[last] = i
				}
			}
		case blockTag.MatchString(part):
			open = open[:0]
			clear(waiting)
		}
	}
	return pair
}

// phrase is what stands between two commas or semicolons in brackets, and the
// one before it with its space, each as the indexes of its parts. A pair of
// brackets within is its opening one.
type phrase struct{ sep, parts []int }

func isSpace(part string) bool { return spacePart.MatchString(part) }
func isLink(part string) bool  { return strings.HasPrefix(part, "<a ") }

// isBracketedID is whether a part is claim IDs in brackets of their own, "[c1]".
func isBracketedID(part string) bool {
	return strings.ContainsAny(part[:1], "[(") && claimID.MatchString(part)
}

// isConjunction is whether a part joins a phrase to the one before it, whatever
// the two are. The other joiners, "to" and a dash, do so between claim IDs only.
func isConjunction(part string) bool { return part == "and" || part == "or" || part == "&amp;" }

// phrases is parts[from:to] as a list. What leads a phrase, ", or c2", stays in
// it: whether that is a joiner or prose is for the whole phrase to say (lead).
func phrases(parts []string, pair []int, from, to int) []phrase {
	list := []phrase{{}}
	for i := from; i < to; i++ {
		last := &list[len(list)-1]
		if parts[i] != "," && parts[i] != ";" {
			last.parts = append(last.parts, i)
			i = max(i, pair[i])
			continue
		}
		var sep []int
		if n := len(last.parts); n > 0 && isSpace(parts[last.parts[n-1]]) {
			sep, last.parts = []int{last.parts[n-1]}, last.parts[:n-1]
		}
		list = append(list, phrase{sep: append(sep, i)})
	}
	return list
}

// lead is how many of a phrase's first words join it to the list, and whether
// they go with the claim IDs after them: "and", "or" and "&", with a slash
// between two, do not, as they can join what is left. Any other joiner counts
// only between IDs to drop, "c1, to c4"; before prose, "c1, to explain", it is
// a word of that. afterID is whether the phrase before ends in IDs to drop.
func lead(parts []string, words []int, afterID, linked bool) (n int, ofIDs bool) {
	for n < len(words) && joinPart.MatchString(parts[words[n]]) {
		n++
	}
	if afterID && n < len(words) && slices.ContainsFunc(words[:n], func(i int) bool { return !isConjunction(parts[i]) }) {
		if runs := idRuns(parts, words[n:], linked); len(runs) > 0 && runs[0].first == 0 {
			return n, true
		}
	}
	return conjunctions(parts, words, 0), false
}

// conjunctions is where the conjunctions from word n on end, "and/or" being two.
func conjunctions(parts []string, words []int, n int) int {
	for n < len(words) && isConjunction(parts[words[n]]) {
		n++
		if n+1 < len(words) && parts[words[n]] == "/" && isConjunction(parts[words[n+1]]) {
			n++
		}
	}
	return n
}

// phraseWords is a phrase's parts without its space and markup.
func phraseWords(parts []string, of []int) []int {
	return slices.DeleteFunc(slices.Clone(of), func(i int) bool { return isSpace(parts[i]) || markupTag.MatchString(parts[i]) })
}

// markListedIDs marks in drop the claim IDs in one pair of brackets,
// parts[from:to]: a phrase of nothing else with its separator, and those beside
// a link (idRuns). With no link in them, linked false, only those in brackets
// of their own go.
func markListedIDs(parts []string, pair []int, drop []bool, from, to int, linked bool) {
	mark := func(is []int) {
		for _, i := range is {
			drop[i] = true
		}
	}
	kept, afterID := false, false
	for _, p := range phrases(parts, pair, from, to) {
		words := phraseWords(parts, p.parts)
		n, ofIDs := lead(parts, words, afterID, linked)
		if n == len(words) && (n == 0 || afterID) {
			// Nothing, or the "and" of "c1, and, c2".
			mark(p.sep)
			mark(p.parts)
			continue
		}
		if n == len(words) {
			n = 0
		}
		at := func(word int) int { i, _ := slices.BinarySearch(p.parts, words[word]); return i }
		joined, first := at(0), at(n)
		words = words[n:]
		runs := idRuns(parts, words, linked)
		afterID = len(runs) > 0 && runs[len(runs)-1].next == len(words)
		if len(runs) == 1 && runs[0].first == 0 && afterID {
			mark(p.sep)
			mark(p.parts)
			continue
		}
		// The first phrase left has nothing before it to be joined to.
		if !kept && len(p.sep) > 0 {
			mark(p.sep)
			mark(p.parts[:first])
		} else if ofIDs {
			mark(p.parts[joined:first])
		}
		kept = true
		for _, run := range runs {
			start, end := run.cut(at, len(words), len(p.parts))
			mark(p.parts[start:end])
		}
	}
}

// idRun is a run of claim IDs in a phrase, by word: its first and last, and the
// words around it and what joins it to them, -1 and the phrase's length for its
// ends.
type idRun struct {
	before, first, last, next int
	// bracketed is whether each is in brackets, "[c1] and [c2]".
	bracketed bool
}

// cut is the stretch of a phrase's parts to drop for a run: its IDs and what
// joins them to the words around them. Of what does on both sides, the second
// stays, as it then joins those. at is where a word is among the parts.
func (run idRun) cut(at func(word int) int, words, parts int) (start, end int) {
	last := run.next == words
	switch {
	case run.before < 0 && last:
		return at(0), parts
	case run.before < 0:
		return at(0), at(run.next)
	case last:
		return at(run.before) + 1, parts
	case run.next > run.last+1:
		return at(run.before) + 1, at(run.last) + 1
	}
	return at(run.first-1) + 1, at(run.last) + 1
}

// idRuns are the runs of claim IDs to drop from a phrase. The whole phrase
// decides: on each side a run has its end or a link, as in "<a>Ice</a> and c1",
// and any other word keeps it, as in "c1 and c2 to 4" or "c1 and d from
// <a>Ice</a>". IDs in brackets of their own are no such words, and always go, as
// does a label, "c1: to explain". With no link in the brackets, linked false,
// only those go. A run beside a link that stays, "c1 and [c2] and steam", is
// split as with no link, so that "[c2]" goes with one joiner: taken alone by
// dropClaimIDs, it left "c1 and and steam".
func idRuns(parts []string, words []int, linked bool) []idRun {
	link := func(i int) bool { return isLink(parts[words[i]]) }
	var runs []idRun
	for i := 0; i < len(words); i++ {
		if !claimID.MatchString(parts[words[i]]) {
			continue
		}
		run := runAt(parts, words, i, linked)
		i = run.last
		// A joiner at an end, "to c3", is of words cut off: no list.
		left := run.first == 0 || run.before >= 0 && link(run.before)
		right := run.next == len(words) || link(run.next) || isLabel(parts, words, run)
		if linked && left && right || run.bracketed {
			runs = append(runs, opened(parts, words, run))
		} else if linked {
			runs = append(runs, bracketedRuns(parts, words, run)...)
		}
	}
	return runs
}

// opened is a run with what stays after it moved past the conjunctions and
// colon that go with it, when it opens its phrase (afterIDs).
func opened(parts []string, words []int, run idRun) idRun {
	if run.before < 0 && run.next < len(words) {
		run.next = afterIDs(parts, words, run)
	}
	return run
}

// pointing is whether the word at i points at what follows: "see", "per" or
// "cf.", in any case. "cf" takes its full stop: alone it is as likely an
// abbreviation of something else, "CF [c2] and asthma", whose "and" stays.
func pointing(parts []string, words []int, i int) bool {
	if parts[words[i]] == "." && i > 0 {
		return strings.EqualFold(parts[words[i-1]], "cf")
	}
	word := parts[words[i]]
	return strings.EqualFold(word, "see") || strings.EqualFold(word, "per")
}

// bracketedRuns are the runs in brackets of their own within a run of claim IDs
// that stays, split where they meet bare ones as with no link (runAt).
func bracketedRuns(parts []string, words []int, merged idRun) []idRun {
	var runs []idRun
	for i := merged.first; i <= merged.last; i++ {
		if !claimID.MatchString(parts[words[i]]) {
			continue
		}
		run := runAt(parts, words, i, false)
		i = run.last
		if run.bracketed {
			runs = append(runs, opened(parts, words, run))
		}
	}
	return runs
}

// spaceAfter is whether a part has space after it, past any markup.
func spaceAfter(parts []string, i int) bool {
	for i++; i < len(parts) && markupTag.MatchString(parts[i]); i++ {
	}
	return i < len(parts) && isSpace(parts[i])
}

// isLabel is whether a run names what comes after it, "c1: ". With no space,
// "c1:2", it may be a ratio.
func isLabel(parts []string, words []int, run idRun) bool {
	colon := run.last + 1
	return run.first == 0 && colon < len(words) && parts[words[colon]] == ":" && spaceAfter(parts, words[colon])
}

// afterIDs is the word that what stays begins with, after a run that opens its
// phrase. The conjunctions and the colon between go with the IDs, and so does a
// dash or slash that stands alone before a link, "[c1] – <a>Ice</a>". The rest
// is of the text: "to" in "[c1] to explain", the sign in "[c1] -5 degrees".
func afterIDs(parts []string, words []int, run idRun) int {
	n := conjunctions(parts, words, run.last+1)
	if n >= run.next {
		return run.next
	}
	switch part := parts[words[n]]; {
	case part == ":":
		n++
	case part != "to" && part != "through" && n+1 < len(words) && isLink(parts[words[n+1]]) && spaceAfter(parts, words[n]):
		n++
	}
	return n
}

// runAt is the run of claim IDs that starts at a word. With no link, linked
// false, it ends where IDs in brackets meet bare ones, "c1 and [c2]": only the
// bracketed go then, and a run of both kept "[c2]" with "c1" and dropped it
// alone, its joiner left, "see c1 and and steam". The bare ID is prose then.
func runAt(parts []string, words []int, first int, linked bool) idRun {
	joins := func(i int) bool { return joinPart.MatchString(parts[words[i]]) }
	bracketed := func(i int) bool { return strings.ContainsAny(parts[words[i]][:1], "[(") }
	run := idRun{before: first - 1, first: first, last: first, next: first + 1, bracketed: bracketed(first)}
	for run.before >= 0 && joins(run.before) {
		run.before--
	}
	for run.next < len(words) {
		if claimID.MatchString(parts[words[run.next]]) {
			if !linked && bracketed(run.next) != run.bracketed {
				break
			}
			run.last = run.next
			run.bracketed = run.bracketed && bracketed(run.next)
		} else if !joins(run.next) {
			break
		}
		run.next++
	}
	if run.next == len(words) {
		run.next = min(run.next, run.last+1)
		return run
	}
	// "c1: <a>Ice</a>", and the full stop of "<a>Ice</a>, c1."
	if part := parts[words[run.next]]; part == ":" || part == "." && run.next == len(words)-1 {
		run.next++
	}
	return run
}

// dropHollow drops the inline markup with nothing in it, "<em><strong></strong></em>",
// that a claim ID leaves behind.
func dropHollow(rendered string) string {
	var kept []string
	for _, tok := range htmlToken.FindAllString(rendered, -1) {
		if n := len(kept); n > 0 && markupTag.MatchString(tok) && strings.HasPrefix(tok, "</") && kept[n-1] == "<"+tok[2:] {
			kept = kept[:n-1]
			continue
		}
		kept = append(kept, tok)
	}
	return strings.Join(kept, "")
}

// editSources is a cited report with each of its source groups as edit has it.
// One that a run of markup starts or ends in is left as it is: taking it out, or
// marking it, would part the tags of a pair.
func editSources(cited string, edit func(string) string) string {
	return sourceGroup.ReplaceAllStringFunc(cited, func(links string) string {
		var open []string
		for _, tag := range inlineTag.FindAllString(links, -1) {
			if !strings.HasPrefix(tag, "</") {
				open = append(open, tag)
				continue
			}
			if len(open) == 0 || open[len(open)-1] != "<"+tag[2:] {
				return links
			}
			open = open[:len(open)-1]
		}
		if len(open) > 0 {
			return links
		}
		return edit(links)
	})
}

// cite is rendered report HTML with its source links and without its claim
// IDs (dropIDs). A source group with no link to the web goes, as it does from
// the plain report.
func cite(rendered string) string {
	// After the IDs: "(<a>A</a>, c1)" is only links once its ID is gone.
	return editSources(dropIDs(rendered), func(links string) string {
		if slices.ContainsFunc(href.FindAllStringSubmatch(links, -1), func(m []string) bool { return webHost(m[1]) != "" }) {
			return links
		}
		return ""
	})
}

// webHost is the host of a rendered link's http(s) address, to be read, and ""
// for a link that has none. Whether the rest is a valid address is the page's to
// say: Go's parser and the browser's disagree on some.
func webHost(dest string) string {
	m := webAddress.FindStringSubmatch(html.UnescapeString(dest))
	if m == nil {
		return ""
	}
	host := m[1][strings.LastIndex(m[1], "@")+1:]
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.HasSuffix(host, "]") {
		host = host[:i]
	}
	if plain, err := url.PathUnescape(host); err == nil {
		host = plain
	}
	return strings.ToLower(host)
}

// markSources marks each source group in a cited report, for the page to take
// out: all of them without citations, else those in which it opens no link.
func markSources(cited string) string {
	return editSources(cited, func(links string) string { return `<span class="source-group">` + links + `</span>` })
}

// report renders a run's report for reading: the .json sidecar's Markdown
// without its citations, or with its source links under ?citations=1.
// Goldmark's default renderer omits raw HTML and dangerous link schemes; the
// page applies its own link rule on top.
func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !IsReportName(name) {
		http.Error(w, "report takes a run's .json name from the reports directory", http.StatusBadRequest)
		return
	}
	if code, msg := s.checkRun(name); code != 0 {
		http.Error(w, msg, code)
		return
	}
	report, _, id, err := s.active(name)
	sayRun(w, id)
	if err != nil {
		http.Error(w, err.Error(), runErrorStatus(err))
		return
	}
	// A summarizer that wrote nothing leaves a complete run with an empty
	// report; the page then shows the audit alone. (A failed run writes no
	// sidecar, and a partial one writes a placeholder report.)
	if strings.TrimSpace(report) == "" {
		http.Error(w, "this run has no report", http.StatusNotFound)
		return
	}
	html, err := Markdown(report)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	shown := uncite
	if r.URL.Query().Get("citations") == "1" {
		shown = cite
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, shown(html))
}

// active is Active, or without one the .json's own report.
func (s *Server) active(name string) (md string, info any, id string, err error) {
	if s.Active != nil {
		return s.Active(s.root, name)
	}
	data, err := fs.ReadFile(s.reports, name)
	if err != nil {
		return "", nil, "", err
	}
	var sidecar struct {
		Report string `json:"report"`
	}
	if err := json.Unmarshal(data, &sidecar); err != nil {
		return "", nil, "", fmt.Errorf("%s is not a run's .json", name)
	}
	if s.RunID != nil {
		id = s.RunID(data)
	}
	return sidecar.Report, struct{}{}, id, nil
}

// revision is the run's report in effect, rendered as report does it, with
// which revision it is and its downloads; the original's are the run's own
// files. It takes a replay's path too, as report does.
func (s *Server) revision(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !IsReportName(name) {
		http.Error(w, "revision takes a run's .json name from the reports directory", http.StatusBadRequest)
		return
	}
	if code, msg := s.checkRun(name); code != 0 {
		http.Error(w, msg, code)
		return
	}
	report, info, id, err := s.active(name)
	sayRun(w, id)
	if err != nil {
		http.Error(w, err.Error(), runErrorStatus(err))
		return
	}
	got, err := withReport(info, report)
	if !isRunName(name) {
		// A replay's is for reading: the page can neither edit nor reshape it.
		maps.DeleteFunc(got, func(key string, _ any) bool {
			return key != "html" && key != "cited" && key != "markdown" && key != "images"
		})
	}
	writeResult(w, got, err)
}

// withReport is info, what the page shows of a revision, with its report
// rendered as "html", and as "cited" with its source links, marked, when that
// is not the same. They go together: asked for apart, a save in another tab
// between the two had the page show one revision and copy another.
func withReport(info any, report string) (map[string]any, error) {
	data, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	html, err := Markdown(report)
	read, cited := uncite(html), markSources(cite(html))
	out["html"] = read
	if cited != read {
		out["cited"] = cited
	}
	return out, err
}

// edit is the page's Apply, Discard and Undo on a run's report edit. It
// writes the report's revisions, so it takes JSON only, as a launch does.
func (s *Server) edit(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "edit takes application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		Run      string   `json:"run"`
		Action   string   `json:"action"`
		Proposal string   `json:"proposal"`
		Before   []Before `json:"before"`
		// Loaded is the run the page shows, as its .json came with it.
		Loaded string `json:"loaded"`
	}
	// As much as a question may carry: the notes waiting to be saved have no
	// end while the chat log cannot be written.
	if err := decodeBody(w, r, maxAskBody, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch {
	case !isRunName(req.Run):
		http.Error(w, "edit takes a run's .json name from the reports directory", http.StatusBadRequest)
		return
	case req.Action != "save" && req.Action != "discard" && req.Action != "undo":
		http.Error(w, "edit takes the action save, discard or undo", http.StatusBadRequest)
		return
	case s.Edit == nil:
		http.Error(w, "editing is not available", http.StatusNotImplemented)
		return
	}
	if !s.sameServedRun(req.Run) {
		http.Error(w, "reports directory was moved or replaced; restart drsh serve to edit", http.StatusConflict)
		return
	}
	if code, msg := s.checkRun(req.Run); code != 0 {
		http.Error(w, msg, code)
		return
	}
	got, waiting, err := s.Edit(s.forPage(r.Context(), req.Loaded), req.Run, req.Before, req.Action, req.Proposal)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Edit    any      `json:"edit"`
		Waiting []string `json:"waiting"`
	}{got, waiting})
}

// forPage is the ctx of a question or an edit: ServedRoot and Loaded.
func (s *Server) forPage(ctx context.Context, loaded string) context.Context {
	return context.WithValue(s.withRoot(ctx), loadedRunKey{}, loaded)
}

// withRoot is ctx carrying the open reports directory (ServedRoot).
func (s *Server) withRoot(ctx context.Context) context.Context {
	return context.WithValue(ctx, servedRootKey{}, s.root)
}

// chat serves a run's saved conversation: each turn as written, which the
// page hands back with the next question, and its answer rendered as ask's
// is.
func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !isRunName(name) {
		http.Error(w, "chat takes a run's .json name from the reports directory", http.StatusBadRequest)
		return
	}
	if code, msg := s.checkRun(name); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if s.Chat == nil {
		http.Error(w, "saved questions are not available", http.StatusNotImplemented)
		return
	}
	turns, id, err := s.Chat(s.root, name)
	sayRun(w, id)
	type shown struct {
		Turn
		HTML string `json:"html"`
	}
	out := make([]shown, len(turns))
	for i, t := range turns {
		if err != nil {
			break
		}
		out[i].Turn = t
		out[i].HTML, err = Markdown(t.Answer)
	}
	writeResult(w, out, err)
}

// maxAskBody bounds a question with the conversation before it, of which the
// page sends the latest turns: they outgrow a launch's limit.
const maxAskBody = 1 << 20

// ask answers a question about a finished run and returns the answer as
// written and rendered, its links kept: they are its sources. Like a launch it spends
// model requests, so it takes JSON only; it does not need the run slot, and
// a question can be asked while a run is going.
func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "ask takes application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		Run      string   `json:"run"`
		Question string   `json:"question"`
		Turns    []Turn   `json:"turns"`
		Before   []Before `json:"before"`
		// Loaded is the run the page shows, as its .json came with it.
		Loaded   string `json:"loaded"`
		Proposal string `json:"proposal"`
	}
	if err := decodeBody(w, r, maxAskBody, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch {
	case !isRunName(req.Run):
		http.Error(w, "ask takes a run's .json name from the reports directory", http.StatusBadRequest)
		return
	case strings.TrimSpace(req.Question) == "":
		http.Error(w, "the question is empty", http.StatusBadRequest)
		return
	case s.Ask == nil:
		http.Error(w, "asking is not available", http.StatusNotImplemented)
		return
	}
	if code, msg := s.checkRun(req.Run); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if !s.sameServedRun(req.Run) {
		http.Error(w, "reports directory was moved or replaced; restart drsh serve to ask", http.StatusConflict)
		return
	}
	answer, edit, waiting, err := s.Ask(s.forPage(r.Context(), req.Loaded), req.Run, req.Turns, req.Before, req.Proposal, strings.TrimSpace(req.Question))
	if err != nil && edit == nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// A question that saved an edit and then failed still saved it: the
	// page is told both.
	var failed string
	if err != nil {
		failed = err.Error()
	}
	var out bytes.Buffer
	if err := markdown.Convert([]byte(answer), &out); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The Markdown goes back too: the page returns it as the next question's
	// conversation, and the rendered text alone would lose the cited URLs.
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Answer  string   `json:"answer"`
		HTML    string   `json:"html"`
		Edit    any      `json:"edit,omitempty"`
		Waiting []string `json:"waiting"`
		Error   string   `json:"error,omitempty"`
	}{answer, out.String(), edit, waiting, failed})
}

// sameServedDir reports whether reportsDir still resolves to the same
// directory inode as s.root.
func (s *Server) sameServedDir() bool {
	if s.root == nil || s.reportsDir == "" {
		return true
	}
	rootDir, err := s.root.Stat(".")
	if err != nil {
		return false
	}
	pathDir, err := os.Stat(s.reportsDir)
	return err == nil && os.SameFile(rootDir, pathDir)
}

// sameServedRun reports whether reportsDir/name still resolves to the exact
// same file inode as s.root/name. Ask and Edit open the reports directory by
// path, so if the reports directory was moved or replaced while serve is
// running they are rejected with 409 rather than touching a replacement run.
func (s *Server) sameServedRun(name string) bool {
	if !s.sameServedDir() {
		return false
	}
	if s.root == nil || s.reportsDir == "" {
		return true
	}
	a, err := s.root.Stat(name)
	if err != nil {
		return true // let the handler return its normal missing-file error
	}
	b, err := os.Stat(filepath.Join(s.reportsDir, name))
	return err == nil && os.SameFile(a, b)
}

const (
	kbDefaultLimit = 10
	kbMaxLimit     = 100
)

func parseKBLimit(raw string) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return kbDefaultLimit, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 || n > kbMaxLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", kbMaxLimit)
	}
	return n, nil
}

// parseKBFilter reads a search's filters, since and until as a listing's (see
// parseRunFilter). The hook parses the sites.
func parseKBFilter(q url.Values, now time.Time) (KBFilter, error) {
	f := KBFilter{Domains: q["domains"]}
	var err error
	if f.Cited, err = boolParam(q, "cited"); err != nil {
		return f, err
	}
	if f.FullText, err = boolParam(q, "full_text"); err != nil {
		return f, err
	}
	if f.Latest, err = boolParam(q, "latest"); err != nil {
		return f, err
	}
	f.Since, f.Until, err = periodParams(q, now)
	return f, err
}

func writeResult(w http.ResponseWriter, got any, err error) {
	if err != nil {
		var se *StatusError
		if errors.As(err, &se) {
			http.Error(w, se.Error(), se.Code)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(got)
}

func (s *Server) kbSearch(w http.ResponseWriter, r *http.Request) {
	if s.KBSearch == nil {
		http.Error(w, "knowledge base search is not available", http.StatusNotImplemented)
		return
	}
	if !s.sameServedDir() {
		http.Error(w, "reports directory was moved or replaced; restart drsh serve", http.StatusConflict)
		return
	}
	limit, err := parseKBLimit(r.URL.Query().Get("limit"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	filter, err := parseKBFilter(r.URL.Query(), time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" && !filter.Latest {
		http.Error(w, "query q is required without latest=true", http.StatusBadRequest)
		return
	}
	got, err := s.KBSearch(r.Context(), q, limit, filter)
	writeResult(w, got, err)
}

func (s *Server) kbShow(w http.ResponseWriter, r *http.Request) {
	if s.KBShow == nil {
		http.Error(w, "knowledge base show is not available", http.StatusNotImplemented)
		return
	}
	if !s.sameServedDir() {
		http.Error(w, "reports directory was moved or replaced; restart drsh serve", http.StatusConflict)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "capture id is required", http.StatusBadRequest)
		return
	}
	got, err := s.KBShow(r.Context(), id)
	writeResult(w, got, err)
}

func (s *Server) kbCheck(w http.ResponseWriter, r *http.Request) {
	if s.KBCheck == nil {
		http.Error(w, "knowledge base check is not available", http.StatusNotImplemented)
		return
	}
	if !s.sameServedDir() {
		http.Error(w, "reports directory was moved or replaced; restart drsh serve", http.StatusConflict)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		http.Error(w, "question q is required", http.StatusBadRequest)
		return
	}
	limit, err := parseKBLimit(r.URL.Query().Get("limit"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	got, err := s.KBCheck(r.Context(), q, limit)
	writeResult(w, got, err)
}

// kbCapture names the capture of one source of the run the page shows. The
// response says which run that is, as the page's may have been written over.
func (s *Server) kbCapture(w http.ResponseWriter, r *http.Request) {
	if s.KBCapture == nil {
		http.Error(w, "knowledge base capture is not available", http.StatusNotImplemented)
		return
	}
	if !s.sameServedDir() {
		http.Error(w, "reports directory was moved or replaced; restart drsh serve", http.StatusConflict)
		return
	}
	run, url := r.URL.Query().Get("run"), r.URL.Query().Get("url")
	if run == "" || url == "" {
		http.Error(w, "run and url are required", http.StatusBadRequest)
		return
	}
	got, err := s.KBCapture(r.Context(), run, url)
	if err == nil && s.RunID != nil {
		if data, err := fs.ReadFile(s.reports, run); err == nil {
			sayRun(w, s.RunID(data))
		}
	}
	writeResult(w, got, err)
}

// plan answers the review's edits with the plan as the run would take it.
func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "plan takes application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		Plan  json.RawMessage `json:"plan"`
		Key   string          `json:"key"`
		Value string          `json:"value"`
		// Run is the start time of the run that made the plan, which the
		// page names it by: the review_cost event says which plan it is for.
		Run string `json:"run"`
		Caps
	}
	if err := decodeBody(w, r, maxAskBody, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := req.check(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.Plan == nil {
		http.Error(w, "plan editing is not available", http.StatusNotImplemented)
		return
	}
	got, err := s.editPlan(r.Context(), req.Run, req.Plan, req.Key, req.Value, req.Caps)
	if errors.Is(err, errReviewOver) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	var unseen ImageCheckError
	if errors.As(err, &unseen) {
		w.Header().Set(imageCheckHeader, "failed")
	}
	if err != nil && got == nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(struct {
			Error string `json:"error"`
			Plan  any    `json:"plan"`
		}{err.Error(), got})
		return
	}
	_ = json.NewEncoder(w).Encode(got)
}

// errReviewOver refuses a check of a plan whose review a launch ended while
// the check waited: what it spent would be in no run.
var errReviewOver = errors.New("a run was started: this plan is no longer under review")

// editPlan is s.Plan for the plan run made. An edit that sets something can
// check the model's vision, which spends: those go one at a time, each from
// what the ones before it left the plan at, whichever tab made them.
func (s *Server) editPlan(ctx context.Context, run string, plan json.RawMessage, key, value string, caps Caps) (any, error) {
	if key == "" {
		return s.Plan(ctx, plan, key, value, caps)
	}
	s.mu.Lock()
	stamp := s.stamp
	s.mu.Unlock()
	release, err := s.holdReview(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	s.mu.Lock()
	// The plan's own run can hold the slot a moment past its done line, with
	// the review already on screen; any other run there is a launch.
	over := s.stamp != stamp || s.cancel != nil && run != s.stamp
	s.mu.Unlock()
	if over {
		return nil, errReviewOver
	}
	got, err := s.Plan(ctx, withCost(plan, s.reviewSpending(run)), key, value, caps)
	if spent, ok := got.(PlanSpent); ok {
		s.reviewSpent(run, spent.Cost)
		got = spent.Plan
	}
	return got, err
}

// holdReview waits for the review's check or launch before this one, until
// ctx ends; release lets the next go.
func (s *Server) holdReview(ctx context.Context) (release func(), err error) {
	select {
	case s.reviewing <- struct{}{}:
		return func() { <-s.reviewing }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// reviewSpending is the cost the review of run's plan has left it at, nil
// when no check of it spent or the stream is another run's.
func (s *Server) reviewSpending(run string) json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run != s.stamp {
		return nil
	}
	return s.reviewCost
}

// withCost is body, a plan or answers, at cost; as it was with either
// missing, or when it is no object, which is its reader's to refuse.
func withCost(body, cost json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if len(body) == 0 || cost == nil || json.Unmarshal(body, &fields) != nil || fields == nil {
		return body
	}
	fields["cost"] = cost
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return out
}

// reviewSpent keeps cost as what the review of run's plan has left it at,
// and adds it to the stream after that run, for every tab and reload to
// take. Not once the stream is another run's: that plan is gone from it.
func (s *Server) reviewSpent(run string, cost any) {
	raw, err := json.Marshal(cost)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil || run == "" || run != s.stamp {
		return
	}
	s.reviewCost = raw
	s.appendReviewCostLocked(raw)
}

func (s *Server) appendReviewCostLocked(cost json.RawMessage) {
	line, _ := json.Marshal(struct {
		Type string          `json:"type"`
		Plan string          `json:"plan"`
		Cost json.RawMessage `json:"cost"`
	}{"review_cost", s.stamp, cost})
	s.appendLocked(line)
}

func (s *Server) vision(w http.ResponseWriter, r *http.Request) {
	if s.Vision != nil {
		if err := s.Vision(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// stop cancels the active run. With ?launch= it cancels that launch and no
// other, also when the launch has yet to arrive: of two tabs launching at
// once, the refused one's cancel stopped the other's run.
func (s *Server) stop(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("launch")
	s.mu.Lock()
	cancel := s.cancel
	if id != "" && (cancel == nil || id != s.launchID) {
		cancel = nil
		s.cancelled = append(s.cancelled, id)
		s.cancelled = s.cancelled[max(0, len(s.cancelled)-maxCancelled):]
	}
	s.mu.Unlock()
	if cancel == nil {
		http.Error(w, "that run is not active", http.StatusConflict)
		return
	}
	cancel()
	w.WriteHeader(http.StatusAccepted)
}

// Write takes the run's JSONL output. A line can arrive in pieces (the JSONL
// sink writes the object and its newline separately), so only whole lines
// reach the buffer.
func (s *Server) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partial = append(s.partial, p...)
	for {
		i := bytes.IndexByte(s.partial, '\n')
		if i < 0 {
			return len(p), nil
		}
		s.appendLocked(bytes.Clone(s.partial[:i]))
		s.partial = s.partial[i+1:]
	}
}

func (s *Server) appendLocked(line []byte) {
	s.lines = append(s.lines, line)
	if len(s.lines) > s.max {
		s.lines = s.lines[1:]
		s.base++
	}
	s.signalLocked()
}

// signalLocked wakes every stream.
func (s *Server) signalLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// since returns the lines after cursor, the id of the first, whether lines
// between the cursor and them were dropped, the launch being prepared if any,
// and the channel that signals the next change. A cursor from an earlier run, a malformed one, or one ahead of
// the stream (a counter from another process) starts at the current run.
func (s *Server) since(cursor int64) (lines [][]byte, from int64, gap bool, preparing string, changed <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.base + int64(len(s.lines))
	from = cursor + 1
	if from < s.start || from > next {
		from = s.start
	}
	if from < s.base {
		from, gap = s.base, true
	}
	if s.preparing {
		preparing = s.launchID
	}
	return slices.Clone(s.lines[from-s.base:]), from, gap, preparing, s.changed
}

// events streams the current run as SSE, resuming after Last-Event-ID.
// A cursor whose lines were already dropped gets an explicit gap event, never
// a stream that silently starts in the middle: the page cannot rebuild the
// frame from a partial history and says so.
//
// With ?watch=<id> it streams that run of the live spool instead
// (watchEvents).
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	if id := r.URL.Query().Get("watch"); id != "" {
		s.watchEvents(w, r, id)
		return
	}
	s.stream(w, r)
}

// stream writes the buffer to w as it grows, until r ends.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	cursor, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if err != nil {
		cursor = -1
	}
	// The buffer is empty only before this process's first run. A tab that
	// reconnects to it after a restart still shows the old process's run as
	// live, and nothing else in the stream would tell it otherwise.
	s.mu.Lock()
	idle := len(s.lines) == 0
	s.mu.Unlock()
	if idle {
		_, _ = io.WriteString(w, "event: idle\ndata: {}\n\n")
	}
	ping := time.NewTicker(ssePing)
	defer ping.Stop()
	told := ""
	for {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		lines, from, gap, preparing, changed := s.since(cursor)
		if gap {
			_, _ = io.WriteString(w, "event: gap\ndata: {}\n\n")
		}
		for i, ln := range lines {
			_, _ = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", from+int64(i), ln)
		}
		if len(lines) > 0 {
			cursor = from + int64(len(lines)) - 1
		}
		// After the lines: they are the run before it. Without an id, as it
		// is no part of a run to resume from.
		if preparing != told {
			told = preparing
			data, _ := json.Marshal(map[string]string{"launch": preparing})
			_, _ = fmt.Fprintf(w, "event: preparing\ndata: %s\n\n", data)
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-changed:
		case <-ping.C:
			// A comment line, which the page ignores: a peer that is gone
			// is found out by the write failing.
			_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}

// reportFiles is the reports directory, as the page links into it.
func (s *Server) reportFiles() http.Handler {
	files := plainTypes(http.StripPrefix("/reports/", http.FileServerFS(noChatLogs{s.reports})))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.serveImage(w, r, strings.TrimPrefix(r.URL.Path, "/reports/")) {
			return
		}
		files.ServeHTTP(w, r)
	})
}

// sayRun has a response say which run it is of, by its RunID: the page puts a
// run together from several, and another can be written over it between them.
func sayRun(w http.ResponseWriter, id string) {
	if id != "" {
		w.Header().Set("X-Drsh-Run", id)
	}
}

// runFile serves a file directly in the reports directory, or a replay's when
// the page asks for it by its path as one name. A run's .json says
// which run it is, read from the bytes sent: asked for on its own, it could
// be that of a run written over the one the page got. It is not cached, as a
// file of the same second would pass for the one the page has.
func (s *Server) runFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.serveImage(w, r, name) {
		return
	}
	if fi, err := fs.Stat(s.reports, name); s.RunID != nil && IsReportName(name) && err == nil && fi.Mode().IsRegular() {
		if data, err := fs.ReadFile(s.reports, name); err == nil {
			sayRun(w, s.RunID(data))
			if s.isReplay(name, bytes.NewReader(data)) {
				w.Header().Set("X-Drsh-Replay", "true")
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
			return
		}
	}
	s.reportFiles().ServeHTTP(w, r)
}

// noChatLogs is the reports directory without its chat logs. The page reads
// one through GET /api/chat, which refuses a symlink in its place; the file
// server would follow it.
type noChatLogs struct{ fs.FS }

func (n noChatLogs) Open(name string) (fs.File, error) {
	if strings.HasSuffix(strings.ToLower(name), ".chat.jsonl") {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return n.FS.Open(name)
}

// plainTypes serves the reports directory with its types taken as given
// and an SVG held to drawing: a chart opened on its own, outside the page's
// <img>, is a document that could run script or load from elsewhere, and
// the program's charts do neither, so no SVG served from here may.
func plainTypes(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasSuffix(strings.ToLower(r.URL.Path), ".svg") {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		}
		h.ServeHTTP(w, r)
	})
}
