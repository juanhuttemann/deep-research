package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// liveText is the page as revisitStub reads it now.
const (
	liveText = "LIVE-TEXT-SENTINEL a fjord today"
	oldText  = "OLD-TEXT-SENTINEL A fjord forms where a glacier erodes a valley."
)

// revisitStub is the stub assistant that revisits pages, reading each as a
// live page whose text carries a sentinel, and keeps every model prompt.
type revisitStub struct {
	stub
	mu      sync.Mutex
	reads   []string
	prompts []string
}

func (r *revisitStub) Revisit(_ context.Context, question, url string) (*agent.ResearchDetail, error) {
	r.mu.Lock()
	r.reads = append(r.reads, url)
	r.mu.Unlock()
	return &agent.ResearchDetail{Findings: []agent.Finding{{Query: question, URL: url, Title: url, Content: liveText, Reader: tools.DirectReader()}},
		Signals: []agent.SourceSignal{{URL: url, Status: "ok"}}}, nil
}

func (r *revisitStub) note(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompts = append(r.prompts, p)
}

func (r *revisitStub) FollowUps(ctx context.Context, p string) ([]agent.FollowUpQuery, error) {
	r.note(p)
	return r.stub.FollowUps(ctx, p)
}

func (r *revisitStub) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	r.note(p)
	return r.stub.Analyze(ctx, p)
}

func (r *revisitStub) FactCheck(ctx context.Context, p string) (*agent.FactCheckResult, error) {
	r.note(p)
	return r.stub.FactCheck(ctx, p)
}

func (r *revisitStub) Summarize(ctx context.Context, p string) (*agent.Summary, error) {
	r.note(p)
	return r.stub.Summarize(ctx, p)
}

// oldCapture saves a run whose cited page has its own title, search query
// and text, each a sentinel no model may be shown, and returns the
// knowledge base's root and the page's capture ID.
func oldCapture(t *testing.T) (root, id string) {
	t.Helper()
	root = t.TempDir()
	m := sidecar()
	m.Citations[0].Title, m.Citations[0].Query = "OLD-TITLE-SENTINEL", "OLD-QUERY-SENTINEL fjord"
	m.Pages["https://ice.example/fjord"] = oldText
	writeJSON(t, filepath.Join(root, "run-1", "fjords.json"), m)
	out, _, err := kbRun(t, "search", "--reports", root, "--json", "--", "fjord valley")
	if err != nil {
		t.Fatal(err)
	}
	var res kb.SearchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res.Results) == 0 || res.Results[0].Best.ID == nil {
		t.Fatalf("no capture to revisit: %v\n%s", err, out)
	}
	return root, *res.Results[0].Best.ID
}

// A page chosen from an earlier run is read again live: the run cites the
// page as read now, and no model is shown anything the earlier run kept of
// it, its title, its query or its text. Its outcome is in --jsonl and in
// the run's .json.
func TestRevisitReadsTheChosenPageLive(t *testing.T) {
	root, id := oldCapture(t)
	out := t.TempDir()
	a := &revisitStub{}
	stdout, err := runCLI(t, out, a, "-p", "How do glaciers carve fjords now?", "--jsonl", "--clarify=off", "--reports", out, "--kb", root, "--revisit", id)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, stdout)
	}
	if len(a.reads) != 1 || a.reads[0] != "https://ice.example/fjord" {
		t.Errorf("read %v, want the chosen page", a.reads)
	}
	onlyLive(t, a.prompts)
	if !strings.Contains(stdout, `"outcome":"read"`) {
		t.Errorf("no revisit outcome in --jsonl:\n%s", stdout)
	}
	records, _ := filepath.Glob(filepath.Join(out, "*", "*.json"))
	var m ui.Meta
	for _, r := range records {
		if data, err := os.ReadFile(r); err == nil && json.Unmarshal(data, &m) == nil && len(m.Revisits) > 0 {
			break
		}
	}
	if len(m.Revisits) != 1 || m.Revisits[0].Outcome != ui.RevisitRead || m.Revisits[0].ID != id {
		t.Errorf("the run's .json keeps %+v, want the page read", m.Revisits)
	}
}

type revisitQuoteStub struct{ revisitStub }

func (r *revisitQuoteStub) Analyze(_ context.Context, p string) (*agent.Analysis, error) {
	r.note(p)
	return &agent.Analysis{Claims: []agent.Claim{
		{ID: "c1", Text: "The page describes erosion.", Sources: []string{"https://ice.example/fjord"}},
		{ID: "c2", Text: "The page mentions a fjord today.", Sources: []string{"https://ice.example/fjord"}},
	}}, nil
}

func (r *revisitQuoteStub) FactCheck(_ context.Context, p string) (*agent.FactCheckResult, error) {
	r.note(p)
	return &agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "c1", Status: "supported", Evidence: []agent.Evidence{{Source: "https://ice.example/fjord", Quote: oldText}}},
		{ID: "c2", Status: "supported", Evidence: []agent.Evidence{{Source: "https://ice.example/fjord", Quote: liveText}}},
	}}, nil
}

func TestRevisitChecksQuotesAgainstTheLivePage(t *testing.T) {
	root, id := oldCapture(t)
	out := t.TempDir()
	a := &revisitQuoteStub{}
	if _, err := runCLI(t, out, a, "-p", "q", "--jsonl", "--clarify=off", "--reports", out, "--kb", root, "--revisit", id); err != nil {
		t.Fatal(err)
	}
	records, err := filepath.Glob(filepath.Join(out, "*", "*.json"))
	if err != nil || len(records) != 1 {
		t.Fatalf("run sidecar: %v, %v", records, err)
	}
	data, err := os.ReadFile(records[0])
	if err != nil {
		t.Fatal(err)
	}
	var m ui.Meta
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Analysis == nil || len(m.Analysis.Claims) != 2 {
		t.Fatalf("expected both claims, got %+v", m.Analysis)
	}
	old, live := m.Analysis.Claims[0], m.Analysis.Claims[1]
	if old.Status != "insufficient" || !strings.Contains(old.Note, "quote_not_located") || live.Status != "supported" {
		t.Errorf("saved-only quote: %+v; live quote: %+v", old, live)
	}
}

// onlyLive checks that no prompt holds what the earlier capture kept, and
// that one holds the page as read now.
func onlyLive(t *testing.T, prompts []string) {
	t.Helper()
	live := false
	for _, p := range prompts {
		if strings.Contains(p, "OLD-") {
			t.Fatalf("a model was shown the earlier capture:\n%s", p)
		}
		live = live || strings.Contains(p, "LIVE-TEXT-SENTINEL")
	}
	if !live {
		t.Error("the page as read now reached no model")
	}
}

// What --revisit is refused with, before anything is spent: an ID that does
// not resolve, too many, --kb alone, an instant run, and a run whose plan
// comes from elsewhere.
func TestRevisitRefusals(t *testing.T) {
	root, id := oldCapture(t)
	many := []string{}
	for range ui.MaxRevisits + 1 {
		many = append(many, "--revisit", id)
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"invalid id":   {[]string{"-p", "q", "--kb", root, "--revisit", "nonsense"}, "invalid_id"},
		"too many":     {append([]string{"-p", "q", "--kb", root}, many...), "at most 10"},
		"kb alone":     {[]string{"-p", "q", "--kb", root}, "needs --revisit"},
		"instant":      {[]string{"-p", "q", "--mode", "instant", "--kb", root, "--revisit", id}, "instant run reads no page again"},
		"with --plan":  {[]string{"--plan", filepath.Join(root, "plan.json"), "--revisit", id}, "[plan revisit]"},
		"with resume":  {[]string{"--resume", filepath.Join(root, "x.partial.json"), "--revisit", id}, "[resume revisit]"},
		"clarify-only": {[]string{"-p", "q", "--clarify-only", "--revisit", id}, "[clarify-only revisit]"},
	} {
		a := &revisitStub{}
		out := t.TempDir()
		if _, err := runCLI(t, out, a, append(c.args, "--reports", out)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if len(a.reads)+len(a.prompts) != 0 {
			t.Errorf("%s: spent %d reads and %d model calls before refusing", name, len(a.reads), len(a.prompts))
		}
	}
}

// --plan-only writes where each chosen page is into the plan, and nothing
// else of it; the approved plan runs without the knowledge base, even once
// the earlier run is gone.
func TestARevisitPlanIsASnapshot(t *testing.T) {
	root, id := oldCapture(t)
	out := t.TempDir()
	planned, err := runCLI(t, out, &revisitStub{}, "-p", "q", "--plan-only", "--jsonl", "--clarify=off", "--reports", out, "--kb", root, "--revisit", id)
	if err != nil {
		t.Fatalf("plan-only: %v", err)
	}
	var plan *ui.Plan
	for _, line := range strings.Split(strings.TrimSpace(planned), "\n") {
		var e ui.Event
		if json.Unmarshal([]byte(line), &e) == nil && e.Type == ui.PlanReady {
			plan = e.Plan
		}
	}
	if plan == nil || len(plan.Revisit) != 1 || plan.Revisit[0].ID != id || plan.Revisit[0].URL != "https://ice.example/fjord" || plan.Revisit[0].RunDate == nil {
		t.Fatalf("plan = %+v", plan)
	}
	if strings.Contains(planned, "OLD-") {
		t.Errorf("the plan carries the earlier capture:\n%s", planned)
	}
	file := filepath.Join(out, "plan.json")
	writeJSON(t, file, plan)
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	a := &revisitStub{}
	if _, err := runCLI(t, out, a, "--plan", file, "--silent", "--reports", out); err != nil {
		t.Fatalf("approved plan: %v", err)
	}
	if len(a.reads) != 1 {
		t.Errorf("the approved plan read %v, want the chosen page", a.reads)
	}
}

// A replay serves the recorded revisits and reads nothing; at another depth
// or budget, which decides what was read, it is refused.
func TestARecordedRevisitReplaysUnread(t *testing.T) {
	root, id := oldCapture(t)
	out := t.TempDir()
	if _, err := runCLI(t, out, &revisitStub{}, "-p", "q", "--silent", "--clarify=off", "--trace", "--reports", out, "--kb", root, "--revisit", id); err != nil {
		t.Fatalf("traced run: %v", err)
	}
	traces, _ := filepath.Glob(filepath.Join(out, "*", "*.trace.json"))
	if len(traces) != 1 {
		t.Fatalf("traces %v", traces)
	}
	if _, err := runCLI(t, out, &revisitStub{}, "--replay", traces[0], "--sources", "9", "--silent", "--reports", out); err == nil || !strings.Contains(err.Error(), "replay it at those") {
		t.Errorf("replay at another budget: %v, want it refused", err)
	}
	a := &revisitStub{}
	tr, err := replay.Load(traces[0])
	if err != nil {
		t.Fatal(err)
	}
	// The recorded values given again are no change: --depth is the old
	// name of --sources.
	if _, err := runCLI(t, out, a, "--replay", traces[0], "--depth", strconv.Itoa(tr.Sources), "--mode", strings.ToUpper(tr.Mode), "--silent", "--reports", out); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(a.reads) != 0 {
		t.Errorf("the replay read %v", a.reads)
	}
	onlyLive(t, a.prompts)
}

// A page the built-in reader saved and reads again is compared with what
// was saved: the same text, or text that differs. kb show names the reader
// that saved it, and no model sees the saved digest.
func TestARevisitComparesWithTheSavedText(t *testing.T) {
	for saved, want := range map[string]string{liveText: ui.TextSame, "an older account of the fjord": ui.TextDiffers} {
		root := t.TempDir()
		m := sidecar()
		m.Citations[0].Reader = tools.DirectReader()
		m.Pages["https://ice.example/fjord"] = saved
		writeJSON(t, filepath.Join(root, "run-1", "fjords.json"), m)
		out, _, err := kbRun(t, "search", "--reports", root, "--json", "--", "fjord")
		var res kb.SearchResult
		if err != nil || json.Unmarshal([]byte(out), &res) != nil || len(res.Results) == 0 {
			t.Fatalf("search: %v\n%s", err, out)
		}
		id := *res.Results[0].Best.ID
		shown, _, err := kbRun(t, "show", "--reports", root, "--json", "--", id)
		var sr kb.ShowResult
		if err != nil || json.Unmarshal([]byte(shown), &sr) != nil || sr.Capture.Reader == nil || *sr.Capture.Reader != tools.DirectReader() {
			t.Fatalf("kb show reader: %v\n%s", err, shown)
		}
		dir := t.TempDir()
		a := &revisitStub{}
		stdout, err := runCLI(t, dir, a, "-p", "q", "--jsonl", "--clarify=off", "--reports", dir, "--kb", root, "--revisit", id)
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if !strings.Contains(stdout, `"text":"`+want+`"`) {
			t.Errorf("saved %q: no %q comparison in --jsonl:\n%s", saved, want, stdout)
		}
		for _, p := range a.prompts {
			if strings.Contains(p, *sr.Capture.TextSHA256) {
				t.Fatalf("a model was shown the saved digest:\n%s", p)
			}
		}
	}
}

// A replay says what the recorded run found of the saved text, read from
// the trace: the comparison is the recording's, and nothing is read.
func TestAReplaySaysTheRecordedComparison(t *testing.T) {
	root := t.TempDir()
	m := sidecar()
	m.Pages["https://ice.example/fjord"] = liveText
	m.Citations[0].Reader = tools.DirectReader()
	writeJSON(t, filepath.Join(root, "run-1", "fjords.json"), m)
	out, _, err := kbRun(t, "search", "--reports", root, "--json", "--", "fjord")
	var res kb.SearchResult
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || len(res.Results) == 0 {
		t.Fatalf("search: %v\n%s", err, out)
	}
	dir := t.TempDir()
	if _, err := runCLI(t, dir, &revisitStub{}, "-p", "q", "--silent", "--clarify=off", "--trace", "--reports", dir, "--kb", root, "--revisit", *res.Results[0].Best.ID); err != nil {
		t.Fatalf("traced run: %v", err)
	}
	traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	a := &revisitStub{}
	stdout, err := runCLI(t, dir, a, "--replay", traces[0], "--jsonl", "--reports", dir)
	if err != nil || len(a.reads) != 0 {
		t.Fatalf("replay: %v, reads %v", err, a.reads)
	}
	var got *ui.RevisitOutcome
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		var e ui.Event
		if json.Unmarshal([]byte(line), &e) == nil && e.Revisit != nil {
			got = e.Revisit
		}
	}
	if got == nil || got.Outcome != ui.RevisitRead || got.Text != ui.TextSame {
		t.Errorf("replayed outcome %+v, want the page read and its text the same", got)
	}
}

func oldCaptureWithShortID(t *testing.T) (root, fullID, shortID string) {
	t.Helper()
	root = t.TempDir()
	m := sidecar()
	m.Citations[0].Title, m.Citations[0].Query = "OLD-TITLE-SENTINEL", "OLD-QUERY-SENTINEL fjord"
	m.Pages["https://ice.example/fjord"] = oldText
	writeJSON(t, filepath.Join(root, "run-1", "fjords.json"), m)

	searchOut, _, err := kbRun(t, "search", "--reports", root, "--json", "--", "fjord valley")
	if err != nil {
		t.Fatal(err)
	}
	var res kb.SearchResult
	if err := json.Unmarshal([]byte(searchOut), &res); err != nil || len(res.Results) == 0 || res.Results[0].Best.ShortID == nil {
		t.Fatalf("search: %v\n%s", err, searchOut)
	}
	return root, *res.Results[0].Best.ID, *res.Results[0].Best.ShortID
}

func planFromJSONL(jsonl string) *ui.Plan {
	for _, line := range strings.Split(strings.TrimSpace(jsonl), "\n") {
		var e ui.Event
		if json.Unmarshal([]byte(line), &e) == nil && e.Type == ui.PlanReady {
			return e.Plan
		}
	}
	return nil
}

func savedRevisits(dir string) []ui.RevisitOutcome {
	records, _ := filepath.Glob(filepath.Join(dir, "*", "*.json"))
	for _, r := range records {
		var m ui.Meta
		if data, err := os.ReadFile(r); err == nil && json.Unmarshal(data, &m) == nil && len(m.Revisits) > 0 {
			return m.Revisits
		}
	}
	return nil
}

func TestRevisitAcceptsShortIDPrefixAndRecordsFullID(t *testing.T) {
	root, fullID, shortID := oldCaptureWithShortID(t)
	prefix := shortID[:8]

	out := t.TempDir()
	planned, err := runCLI(t, out, &revisitStub{}, "-p", "q", "--plan-only", "--jsonl", "--clarify=off", "--reports", out, "--kb", root, "--revisit", prefix)
	if err != nil {
		t.Fatalf("plan-only with short prefix: %v", err)
	}
	if plan := planFromJSONL(planned); plan == nil || len(plan.Revisit) != 1 || plan.Revisit[0].ID != fullID {
		t.Fatalf("plan revisit = %+v, want canonical full ID %q", plan, fullID)
	}

	runDir := t.TempDir()
	if _, err := runCLI(t, runDir, &revisitStub{}, "-p", "q", "--jsonl", "--clarify=off", "--reports", runDir, "--kb", root, "--revisit", prefix); err != nil {
		t.Fatalf("run with short prefix: %v", err)
	}
	if got := savedRevisits(runDir); len(got) != 1 || got[0].Outcome != ui.RevisitRead || got[0].ID != fullID {
		t.Errorf("saved revisits = %+v, want read with canonical full ID %q", got, fullID)
	}

	if _, err := runCLI(t, t.TempDir(), &revisitStub{}, "-p", "q", "--kb", root, "--revisit", "00000000", "--reports", t.TempDir()); err == nil || !strings.Contains(err.Error(), kb.CodeNotFound) {
		t.Errorf("unknown short ID revisit = %v, want not_found", err)
	}
}

// A page staged on the serve page whose run was deleted, or changed, since was
// found missing only by the planning step, once the clarifying one had been
// paid for, and named by its encoded ID. The launch itself is refused, before
// the run starts, naming each such page by its address and no other.
func TestServeRefusesALaunchWithAGoneRevisit(t *testing.T) {
	root, kept := oldCapture(t)
	base := webKBBase(root)
	stage := func(name string) string {
		t.Helper()
		m := sidecar()
		url := "https://" + name + ".example/page"
		m.Citations[0].URL = url
		writeJSON(t, filepath.Join(root, name, name+".json"), m)
		ref, err := base.Find(name+"/"+name+".json", url)
		if err != nil {
			t.Fatal(err)
		}
		return ref.ID
	}
	deleted, changed := stage("deleted"), stage("changed")
	if err := os.RemoveAll(filepath.Join(root, "deleted")); err != nil {
		t.Fatal(err)
	}
	m := sidecar()
	m.Question = "another run"
	writeJSON(t, filepath.Join(root, "changed", "changed.json"), m)

	runs := make(chan web.Request, 1)
	s, closeRoot, err := web.NewDir(t.Context(), root, func(_ context.Context, r web.Request, w io.Writer) {
		runs <- r
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	}, web.Hooks{Revisit: webRevisitCheck(base)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	const deletedURL, changedURL = "https://deleted.example/page", "https://changed.example/page"
	for name, tc := range map[string]struct {
		req  web.Request
		want []string
	}{
		"clarify, deleted": {web.Request{ClarifyOnly: true, Revisit: []string{kept, deleted}}, []string{deletedURL, "Remove it"}},
		"clarify, both":    {web.Request{ClarifyOnly: true, Revisit: []string{deleted, kept, changed}}, []string{deletedURL, changedURL, "Remove them"}},
		"plan, changed":    {web.Request{PlanOnly: true, Revisit: []string{changed}}, []string{changedURL, "Remove it"}},
	} {
		code, body := launchFromPage(t, s, tc.req)
		if code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want 422: %s", name, code, body)
		}
		for _, want := range tc.want {
			if !strings.Contains(body, want) {
				t.Errorf("%s: %q does not say %q", name, body, want)
			}
		}
		if strings.Contains(body, "ice.example") || strings.Contains(body, "a1.") || strings.Contains(body, "--revisit") {
			t.Errorf("%s: %q names a page still there, an ID or a flag", name, body)
		}
	}
	if len(runs) != 0 {
		t.Fatalf("a refused launch ran: %+v", <-runs)
	}
	if code, body := launchFromPage(t, s, web.Request{ClarifyOnly: true, Revisit: []string{kept}}); code != http.StatusAccepted {
		t.Fatalf("a page still saved: status %d: %s", code, body)
	}
	if r := <-runs; len(r.Revisit) != 1 || r.Revisit[0] != kept {
		t.Errorf("the run was sent %v, want the page still saved", r.Revisit)
	}
}

// launchFromPage posts r as the serve page launches it, and returns the
// answer's status and body.
func launchFromPage(t *testing.T, s *web.Server, r web.Request) (int, string) {
	t.Helper()
	r.Question = "How do fjords form?"
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/run", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:40000"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w.Code, w.Body.String()
}
