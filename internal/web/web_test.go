package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

type sse struct {
	id    int64
	event string
	data  string
}

// readEvents reads SSE messages from body until it has n of them.
func readEvents(t *testing.T, sc *bufio.Scanner, n int) []sse {
	t.Helper()
	var out []sse
	var cur sse
	for len(out) < n && sc.Scan() {
		switch ln := sc.Text(); {
		case ln == "":
			out = append(out, cur)
			cur = sse{}
		case strings.HasPrefix(ln, "id: "):
			cur.id, _ = strconv.ParseInt(ln[4:], 10, 64)
		case strings.HasPrefix(ln, "event: "):
			cur.event = ln[7:]
		case strings.HasPrefix(ln, "data: "):
			cur.data = ln[6:]
		}
	}
	if len(out) < n {
		t.Fatalf("stream ended after %d of %d events: %v", len(out), n, sc.Err())
	}
	return out
}

// connect opens the event stream, resuming after cursor when it is not "".
func connect(t *testing.T, url, cursor string) (*bufio.Scanner, func()) {
	t.Helper()
	req, _ := http.NewRequest("GET", url+"/api/events", nil)
	if cursor != "" {
		req.Header.Set("Last-Event-ID", cursor)
	}
	// A stream missing an event waits forever; the timeout fails it instead.
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	return bufio.NewScanner(resp.Body), func() { _ = resp.Body.Close() }
}

func launch(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Post(url+"/api/run", "application/json", strings.NewReader(`{"question":"q"}`))
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// A reload resumes from Last-Event-ID: it gets every line after the one it
// saw, none twice, through to the done line, even though the run wrote each
// line in two pieces.
func TestReplayResumesWithoutDuplicates(t *testing.T) {
	step := make(chan struct{})
	run := func(ctx context.Context, _ Request, w io.Writer) {
		for i := range 4 {
			if i == 2 {
				<-step
			}
			_, _ = fmt.Fprintf(w, `{"type":"info","detail":"%d"}`, i)
			_, _ = io.WriteString(w, "\n")
		}
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{}, run).Handler())
	defer srv.Close()

	if code := launch(t, srv.URL); code != http.StatusAccepted {
		t.Fatalf("launch = %d", code)
	}
	sc, closeFirst := connect(t, srv.URL, "")
	first := readEvents(t, sc, 3) // start, 0, 1
	closeFirst()
	if !strings.Contains(first[0].data, `"type":"start"`) || !strings.Contains(first[2].data, `"detail":"1"`) {
		t.Fatalf("first connection got %v", first)
	}
	close(step)

	sc, closeSecond := connect(t, srv.URL, strconv.FormatInt(first[2].id, 10))
	defer closeSecond()
	rest := readEvents(t, sc, 3) // 2, 3, done
	for i, e := range rest {
		if e.id != first[2].id+int64(i)+1 {
			t.Errorf("event %d has id %d after cursor %d", i, e.id, first[2].id)
		}
	}
	if !strings.Contains(rest[0].data, `"detail":"2"`) || !strings.Contains(rest[2].data, `"type":"done"`) {
		t.Errorf("resumed stream = %v, want lines 2, 3 and done", rest)
	}
}

// Ids keep counting across runs, so a tab holding the last run's id replays
// the new run from its start line instead of skipping it; a cursor whose lines
// were dropped gets a gap, not a stream that quietly starts mid-run.
func TestCursorsAcrossRunsAndGaps(t *testing.T) {
	lines := 0
	run := func(_ context.Context, _ Request, w io.Writer) {
		for range lines {
			_, _ = io.WriteString(w, "{}\n")
		}
	}
	s := New(context.Background(), fstest.MapFS{}, run)
	s.max = 4
	wait := func() {
		for {
			s.mu.Lock()
			idle := s.cancel == nil
			s.mu.Unlock()
			if idle {
				return
			}
			runtime.Gosched()
		}
	}

	lines = 2
	s.begin(Request{})
	wait()
	got, _, _, _, _ := s.since(-1)
	if len(got) != 3 {
		t.Fatalf("first run replays %d lines, want start + 2", len(got))
	}
	last := s.base + int64(len(s.lines)) - 1

	lines = 10
	s.begin(Request{})
	wait()
	if s.start <= last {
		t.Fatalf("second run starts at id %d, not after the first run's %d", s.start, last)
	}
	got, from, gap, _, _ := s.since(last)
	if !gap || from != s.base || len(got) != s.max {
		t.Errorf("old cursor: gap=%v from=%d (base %d) lines=%d, want a gap and the %d kept lines", gap, from, s.base, len(got), s.max)
	}
	if _, _, gap, _, _ := s.since(s.base); gap {
		t.Error("a cursor inside the kept lines reported a gap")
	}
	if got, from, _, _, _ := s.since(1 << 62); from != s.base || len(got) != s.max {
		t.Errorf("a cursor ahead of the stream did not restart at the run: from=%d lines=%d", from, len(got))
	}
}

// The launch spends API credits, so it takes JSON only (another site's form
// or text/plain POST needs no preflight), answers only to localhost (a
// rebound name is same-origin to the browser), and runs one at a time.
func TestLaunchGuards(t *testing.T) {
	release := make(chan struct{})
	run := func(ctx context.Context, _ Request, w io.Writer) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		_, _ = io.WriteString(w, `{"type":"done","status":"cancelled"}`+"\n")
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{}, run).Handler())
	defer srv.Close()
	defer close(release)

	resp, _ := http.Post(srv.URL+"/api/run", "text/plain", strings.NewReader(`{"question":"q"}`))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain launch = %d, want 415", resp.StatusCode)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/", nil)
	req.Host = "evil.example:80"
	resp, _ = http.DefaultClient.Do(req)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Host = %d, want 403", resp.StatusCode)
	}
	// A server that has run nothing says so, or a tab reconnecting after a
	// restart keeps showing the dead process's run as live.
	sc, closeIdle := connect(t, srv.URL, "12345")
	if got := readEvents(t, sc, 1); got[0].event != "idle" {
		t.Errorf("fresh server's first event = %+v, want idle", got[0])
	}
	closeIdle()
	// httptest listens on 127.0.0.1, which the Host check accepts.
	if code := launch(t, srv.URL); code != http.StatusAccepted {
		t.Fatalf("launch = %d", code)
	}
	if code := launch(t, srv.URL); code != http.StatusConflict {
		t.Errorf("second launch while one runs = %d, want 409", code)
	}
	resp, _ = http.Post(srv.URL+"/api/cancel", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("cancel = %d, want 202", resp.StatusCode)
	}
	sc, done := connect(t, srv.URL, "")
	defer done()
	if got := readEvents(t, sc, 2); got[0].event == "idle" || !strings.Contains(got[1].data, "cancelled") {
		t.Errorf("cancelled run's stream = %v", got)
	}
}

var (
	sampleRunJSON        = []byte(`{"version":"1","question":"Sample question?","timestamp":"2026-01-01T00:00:00Z","report":"Sample report.","citations":[]}`)
	sampleCheckpointJSON = []byte(`{"version":1,"question":"Sample checkpoint?","plan":[{"name":"topic"}]}`)
)

// The start screen lists past runs from the reports directory, newest first,
// without the trace files that sit beside them.
func TestRunsListsReportsNewestFirst(t *testing.T) {
	now := time.Now()
	reports := fstest.MapFS{
		"old-1.json":       {ModTime: now.Add(-time.Hour), Data: sampleRunJSON},
		"new-2.json":       {ModTime: now, Data: sampleRunJSON},
		"new-2.md":         {ModTime: now},
		"new-2.trace.json": {ModTime: now, Data: sampleCheckpointJSON},
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/runs")
	if err != nil {
		t.Fatalf("runs: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got []run
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 2 || got[0].Name != "new-2.json" || got[1].Name != "old-1.json" {
		t.Errorf("runs = %+v, want new-2.json then old-1.json", got)
	}
}

// A question's several runs are numbered over the whole directory: the
// list is cut to 50, and run 2 counted among those alone lost its number
// once run 1 fell past the cut.
func TestRunsNumberAQuestionsRunsBeforeTheCut(t *testing.T) {
	now := time.Now()
	hash := strings.Repeat("ab", 16)
	reports := fstest.MapFS{
		"q-" + hash + ".json":                {ModTime: now.Add(-100 * time.Hour), Data: sampleRunJSON},
		"q-" + hash + "-2.json":              {ModTime: now, Data: sampleRunJSON},
		"q-" + hash + ".c0ffee.partial.json": {ModTime: now, Data: sampleCheckpointJSON},
		"once-" + hash + ".json":             {ModTime: now, Data: sampleRunJSON},
	}
	for i := range 60 {
		reports[fmt.Sprintf("filler-%02d-%s.json", i, hash)] = &fstest.MapFile{ModTime: now.Add(-time.Duration(i+1) * time.Minute), Data: sampleRunJSON}
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/runs")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got []run
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	numbers := map[string]int{}
	for _, r := range got {
		numbers[r.Name] = r.Number
	}
	if _, listed := numbers["q-"+hash+".json"]; listed || len(got) != 50 {
		t.Fatalf("run 1 should fall past the cut of 50: %d listed", len(got))
	}
	if n := numbers["q-"+hash+"-2.json"]; n != 2 {
		t.Errorf("run 2 numbered %d past the cut, want 2", n)
	}
	if n := numbers["once-"+hash+".json"] + numbers["q-"+hash+".c0ffee.partial.json"]; n != 0 {
		t.Errorf("a question run once, or a checkpoint, was numbered")
	}
}

// A search covers every run in the directory, not the 50 the page lists: a
// filter over the listing could never find an older run. It keeps the runs
// holding every word, as /resume's picker does, in the headline, the
// question or the name, and leaves interrupted runs to their own list.
func TestRunsSearchFindsARunPastTheCut(t *testing.T) {
	now := time.Now()
	hash := strings.Repeat("ab", 16)
	sidecar := func(question, title string) []byte {
		b, _ := json.Marshal(map[string]string{"version": "1", "question": question, "title": title})
		return append(b[:len(b)-1], []byte(`,"timestamp":"2026-01-01T00:00:00Z"}`)...)
	}
	reports := fstest.MapFS{
		"why-do-otters-hold-hands-" + hash + ".json": {
			ModTime: now.Add(-100 * time.Hour), Data: sidecar("Why do otters hold hands while drifting?", "Otters asleep"),
		},
		"why-do-otters-hold-hands-" + hash + "-2.json":              {ModTime: now, Data: sidecar("Why do otters hold hands?", "")},
		"lighthouse-lenses-" + hash + ".json":                       {ModTime: now.Add(-200 * time.Hour), Data: sidecar("How do Fresnel optics work?", "")},
		"the-earth-s-core-" + hash + ".json":                        {ModTime: now.Add(-300 * time.Hour), Data: sidecar("What is inside the planet?", "")},
		"why-do-otters-hold-hands-" + hash + ".c0ffee.partial.json": {ModTime: now, Data: sampleCheckpointJSON},
	}
	for i := range 60 {
		reports[fmt.Sprintf("filler-%02d-%s.json", i, hash)] = &fstest.MapFile{ModTime: now.Add(-time.Duration(i+1) * time.Minute), Data: sampleRunJSON}
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()

	if got := listRuns(t, srv.URL+"/api/runs"); len(got) != 50 {
		t.Fatalf("no search lists %d runs, want the 50 most recent", len(got))
	}
	got := listRuns(t, srv.URL+"/api/runs?q=%20%20OTTERS%20%20%20hands%20")
	if len(got) != 2 || got[0].Name != "why-do-otters-hold-hands-"+hash+"-2.json" || got[1].Number != 1 || got[0].Number != 2 {
		t.Fatalf("otters search = %+v, want both finished runs, numbered 2 then 1", got)
	}
	otters1 := "why-do-otters-hold-hands-" + hash + ".json"
	for _, c := range []struct {
		why, q string
		want   []string
	}{
		{"a word only the question holds", "drifting", []string{otters1}},
		{"a word only the headline holds", "asleep", []string{otters1}},
		{"a run with no head, by its name", "lighthouse+lenses", []string{"lighthouse-lenses-" + hash + ".json"}},
		{"a name as the list reads it back", "earth's+core", []string{"the-earth-s-core-" + hash + ".json"}},
		{"a name as it is spelled", "earth+s+core", []string{"the-earth-s-core-" + hash + ".json"}},
		{"a run must hold every word", "otters+lighthouse", nil},
		{"the name's hash is not searched", hash[:8], nil},
	} {
		var names []string
		for _, r := range listRuns(t, srv.URL+"/api/runs?q="+c.q) {
			names = append(names, r.Name)
		}
		if !slices.Equal(names, c.want) {
			t.Errorf("%s: search %q = %v, want %v", c.why, c.q, names, c.want)
		}
	}
}

// The page shows the model and search the server's runs use.
func TestInfoServesTheSetup(t *testing.T) {
	calls := 0
	s := New(context.Background(), fstest.MapFS{}, nil)
	s.Info = func() (any, error) {
		calls++
		return map[string]string{"model": "m" + strconv.Itoa(calls)}, nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	for want := 1; want <= 2; want++ {
		resp, err := http.Get(srv.URL + "/api/info")
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		_ = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if got["model"] != "m"+strconv.Itoa(want) {
			t.Errorf("load %d: %v", want, got)
		}
	}
	bare := httptest.NewServer(New(context.Background(), fstest.MapFS{}, nil).Handler())
	defer bare.Close()
	resp, err := http.Get(bare.URL + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || strings.TrimSpace(string(b)) != "{}" {
		t.Errorf("no Info: %d %q", resp.StatusCode, b)
	}
}

// The page calls the server by path; a typo in one is invisible until a
// button does nothing.
func TestPageCallsTheServedEndpoints(t *testing.T) {
	for _, path := range []string{`"/api/events"`, `"/api/runs"`, `"/api/run"`, `"/api/cancel"`, `"/reports/"`, `"/api/report/"`, `"/api/ask"`, `"/api/info"`, `"/api/plan"`, `"/api/revision/"`, `"/api/compare/"`} {
		if !strings.Contains(string(page), path) {
			t.Errorf("index.html never calls %s", path)
		}
	}
}

// The report view is for reading: citations and claim IDs come out, the
// Markdown is rendered, and raw HTML a model or a page smuggled in does not.
// What only looks like a claim ID, in a link's destination or in code, stays:
// stripping the Markdown source cut it out of both, sending the reader to a
// different URL.
func TestReportRendersWithoutCitations(t *testing.T) {
	sidecar, _ := json.Marshal(map[string]string{
		"version":   "1",
		"question":  "Which model leads?",
		"timestamp": "2026-01-01T00:00:00Z",
		"report": "## Answer\n\n" +
			"Qwen leads ([aireiter](https://a.example/x), [kingy](https://k.example)) on most tests [c4, c6] (c1).\n\n" +
			"| A | B |\n|---|---|\n| x ([s](https://s.example)) | y |\n\n" +
			"<script>alert(1)</script>\n\nSee [the docs](https://d.example).\n\n" +
			"Not citations: [a](https://e.example/a/(c1)), [b](https://e.example/[c4]) and `use [c1] here`.\n",
	})
	reports := fstest.MapFS{
		"r.json":      {Data: sidecar},
		"failed.json": {Data: []byte(`{"version":"1","question":"Empty summarizer?","timestamp":"2026-01-01T00:00:00Z","report":""}`)},
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()

	code, body := getReport(t, srv.URL, "r.json")
	if code != http.StatusOK {
		t.Fatalf("report = %d, want 200", code)
	}
	for _, want := range []string{"<h2>Answer</h2>", "Qwen leads on most tests.", "<td>x</td>", `<a href="https://d.example">the docs</a>`,
		`<a href="https://e.example/a/(c1)">a</a>`, `<a href="https://e.example/%5Bc4%5D">b</a>`, "<code>use [c1] here</code>"} {
		if !strings.Contains(body, want) {
			t.Errorf("report lacks %q:\n%s", want, body)
		}
	}
	for _, bad := range []string{"aireiter", "s.example", "[c4, c6]", " (c1).", "<script>"} {
		if strings.Contains(body, bad) {
			t.Errorf("report still has %q:\n%s", bad, body)
		}
	}
	for name, want := range map[string]int{"failed.json": http.StatusNotFound, "missing.json": http.StatusNotFound,
		"..%2Fr.json": http.StatusBadRequest, "r.md": http.StatusBadRequest} {
		if code, _ := getReport(t, srv.URL, name); code != want {
			t.Errorf("report %s = %d, want %d", name, code, want)
		}
	}
}

// uncite works on goldmark's HTML. Every shape the summarizer writes a source
// group in comes out. What stays as written: parentheses with the answer's
// own prose between two links (a pattern that crossed from one link to the
// next ate that clause), code, fenced or inline, and a destination or a title
// that only looks like a claim ID. The title is escaped by goldmark, so its
// ">" cannot end the tag early and leave "(c1)" looking like text.
func TestUnciteOnGoldmarkOutput(t *testing.T) {
	for _, tc := range []struct{ md, want string }{
		{"x ([a](https://a.example), [b](https://b.example)).", "<p>x.</p>\n"},
		{"x ([a](https://a.example); [b](https://b.example \"T\")).", "<p>x.</p>\n"},
		{"x ([a](https://a.example) and [b](https://b.example)).", "<p>x.</p>\n"},
		{"x ([a](https://a.example), [b](https://b.example), and [c](https://c.example)).", "<p>x.</p>\n"},
		{"x ([**a**](https://a.example), [b](https://b.example)).", "<p>x.</p>\n"},
		{"x [c4 and c6] (c1).", "<p>x.</p>\n"},
		{"([a](https://a.example))", "<p></p>\n"},
		{"(see [a](https://a.example))", "<p>(see <a href=\"https://a.example\">a</a>)</p>\n"},
		{"x ([a](https://a.example) argues this, while [b](https://b.example)).",
			"<p>x (<a href=\"https://a.example\">a</a> argues this, while <a href=\"https://b.example\">b</a>).</p>\n"},
		{"x ([a](https://a.example), see also [b](https://b.example))",
			"<p>x (<a href=\"https://a.example\">a</a>, see also <a href=\"https://b.example\">b</a>)</p>\n"},
		{"[x](https://e.example \"see > (c1)\")", "<p><a href=\"https://e.example\" title=\"see &gt; (c1)\">x</a></p>\n"},
		{"```go\nf([c1]) (c2)\n```", "<pre><code class=\"language-go\">f([c1]) (c2)\n</code></pre>\n"},
		{"`use [c1] here`", "<p><code>use [c1] here</code></p>\n"},
		{"[a](https://e.example/a/(c1))", "<p><a href=\"https://e.example/a/(c1)\">a</a></p>\n"},
	} {
		var html strings.Builder
		if err := markdown.Convert([]byte(tc.md), &html); err != nil {
			t.Fatal(err)
		}
		if got := uncite(html.String()); got != tc.want {
			t.Errorf("uncite(%q) = %q, want %q", tc.md, got, tc.want)
		}
	}
}

// Splitting into tags and text and joining them again must lose nothing,
// or HTML with no citation in it would still come out changed.
func TestUnciteLeavesOtherHTMLWhole(t *testing.T) {
	for _, html := range []string{"<p>a &lt; b</p>", "<p>a < b", "x <", "<td>[c]</td>", "<!-- raw HTML omitted -->", ""} {
		if got := uncite(html); got != html {
			t.Errorf("uncite(%q) = %q, want it unchanged", html, got)
		}
	}
}

func getReport(t *testing.T, url, name string) (int, string) {
	t.Helper()
	resp, err := http.Get(url + "/api/report/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// The page hands back the plan it edited; the server passes it to the run as
// the page wrote it, and the run checks it.
func TestLaunchPassesThePlanThrough(t *testing.T) {
	got := make(chan Request, 1)
	run := func(_ context.Context, r Request, w io.Writer) {
		got <- r
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{}, run).Handler())
	defer srv.Close()
	// A launch made before the last run released its slot is refused; the
	// page would try again, and so does this.
	post := func(body string) Request {
		t.Helper()
		for range 200 {
			resp, err := http.Post(srv.URL+"/api/run", "application/json", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusConflict {
				return <-got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("the server never took the launch")
		return Request{}
	}
	plan := `{"question":"q","sub_topics":[{"name":"a"}]}`
	if r := post(`{"plan":` + plan + `}`); string(r.Plan) != plan {
		t.Errorf("the run got plan %s, want %s", r.Plan, plan)
	}
	// The page's Research sends plan_only; misread, every launch would run
	// in full before the reader saw the plan.
	if r := post(`{"question":"q","plan_only":true}`); !r.PlanOnly {
		t.Error("plan_only was not read from the request")
	}
	if r := post(`{"plan":{"question":"q"},"refine":"more"}`); !r.PlanOnly || r.Refine != "more" {
		t.Errorf("a change to a plan was taken as %+v", r)
	}
	if r := post(`{"question":"q","settings":{"mode":"deep","follow-ups":"off"}}`); r.Settings["mode"] != "deep" || r.Settings["follow-ups"] != "off" {
		t.Errorf("settings were not read from the request: %v", r.Settings)
	}
}

// listRuns is the start screen's list of runs at a URL of /api/runs.
func listRuns(t *testing.T, url string) []run {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out []run
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out
}

// discardRun asks to discard name and returns the status.
func discardRun(t *testing.T, url, name string) int {
	t.Helper()
	req, _ := http.NewRequest("DELETE", url+"/api/runs/"+name, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// checkpointServer serves a report and an interrupted run's checkpoint; its
// runs wait for release.
func checkpointServer(t *testing.T) (srv *httptest.Server, reports fstest.MapFS, got chan Request, release chan struct{}) {
	reports = fstest.MapFS{
		"q-1.json":              {ModTime: time.Now(), Data: sampleRunJSON},
		"q-1.ab12.partial.json": {ModTime: time.Now(), Data: sampleCheckpointJSON},
	}
	got, release = make(chan Request, 1), make(chan struct{})
	s := New(context.Background(), reports, func(_ context.Context, r Request, w io.Writer) {
		got <- r
		<-release
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	})
	s.remove = func(name string) error { delete(reports, name); return nil }
	srv = httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv, reports, got, release
}

// An interrupted run's checkpoint is listed apart from finished runs, so the
// start screen can offer to resume it, and not while a run is active, which
// may be the one writing it. Resume takes only a checkpoint's bare name in
// the reports directory.
func TestInterruptedRunsAreOfferedForResume(t *testing.T) {
	srv, _, got, release := checkpointServer(t)
	defer close(release)
	if l := listRuns(t, srv.URL+"/api/runs"); len(l) != 2 || !slices.ContainsFunc(l, func(r run) bool { return r.Interrupted && r.Name == "q-1.ab12.partial.json" }) {
		t.Errorf("runs = %+v, want the report and the checkpoint marked interrupted", l)
	}
	for _, bad := range []string{"../q-1.ab12.partial.json", "sub/q.partial.json", "q-1.json"} {
		if code := post(t, srv.URL, `{"resume":"`+bad+`"}`); code != http.StatusBadRequest {
			t.Errorf("resume %q = %d, want 400", bad, code)
		}
	}
	// A resumed run has its own plan: the change was dropped and the run went
	// on, announced as a change to a plan.
	if code := post(t, srv.URL, `{"resume":"q-1.ab12.partial.json","refine":"more"}`); code != http.StatusBadRequest {
		t.Errorf("a resume with a change = %d, want 400", code)
	}
	if code := post(t, srv.URL, `{"resume":"q-1.ab12.partial.json"}`); code != http.StatusAccepted {
		t.Fatalf("resume = %d", code)
	}
	if r := <-got; r.Resume != "q-1.ab12.partial.json" {
		t.Errorf("the run got resume %q", r.Resume)
	}
	if l := listRuns(t, srv.URL+"/api/runs"); len(l) != 1 || l[0].Interrupted {
		t.Errorf("runs while one is active = %+v, want no checkpoint offered", l)
	}
}

// Discard gives up an interrupted run's saved work: only a checkpoint, and
// not while a run is active.
func TestDiscardRemovesOnlyACheckpoint(t *testing.T) {
	srv, reports, got, release := checkpointServer(t)
	if code := post(t, srv.URL, `{"question":"q"}`); code != http.StatusAccepted {
		t.Fatalf("launch = %d", code)
	}
	<-got
	if code := discardRun(t, srv.URL, "q-1.ab12.partial.json"); code != http.StatusConflict {
		t.Errorf("discard during a run = %d, want 409", code)
	}
	close(release)
	for range 200 {
		if discardRun(t, srv.URL, "q-1.ab12.partial.json") == http.StatusNoContent {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, ok := reports["q-1.ab12.partial.json"]; ok {
		t.Error("discard left the checkpoint")
	}
	if code := discardRun(t, srv.URL, "q-1.json"); code != http.StatusBadRequest {
		t.Errorf("discard of a report = %d, want 400", code)
	}
}

func lockedCheckpointServer(t *testing.T) (srv *httptest.Server, dir string, locked map[string]bool, launched chan Request) {
	t.Helper()
	dir = t.TempDir()
	files := map[string][]byte{
		"q-1.json":                       sampleRunJSON,
		"active.ab12.partial.json":       sampleCheckpointJSON,
		".active.ab12.partial.json.lock": []byte(`{}`),
		"idle.cd34.partial.json":         sampleCheckpointJSON,
		".idle.cd34.partial.json.lock":   []byte(`{}`),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	locked = map[string]bool{"active.ab12.partial.json": true}
	launched = make(chan Request, 1)
	s := New(context.Background(), root.FS(), func(_ context.Context, r Request, w io.Writer) {
		launched <- r
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	})
	s.root = root
	s.remove = root.Remove
	s.Locked = func(_ *os.Root, name string) bool { return locked[name] }
	s.Lock = func(r *os.Root, name string) (any, func(bool), bool, error) {
		if locked[name] {
			return nil, nil, true, nil
		}
		return "tok", func(removeLock bool) {
			if removeLock {
				_ = r.Remove("." + name + ".lock")
			}
		}, false, nil
	}
	srv = httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv, dir, locked, launched
}

func runNames(runs []run) []string {
	out := make([]string, len(runs))
	for i, r := range runs {
		out[i] = r.Name
	}
	return out
}

func assertDiscardUnlocked(t *testing.T, url, dir string) {
	t.Helper()
	// Discarding a missing checkpoint returns 404 without creating a lock file.
	if code := discardRun(t, url, "missing.ef56.partial.json"); code != http.StatusNotFound {
		t.Errorf("discard missing = %d, want 404", code)
	}
	if _, err := os.Stat(filepath.Join(dir, ".missing.ef56.partial.json.lock")); err == nil {
		t.Error("discard of missing checkpoint created a lock file")
	}
	// Discarding an idle checkpoint removes both checkpoint and companion lock.
	if code := discardRun(t, url, "idle.cd34.partial.json"); code != http.StatusNoContent {
		t.Errorf("discard idle = %d, want 204", code)
	}
	for _, name := range []string{"idle.cd34.partial.json", ".idle.cd34.partial.json.lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("discard left %s behind", name)
		}
	}
}

func TestLockedCheckpointOmittedAndRefused(t *testing.T) {
	srv, dir, locked, launched := lockedCheckpointServer(t)

	// While active.ab12.partial.json is locked, it is omitted from /api/runs
	// while the idle checkpoint and finished report stay listed.
	names := runNames(listRuns(t, srv.URL+"/api/runs"))
	if slices.Contains(names, "active.ab12.partial.json") || !slices.Contains(names, "idle.cd34.partial.json") || !slices.Contains(names, "q-1.json") {
		t.Fatalf("runs = %v, want idle checkpoint and finished report without active checkpoint", names)
	}

	// Resuming or discarding the locked checkpoint returns 409 Conflict.
	if code := post(t, srv.URL, `{"resume":"active.ab12.partial.json"}`); code != http.StatusConflict {
		t.Errorf("resume locked = %d, want 409", code)
	}
	if code := discardRun(t, srv.URL, "active.ab12.partial.json"); code != http.StatusConflict {
		t.Errorf("discard locked = %d, want 409", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "active.ab12.partial.json")); err != nil {
		t.Errorf("locked checkpoint was deleted: %v", err)
	}

	assertDiscardUnlocked(t, srv.URL, dir)

	// Once the external lock is released, the checkpoint appears as stopped and
	// can be resumed.
	locked["active.ab12.partial.json"] = false
	runs := listRuns(t, srv.URL+"/api/runs")
	if !slices.ContainsFunc(runs, func(r run) bool { return r.Interrupted && r.Name == "active.ab12.partial.json" }) {
		t.Fatalf("unlocked checkpoint not listed as interrupted: %+v", runs)
	}
	if code := post(t, srv.URL, `{"resume":"active.ab12.partial.json"}`); code != http.StatusAccepted {
		t.Fatalf("resume after unlock = %d, want 202", code)
	}
	if got := <-launched; got.Resume != "active.ab12.partial.json" {
		t.Errorf("launched resume = %q", got.Resume)
	}
}

// Two servers racing to resume the same checkpoint: the first acquires the
// lock synchronously before returning 202 and passes it into its run context;
// the second gets 409 without starting a run or emitting a start event. When
// the first run ends without taking ownership, the lock is released and the
// second server can resume.
func TestResumeContentionRefusesWithoutStarting(t *testing.T) {
	reports := fstest.MapFS{"shared.ab12.partial.json": {ModTime: time.Now(), Data: []byte(`{}`)}}
	var lockMu sync.Mutex
	held := map[string]bool{}
	lockHook := func(_ *os.Root, name string) (any, func(bool), bool, error) {
		lockMu.Lock()
		defer lockMu.Unlock()
		if held[name] {
			return nil, nil, true, nil
		}
		held[name] = true
		return "held:" + name, func(bool) {
			lockMu.Lock()
			delete(held, name)
			lockMu.Unlock()
		}, false, nil
	}

	gotLock := make(chan any, 1)
	release := make(chan struct{})
	s1 := New(context.Background(), reports, func(ctx context.Context, _ Request, _ io.Writer) {
		gotLock <- CheckpointLock(ctx)
		<-release
	})
	s1.Lock = lockHook
	srv1 := httptest.NewServer(s1.Handler())
	t.Cleanup(srv1.Close)

	s2Started := make(chan Request, 1)
	s2 := New(context.Background(), reports, func(_ context.Context, r Request, _ io.Writer) {
		s2Started <- r
	})
	s2.Lock = lockHook
	srv2 := httptest.NewServer(s2.Handler())
	t.Cleanup(srv2.Close)

	if code := post(t, srv1.URL, `{"resume":"shared.ab12.partial.json"}`); code != http.StatusAccepted {
		t.Fatalf("first resume = %d, want 202", code)
	}
	// Contending resume arrives immediately after 202 (before s1 finishes):
	// must fail synchronously with 409, no run launched, no start line written.
	if code := post(t, srv2.URL, `{"resume":"shared.ab12.partial.json"}`); code != http.StatusConflict {
		t.Fatalf("contending resume = %d, want 409", code)
	}
	select {
	case r := <-s2Started:
		t.Fatalf("contending server started a run: %+v", r)
	default:
	}
	s2.mu.Lock()
	lines := len(s2.lines)
	s2.mu.Unlock()
	if lines != 0 {
		t.Fatalf("contending server emitted %d lines, want 0", lines)
	}
	if tok := <-gotLock; tok != "held:shared.ab12.partial.json" {
		t.Fatalf("run context lock = %v, want held token", tok)
	}

	// Releasing s1 drops the lock automatically even if s1's run didn't consume it.
	close(release)
	for range 200 {
		if post(t, srv2.URL, `{"resume":"shared.ab12.partial.json"}`) == http.StatusAccepted {
			<-s2Started
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("lock was not released after first run exited")
}

// If a concurrent discard deletes the checkpoint between the initial lookup and
// lock acquisition, POST /api/run revalidates under the lock, releases it,
// cleans up any stray companion lock file, and returns 404 without starting a
// run or emitting a start event.
func TestResumeRejectsCheckpointRemovedBeforeLock(t *testing.T) {
	dir := t.TempDir()
	name := "vanishing.ab12.partial.json"
	cpPath := filepath.Join(dir, name)
	lockPath := filepath.Join(dir, "."+name+".lock")
	if err := os.WriteFile(cpPath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var started, released, removedLock bool
	s, closeRoot, err := NewDir(context.Background(), dir, func(context.Context, Request, io.Writer) {
		started = true
	}, Hooks{
		Lock: func(root *os.Root, n string) (any, func(bool), bool, error) {
			// Deterministically remove the checkpoint right as lock acquisition
			// runs (simulating a concurrent discard finishing in that window).
			if err := root.Remove(n); err != nil {
				return nil, nil, false, err
			}
			f, err := root.OpenFile("."+n+".lock", os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				return nil, nil, false, err
			}
			return "held", func(rm bool) {
				released = true
				_ = f.Close()
				if rm {
					removedLock = true
					_ = root.Remove("." + n + ".lock")
				}
			}, false, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRoot() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	if code := post(t, srv.URL, `{"resume":"`+name+`"}`); code != http.StatusNotFound {
		t.Fatalf("POST /api/run after concurrent discard = %d, want 404", code)
	}
	if !released || !removedLock {
		t.Errorf("lock cleanup = released:%v removedLock:%v, want both true", released, removedLock)
	}
	if started {
		t.Error("runner was invoked for a discarded checkpoint")
	}
	s.mu.Lock()
	lines := len(s.lines)
	s.mu.Unlock()
	if lines != 0 {
		t.Errorf("server emitted %d lines, want 0", lines)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stray lock file after 404: Stat = %v, want os.ErrNotExist", err)
	}
}

// If a second DELETE races behind a first DELETE that removes the checkpoint
// and its companion lock between the initial lookup and lock acquisition, the
// losing DELETE cleans up the fresh companion it just created and returns 404.
func TestDiscardCleansUpOrphanLockWhenCheckpointRemovedBeforeLock(t *testing.T) {
	dir := t.TempDir()
	name := "raced.ab12.partial.json"
	cpPath := filepath.Join(dir, name)
	lockPath := filepath.Join(dir, "."+name+".lock")
	if err := os.WriteFile(cpPath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var released, removedLock bool
	s, closeRoot, err := NewDir(context.Background(), dir, nil, Hooks{
		Lock: func(root *os.Root, n string) (any, func(bool), bool, error) {
			if err := root.Remove(n); err != nil {
				return nil, nil, false, err
			}
			f, err := root.OpenFile("."+n+".lock", os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				return nil, nil, false, err
			}
			return "held", func(rm bool) {
				released = true
				_ = f.Close()
				if rm {
					removedLock = true
					_ = root.Remove("." + n + ".lock")
				}
			}, false, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRoot() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	if code := discardRun(t, srv.URL, name); code != http.StatusNotFound {
		t.Fatalf("raced DELETE = %d, want 404", code)
	}
	if !released || !removedLock {
		t.Errorf("lock cleanup = released:%v removedLock:%v, want both true", released, removedLock)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphan lock file left after raced DELETE: Stat = %v, want os.ErrNotExist", err)
	}
}

func post(t *testing.T, url, body string) int {
	t.Helper()
	resp, err := http.Post(url+"/api/run", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// ask posts a question about a run and returns the status and body.
func ask(t *testing.T, url, contentType, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url+"/api/ask", contentType, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A question spends model requests, so it is guarded as a launch is, and it
// names a run's .json in the reports directory and nothing else: not a path
// out of it, not a checkpoint or a trace, which hold no report.
func TestAskGuards(t *testing.T) {
	reports := fstest.MapFS{
		"r.json":         {Data: sampleRunJSON},
		"plan.json":      {Data: []byte(`{"question":"Plan?","depth":{"key":"standard"},"sub_topics":[{"name":"a"}]}`)},
		"r.partial.json": {Data: sampleCheckpointJSON},
		"r.trace.json":   {Data: sampleCheckpointJSON},
	}
	s := New(context.Background(), reports, nil)
	asked := 0
	s.Ask = func(context.Context, string, []Turn, []Before, string, string) (string, any, []string, error) {
		asked++
		return "ok", nil, nil, nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	if code, _ := ask(t, srv.URL, "text/plain", `{"run":"r.json","question":"q"}`); code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain ask = %d, want 415", code)
	}
	for run, want := range map[string]int{"../r.json": 400, "r.partial.json": 400, "r.trace.json": 400, "r.md": 400, "plan.json": 400, "missing.json": 404} {
		if code, _ := ask(t, srv.URL, "application/json", `{"run":"`+run+`","question":"q"}`); code != want {
			t.Errorf("ask about %s = %d, want %d", run, code, want)
		}
	}
	if code, _ := ask(t, srv.URL, "application/json", `{"run":"r.json","question":"  "}`); code != http.StatusBadRequest {
		t.Errorf("an empty question = %d, want 400", code)
	}
	if asked != 0 {
		t.Errorf("a refused question reached the model %d times", asked)
	}
}

// The page sends the conversation it shows with each question, and gets the
// answer back as written and rendered, its links kept: they are the answer's sources. Raw
// HTML a model wrote does not survive, as in the report.
func TestAskRendersTheAnswer(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{"r.json": {Data: sampleRunJSON}}, nil)
	var gotRun, gotQ string
	var gotTurns []Turn
	s.Ask = func(_ context.Context, run string, turns []Turn, _ []Before, _, q string) (string, any, []string, error) {
		gotRun, gotTurns, gotQ = run, turns, q
		return "It costs **12 euros** ([docs](https://a.example/acme)).\n\n<script>alert(1)</script>", nil, nil, nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	code, body := ask(t, srv.URL, "application/json",
		`{"run":"r.json","question":"And in dollars?","turns":[{"question":"How much?","answer":"12 euros"}]}`)
	if code != http.StatusOK {
		t.Fatalf("ask = %d: %s", code, body)
	}
	// The page sends the Markdown back as the conversation's next turn: the
	// rendered text alone would lose the URLs the model cited.
	var got struct{ Answer, HTML string }
	if err := json.Unmarshal([]byte(body), &got); err != nil || !strings.Contains(got.Answer, "(https://a.example/acme)") {
		t.Fatalf("ask returned %q (%v), want JSON with the Markdown answer", body, err)
	}
	body = got.HTML
	if gotRun != "r.json" || gotQ != "And in dollars?" || len(gotTurns) != 1 || gotTurns[0] != (Turn{Question: "How much?", Answer: "12 euros"}) {
		t.Errorf("asked run=%q q=%q turns=%+v", gotRun, gotQ, gotTurns)
	}
	for _, want := range []string{"<strong>12 euros</strong>", `<a href="https://a.example/acme">docs</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("answer lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Errorf("raw HTML came through:\n%s", body)
	}
}

// The review's edits go to the server, which works out the budget and the
// settings as the terminal brief does; the page keeps no copy of either.
func TestPlanEditsGoToThePlanFunc(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{}, nil)
	var got struct{ plan, key, value string }
	s.Plan = func(plan json.RawMessage, key, value string) (any, error) {
		got.plan, got.key, got.value = string(plan), key, value
		return map[string]int{"per_topic": 5}, nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/api/plan", "application/json",
		strings.NewReader(`{"plan":{"question":"q"},"key":"mode","value":"deep"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]int
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if got.plan != `{"question":"q"}` || got.key != "mode" || got.value != "deep" || out["per_topic"] != 5 {
		t.Errorf("PlanFunc got %+v and answered %v", got, out)
	}
	bare := httptest.NewServer(New(context.Background(), fstest.MapFS{}, nil).Handler())
	defer bare.Close()
	resp2, err := http.Post(bare.URL+"/api/plan", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotImplemented {
		t.Errorf("no PlanFunc: status %d, want 501", resp2.StatusCode)
	}
}

// The guard read only the Host header, which any client sets: with --addr
// off loopback, another machine sending Host: localhost launched runs on
// this machine's credentials. The peer address is checked too.
func TestRemotePeerIsRefusedWhateverItsHost(t *testing.T) {
	ran := make(chan struct{}, 1)
	run := func(context.Context, Request, io.Writer) { ran <- struct{}{} }
	h := New(context.Background(), fstest.MapFS{}, run).Handler()
	req := httptest.NewRequest("POST", "http://localhost/api/run", strings.NewReader(`{"question":"q"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.9:40000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("remote peer with Host: localhost = %d, want 403", rec.Code)
	}
	select {
	case <-ran:
		t.Error("a remote peer launched a run")
	case <-time.After(50 * time.Millisecond):
	}
	for _, peer := range []string{"127.0.0.1:5000", "[::1]:5000", "[::ffff:127.0.0.1]:5000"} {
		if !loopbackPeer(peer) {
			t.Errorf("loopbackPeer(%q) = false", peer)
		}
	}
}

// Discard checked that no run was active, let the lock go, and removed the
// checkpoint: a launch in that gap, resuming this very checkpoint, lost it
// under its feet. A launch waits until the removal is done.
func TestDiscardHoldsOffALaunch(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{}, func(context.Context, Request, io.Writer) {})
	launched := make(chan bool, 1)
	removing := make(chan struct{})
	s.remove = func(string) error {
		go func() {
			code, _ := s.begin(Request{Question: "q"})
			launched <- code == 0
		}()
		close(removing)
		select {
		case <-launched:
			t.Error("a run launched while the checkpoint was being removed")
		case <-time.After(50 * time.Millisecond):
		}
		return nil
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/runs/q-1.ab12.partial.json", nil)
	req.SetPathValue("name", "q-1.ab12.partial.json")
	s.discard(rec, req)
	<-removing
	if rec.Code != http.StatusNoContent {
		t.Errorf("discard = %d, want 204", rec.Code)
	}
	select {
	case <-launched: // after the removal, it goes ahead
	case <-time.After(time.Second):
		t.Error("the launch never went ahead after the removal")
	}
}

// The page's edit buttons write the report's revisions, so they are
// guarded as a launch is: JSON only, a run's .json by bare name, and one of
// the three actions.
func TestEditGuards(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{
		"r.json":    {Data: sampleRunJSON},
		"plan.json": {Data: []byte(`{"question":"Plan?","sub_topics":[{"name":"a"}]}`)},
	}, nil)
	var got []string
	s.Edit = func(_ context.Context, run string, _ []Before, action, _ string) (any, []string, error) {
		got = append(got, run+" "+action)
		return map[string]int{"revision": 1}, nil, nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	post := func(ct, body string) int {
		t.Helper()
		r, err := http.Post(srv.URL+"/api/edit", ct, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		return r.StatusCode
	}
	if code := post("text/plain", `{"run":"r.json","action":"save"}`); code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain edit = %d, want 415", code)
	}
	for _, body := range []string{`{"run":"../r.json","action":"save"}`, `{"run":"r.partial.json","action":"save"}`, `{"run":"r.json","action":"delete"}`, `{"run":"plan.json","action":"undo"}`} {
		if code := post("application/json", body); code != http.StatusBadRequest {
			t.Errorf("edit %s = %d, want 400", body, code)
		}
	}
	if code := post("application/json", `{"run":"r.json","action":"undo"}`); code != http.StatusOK || len(got) != 1 || got[0] != "r.json undo" {
		t.Errorf("edit = %d, calls %v", code, got)
	}
}

// With an edit saved, the report read is the revision's, not the .json's.
func TestReportIsTheRevisionInEffect(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{"r.json": {Data: []byte(`{"version":"1","question":"Original?","timestamp":"2026-01-01T00:00:00Z","report":"the original"}`)}}, nil)
	s.Active = func(_ *os.Root, _ string) (string, any, string, error) {
		return "the **edit**", map[string]int{"revision": 2}, "", nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	r, err := http.Get(srv.URL + "/api/report/r.json")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if !strings.Contains(string(b), "<strong>edit</strong>") || strings.Contains(string(b), "original") {
		t.Errorf("report = %s", b)
	}
	r, err = http.Get(srv.URL + "/api/revision/r.json")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(r.Body)
	_ = r.Body.Close()
	if strings.TrimSpace(string(b)) != `{"html":"\u003cp\u003ethe \u003cstrong\u003eedit\u003c/strong\u003e\u003c/p\u003e\n","revision":2}` {
		t.Errorf("revision = %s", b)
	}
}

// A chart opened on its own is an SVG document: served from the reports
// directory it may draw and nothing else, and no file's type is sniffed.
func TestReportFilesHoldSVGToDrawing(t *testing.T) {
	reports := fstest.MapFS{
		"chart-0123456789abcdef.svg": {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		"run.md":                     {Data: []byte("# r")},
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()
	for name, csp := range map[string]bool{"chart-0123456789abcdef.svg": true, "run.md": false} {
		resp, err := http.Get(srv.URL + "/reports/" + name)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: status %d, nosniff %q", name, resp.StatusCode, resp.Header.Get("X-Content-Type-Options"))
		}
		if got := resp.Header.Get("Content-Security-Policy"); (got != "") != csp || csp && !strings.Contains(got, "default-src 'none'") {
			t.Errorf("%s: CSP %q", name, got)
		}
	}
	// The page keeps an image only when the run drew it.
	if !strings.Contains(string(page), "if (!charts.has(src)) { img.remove(); continue; }") {
		t.Error("inert() no longer drops the images the run did not draw")
	}
}

// A run's headline is listed with it, read from the head of its .json and
// never past the timestamp; a run before headlines lists none, and a corrupt
// file is omitted rather than listed.
func TestRunsListTheReportTitle(t *testing.T) {
	now := time.Now()
	reports := fstest.MapFS{
		"titled.json":         {ModTime: now, Data: []byte(`{"version":"1","question":"q?","title":"  EU Power\n Mix ","timestamp":"2026-01-01T00:00:00Z"}`)},
		"older.json":          {ModTime: now.Add(-time.Minute), Data: []byte(`{"version":"1","question":"q?","timestamp":"2026-01-01T00:00:00Z","title":"late"}`)},
		"broken.json":         {ModTime: now.Add(-time.Hour), Data: []byte(`not json`)},
		"run.a1.partial.json": {ModTime: now.Add(-2 * time.Hour), Data: []byte(`{"version":1,"question":"checkpoint?","title":"checkpoint","plan":[{"name":"a"}]}`)},
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/runs")
	if err != nil {
		t.Fatalf("runs: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got []run
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	titles := map[string]string{}
	for _, r := range got {
		titles[r.Name] = r.Title
	}
	want := map[string]string{"titled.json": "EU Power Mix", "older.json": "", "run.a1.partial.json": ""}
	if !maps.Equal(titles, want) {
		t.Errorf("titles = %v, want %v", titles, want)
	}
}

// Helper JSON files (plans, refined plans, clarifying questions, answers,
// arbitrary/corrupt JSON, invalid checkpoints) in --reports never appear in
// /api/runs (full or search) and are rejected with HTTP 400 on /api/report,
// /api/revision, /api/ask, and /api/edit, while legacy and empty-summarizer
// runs continue to work normally.
func TestRunsAndEndpointsRejectNonRunJSON(t *testing.T) {
	now := time.Now()
	reports := fstest.MapFS{
		"plan.json":                    {ModTime: now, Data: []byte(`{"question":"Plan topic?","depth":{"key":"standard"},"sub_topics":[{"name":"a"}],"report":{"format":"brief"}}`)},
		"plan-refined.json":            {ModTime: now, Data: []byte(`{"question":"Refined plan?","sub_topics":[{"name":"a"}]}`)},
		"questions.json":               {ModTime: now, Data: []byte(`{"questions":[{"id":"q1","text":"Which coast?"}],"answers":[]}`)},
		"answers.json":                 {ModTime: now, Data: []byte(`{"questions":[],"answers":[{"question":"Which coast?","answer":"Pacific"}]}`)},
		"arbitrary.json":               {ModTime: now, Data: []byte(`{"foo":"bar"}`)},
		"null.json":                    {ModTime: now, Data: []byte(`null`)},
		"bad.ab12.partial.json":        {ModTime: now, Data: []byte(`{"version":1,"question":"Missing plan?"}`)},
		"empty-plan.ab12.partial.json": {ModTime: now, Data: []byte(`{"version":1,"question":"Empty plan?","plan":[]}`)},
		"legacy.json":                  {ModTime: now.Add(-time.Minute), Data: []byte(`{"version":"1","question":"Legacy question?","timestamp":"2026-01-01T00:00:00Z","report":"Legacy body.","citations":[]}`)},
		"empty-report.json":            {ModTime: now.Add(-2 * time.Minute), Data: []byte(`{"version":"1","question":"No summary?","timestamp":"2026-01-02T00:00:00Z","report":"","citations":null}`)},
		"valid.cd34.partial.json":      {ModTime: now.Add(-3 * time.Minute), Data: sampleCheckpointJSON},
	}
	s := New(context.Background(), reports, nil)
	s.Ask = func(context.Context, string, []Turn, []Before, string, string) (string, any, []string, error) {
		return "ok", nil, nil, nil
	}
	s.Edit = func(context.Context, string, []Before, string, string) (any, []string, error) {
		return map[string]int{"revision": 1}, nil, nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	names := runNames(listRuns(t, srv.URL+"/api/runs"))
	slices.Sort(names)
	want := []string{"empty-report.json", "legacy.json", "valid.cd34.partial.json"}
	if !slices.Equal(names, want) {
		t.Fatalf("/api/runs = %v, want %v", names, want)
	}
	if searched := runNames(listRuns(t, srv.URL+"/api/runs?q=plan")); len(searched) != 0 {
		t.Fatalf("/api/runs?q=plan = %v, want empty", searched)
	}

	for _, bad := range []string{"plan.json", "plan-refined.json", "questions.json", "answers.json", "arbitrary.json", "null.json"} {
		if code, _ := getReport(t, srv.URL, bad); code != http.StatusBadRequest {
			t.Errorf("GET /api/report/%s = %d, want 400", bad, code)
		}
		resp, err := http.Get(srv.URL + "/api/revision/" + bad)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET /api/revision/%s = %d, want 400", bad, resp.StatusCode)
		}
		if code, _ := ask(t, srv.URL, "application/json", `{"run":"`+bad+`","question":"q"}`); code != http.StatusBadRequest {
			t.Errorf("POST /api/ask %s = %d, want 400", bad, code)
		}
		editResp, err := http.Post(srv.URL+"/api/edit", "application/json", strings.NewReader(`{"run":"`+bad+`","action":"undo"}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = editResp.Body.Close()
		if editResp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST /api/edit %s = %d, want 400", bad, editResp.StatusCode)
		}
	}

	// Valid runs still work: legacy returns 200, empty-summarizer returns 404.
	if code, body := getReport(t, srv.URL, "legacy.json"); code != http.StatusOK || !strings.Contains(body, "Legacy body.") {
		t.Errorf("GET /api/report/legacy.json = %d %q, want 200", code, body)
	}
	if code, _ := getReport(t, srv.URL, "empty-report.json"); code != http.StatusNotFound {
		t.Errorf("GET /api/report/empty-report.json = %d, want 404", code)
	}
}

func assertGETStatus(t *testing.T, url string, want int) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Errorf("GET %s = %d, want %d", url, resp.StatusCode, want)
	}
}

func TestKBEndpoints(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{}, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// Unconfigured hooks return 501.
	for _, u := range []string{"/api/kb/search?q=glacier", "/api/kb/show?id=abc12345", "/api/kb/check?q=glacier"} {
		assertGETStatus(t, srv.URL+u, http.StatusNotImplemented)
	}

	var gotQuery string
	var gotLimit int
	s.KBSearch = func(_ context.Context, q string, limit int) (any, error) {
		gotQuery, gotLimit = q, limit
		if q == "bad" {
			return nil, &StatusError{Code: http.StatusBadRequest, Err: errors.New("bad query")}
		}
		return map[string]any{"query": q, "limit": limit}, nil
	}
	s.KBShow = func(_ context.Context, id string) (any, error) {
		if id == "missing" {
			return nil, &StatusError{Code: http.StatusNotFound, Err: errors.New("not found")}
		}
		if id == "stale" {
			return nil, &StatusError{Code: http.StatusConflict, Err: errors.New("stale capture")}
		}
		return map[string]any{"capture": map[string]string{"id": id}}, nil
	}
	s.KBCheck = func(_ context.Context, q string, limit int) (any, error) {
		return map[string]any{"question": q, "limit": limit}, nil
	}

	// Missing parameters, bad limits, StatusError mappings, and happy paths.
	for _, tc := range []struct {
		url  string
		want int
	}{
		{"/api/kb/search", http.StatusBadRequest},
		{"/api/kb/search?q=ok&limit=0", http.StatusBadRequest},
		{"/api/kb/search?q=ok&limit=101", http.StatusBadRequest},
		{"/api/kb/show", http.StatusBadRequest},
		{"/api/kb/check", http.StatusBadRequest},
		{"/api/kb/check?q=ok&limit=abc", http.StatusBadRequest},
		{"/api/kb/search?q=bad", http.StatusBadRequest},
		{"/api/kb/show?id=missing", http.StatusNotFound},
		{"/api/kb/show?id=stale", http.StatusConflict},
		{"/api/kb/show?id=abcd1234", http.StatusOK},
		{"/api/kb/check?q=how+do+glaciers+move", http.StatusOK},
	} {
		assertGETStatus(t, srv.URL+tc.url, tc.want)
	}

	assertGETStatus(t, srv.URL+"/api/kb/search?q=fjords&limit=15", http.StatusOK)
	if gotQuery != "fjords" || gotLimit != 15 {
		t.Errorf("search got (%q, %d), want (fjords, 15)", gotQuery, gotLimit)
	}
}

func TestLaunchRevisitValidationAndStartEvent(t *testing.T) {
	gotCh := make(chan Request, 2)
	s := New(context.Background(), fstest.MapFS{}, func(_ context.Context, r Request, w io.Writer) {
		gotCh <- r
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	})
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// Revisit cannot be combined with resume or plan.
	for _, body := range []string{
		`{"resume":"a.1234.partial.json","revisit":["abcd1234"]}`,
		`{"plan":{"question":"q"},"revisit":["abcd1234"]}`,
	} {
		resp, err := http.Post(srv.URL+"/api/run", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", body, resp.StatusCode)
		}
	}

	// Clarify-only launch preserves revisit on both the RunFunc request and the start event.
	resp, err := http.Post(srv.URL+"/api/run", "application/json",
		strings.NewReader(`{"question":"How do fjords form?","clarify_only":true,"revisit":["a1.id.1","a1.id.2"]}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST clarify_only+revisit = %d, want 202", resp.StatusCode)
	}
	req := <-gotCh
	if !slices.Equal(req.Revisit, []string{"a1.id.1", "a1.id.2"}) {
		t.Fatalf("RunFunc Revisit = %v, want [a1.id.1 a1.id.2]", req.Revisit)
	}
	s.mu.Lock()
	startLine := string(s.lines[0])
	s.mu.Unlock()
	if !strings.Contains(startLine, `"revisit":["a1.id.1","a1.id.2"]`) {
		t.Errorf("start event missing revisit: %s", startLine)
	}
}

func TestModelSwitchGoesToItsHook(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{}, nil)
	do := func(method, path, kind, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:40000"
		req.Header.Set("Content-Type", kind)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	const js = "application/json"
	if code, _ := do("GET", "/api/models", "", ""); code != http.StatusNotImplemented {
		t.Errorf("no Models: %d, want 501", code)
	}
	if code, _ := do("POST", "/api/model", js, `{}`); code != http.StatusNotImplemented {
		t.Errorf("no SetModel: %d, want 501", code)
	}
	var picked []string
	s.Models = func() (any, error) { return []string{"a"}, nil }
	s.SetModel = func(id string) (any, error) {
		picked = append(picked, id)
		if id == "bad" {
			return nil, &StatusError{Code: http.StatusBadRequest, Err: errors.New("not saved")}
		}
		return []string{id}, nil
	}
	if code, body := do("GET", "/api/models", "", ""); code != http.StatusOK || body != `["a"]` {
		t.Errorf("models: %d %s", code, body)
	}
	if code, body := do("POST", "/api/model", js, `{"id":"a"}`); code != http.StatusOK || body != `["a"]` {
		t.Errorf("pick: %d %s", code, body)
	}
	if code, body := do("POST", "/api/model", js, `{"id":"bad"}`); code != http.StatusBadRequest || body != "not saved" {
		t.Errorf("refused pick: %d %s", code, body)
	}
	for _, c := range []struct{ kind, body string }{{"text/plain", `{"id":"a"}`}, {js, `{`}} {
		if code, _ := do("POST", "/api/model", c.kind, c.body); code < 400 {
			t.Errorf("%s %s: %d, want a refusal", c.kind, c.body, code)
		}
	}
	if len(picked) != 2 {
		t.Errorf("hook called with %q, want the two well-formed picks", picked)
	}
}

// The start line says a run has its configuration: it waits for Pin, which
// holds the slot while every stream says so. A cancel drops the run at once,
// with the configuration still loading.
func TestStartWaitsForThePinnedConfiguration(t *testing.T) {
	type key struct{}
	pinning, pinned := make(chan struct{}, 2), make(chan struct{})
	got, finish := make(chan any, 2), make(chan struct{})
	s := New(context.Background(), fstest.MapFS{}, func(ctx context.Context, _ Request, w io.Writer) {
		got <- ctx.Value(key{})
		<-finish
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	})
	s.Pin = func(ctx context.Context) context.Context {
		pinning <- struct{}{}
		<-pinned
		return context.WithValue(ctx, key{}, "the configuration")
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	code := make(chan int, 1)
	start := func() {
		go func() { code <- launch(t, srv.URL) }()
		<-pinning
	}
	start()
	sc, closeStream := connect(t, srv.URL, "")
	defer closeStream()
	says := func(want ...string) {
		t.Helper()
		for i, ev := range readEvents(t, sc, len(want)) {
			if !strings.Contains(ev.event+" "+ev.data, want[i]) {
				t.Errorf("the stream says %+v, want %s", ev, want[i])
			}
		}
	}
	says("idle", `preparing {"launch":"`)
	if c := launch(t, srv.URL); c != http.StatusConflict {
		t.Errorf("a second launch meanwhile = %d, want 409", c)
	}
	// A cancel meant for another launch leaves this one.
	if c := cancelRun(t, srv.URL, "?launch=other"); c != http.StatusConflict {
		t.Errorf("another launch's cancel = %d, want 409", c)
	}
	if c := cancelRun(t, srv.URL, ""); c != http.StatusAccepted {
		t.Errorf("cancel = %d, want 202", c)
	}
	if c := <-code; c != http.StatusServiceUnavailable {
		t.Errorf("the cancelled launch = %d, want 503", c)
	}
	says(`preparing {"launch":""}`)

	start()
	says(`preparing {"launch":"`)
	close(pinned)
	if c := <-code; c != http.StatusAccepted {
		t.Errorf("the next launch = %d, want 202", c)
	}
	says(`"type":"start"`, `preparing {"launch":""}`)
	close(finish)
	says(`"complete"`)
	if v := <-got; v != "the configuration" || len(got) != 0 {
		t.Errorf("the run's context holds %v, and %d more runs were made", v, len(got))
	}
}

func cancelRun(t *testing.T, url, query string) int {
	t.Helper()
	resp, err := http.Post(url+"/api/cancel"+query, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// A launch carries its name to the start line, and a cancel by that name
// stops it and no other.
func TestCancelNamesItsLaunch(t *testing.T) {
	ended := make(chan struct{})
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{}, func(ctx context.Context, _ Request, _ io.Writer) {
		<-ctx.Done()
		close(ended)
	}).Handler())
	defer srv.Close()
	if c := post(t, srv.URL, `{"question":"q","launch":"mine"}`); c != http.StatusAccepted {
		t.Fatalf("launch = %d", c)
	}
	sc, closeStream := connect(t, srv.URL, "")
	defer closeStream()
	if ev := readEvents(t, sc, 1)[0]; !strings.Contains(ev.data, `"launch":"mine"`) {
		t.Errorf("start line = %s, want the launch's name", ev.data)
	}
	if c := cancelRun(t, srv.URL, "?launch=refused"); c != http.StatusConflict {
		t.Errorf("the refused launch's cancel = %d, want 409", c)
	}
	select {
	case <-ended:
		t.Fatal("it stopped the other's run")
	default:
	}
	if c := cancelRun(t, srv.URL, "?launch=mine"); c != http.StatusAccepted {
		t.Errorf("its own cancel = %d, want 202", c)
	}
	<-ended
}

// A cancel that overtook its launch found nothing to stop, and the launch
// ran: it could not be cancelled while its configuration was loading.
func TestACancelBeforeItsLaunchRefusesIt(t *testing.T) {
	ran := make(chan string, 1)
	s := New(context.Background(), fstest.MapFS{}, func(_ context.Context, r Request, _ io.Writer) { ran <- r.Launch })
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	if c := cancelRun(t, srv.URL, "?launch=early"); c != http.StatusConflict {
		t.Errorf("early cancel = %d, want 409", c)
	}
	if c := post(t, srv.URL, `{"question":"q","launch":"early"}`); c != http.StatusServiceUnavailable {
		t.Errorf("the cancelled launch = %d, want 503", c)
	}
	if c := post(t, srv.URL, `{"question":"q","launch":"next"}`); c != http.StatusAccepted {
		t.Errorf("the next launch = %d, want 202", c)
	}
	if got := <-ran; got != "next" {
		t.Errorf("%q ran", got)
	}
	for range 2 * maxCancelled {
		cancelRun(t, srv.URL, "?launch=gone")
	}
	if n := len(s.cancelled); n != maxCancelled {
		t.Errorf("%d cancelled launches kept, want %d", n, maxCancelled)
	}
}

// A reshape names one finished run in the reports directory and nothing
// else, and the page reads from the start line which run it was.
func TestLaunchReshape(t *testing.T) {
	gotCh := make(chan Request, 1)
	s := New(context.Background(), fstest.MapFS{
		"a.json":         {Data: []byte(`{"question":"q","timestamp":"2026-01-01T00:00:00Z","report":"r","citations":[]}`)},
		"plan.json":      {Data: []byte(`{"question":"q","sub_topics":[]}`)},
		"replay/b.json":  {Data: []byte(`{"question":"q","timestamp":"2026-01-01T00:00:00Z","report":"r","citations":[]}`)},
		"c.partial.json": {Data: []byte(`{"question":"q","plan":[{}]}`)},
	}, func(_ context.Context, r Request, w io.Writer) {
		gotCh <- r
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	})
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	for body, want := range map[string]int{
		`{"reshape":"../a.json"}`:                     http.StatusBadRequest,
		`{"reshape":"replay/b.json"}`:                 http.StatusBadRequest,
		`{"reshape":"c.partial.json"}`:                http.StatusBadRequest,
		`{"reshape":"plan.json"}`:                     http.StatusBadRequest,
		`{"reshape":"gone.json"}`:                     http.StatusNotFound,
		`{"reshape":"a.json","question":"another"}`:   http.StatusBadRequest,
		`{"reshape":"a.json","plan":{"question":""}}`: http.StatusBadRequest,
		`{"reshape":"a.json","plan_only":true}`:       http.StatusBadRequest,
	} {
		if got := post(t, srv.URL, body); got != want {
			t.Errorf("POST %s = %d, want %d", body, got, want)
		}
	}
	if got := post(t, srv.URL, `{"reshape":"a.json","settings":{"format":"brief"}}`); got != http.StatusAccepted {
		t.Fatalf("a reshape = %d, want 202", got)
	}
	if r := <-gotCh; r.Reshape != "a.json" || r.Settings["format"] != "brief" {
		t.Errorf("ran %+v", r)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.Contains(string(s.lines[0]), `"reshape":"a.json"`) {
		t.Errorf("start line = %s", s.lines[0])
	}
}

const compareHash = "-0123456789abcdef0123456789abcdef"

// compareGet serves the runs given by name, as a question, an error and an
// hour, and returns what a path of theirs answers.
func compareGet(t *testing.T, runs map[string][2]string) func(path string) (int, string) {
	t.Helper()
	fsys, hour := fstest.MapFS{}, 0
	for _, name := range slices.Sorted(maps.Keys(runs)) {
		hour++
		data, err := json.Marshal(map[string]any{"question": runs[name][0], "timestamp": "2026-01-01T00:00:00Z",
			"report": "**report** " + name, "error": runs[name][1], "citations": []string{}})
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: data, ModTime: time.Date(2026, 1, 1, hour, 0, 0, 0, time.UTC)}
	}
	srv := httptest.NewServer(New(context.Background(), fsys, nil).Handler())
	t.Cleanup(srv.Close)
	return func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
}

// compared is the runs a report is offered against: name, number, replay.
func compared(t *testing.T, get func(string) (int, string), name string) []string {
	t.Helper()
	code, body := get("/api/compare/" + url.PathEscape(name))
	var runs []run
	if err := json.Unmarshal([]byte(body), &runs); code != http.StatusOK || err != nil {
		t.Fatalf("compare %s = %d %s", name, code, body)
	}
	var out []string
	for _, r := range runs {
		out = append(out, fmt.Sprintf("%s %d %v", r.Name, r.Number, r.Replay))
	}
	return out
}

// A report is compared with the other finished runs of its question, the
// replays' included, which no other list shows.
func TestCompareListsTheRunsOfOneQuestion(t *testing.T) {
	q := "q" + compareHash
	get := compareGet(t, map[string][2]string{
		q + ".json": {"q"}, q + "-2.json": {"q"}, "other" + compareHash + ".json": {"other"},
		"replay/" + q + ".json": {"q"}, "replay/" + q + "-2.json": {"q"}, "replay/" + q + ".trace.json": {"q"},
	})
	// Newest first: the runs' hours follow their names.
	got := compared(t, get, q+".json")
	want := []string{"replay/" + q + ".json 1 true", "replay/" + q + "-2.json 2 true", q + "-2.json 2 false"}
	if !slices.Equal(got, want) {
		t.Errorf("compared with %v, want %v", got, want)
	}
	if got := compared(t, get, "other"+compareHash+".json"); len(got) != 0 {
		t.Errorf("a question run once is compared with %v", got)
	}
	if _, body := get("/api/runs"); strings.Contains(body, "replay/") {
		t.Errorf("past runs list replays: %s", body)
	}
}

// Comparing reaches into the replay directory and nowhere else.
func TestCompareNames(t *testing.T) {
	q := "q" + compareHash
	get := compareGet(t, map[string][2]string{q + ".json": {"q"}, "replay/" + q + ".json": {"q"}, "replay/" + q + ".trace.json": {"q"}})
	if code, body := get("/api/report/" + url.PathEscape("replay/"+q+".json")); code != http.StatusOK || !strings.Contains(body, "<strong>report</strong> replay/") {
		t.Errorf("a replay's report = %d %s", code, body)
	}
	for _, bad := range []string{"replay/../" + q + ".json", "elsewhere/q.json", "replay/" + q + ".trace.json"} {
		if code, _ := get("/api/compare/" + url.PathEscape(bad)); code != http.StatusBadRequest {
			t.Errorf("compare %s = %d, want 400", bad, code)
		}
	}
}

// A run that ended before its report holds a notice in its place: it is
// neither compared nor offered a comparison. A thin run has its report.
func TestCompareLeavesOutRunsWithNoReport(t *testing.T) {
	rescued, thin := "r"+compareHash, "t"+compareHash
	get := compareGet(t, map[string][2]string{
		rescued + ".json": {"r", "report writing failed: timeout"}, rescued + "-2.json": {"r"},
		thin + ".json": {"t", "incomplete research: 3 of 4 searches failed"}, thin + "-2.json": {"t", "analysis failed: timeout"}, thin + "-3.json": {"t"},
	})
	for name, want := range map[string][]string{
		rescued + "-2.json": nil, rescued + ".json": nil,
		thin + ".json": {thin + "-3.json 3 false"}, thin + "-3.json": {thin + ".json 1 false"},
	} {
		if got := compared(t, get, name); !slices.Equal(got, want) {
			t.Errorf("%s is compared with %v, want %v", name, got, want)
		}
	}
}

// A run's saved conversation is served with its answers rendered, raw HTML
// left out, and refused for what is not a finished run.
func TestChatServesTheSavedConversation(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{"r.json": {Data: sampleRunJSON}, "plan.json": {Data: []byte(`{"question":"Plan?"}`)}}, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	get := func(name string) (int, string) {
		t.Helper()
		r, err := http.Get(srv.URL + "/api/chat/" + name)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, strings.TrimSpace(string(b))
	}
	if code, _ := get("r.json"); code != http.StatusNotImplemented {
		t.Errorf("with no hook = %d, want 501", code)
	}
	var turns []Turn
	s.Chat = func(*os.Root, string) ([]Turn, string, error) { return turns, "", nil }
	if code, body := get("r.json"); code != http.StatusOK || body != "[]" {
		t.Errorf("a run never asked about = %d %s, want an empty list", code, body)
	}
	turns = []Turn{{Question: "q?", Answer: "**yes** <script>x</script>", Edit: "saved revision 1"}}
	_, body := get("r.json")
	var got []struct {
		Turn
		HTML string `json:"html"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || len(got) != 1 || got[0].Turn != turns[0] ||
		!strings.Contains(got[0].HTML, "<strong>yes</strong>") || strings.Contains(got[0].HTML, "<script>") {
		t.Errorf("chat = %s, %v", body, err)
	}
	for _, bad := range []string{"plan.json", "r.partial.json", "..%2Fr.json", "r.chat.jsonl"} {
		if code, _ := get(bad); code != http.StatusBadRequest {
			t.Errorf("GET /api/chat/%s = %d, want 400", bad, code)
		}
	}
}

// Recent runs had a run asked about today under the day it was made, where
// /resume had it first. A run asked about before it was written, or never,
// keeps its file's time.
func TestRunsAreDatedByTheirLastQuestion(t *testing.T) {
	now := time.Now()
	s := New(context.Background(), fstest.MapFS{
		"old.json": {Data: sampleRunJSON, ModTime: now.Add(-3 * time.Hour)},
		"new.json": {Data: sampleRunJSON, ModTime: now.Add(-time.Hour)},
		"not.json": {Data: sampleRunJSON, ModTime: now.Add(-2 * time.Hour)},
	}, nil)
	s.LastAsked = func(_ *os.Root, run string) time.Time {
		return map[string]time.Time{"old.json": now, "new.json": now.Add(-4 * time.Hour)}[run]
	}
	got, err := s.listRuns()
	if err != nil || len(got) != 3 || got[0].Name != "old.json" || !got[0].Modified.Equal(now) ||
		!got[1].Modified.Equal(now.Add(-time.Hour)) || got[2].Name != "not.json" || !got[2].Modified.Equal(now.Add(-2*time.Hour)) {
		t.Errorf("runs = %+v, %v; want the one asked about last first", got, err)
	}
}

// The file server leaves chat logs to GET /api/chat, however their name is
// put, a link in one's place included, and serves the rest as it did.
func TestReportFilesLeaveOutChatLogs(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"r.json": string(sampleRunJSON), "r.chat.jsonl": "secret", "r.md": "# r"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("r.json", filepath.Join(dir, "linked.chat.jsonl")); err != nil {
		t.Logf("no link to try: %v", err)
	}
	s, closeRoot, err := NewDir(context.Background(), dir, nil, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	for name, want := range map[string]int{"r.md": 200, "r.json": 200, "r.chat.jsonl": 404, "R.CHAT.JSONL": 404,
		"r.chat.jsonl/": 404, "r%2Echat.jsonl": 404, "linked.chat.jsonl": 404} {
		r, err := http.Get(srv.URL + "/reports/" + name)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != want {
			t.Errorf("GET /reports/%s = %d, want %d", name, r.StatusCode, want)
		}
	}
}
