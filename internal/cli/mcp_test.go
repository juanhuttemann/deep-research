package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/live"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// heldAnalysis is the stub assistant holding its analysis until released or
// cancelled: by then the searches are done and the checkpoint is written.
type heldAnalysis struct {
	stub
	reached, release chan struct{}
}

func holdAnalysis() heldAnalysis {
	return heldAnalysis{reached: make(chan struct{}, 8), release: make(chan struct{})}
}

func (h heldAnalysis) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	h.reached <- struct{}{}
	select {
	case <-h.release:
		return h.stub.Analyze(ctx, p)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h heldAnalysis) wait(t *testing.T) {
	t.Helper()
	select {
	case <-h.reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never reached its analysis")
	}
}

// mcpClient is a client of `drsh mcp`, run in-process on pipes.
type mcpClient struct {
	t       *testing.T
	reports string
	*mcp.ClientSession
	exited chan error
}

func mcpDeps(t *testing.T, a agent.Assistant) Deps {
	t.Helper()
	return Deps{Assistant: always(a), Config: config.Config{DataFile: filepath.Join(t.TempDir(), "r.jsonl"),
		Config: agent.Config{ModelCallTimeout: 5 * time.Second, SearXNGURL: "http://127.0.0.1:1"}}}
}

func startMCP(t *testing.T, d Deps, reports string, args ...string) *mcpClient {
	t.Helper()
	toServer, clientOut := io.Pipe()
	clientIn, fromServer := io.Pipe()
	cmd := New(func() (Deps, error) { return d, nil })
	cmd.SetIn(toServer)
	cmd.SetOut(fromServer)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append([]string{"mcp", "--reports", reports}, args...))
	c := &mcpClient{t: t, reports: reports, exited: make(chan error, 1)}
	go func() {
		c.exited <- cmd.ExecuteContext(context.Background())
		_ = fromServer.Close()
	}()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).
		Connect(context.Background(), &mcp.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.ClientSession = session
	t.Cleanup(func() { _ = session.Close() })
	return c
}

// stop disconnects the client and waits for the server to end.
func (c *mcpClient) stop() {
	c.t.Helper()
	_ = c.Close()
	select {
	case err := <-c.exited:
		if err != nil {
			c.t.Errorf("drsh mcp ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		c.t.Fatal("drsh mcp did not end with its client")
	}
}

type args = map[string]any

// call calls a tool; its JSON goes to out, and the text of a tool's error is
// returned.
func (c *mcpClient) call(name string, in args, out any) string {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: in})
	if err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		return text
	}
	if out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			c.t.Fatalf("%s: %v\n%s", name, err, text)
		}
	}
	return ""
}

func (c *mcpClient) ok(name string, in args, out any) {
	c.t.Helper()
	if msg := c.call(name, in, out); msg != "" {
		c.t.Fatalf("%s %v: %s", name, in, msg)
	}
}

func (c *mcpClient) refused(name string, in args, want string) {
	c.t.Helper()
	if msg := c.call(name, in, nil); !strings.Contains(msg, want) {
		c.t.Errorf("%s %v = %q, want an error with %q", name, in, msg, want)
	}
}

// ended polls a run's status until it ended, as an agent does.
func (c *mcpClient) ended(id string) runStatus {
	c.t.Helper()
	for until := time.Now().Add(20 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		var st runStatus
		c.ok("research_status", args{"id": id}, &st)
		if st.Status != mcpRunning {
			return st
		}
	}
	c.t.Fatal("the run never ended")
	return runStatus{}
}

func TestMCPServesItsToolsWithTheRunSettings(t *testing.T) {
	c := startMCP(t, mcpDeps(t, stub{}), t.TempDir())
	res, err := c.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	params := map[string]map[string]any{}
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		params[tool.Name], _ = tool.InputSchema.(map[string]any)["properties"].(map[string]any)
	}
	slices.Sort(names)
	want := []string{"kb_search", "kb_show", "research_ask", "research_cancel", "research_list", "research_result", "research_start", "research_status"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	// Every setting but clarify, whatever is added to ui.Settings.
	for _, st := range ui.Settings(ui.RunSettings{}) {
		if _, has := params["research_start"][mcpParam(st)]; has != (st.Key != ui.SettingClarify) {
			t.Errorf("research_start has %q: %v", mcpParam(st), has)
		}
	}
	for _, name := range []string{"question", "resume", "domains", "max_tokens", "max_cost_usd"} {
		if params["research_start"][name] == nil {
			t.Errorf("research_start lacks %q", name)
		}
	}
	c.stop()
}

// Status, list, the knowledge base and a second start all answer while a run
// is going, and the run is then read by its session's id and its saved one.
func TestMCPRunGoesOnBesideOtherCalls(t *testing.T) {
	held := holdAnalysis()
	reports := t.TempDir()
	writeJSON(t, filepath.Join(reports, "fjords.json"), sidecar())
	c := startMCP(t, mcpDeps(t, held), reports)
	var run runStatus
	c.ok("research_start", args{"question": "how do tides work", "mode": "quick", "topics": 1, "follow_ups": "off"}, &run)
	if run.ID == "" || run.Status != mcpRunning {
		t.Fatalf("start = %+v", run)
	}
	held.wait(t)
	checkBesideRun(t, c, run.ID)

	close(held.release)
	st := c.ended(run.ID)
	if st.Status != "complete" || st.RunID == "" || st.ResumeID != "" {
		t.Fatalf("the run ended as %+v", st)
	}
	for _, id := range []string{run.ID, st.RunID} {
		checkResult(t, c, id)
	}
	var l mcpList
	c.ok("research_list", args{"limit": 1}, &l)
	if l.Total != 2 || len(l.Runs) != 1 || l.Runs[0].RunID != st.RunID {
		t.Errorf("list = %+v, want the ended run once, of two", l)
	}
	c.stop()
}

// checkBesideRun calls the other tools while run id is held at its analysis,
// with one saved run, fjords.json, beside it.
func checkBesideRun(t *testing.T, c *mcpClient, id string) {
	t.Helper()
	var st runStatus
	c.ok("research_status", args{"id": id}, &st)
	if st.Status != mcpRunning || st.Phase == "" || len(st.SubTopics) != 1 || st.SubTopics[0].State != "done" {
		t.Errorf("status = %+v, want a running run with its one sub-topic done", st)
	}
	c.refused("research_start", args{"question": "another"}, id)
	c.refused("research_result", args{"id": id}, "still going")
	var l mcpList
	c.ok("research_list", args{}, &l)
	if l.Total != 2 || l.Runs[0].ID != id || l.Runs[0].Status != mcpRunning || l.Runs[1].ID != "fjords.json" {
		t.Errorf("list = %+v, want the active run and the saved one", l)
	}
	var found kb.SearchResult
	c.ok("kb_search", args{"query": "glacier"}, &found)
	if len(found.Results) == 0 {
		t.Error("the knowledge base found nothing during a run")
	}
}

// checkResult reads the finished stub run by id.
func checkResult(t *testing.T, c *mcpClient, id string) {
	t.Helper()
	var res mcpResult
	c.ok("research_result", args{"id": id}, &res)
	if res.Question != "how do tides work" || res.Status != "complete" || res.Confidence == "" || !strings.Contains(res.Report, "stub report") {
		t.Errorf("result of %s = %+v", id, res)
	}
	if len(res.Files) != 3 || !filepath.IsAbs(res.Files[0]) {
		t.Errorf("files = %v, want the .md, .pdf and .json", res.Files)
	}
}

// A cancelled run keeps its checkpoint, and resume goes on from it without
// searching again, by the session's id or, on a later server, the saved one.
func TestMCPCancelKeepsAResumableCheckpoint(t *testing.T) {
	for _, later := range []bool{false, true} {
		held := holdAnalysis()
		reports := t.TempDir()
		c := startMCP(t, mcpDeps(t, held), reports)
		var run, st runStatus
		c.ok("research_start", args{"question": "how do tides work", "mode": "quick"}, &run)
		held.wait(t)
		c.ok("research_cancel", args{"id": run.ID}, &st)
		if st.Status != "cancelled" || st.ResumeID == "" || st.RunID != "" {
			t.Fatalf("cancel = %+v, want a cancelled run with a checkpoint", st)
		}
		c.refused("research_result", args{"id": run.ID}, st.ResumeID)
		c.refused("research_start", args{"resume": run.ID, "mode": "deep"}, "mode cannot be given with resume")

		var searches int
		resume := run.ID
		if later {
			c.stop()
			c = startMCP(t, mcpDeps(t, searchCounter{searches: &searches}), reports)
			resume = st.ResumeID
			var l mcpList
			c.ok("research_list", args{}, &l)
			if len(l.Runs) != 1 || l.Runs[0].ID != resume || l.Runs[0].Status != mcpStopped {
				t.Fatalf("list = %+v, want the stopped run", l)
			}
		} else {
			close(held.release)
		}
		c.ok("research_start", args{"resume": resume}, &run)
		if run.Question != "how do tides work" {
			t.Errorf("the resumed run's question = %q", run.Question)
		}
		if st = c.ended(run.ID); st.Status != "complete" || searches != 0 {
			t.Errorf("the resumed run ended as %+v after %d searches", st, searches)
		}
		c.stop()
	}
}

// The client going away ends the run it left, whose checkpoint stays.
func TestMCPDisconnectCancelsTheRun(t *testing.T) {
	held := holdAnalysis()
	c := startMCP(t, mcpDeps(t, held), t.TempDir())
	c.ok("research_start", args{"question": "how do tides work", "mode": "quick"}, nil)
	held.wait(t)
	c.stop()
	if left, _ := filepath.Glob(filepath.Join(c.reports, "*.partial.json")); len(left) != 1 {
		t.Errorf("checkpoints = %v, want the cancelled run's", left)
	}
}

// drsh serve watches the runs of drsh mcp as it does a harness's.
func TestMCPRunIsSpooledWithLiveRunsOn(t *testing.T) {
	for _, on := range []bool{true, false} {
		dir := spoolAt(t)
		d := mcpDeps(t, stub{})
		d.Config.LiveRuns = on
		c := startMCP(t, d, t.TempDir())
		var run runStatus
		c.ok("research_start", args{"question": "how do tides work", "mode": "quick"}, &run)
		c.ended(run.ID)
		c.stop()
		runs, err := live.List(dir)
		if err != nil || (len(runs) == 1) != on {
			t.Fatalf("live_runs %v: spool = %+v, %v", on, runs, err)
		}
		if on && (runs[0].Live || runs[0].Question != "how do tides work" || runs[0].Reports != c.reports) {
			t.Errorf("spooled run = %+v", runs[0])
		}
	}
}

func TestMCPStartRefusals(t *testing.T) {
	reports := t.TempDir()
	path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast."}, reports)
	if err != nil {
		t.Fatal(err)
	}
	outside, err := saveMeta(ui.Meta{Question: "Is Bolt worth it?", Report: "Bolt is slow."}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := startMCP(t, mcpDeps(t, stub{}), reports, "--max-tokens", "1000", "--max-cost-usd", "0.5")
	for _, tc := range []struct {
		in   args
		want string
	}{
		{args{}, "give a question"},
		{args{"question": "  "}, "give a question"},
		{args{"question": "q", "max_tokens": 1001}, "above this server's cap of 1000"},
		{args{"question": "q", "max_cost_usd": 0.6}, "above this server's cap of 0.5"},
		{args{"question": "q", "words": 500, "pages": 5}, "two ways to ask for one length"},
		{args{"question": "q", "domains": []string{}}, "names no site"},
		{args{"question": "q", "mode": "deeep"}, "mode"},
		{args{"question": "q", "clarify": "off"}, "clarify"},
		{args{"resume": "nothing"}, "no run"},
		{args{"resume": mcpRunID(path)}, "is finished"},
		{args{"resume": "q", "question": "q"}, "question cannot be given with resume"},
	} {
		c.refused("research_start", tc.in, tc.want)
	}
	// An id names a run of the reports folder, never a path.
	for _, id := range []string{outside, path, "../" + filepath.Base(outside), "", "."} {
		for _, tool := range []string{"research_result", "research_status"} {
			c.refused(tool, args{"id": id}, "no run")
		}
		c.refused("research_ask", args{"id": id, "question": "q"}, "no run")
	}
	c.refused("research_cancel", args{"id": mcpRunID(path)}, "not started by this server")
	var run runStatus
	c.ok("research_start", args{"question": "q", "mode": "quick", "max_tokens": 900}, &run)
	if run.MaxTokens != 900 || run.MaxCostUSD != 0.5 || run.CostNote == "" {
		t.Errorf("caps = %+v, want the lower token cap, the server's cost cap and its note for an unpriced model", run)
	}
	c.ended(run.ID)
	c.stop()
}

// budgetTaker records the caps a run is given.
type budgetTaker struct {
	stub
	got *agent.Budget
}

func (b budgetTaker) SetBudget(x agent.Budget) { *b.got = x }

func TestMCPCapsReachTheRun(t *testing.T) {
	var got agent.Budget
	d := mcpDeps(t, budgetTaker{got: &got})
	d.Config.Budget = agent.Budget{MaxTokens: 5000, MaxCostUSD: 2}
	c := startMCP(t, d, t.TempDir(), "--max-tokens", "1000")
	for _, tc := range []struct {
		in   args
		want agent.Budget
	}{
		{args{"question": "q", "mode": "quick"}, agent.Budget{MaxTokens: 1000, MaxCostUSD: 2}},
		{args{"question": "q", "mode": "quick", "max_cost_usd": 0.25}, agent.Budget{MaxTokens: 1000, MaxCostUSD: 0.25}},
	} {
		var run runStatus
		c.ok("research_start", tc.in, &run)
		c.ended(run.ID)
		if got != tc.want {
			t.Errorf("%v ran under %+v, want %+v", tc.in, got, tc.want)
		}
	}
	c.stop()
}

func TestMCPResultGivesBlockedStatementsAndNoPages(t *testing.T) {
	reports := t.TempDir()
	m := sidecar()
	m.ExecutiveSummary, m.Confidence = "Glaciers carve them.", "medium"
	m.Analysis.Conclusions = []agent.Recommendation{{Statement: "Every fjord is glacial.", Blocked: "c9 is insufficient"}, {Statement: "Glaciers erode."}}
	m.Analysis.Recommendations = []agent.Recommendation{{Choose: "Visit in June", When: "it is dry", Blocked: "does not follow"}}
	writeJSON(t, filepath.Join(reports, "fjords", "fjords.json"), m)
	c := startMCP(t, mcpDeps(t, stub{}), reports)
	var res mcpResult
	c.ok("research_result", args{"id": "fjords"}, &res)
	want := []mcpBlocked{{"Visit in June (when: it is dry)", "does not follow"}, {"Every fjord is glacial.", "c9 is insufficient"}}
	if res.Answer != "Glaciers carve them." || res.Confidence != "medium" || !slices.Equal(res.Blocked, want) {
		t.Errorf("result = %+v", res)
	}
	if len(res.Citations) != 2 || !res.Citations[0].Cited || res.Citations[1].Cited {
		t.Errorf("citations = %+v", res.Citations)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "below sea level") {
		t.Error("the result carries a page's stored text")
	}
	c.stop()
}

// askServer answers questions about a run after one round of tools, at 110
// tokens a request, and keeps the requests.
func askServer(t *testing.T) (string, *atomic.Int64, *atomic.Value) {
	t.Helper()
	var calls atomic.Int64
	var last atomic.Value
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		last.Store(string(body))
		msg, reason := map[string]any{"role": "assistant", "content": "Yes, it is fast."}, "stop"
		if calls.Add(1)%2 == 1 {
			reason = "tool_calls"
			msg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": "c", "type": "function",
				"function": map[string]any{"name": "search_sources", "arguments": `{"query":"fast"}`}}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": reason, "message": msg}},
			"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls, &last
}

func TestMCPAskIsReadOnlyAndSaved(t *testing.T) {
	url, _, last := askServer(t)
	path, _ := editCmdRun(t)
	c := startMCP(t, editCmdDeps(url), filepath.Dir(path))
	var a mcpAnswer
	c.ok("research_ask", args{"id": mcpRunID(path), "question": "Is it fast?"}, &a)
	if a.Answer != "Yes, it is fast." || a.Tokens != 220 || a.RunTokens != 220 || a.Warning != "" {
		t.Errorf("answer = %+v", a)
	}
	body := last.Load().(string)
	if !strings.Contains(body, `"read_source"`) || strings.Contains(body, `"edit_report"`) || strings.Contains(body, `"save_edit"`) {
		t.Errorf("the model was given these tools:\n%s", body)
	}
	if turns := savedTurns(t, path); len(turns) != 1 || turns[0].Question != "Is it fast?" {
		t.Errorf("saved turns = %+v", turns)
	}
	c.stop()
}

// Each question is held to its own cap, and all of them about one run to the
// server's, from one model request to the next.
func TestMCPAskCaps(t *testing.T) {
	url, calls, _ := askServer(t)
	path, _ := editCmdRun(t)
	other, err := saveMeta(ui.Meta{Question: "Is Bolt worth it?", Report: "Bolt is slow."}, filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	c := startMCP(t, editCmdDeps(url), filepath.Dir(path), "--max-tokens", "400")
	ask := func(path string, extra args) args {
		in := args{"id": mcpRunID(path), "question": "Is it fast?"}
		for k, v := range extra {
			in[k] = v
		}
		return in
	}
	c.refused("research_ask", ask(path, args{"max_tokens": 401}), "above this server's cap of 400")
	if calls.Load() != 0 {
		t.Fatal("a refused question reached the model")
	}
	// Stopped after its first request, inside the tool loop.
	c.refused("research_ask", ask(path, args{"max_tokens": 100}), "it used 110 tokens")
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d requests, want the cap to stop the second", n)
	}
	calls.Store(0)
	var a mcpAnswer
	c.ok("research_ask", ask(path, nil), &a)
	if a.Tokens != 220 || a.RunTokens != 330 {
		t.Errorf("answer = %+v, want 330 tokens for the run's questions", a)
	}
	// 70 tokens are left: the next question gets one request, and then none.
	c.refused("research_ask", ask(path, nil), "the questions about this run 440 tokens")
	before := calls.Load()
	c.refused("research_ask", ask(path, nil), "allowance")
	if calls.Load() != before {
		t.Error("a question past the server's cap reached the model")
	}
	calls.Store(0)
	c.ok("research_ask", ask(other, nil), &a)
	if a.RunTokens != 220 {
		t.Errorf("another run's questions = %+v, want an allowance of their own", a)
	}
	c.stop()
}

func TestMCPKnowledgeBase(t *testing.T) {
	reports := t.TempDir()
	writeJSON(t, filepath.Join(reports, "fjords.json"), sidecar())
	c := startMCP(t, mcpDeps(t, stub{}), reports)
	var got kb.SearchResult
	c.ok("kb_search", args{"query": "glacier"}, &got)
	if len(got.Results) != 2 {
		t.Fatalf("search = %+v, want both pages", got)
	}
	// The same document the CLI prints.
	out, _, err := kbRun(t, "search", "--reports", reports, "--json", "glacier")
	var cli kb.SearchResult
	if err != nil || json.Unmarshal([]byte(out), &cli) != nil {
		t.Fatalf("kb search --json: %v\n%s", err, out)
	}
	mine, _ := json.Marshal(got)
	theirs, _ := json.Marshal(cli)
	if string(mine) != string(theirs) {
		t.Errorf("kb_search gives\n%s\nand drsh kb search --json\n%s", mine, theirs)
	}
	var shown kb.ShowResult
	c.ok("kb_show", args{"id": got.Results[0].Best.ID}, &shown)
	if shown.Capture == nil || shown.Capture.URL == "" {
		t.Errorf("show = %+v", shown)
	}
	for _, tc := range []struct {
		in   args
		want int
	}{
		{args{"query": "glacier", "cited": true}, 1},
		{args{"query": "glacier", "full_text": true}, 1},
		{args{"query": "glacier", "domains": []string{"snow.example"}}, 1},
		{args{"query": "glacier", "since": "2026-03-02"}, 0},
		{args{"query": "glacier", "until": "2026-03-02"}, 2},
		{args{"query": "glacier", "limit": 1}, 1},
	} {
		c.ok("kb_search", tc.in, &got)
		if len(got.Results) != tc.want {
			t.Errorf("%v found %d pages, want %d", tc.in, len(got.Results), tc.want)
		}
	}
	c.refused("kb_search", args{"query": "x", "limit": 101}, "between 1 and 100")
	c.refused("kb_search", args{"query": "x", "since": "someday"}, "invalid since")
	c.refused("kb_search", args{"query": "x", "domains": []string{}}, "names no site")
	c.refused("kb_show", args{"id": "nope"}, `"error":{"code"`)
	c.stop()
}

func TestMCPReportsDefaultToTheRunsFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got, err := mcpReports(mcpCmd(nil)); err != nil || got != filepath.Join(home, ".deep-research", "runs") {
		t.Errorf("reports = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".deep-research")); err == nil {
		t.Error("the folder was made before a run")
	}
}
