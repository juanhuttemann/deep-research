package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/live"
)

// Watching a run serve did not start: one a harness (the Claude Code skill,
// the Pi extension, a script) started with --jsonl and live_runs on, whose
// events drsh copies to the live spool (package live). Serve shows it in the
// same live frame and finished view as its own, read-only: it can neither
// cancel the run, which is another process, nor answer questions about it
// with the model the run used, which lived in the harness.

// watchPrefix names a watched run's files, "live/<id>/<file>", as
// "replay/<file>" names a replay's: one validated level, never a path.
const watchPrefix = "live/"

// spoolEvery is how often an idle serve looks for a run to watch, and
// tailEvery how often a watched run's events are read for new lines.
const (
	spoolEvery = 2 * time.Second
	tailEvery  = 250 * time.Millisecond
)

// watchingOff answers a request to watch with live_runs off.
const watchingOff = "watching runs is off: set live_runs to true"

// watchedLaunch is the launch id a watched run is shown under, which the
// page's Stop watching sends back as a cancel names its launch.
func watchedLaunch(id string) string { return "watch-" + id }

// liveName splits a watched run's file name, "live/<id>/<file>", into the
// run's spool id and the file's name in its reports folder: a bare one, or
// one in the run's own folder there, "<stem>/<file>".
func liveName(name string) (id, file string, ok bool) {
	rest, ok := strings.CutPrefix(name, watchPrefix)
	if !ok {
		return "", "", false
	}
	id, file, ok = strings.Cut(rest, "/")
	if !ok || !live.ValidID(id) {
		return "", "", false
	}
	base := file
	if dir, inner, nested := strings.Cut(file, "/"); nested {
		if !isRunFolder(dir) {
			return "", "", false
		}
		base = inner
	}
	if base == "" || base == "." || base == ".." || path.Base(base) != base || strings.ContainsAny(base, `/\`) {
		return "", "", false
	}
	return id, file, true
}

// liveServer is a read-only server on run id's reports folder, which the
// spool registered: only a folder named by a manifest in it is ever opened,
// and once the run is pruned its folder is closed again.
func (s *Server) liveServer(id string) (*Server, error) {
	if s.liveDir == "" {
		return nil, fs.ErrNotExist
	}
	e, err := live.Find(s.liveDir, id)
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if err != nil {
		if sub := s.subs[id]; sub != nil {
			_ = sub.root.Close()
			delete(s.subs, id)
		}
		return nil, fs.ErrNotExist
	}
	if sub := s.subs[id]; sub != nil {
		return sub, nil
	}
	root, err := os.OpenRoot(e.Reports)
	if err != nil {
		return nil, err
	}
	sub := New(s.ctx, servedFS{root}, nil)
	sub.root, sub.reportsDir = root, e.Reports
	sub.RunID, sub.Active = s.RunID, s.Active
	if s.subs == nil {
		s.subs = map[string]*Server{}
	}
	s.subs[id] = sub
	return sub, nil
}

// onLive routes a request that names a watched run's file to the server on
// that run's folder, with the name made bare there, and any other to s.
func (s *Server) onLive(h func(*Server, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, file, ok := liveName(r.PathValue("name"))
		if !ok {
			h(s, w, r)
			return
		}
		sub, err := s.liveServer(id)
		if err != nil {
			http.Error(w, "no such watched run", http.StatusNotFound)
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path, r2.URL.RawPath = "/reports/"+file, ""
		r2.SetPathValue("name", file)
		h(sub, w, r2)
	}
}

// liveRun is a run in the spool as the page's Live runs list shows it.
type liveRun struct {
	ID       string    `json:"id"`
	Question string    `json:"question"`
	Started  time.Time `json:"started"`
	Watching bool      `json:"watching,omitempty"`
}

// liveRuns lists the runs in the spool that are still going, newest first,
// empty when live_runs is off.
func (s *Server) liveRuns(w http.ResponseWriter, _ *http.Request) {
	out := []liveRun{}
	entries, err := s.spool()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	watching := s.watching
	s.mu.Unlock()
	for _, e := range entries {
		if e.Live {
			out = append(out, liveRun{ID: e.ID, Question: e.Question, Started: e.Started, Watching: e.ID == watching})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) spool() ([]live.Entry, error) {
	if s.liveDir == "" {
		return nil, nil
	}
	return live.List(s.liveDir)
}

// watch attaches to the run the page picked from its Live runs.
func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "watch takes application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeBody(w, r, 4<<10, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if code, msg := s.attach(req.ID, false); code != 0 {
		http.Error(w, msg, code)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// watchEvents streams run id of the spool to one page, /?watch=<id>, from
// its first event to its done line, whether the run is still going or ended.
// It takes no run slot: serve's own runs, its automatic attach and other
// watched runs cannot replace what that page shows, nor it theirs. Every
// connection reads the spool from the start, so a page that reconnects gets
// the whole run again behind a new start line.
func (s *Server) watchEvents(w http.ResponseWriter, r *http.Request, id string) {
	r = r.Clone(r.Context())
	r.Header.Del("Last-Event-ID")
	own := New(r.Context(), s.reports, nil)
	own.liveDir = s.liveDir
	// The spool has every event, and a page opened late is to get them all.
	own.max = math.MaxInt
	if code, msg := own.attach(id, false); code != 0 {
		http.Error(w, msg, code)
		return
	}
	s.leaveToPage(id)
	own.stream(w, r)
}

// leaveToPage keeps the automatic attach off run id, which has a page of its
// own: "stop watching" there opens the start screen, and that would have
// shown the same run again.
func (s *Server) leaveToPage(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[id] = true
}

// openRun opens the page of the spooled run whose files go to the reports
// folder named, for a program that started the run and knows it by that
// folder (the Pi extension). It answers with the page's URL and whether a
// browser was opened on it: a machine with none (SSH) is no error, the
// caller shows the URL.
func (s *Server) openRun(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "open takes application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		Reports string `json:"reports"`
	}
	if err := decodeBody(w, r, 16<<10, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !filepath.IsAbs(req.Reports) {
		http.Error(w, "reports takes an absolute path", http.StatusBadRequest)
		return
	}
	if s.liveDir == "" {
		http.Error(w, watchingOff, http.StatusNotImplemented)
		return
	}
	entries, err := s.spool()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Newest first: a folder that took several runs is asked for its last.
	i := slices.IndexFunc(entries, func(e live.Entry) bool { return sameFolder(e.Reports, req.Reports) })
	if i < 0 {
		http.Error(w, "no run of that folder in the live spool", http.StatusNotFound)
		return
	}
	s.leaveToPage(entries[i].ID)
	var out struct {
		URL    string `json:"url"`
		Opened bool   `json:"opened"`
	}
	// localOnly let the request in, so its Host is this machine's.
	out.URL = "http://" + r.Host + "/?watch=" + entries[i].ID
	if s.Open != nil {
		// Why a browser did not open changes nothing for the caller.
		out.Opened, _ = s.Open(out.URL)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// sameFolder reports whether a and b name one folder, through a link too.
func sameFolder(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// attach shows run id from the spool in the run slot: a start line of its
// own, then the run's events from its first, read as they are written. auto
// is the idle serve's own attach, which leaves alone a run already watched
// or left. The slot is held until the run's done line, or until the page
// stops watching; launches are refused meanwhile, as during a run.
func (s *Server) attach(id string, auto bool) (int, string) {
	if s.liveDir == "" {
		return http.StatusNotImplemented, watchingOff
	}
	e, err := live.Find(s.liveDir, id)
	if err != nil {
		return http.StatusNotFound, "no such run in the live spool"
	}
	f, err := live.Events(s.liveDir, id)
	if err != nil {
		return http.StatusNotFound, "no such run in the live spool"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case auto && s.seen[id]:
		_ = f.Close()
		return http.StatusConflict, "already watched"
	case s.cancel != nil || s.deleting:
		_ = f.Close()
		return http.StatusConflict, "a run is already active"
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.cancel, s.launchID, s.watching = cancel, watchedLaunch(id), id
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[id] = true
	s.announceWatchLocked(e)
	go s.tail(ctx, id, f, func() {
		s.mu.Lock()
		s.cancel, s.watching = nil, ""
		s.signalLocked()
		s.mu.Unlock()
		cancel()
	})
	return 0, ""
}

// announceWatchLocked clears the last run's events and writes the watched
// run's start line: what it asks and the spool id the page names its files
// by. The run's own stream has no start line, which serve writes for its own
// launches from the request.
func (s *Server) announceWatchLocked(e live.Entry) {
	s.preparing = false
	s.start = s.base + int64(len(s.lines))
	s.base, s.lines, s.partial = s.start, nil, nil
	s.stamp, s.reviewCost = "", nil
	start, _ := json.Marshal(struct {
		Type     string    `json:"type"`
		Time     time.Time `json:"time"`
		Launch   string    `json:"launch"`
		Question string    `json:"question,omitempty"`
		Watch    string    `json:"watch"`
	}{"start", e.Started, watchedLaunch(e.ID), e.Question, e.ID})
	s.appendLocked(start)
}

// tail copies run id's events into the buffer until its done line. A run
// whose process ended without one (killed) gets a failed done line, and a
// stop from the page a "left" one, so no tab waits on a run that will say
// nothing more.
func (s *Server) tail(ctx context.Context, id string, f *os.File, release func()) {
	defer release()
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	var line []byte
	ended := false
	for {
		chunk, err := r.ReadBytes('\n')
		line = append(line, chunk...)
		if err == nil {
			s.writeLine(line)
			if isDone(line) {
				return
			}
			line = nil
			continue
		}
		if !errors.Is(err, io.EOF) || ended {
			s.endWatch("failed", "the run stopped without saying how it ended")
			return
		}
		// Read once more after the lock is let go: its last lines may have
		// landed after the read that came up empty.
		ended = !live.Live(s.liveDir, id)
		if ended {
			continue
		}
		select {
		case <-ctx.Done():
			s.endWatch("left", "")
			return
		case <-time.After(tailEvery):
		}
	}
}

func (s *Server) writeLine(line []byte) {
	if len(line) > 0 && line[len(line)-1] != '\n' {
		line = append(line, '\n')
	}
	_, _ = s.Write(line)
}

// endWatch writes a done line for a watched run that will write none.
func (s *Server) endWatch(status, detail string) {
	line, _ := json.Marshal(struct {
		Type   string    `json:"type"`
		Time   time.Time `json:"time"`
		Status string    `json:"status"`
		Detail string    `json:"detail,omitempty"`
	}{"done", time.Now(), status, detail})
	s.writeLine(line)
}

func isDone(line []byte) bool {
	var e struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(line, &e) == nil && e.Type == "done"
}

// followSpool attaches an idle serve to a run in the spool every
// spoolEvery, until ctx ends.
func (s *Server) followSpool(ctx context.Context) {
	if s.liveDir == "" {
		return
	}
	t := time.NewTicker(spoolEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.autoAttach()
		}
	}
}

// autoAttach watches the one live run in the spool, when there is exactly
// one, serve is idle, and that run has not been watched or left already.
// With several the page's Live runs list is for the user to pick from.
func (s *Server) autoAttach() {
	s.mu.Lock()
	busy := s.cancel != nil || s.deleting
	s.mu.Unlock()
	if busy {
		return
	}
	entries, err := s.spool()
	if err != nil {
		return
	}
	var running []live.Entry
	for _, e := range entries {
		if e.Live {
			running = append(running, e)
		}
	}
	if len(running) == 1 {
		s.attach(running[0].ID, true)
	}
}
