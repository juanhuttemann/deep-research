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
	"io"
	"io/fs"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/netip"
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
}

// checkpointSuffix ends the file an interrupted run left in the reports
// directory, the one Resume names.
const checkpointSuffix = ".partial.json"

// isCheckpoint reports whether name is a checkpoint directly in the reports
// directory: a bare file name, so a request cannot name a path elsewhere.
func isCheckpoint(name string) bool {
	return strings.HasSuffix(name, checkpointSuffix) && path.Base(name) == name && !strings.ContainsAny(name, `/\`)
}

// isRunName reports whether name is a finished run's .json directly in the
// reports directory: a bare file name, and not a checkpoint or a trace,
// which hold no report.
func isRunName(name string) bool {
	return strings.HasSuffix(name, ".json") && path.Base(name) == name && !strings.ContainsAny(name, `/\`) &&
		!isCheckpoint(name) && !strings.HasSuffix(name, ".trace.json")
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

// ServedRoot is the open reports directory attached to ctx for a reshape
// (Server.begin), a question or an edit, which save there, or nil: the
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
	RunID     RunIDFunc
	Info      InfoFunc
	Plan      PlanFunc
	Edit      EditFunc
	Active    ActiveFunc
	KBSearch  KBSearchFunc
	KBShow    KBShowFunc
	KBCheck   KBCheckFunc
	Models    ModelsFunc
	SetModel  SetModelFunc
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
}

// KBSearchFunc searches saved captures in the reports directory.
type KBSearchFunc func(ctx context.Context, query string, limit int) (any, error)

// KBShowFunc resolves one saved capture by full or short ID.
type KBShowFunc func(ctx context.Context, id string) (any, error)

// KBCheckFunc lists exact and related earlier runs for a question.
type KBCheckFunc func(ctx context.Context, question string, limit int) (any, error)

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
// not again in the page. Any JSON-encodable value.
type PlanFunc func(plan json.RawMessage, key, value string) (any, error)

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
	// RunID goes with each .json served; nil leaves it out.
	RunID RunIDFunc
	// Info describes the configured setup; nil serves an empty object.
	Info InfoFunc
	// Plan re-derives an edited plan; nil refuses.
	Plan PlanFunc
	// Edit applies the page's edit buttons; nil refuses them.
	Edit EditFunc
	// Active is the report in effect; nil serves the run's own.
	Active ActiveFunc
	// KBSearch, KBShow and KBCheck back /api/kb/*; nil refuses each.
	KBSearch KBSearchFunc
	KBShow   KBShowFunc
	KBCheck  KBCheckFunc
	// Models and SetModel back the model menu; nil refuses each.
	Models   ModelsFunc
	SetModel SetModelFunc
	// Pin is Hooks.Pin; nil leaves the context as it is.
	Pin func(ctx context.Context) context.Context
	// Locked probes whether a checkpoint in root is owned by an active run.
	Locked func(root *os.Root, name string) bool
	// Lock acquires a checkpoint's OS lock in root for resume or discard.
	Lock func(root *os.Root, name string) (held any, release func(removeLock bool), busy bool, err error)
	// remove deletes a file in the reports directory: a discarded
	// checkpoint. Nil refuses every discard.
	remove func(name string) error
	ctx    context.Context
	max    int

	mu     sync.Mutex
	cancel context.CancelFunc // nil when no run is active
	// preparing is whether the active run waits for Pin, not yet announced.
	preparing bool
	launchID  string // the active run's Request.Launch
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
		start: seed, base: seed, changed: make(chan struct{})}
}

// Handler routes the page, the stream and the two controls.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /api/runs", s.runs)
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/models", s.models)
	mux.HandleFunc("POST /api/model", s.setModel)
	mux.HandleFunc("DELETE /api/runs/{name}", s.discard)
	mux.HandleFunc("POST /api/run", s.launch)
	mux.HandleFunc("POST /api/cancel", s.stop)
	mux.HandleFunc("GET /api/report/{name}", s.report)
	mux.HandleFunc("GET /api/compare/{name}", s.compare)
	mux.HandleFunc("POST /api/ask", s.ask)
	mux.HandleFunc("GET /api/chat/{name}", s.chat)
	mux.HandleFunc("POST /api/edit", s.edit)
	mux.HandleFunc("GET /api/revision/{name}", s.revision)
	mux.HandleFunc("POST /api/plan", s.plan)
	mux.HandleFunc("GET /api/kb/search", s.kbSearch)
	mux.HandleFunc("GET /api/kb/show", s.kbShow)
	mux.HandleFunc("GET /api/kb/check", s.kbCheck)
	mux.HandleFunc("GET /reports/{name}", s.runFile)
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
	s := New(ctx, root.FS(), run)
	s.root = root
	s.reportsDir = reports
	s.remove = root.Remove
	s.RunID = h.RunID
	s.Ask, s.Chat, s.LastAsked, s.Info, s.Plan, s.Edit, s.Active = h.Ask, h.Chat, h.LastAsked, h.Info, h.Plan, h.Edit, h.Active
	s.KBSearch, s.KBShow, s.KBCheck = h.KBSearch, h.KBShow, h.KBCheck
	s.Models, s.SetModel = h.Models, h.SetModel
	s.Pin, s.Locked, s.Lock = h.Pin, h.Locked, h.Lock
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
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	// localhost, whatever the bind: localOnly refuses any other name or peer.
	url := fmt.Sprintf("http://localhost:%d", ln.Addr().(*net.TCPAddr).Port)
	// No ReadTimeout or WriteTimeout: a question and the event stream run
	// for minutes, and either one cancels a request that outlives it. Bodies
	// are read under a deadline of their own (decodeBody), the stream writes
	// under one per write (events), and an idle keep-alive is closed.
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	if ready != nil {
		ready(url)
	}
	return srv.Serve(ln)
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
	Name        string    `json:"name"`
	Modified    time.Time `json:"modified"`
	Interrupted bool      `json:"interrupted,omitempty"`
	// Title is the report's headline, "" for a run with none (older and
	// instant runs, checkpoints): the page reads the file name back then.
	Title string `json:"title,omitempty"`
	// Number is the run's among the runs of its question, when there are
	// several: 1 for "<slug>.json", N for a rerun's "<slug>-N.json". It is
	// counted over the whole directory, before the listing is cut to 50.
	Number int `json:"number,omitempty"`
	// Replay marks a run in the replay directory, which only compare lists.
	Replay bool `json:"replay,omitempty"`
	// question is what the run was asked, for a search; not sent.
	question string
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
			if parts[i] = slugRun.FindStringSubmatch(r.Name); parts[i] != nil {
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
// cut to 50: a filter in the page would never see a run past the cut.
func (s *Server) runs(w http.ResponseWriter, r *http.Request) {
	out, err := s.listRuns()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if words := strings.Fields(strings.ToLower(r.URL.Query().Get("q"))); len(words) > 0 {
		out = s.searchRuns(out, words)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out[:min(len(out), 50)])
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
	active := s.cancel != nil
	s.mu.Unlock()
	out := []run{}
	for _, e := range entries {
		name := e.Name()
		interrupted := isCheckpoint(name)
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".trace.json") ||
			(interrupted && (!e.Type().IsRegular() || active || s.checkpointLocked(name))) {
			continue
		}
		if info, err := e.Info(); err == nil {
			r := run{Name: name, Modified: info.ModTime(), Interrupted: interrupted}
			if interrupted {
				if !s.validCheckpoint(name) {
					continue
				}
			} else {
				h, ok := s.runHead(name)
				if !ok {
					continue
				}
				r.Title, r.question = h.title, h.question
				r.Modified = s.lastAsked(name, r.Modified)
			}
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b run) int { return b.Modified.Compare(a.Modified) })
	// Numbered before any search or cut, so a run keeps its number in both.
	numberRuns(out)
	return out, nil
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
	if req.Resume != "" && !isCheckpoint(req.Resume) {
		http.Error(w, "resume takes a checkpoint name from the reports directory", http.StatusBadRequest)
		return
	}
	if req.Resume != "" && req.Refine != "" {
		http.Error(w, "refine changes a plan: a resumed run has its own", http.StatusBadRequest)
		return
	}
	if len(req.Revisit) > 0 && (req.Resume != "" || len(req.Plan) > 0) {
		http.Error(w, "revisit chooses pages for a new plan; a plan or checkpoint carries its own", http.StatusBadRequest)
		return
	}
	if req.Reshape != "" {
		if code, msg := s.checkReshape(req); code != 0 {
			http.Error(w, msg, code)
			return
		}
	}
	// A change to a plan ends at the plan; the page reads which step it is
	// from the start line.
	req.PlanOnly = req.PlanOnly || req.Refine != ""
	if req.Launch == "" {
		req.Launch = rand.Text()
	}
	if code, msg := s.begin(req); code != 0 {
		http.Error(w, msg, code)
		return
	}
	w.WriteHeader(http.StatusAccepted)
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
	if s.cancel != nil {
		return nil, nil, http.StatusConflict, "a run is already active"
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
	if req.Reshape != "" && s.root != nil {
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
	// The first line of every run, so a tab showing the last one knows to
	// clear it; it carries what was asked, which no ui event repeats. Not an
	// edited plan: the run's plan event carries that, and a 64 KB request
	// body would make this the longest line the buffer keeps.
	shown := req
	shown.Plan = nil
	start, _ := json.Marshal(struct {
		Type string    `json:"type"`
		Time time.Time `json:"time"`
		Request
	}{"start", time.Now(), shown})
	s.appendLocked(start)
}

// discard deletes an interrupted run's checkpoint: the work it saved is given
// up. Only a checkpoint, and not while a run is active, which may be the one
// writing it.
func (s *Server) discard(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !isCheckpoint(name) || s.remove == nil {
		http.Error(w, "only an interrupted run's checkpoint can be discarded", http.StatusBadRequest)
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

// The report view is for reading; the audit beside it keeps every source. So
// citations come out, and out of the rendered HTML, not the Markdown: there a
// link's destination is an attribute and "<" and ">" are escaped everywhere
// else, so a pattern can only match what the reader sees. Rewriting the
// Markdown cut "(c1)" out of a URL and a code sample.
var (
	// citeGroup is parentheses holding only links: "(<a>a</a>, <a>b</a>)",
	// joined by ",", ";" or "and" as prose joins them, labels with markup or
	// not. The "<" that opens a link cannot occur in an attribute or in code.
	// A label is anything but "</a": a lazy .*? ran on to a later link and
	// took the prose between, "(A argues this, while B)", with it.
	// ponytail: a group joined by any other word ("or", "see") stays in; add
	// it here if reports write it.
	citeGroup = regexp.MustCompile(`\s*\((?:\s*(?:and\s+)?<a\b[^>]*>(?:[^<]|<[^/]|</[^a])*</a>\s*[,;]?)+\s*\)`)
	// claimIDs are claim IDs the summarizer left in, "[c4, c6]" or "(c1)".
	claimIDs = regexp.MustCompile(`\s*[\[(]c\d+(?:\s*(?:[,;]|and)\s*c\d+)*[\])]`)
	// htmlToken is a tag, or the text between two. Every byte is in some
	// token, an unclosed "<" included, so joining them loses nothing.
	htmlToken = regexp.MustCompile(`<[^>]*>?|[^<]+`)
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

// uncite drops the citations from rendered report HTML: the source groups
// wherever they are, the claim IDs only in text outside code.
func uncite(html string) string {
	var out strings.Builder
	code := 0
	for _, tok := range htmlToken.FindAllString(citeGroup.ReplaceAllString(html, ""), -1) {
		switch {
		case strings.HasPrefix(tok, "<code") || strings.HasPrefix(tok, "<pre"):
			code++
		case tok == "</code>" || tok == "</pre>":
			code--
		case tok[0] != '<' && code == 0:
			tok = claimIDs.ReplaceAllString(tok, "")
		}
		out.WriteString(tok)
	}
	return out.String()
}

// report renders a run's report for reading: the .json sidecar's Markdown
// without its citations. Goldmark's default renderer omits raw HTML and
// dangerous link schemes; the page applies its own link rule on top.
func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !isReportName(name) {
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
	var out bytes.Buffer
	if err := markdown.Convert([]byte(report), &out); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, uncite(out.String()))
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
	if !isReportName(name) {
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
		maps.DeleteFunc(got, func(key string, _ any) bool { return key != "html" && key != "markdown" })
	}
	writeResult(w, got, err)
}

// withReport is info, what the page shows of a revision, with its report
// rendered as "html". They go together: asked for apart, a save in another tab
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
	out["html"] = uncite(html)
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
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		http.Error(w, "query q is required", http.StatusBadRequest)
		return
	}
	limit, err := parseKBLimit(r.URL.Query().Get("limit"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	got, err := s.KBSearch(r.Context(), q, limit)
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
	}
	if err := decodeBody(w, r, maxAskBody, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.Plan == nil {
		http.Error(w, "plan editing is not available", http.StatusNotImplemented)
		return
	}
	got, err := s.Plan(req.Plan, req.Key, req.Value)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(got)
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
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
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
	return plainTypes(http.StripPrefix("/reports/", http.FileServerFS(noChatLogs{s.reports})))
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
	if fi, err := fs.Stat(s.reports, name); s.RunID != nil && isReportName(name) && err == nil && fi.Mode().IsRegular() {
		if data, err := fs.ReadFile(s.reports, name); err == nil {
			sayRun(w, s.RunID(data))
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
			return
		}
	}
	s.reportFiles().ServeHTTP(w, r)
}

// noChatLogs is the reports directory without its chat logs. The page reads
// one through GET /api/chat, which refuses a symlink or a named pipe in its
// place; the file server would follow the one and wait on the other.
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
