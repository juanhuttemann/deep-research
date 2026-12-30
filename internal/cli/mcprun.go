package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// The statuses a run is given besides those of its done event (complete,
// incomplete, failed, cancelled).
const (
	mcpRunning    = "running"
	mcpCancelling = "cancelling"
	// mcpFinished is a saved run in a list, which reads only its head: whether
	// it is complete is research_status's to say.
	mcpFinished = "finished"
	mcpStopped  = "stopped"
)

// mcpSession is a run this server started. It is the writer of the run's
// --jsonl events, from which it keeps where the run is.
type mcpSession struct {
	id     string
	cancel context.CancelFunc

	mu   sync.Mutex
	line []byte // the start of an event not whole yet
	st   runStatus
	// json and checkpoint are the files the run left, "" for none.
	json, checkpoint string
	artifacts        []string
}

// runStatus is a run as research_status and research_start give it.
type runStatus struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Question string `json:"question"`
	// RunID and ResumeID are the ids of the finished run and of the checkpoint
	// this one left in the reports folder, by which they are found once this
	// server has ended.
	RunID      string        `json:"run_id,omitempty"`
	ResumeID   string        `json:"resume_id,omitempty"`
	Phase      string        `json:"phase,omitempty"`
	Detail     string        `json:"detail,omitempty"`
	SubTopics  []mcpSubTopic `json:"sub_topics,omitempty"`
	Sources    int           `json:"sources"`
	Tokens     int           `json:"tokens"`
	CostUSD    float64       `json:"cost_usd,omitempty"`
	MaxTokens  int64         `json:"max_tokens,omitempty"`
	MaxCostUSD float64       `json:"max_cost_usd,omitempty"`
	// CostNote says what the cost cap cannot hold the run to.
	CostNote string     `json:"cost_note,omitempty"`
	Started  *time.Time `json:"started,omitempty"`
	Ended    *time.Time `json:"ended,omitempty"`
	Error    string     `json:"error,omitempty"`
}

type mcpSubTopic struct {
	id    string
	Name  string `json:"name"`
	State string `json:"state"`
}

// Write takes the run's events, one JSON object a line.
func (r *mcpSession) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.line = append(r.line, p...)
	for {
		line, rest, whole := bytes.Cut(r.line, []byte("\n"))
		if !whole {
			return len(p), nil
		}
		var e ui.Event
		if json.Unmarshal(line, &e) == nil {
			r.take(e)
		}
		r.line = append([]byte(nil), rest...)
	}
}

// take notes what e says of the run. r.mu is held.
func (r *mcpSession) take(e ui.Event) {
	st := &r.st
	// The totals only grow, and an event that carries none has a zero.
	st.Sources, st.Tokens, st.CostUSD = max(st.Sources, e.Sources), max(st.Tokens, e.Tokens), max(st.CostUSD, e.CostUSD)
	switch e.Type {
	case ui.Phase:
		st.Phase, st.Detail = e.Phase, e.Detail
	case ui.Info, ui.Error:
		if e.Code == ui.UnpricedCap {
			st.CostNote = e.Detail
		} else if e.Detail != "" {
			st.Detail = e.Detail
		}
	case ui.SubAgent:
		r.subTopic(e)
	case ui.Done:
		st.Status, st.Error, st.Detail = e.Status, e.Detail, ""
		r.checkpoint, r.artifacts = e.Checkpoint, e.Artifacts
		for _, path := range e.Artifacts {
			if strings.HasSuffix(path, ".json") && !strings.HasSuffix(path, ".trace.json") {
				r.json = path
			}
		}
	}
}

func (r *mcpSession) subTopic(e ui.Event) {
	i := slices.IndexFunc(r.st.SubTopics, func(t mcpSubTopic) bool { return t.id == e.SubID })
	if i < 0 {
		i = len(r.st.SubTopics)
		r.st.SubTopics = append(r.st.SubTopics, mcpSubTopic{id: e.SubID})
	}
	t := &r.st.SubTopics[i]
	t.Name, t.State = cmp.Or(e.SubName, t.Name), cmp.Or(e.SubState, t.State)
}

// end closes the session once its run has returned.
func (r *mcpSession) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.Status == mcpRunning || r.st.Status == mcpCancelling {
		r.st.Status, r.st.Error = "failed", "the run ended without saying how"
	}
	r.st.Ended = new(time.Now())
}

// active is whether the run is still going. Its done line comes a moment
// before it has let go of its files, so that alone does not end it.
func (r *mcpSession) active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st.Ended == nil
}

// status is a copy of where the run is, with the ids of the files it left that
// are still there.
func (r *mcpSession) status() runStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.st
	st.SubTopics = slices.Clone(st.SubTopics)
	if r.st.Ended == nil {
		// Not over until its files are let go of.
		if st.Status != mcpCancelling {
			st.Status = mcpRunning
		}
		return st
	}
	if fileExists(r.json) {
		st.RunID = mcpRunID(r.json)
	}
	if fileExists(r.checkpoint) {
		st.ResumeID = mcpRunID(r.checkpoint)
	}
	return st
}

// mcpRunID is the id of the saved run or checkpoint at path: its folder's name
// for a run in one of its own, else its file's. It names no path, and is only
// ever compared with those of the runs in the reports folder.
func mcpRunID(path string) string {
	file, folder := filepath.Base(path), filepath.Base(filepath.Dir(path))
	if file == folder+".json" {
		return folder
	}
	return file
}

func (s *mcpServer) start(_ context.Context, _ *mcp.CallToolRequest, args map[string]json.RawMessage) (*mcp.CallToolResult, any, error) {
	if active := s.activeSession(); active != nil {
		return nil, nil, errMCPActive(active)
	}
	d, err := s.load()
	if err != nil {
		return nil, nil, err
	}
	req, question, err := s.request(args, d.Config)
	if err != nil {
		return nil, nil, err
	}
	// Refused here, where the call can say so, and not in a run that ends at once.
	if _, _, err := webArgs(req, s.reports, d.Config); err != nil {
		return nil, nil, err
	}
	if _, err := agent.ParseDomains(req.Domains); err != nil {
		return nil, nil, err
	}
	d.Config.Budget = agent.Budget(req.Caps)
	ctx, cancel := context.WithCancel(context.WithValue(s.ctx, watchable{}, true))
	r := &mcpSession{id: store.NewID(), cancel: cancel}
	r.st = runStatus{ID: r.id, Status: mcpRunning, Question: question, MaxTokens: req.MaxTokens, MaxCostUSD: req.MaxCostUSD,
		CostNote: d.Config.Describe().CostNote, Started: new(time.Now())}
	if err := s.register(r); err != nil {
		cancel()
		return nil, nil, err
	}
	go func() {
		defer s.running.Done()
		defer cancel()
		defer r.end()
		webRun(func() (Deps, error) { return d, nil }, s.reports, s.log)(ctx, req, r)
	}()
	return nil, r.status(), nil
}

// register adds r to the sessions unless another is active.
func (s *mcpServer) register(r *mcpSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("the server is stopping")
	}
	for _, other := range s.sessions {
		if other.active() {
			return errMCPActive(other)
		}
	}
	s.sessions = append(s.sessions, r)
	s.running.Add(1)
	return nil
}

func (s *mcpServer) activeSession() *mcpSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.sessions {
		if r.active() {
			return r
		}
	}
	return nil
}

func errMCPActive(r *mcpSession) error {
	return fmt.Errorf("run %s is still going, and this server runs one at a time: wait for it, or stop it with research_cancel", r.id)
}

// request is research_start's arguments as a launch from the serve page has
// them, whose path to a run this one shares, and the question to show.
func (s *mcpServer) request(args map[string]json.RawMessage, cfg config.Config) (web.Request, string, error) {
	var in struct {
		Question   string
		Resume     string
		Domains    []string
		MaxTokens  int64
		MaxCostUSD float64
	}
	for name, to := range map[string]any{"question": &in.Question, "resume": &in.Resume, "domains": &in.Domains,
		"max_tokens": &in.MaxTokens, "max_cost_usd": &in.MaxCostUSD} {
		if raw, ok := args[name]; ok {
			if err := json.Unmarshal(raw, to); err != nil {
				return web.Request{}, "", fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	budget, err := lowerCaps(cfg.Budget, in.MaxTokens, in.MaxCostUSD)
	if err != nil {
		return web.Request{}, "", err
	}
	req := web.Request{Caps: web.Caps(budget)}
	if _, ok := args["resume"]; ok {
		return s.resumeRequest(req, args, in.Resume)
	}
	if req.Question = strings.TrimSpace(in.Question); req.Question == "" {
		return req, "", errors.New("give a question to research, or the id of a stopped run in resume")
	}
	if _, ok := args["domains"]; ok && len(in.Domains) == 0 {
		return req, "", errors.New("domains names no site")
	}
	req.Domains = in.Domains
	req.Settings, err = mcpChosen(args, cfg)
	return req, req.Question, err
}

func (s *mcpServer) resumeRequest(req web.Request, args map[string]json.RawMessage, id string) (web.Request, string, error) {
	for name := range args {
		if !slices.Contains([]string{"resume", "max_tokens", "max_cost_usd"}, name) {
			return req, "", fmt.Errorf("a resumed run keeps its own question and settings: %s cannot be given with resume", name)
		}
	}
	if r := s.session(id); r != nil {
		st := r.status()
		if st.ResumeID == "" {
			return req, "", fmt.Errorf("run %s left nothing to resume (status %s)", id, st.Status)
		}
		id = st.ResumeID
	}
	run, err := s.savedRun(id)
	switch {
	case err != nil:
		return req, "", err
	case !run.Interrupted:
		return req, "", fmt.Errorf("run %s is finished: read it with research_result", id)
	case replay.CheckpointLocked(run.Path):
		return req, "", fmt.Errorf("run %s is still going in another drsh", id)
	}
	req.Resume = filepath.Base(run.Path)
	return req, run.Title, nil
}

func (s *mcpServer) session(id string) *mcpSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.sessions {
		if r.id == id {
			return r
		}
	}
	return nil
}

// savedRun is the run of the reports folder whose id is id, a checkpoint
// included. It is looked for among the runs there, so an id cannot lead out
// of the folder or to a file that is no run.
func (s *mcpServer) savedRun(id string) (ui.Session, error) {
	runs, err := s.savedRuns(nil)
	if err != nil {
		return ui.Session{}, err
	}
	for _, run := range runs {
		if mcpRunID(run.Path) == id {
			return run, nil
		}
	}
	return ui.Session{}, fmt.Errorf("no run %q: research_list gives the ids", id)
}

func (s *mcpServer) savedRuns(locked func(string) bool) ([]ui.Session, error) {
	runs, err := ui.Sessions(s.reports, locked)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil // made by the first run
	}
	return runs, err
}

// finishedRun is the .json of the finished run id names, as one of this
// server's sessions or a saved one.
func (s *mcpServer) finishedRun(id string) (string, error) {
	if r := s.session(id); r != nil {
		st := r.status()
		switch {
		case st.Ended == nil:
			return "", fmt.Errorf("run %s is still going: research_status says how far it is", id)
		case st.RunID != "":
			id = st.RunID
		default:
			return "", errors.New(noReport(id, st))
		}
	}
	run, err := s.savedRun(id)
	if err != nil {
		return "", err
	}
	if run.Interrupted {
		return "", errors.New(noReport(id, runStatus{Status: mcpStopped, ResumeID: id}))
	}
	return run.Path, nil
}

// noReport says why a run that ended has no report, and what can be done.
func noReport(id string, st runStatus) string {
	msg := fmt.Sprintf("run %s has no report (status %s)", id, st.Status)
	if st.Error != "" {
		msg += ": " + st.Error
	}
	if st.ResumeID != "" {
		msg += fmt.Sprintf("\nresume it with research_start and resume %q", st.ResumeID)
	}
	return msg
}

type mcpRunArgs struct {
	ID string `json:"id" jsonschema:"the run's id, from research_start or research_list"`
}

func (s *mcpServer) status(_ context.Context, _ *mcp.CallToolRequest, in mcpRunArgs) (*mcp.CallToolResult, any, error) {
	if r := s.session(in.ID); r != nil {
		return nil, r.status(), nil
	}
	run, err := s.savedRun(in.ID)
	if err != nil {
		return nil, nil, err
	}
	if run.Interrupted {
		st := runStatus{ID: in.ID, Status: mcpStopped, Question: run.Title, ResumeID: in.ID}
		if replay.CheckpointLocked(run.Path) {
			st.Status, st.ResumeID = mcpRunning, ""
			st.Detail = "running in another drsh"
		}
		return nil, st, nil
	}
	m, err := ui.LoadMeta(run.Path)
	if err != nil {
		return nil, nil, err
	}
	return nil, runStatus{ID: in.ID, Status: savedStatus(m), Question: m.Question, RunID: in.ID, Sources: m.Sources,
		Tokens: m.Tokens, CostUSD: m.CostUSD, Error: m.Error}, nil
}

func savedStatus(m *ui.Meta) string {
	if m.Error != "" {
		return "incomplete"
	}
	return "complete"
}

func (s *mcpServer) cancelRun(ctx context.Context, _ *mcp.CallToolRequest, in mcpRunArgs) (*mcp.CallToolResult, any, error) {
	r := s.session(in.ID)
	if r == nil {
		return nil, nil, fmt.Errorf("run %q was not started by this server, which can only cancel its own", in.ID)
	}
	r.mu.Lock()
	if r.st.Ended == nil {
		r.st.Status = mcpCancelling
	}
	r.mu.Unlock()
	r.cancel()
	// A cancelled run ends in a moment, and the answer can then say what it
	// left to resume. One that does not is reported as cancelling.
	for wait := time.Now().Add(5 * time.Second); r.active() && time.Now().Before(wait) && ctx.Err() == nil; {
		time.Sleep(20 * time.Millisecond)
	}
	return nil, r.status(), nil
}

// mcpListLimit is how many runs research_list gives when not told.
const mcpListLimit = 20

type mcpListArgs struct {
	Limit int `json:"limit,omitempty" jsonschema:"most runs to list, from 1 (default 20)"`
}

type mcpListed struct {
	ID         string     `json:"id"`
	RunID      string     `json:"run_id,omitempty"`
	ResumeID   string     `json:"resume_id,omitempty"`
	Status     string     `json:"status"`
	Question   string     `json:"question"`
	Modified   *time.Time `json:"modified,omitempty"`
	Confidence string     `json:"confidence,omitempty"`
	// Blocked counts the statements the fact-check did not approve.
	Blocked *int `json:"blocked,omitempty"`
}

type mcpList struct {
	Runs    []mcpListed `json:"runs"`
	Total   int         `json:"total"`
	Reports string      `json:"reports"`
}

func (s *mcpServer) list(_ context.Context, _ *mcp.CallToolRequest, in mcpListArgs) (*mcp.CallToolResult, any, error) {
	if in.Limit < 0 {
		return nil, nil, errors.New("limit must be at least 1")
	}
	saved, err := s.savedRuns(replay.CheckpointLocked)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	sessions := slices.Clone(s.sessions)
	s.mu.Unlock()
	out := []mcpListed{}
	at := map[string]int{} // a saved run's id, to its session's place in out
	for _, r := range slices.Backward(sessions) {
		st := r.status()
		for _, id := range []string{st.RunID, st.ResumeID} {
			if _, taken := at[id]; id != "" && !taken {
				at[id] = len(out)
			}
		}
		out = append(out, mcpListed{ID: st.ID, RunID: st.RunID, ResumeID: st.ResumeID, Status: st.Status, Question: st.Question,
			Modified: cmp.Or(st.Ended, st.Started)})
	}
	for _, run := range saved {
		id := mcpRunID(run.Path)
		if i, ok := at[id]; ok {
			// Listed as the session that made it.
			if !run.Interrupted {
				out[i].Confidence, out[i].Blocked = run.Quality.Confidence, run.Quality.Blocked
			}
			continue
		}
		l := mcpListed{ID: id, Status: mcpFinished, Question: run.Title, Modified: new(run.Modified),
			Confidence: run.Quality.Confidence, Blocked: run.Quality.Blocked}
		if run.Interrupted {
			l.Status = mcpStopped
		}
		out = append(out, l)
	}
	total := len(out)
	return nil, mcpList{Runs: out[:min(total, cmp.Or(in.Limit, mcpListLimit))], Total: total, Reports: s.reports}, nil
}

type mcpResult struct {
	ID         string        `json:"id"`
	Status     string        `json:"status"`
	Question   string        `json:"question"`
	Title      string        `json:"title,omitempty"`
	Answer     string        `json:"answer"`
	Confidence string        `json:"confidence"`
	Blocked    []mcpBlocked  `json:"blocked"`
	Citations  []mcpCitation `json:"citations"`
	Files      []string      `json:"files"`
	// Revision is the saved edit the report is, 0 for the run's own.
	Revision int     `json:"revision,omitempty"`
	Report   string  `json:"report"`
	Model    string  `json:"model,omitempty"`
	Tokens   int     `json:"tokens"`
	CostUSD  float64 `json:"cost_usd,omitempty"`
	Error    string  `json:"error,omitempty"`
	Note     string  `json:"note,omitempty"`
}

// mcpBlocked is a statement the fact-check did not approve, and why.
type mcpBlocked struct {
	Statement string `json:"statement"`
	Reason    string `json:"reason"`
}

type mcpCitation struct {
	Title  string `json:"title"`
	URL    string `json:"url"`
	Status string `json:"status"`
	// Cited is whether the report refers to the source, not only read it.
	Cited bool `json:"cited"`
}

func (s *mcpServer) result(_ context.Context, _ *mcp.CallToolRequest, in mcpRunArgs) (*mcp.CallToolResult, any, error) {
	path, err := s.finishedRun(in.ID)
	if err != nil {
		return nil, nil, err
	}
	m, err := ui.LoadMeta(path)
	if err != nil {
		return nil, nil, err
	}
	res := mcpResult{ID: in.ID, Status: savedStatus(m), Question: m.Question, Title: m.Title, Answer: m.ExecutiveSummary,
		Confidence: m.Confidence, Blocked: blockedStatements(m.Analysis), Citations: []mcpCitation{}, Files: runFilesAt(path),
		Model: m.Model, Tokens: m.Tokens, CostUSD: m.CostUSD, Error: m.Error}
	for _, c := range m.Citations {
		res.Citations = append(res.Citations, mcpCitation{Title: c.Title, URL: c.URL, Status: c.Status, Cited: c.Cited})
	}
	rev, err := activeRevision(path, m)
	if err != nil {
		res.Note = fmt.Sprintf("the saved edits could not be read, so this is the original report: %v", err)
	}
	_, view := activeView(m, rev)
	res.Revision, res.Report = view.Revision, view.Markdown
	return nil, res, nil
}

// blockedStatements are a's recommendations and conclusions that the
// fact-check did not approve, those BlockedCount counts.
func blockedStatements(a *agent.Analysis) []mcpBlocked {
	out := []mcpBlocked{}
	if a == nil {
		return out
	}
	for _, r := range slices.Concat(a.Recommendations, a.Conclusions) {
		if r.Blocked == "" {
			continue
		}
		text := cmp.Or(r.Statement, r.Choose)
		if r.Statement == "" && r.When != "" {
			text += " (when: " + r.When + ")"
		}
		out = append(out, mcpBlocked{Statement: text, Reason: r.Blocked})
	}
	return out
}

// runFilesAt are the run's own files that are there, its .json at path.
func runFilesAt(path string) []string {
	stem := strings.TrimSuffix(path, ".json")
	return slices.DeleteFunc([]string{stem + ".md", stem + ".pdf", path}, func(p string) bool { return !fileExists(p) })
}
