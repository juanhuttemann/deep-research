package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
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

// Each finished run listed says its confidence and how many conclusions and
// recommendations the fact-check blocked; a run whose .json says neither
// (an older or instant run) and a checkpoint send none.
func TestRunsCarryModelConfidenceAndBlocked(t *testing.T) {
	now := time.Now()
	checked := []byte(`{"version":"1","question":"Checked?","timestamp":"2026-01-01T00:00:00Z","model":"Lab/Atlas-1","confidence":"medium",` +
		`"report":"r","analysis":{"recommendations":[{"statement":"a","blocked":"c1 contradicted"}],` +
		`"conclusions":[{"statement":"b","blocked":"does not follow"},{"statement":"c"}]},"citations":[]}`)
	reports := fstest.MapFS{
		"checked.json":          {ModTime: now, Data: checked},
		"older.json":            {ModTime: now.Add(-time.Hour), Data: sampleRunJSON},
		"q-1.ab12.partial.json": {ModTime: now.Add(-2 * time.Hour), Data: sampleCheckpointJSON},
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/runs")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || len(got) != 3 {
		t.Fatalf("runs = %+v, %v", got, err)
	}
	if got[0]["model"] != "Lab/Atlas-1" || got[0]["confidence"] != "medium" || got[0]["blocked"] != float64(2) {
		t.Errorf("checked run = %+v, want Lab/Atlas-1, medium confidence and 2 blocked", got[0])
	}
	for _, r := range got[1:] {
		if _, ok := r["model"]; ok {
			t.Errorf("%v says a model", r["name"])
		}
		if _, ok := r["confidence"]; ok {
			t.Errorf("%v says a confidence", r["name"])
		}
		if _, ok := r["blocked"]; ok {
			t.Errorf("%v says a blocked count", r["name"])
		}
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
	src := pageSource(t)
	for _, path := range []string{`"/api/events"`, `"/api/runs"`, `"/api/run"`, `"/api/cancel"`, `"/reports/"`, `"/api/report/"`, `"/api/ask"`, `"/api/info"`, `"/api/plan"`, `"/api/revision/"`, `"/api/compare/"`} {
		if !strings.Contains(src, path) {
			t.Errorf("the serve page never calls %s", path)
		}
	}
}

// The page's stylesheet and scripts are separate embedded files. A file the
// page names but the server does not serve leaves it unstyled or dead, one
// served but never named holds code that never runs (and markers the parity
// test would count), and one cached without revalidation runs old code
// against a server `drsh update` replaced.
func TestStaticFilesServeThePage(t *testing.T) {
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{}, nil).Handler())
	defer srv.Close()
	named := regexp.MustCompile(`(?:src|href)="(/static/[^"]+)"`).FindAllStringSubmatch(string(page), -1)
	if len(named) < 2 {
		t.Fatalf("index.html names %d static files", len(named))
	}
	served := map[string]bool{}
	for _, m := range named {
		served[m[1]] = true
		checkStatic(t, srv.URL, m[1])
	}
	err := fs.WalkDir(staticDir, "static", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !served["/"+name] {
			t.Errorf("%s is embedded but index.html never loads it", name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/static/", "/static/js/", "/static/js/none.js", "/static/../index.html"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("GET %s = 200, want no file", path)
		}
	}
}

// checkStatic fetches one static file, then asks again with its ETag.
func checkStatic(t *testing.T, base, path string) {
	t.Helper()
	resp, err := http.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	want := map[string]string{".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8"}[filepath.Ext(path)]
	h := resp.Header
	if resp.StatusCode != http.StatusOK || h.Get("Content-Type") != want || h.Get("Cache-Control") != "no-cache" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("ETag") == "" {
		t.Fatalf("GET %s = %d %v", path, resp.StatusCode, h)
	}
	req, _ := http.NewRequest(http.MethodGet, base+path, nil)
	req.Header.Set("If-None-Match", h.Get("ETag"))
	again, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = again.Body.Close()
	if again.StatusCode != http.StatusNotModified {
		t.Errorf("GET %s with its ETag = %d, want 304", path, again.StatusCode)
	}
}

// pageSource is the page as the browser runs it: index.html and every
// embedded file it loads.
func pageSource(t *testing.T) string {
	t.Helper()
	b := bytes.NewBuffer(slices.Clone(page))
	err := fs.WalkDir(staticDir, "static", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := staticDir.ReadFile(name)
		b.WriteByte('\n')
		b.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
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
		{"x ([a](https://a.example), c1).", "<p>x.</p>\n"},
		{"x [ c1, c2 ] [c1, c2, and c3] `[ c1 ]`.", "<p>x <code>[ c1 ]</code>.</p>\n"},
		{"x [**c1**] [*c2*; c3] `[**c1**]`.", "<p>x <code>[**c1**]</code>.</p>\n"},
		{"x **[c1]** ([a](https://a.example) and [c1] and [b](https://b.example)).", "<p>x.</p>\n"},
		{"x [c1](https://www.a.example/p) [[c2]](https://b.example).",
			"<p>x <a href=\"https://www.a.example/p\">a.example</a> <a href=\"https://b.example\">b.example</a>.</p>\n"},
		{"([a](https://a.example))", "<p></p>\n"},
		{"(see [a](https://a.example))", "<p>(see <a href=\"https://a.example\">a</a>)</p>\n"},
		{"x ([a](https://a.example) argues this, while [b](https://b.example)).",
			"<p>x (<a href=\"https://a.example\">a</a> argues this, while <a href=\"https://b.example\">b</a>).</p>\n"},
		{"x ([a](https://a.example), see also [b](https://b.example))",
			"<p>x (<a href=\"https://a.example\">a</a>, see also <a href=\"https://b.example\">b</a>)</p>\n"},
		{"[x](https://e.example \"see > (c1)\")", "<p><a href=\"https://e.example\" title=\"see &gt; (c1)\">x</a></p>\n"},
		{"```go\nf([c1]) (c2)\n```", "<pre><code class=\"language-go\">f([c1]) (c2)\n</code></pre>\n"},
		{"x (ice, [c1], steam) (ice and [c1] and steam) (see c1, the first) (c1 * c2).",
			"<p>x (ice, steam) (ice and steam) (see c1, the first) (c1 * c2).</p>\n"},
		{"```go\nf(a, [c1], b)\n```", "<pre><code class=\"language-go\">f(a, [c1], b)\n</code></pre>\n"},
		{"```\nf(a, [c1], b)\n```\n\n`x` (ice, [c1], steam).",
			"<pre><code>f(a, [c1], b)\n</code></pre>\n<p><code>x</code> (ice, steam).</p>\n"},
		{"`use [c1] here`", "<p><code>use [c1] here</code></p>\n"},
		{"Water forms ice, [c1], steam. It melts ice and [c1] and steam (see c1, the first).",
			"<p>Water forms ice, steam. It melts ice and steam (see c1, the first).</p>\n"},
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

// With citations asked for, the source links stay and the claim IDs still go,
// but not from code.
func TestReportWithCitations(t *testing.T) {
	const report = "Ice floats ([Ice](https://ice.example/a), [[c1]](https://sea.example/b)) [c1, c2] ([Sea](https://sea.example), c3, revised (2024)). See ([Appendix](/appendix), c1). Run `f [c1]`. [bad](javascript:alert(1))"
	const link = `(<a href="https://ice.example/a">Ice</a>, <a href="https://sea.example/b">sea.example</a>)`
	run := func(report string) *fstest.MapFile {
		data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z", "report": report})
		if err != nil {
			t.Fatal(err)
		}
		return &fstest.MapFile{Data: data}
	}
	srv := httptest.NewServer(New(context.Background(), fstest.MapFS{
		"r.json": run(report), "replay/r.json": run(report), "plain.json": run("Ice floats [c1]."),
	}, nil).Handler())
	defer srv.Close()

	const sea = `(<a href="https://sea.example">Sea</a>`
	code, clean := getReport(t, srv.URL, "r.json")
	if code != http.StatusOK || !strings.Contains(clean, "<p>Ice floats "+sea+", revised (2024)). See. Run <code>f [c1]</code>.") {
		t.Errorf("report = %d %q, want it without citations", code, clean)
	}
	for _, query := range []string{"?citations=0", "?citations="} {
		if _, got := getReport(t, srv.URL, "r.json"+query); got != clean {
			t.Errorf("report%s = %q, want %q", query, got, clean)
		}
	}
	code, cited := getReport(t, srv.URL, "r.json?citations=1")
	if code != http.StatusOK || !strings.Contains(cited, "<p>Ice floats "+link+" "+sea+", revised (2024)). See. Run <code>f [c1]</code>.") {
		t.Errorf("cited report = %d %q, want its source link and no claim IDs", code, cited)
	}
	if strings.Contains(cited, "javascript:") {
		t.Errorf("cited report keeps a javascript: link: %q", cited)
	}

	// Each group is marked, for the page to judge its links.
	marked := strings.Replace(cited, " "+link, `<span class="source-group"> `+link+"</span>", 1)
	// The page switches between the two it got with one revision. A report
	// with no source link has one only, and the page then shows no button.
	for name, want := range map[string][2]string{
		"r.json": {clean, marked}, "replay%2Fr.json": {clean, marked}, "plain.json": {"<p>Ice floats.</p>\n", ""},
	} {
		resp, err := http.Get(srv.URL + "/api/revision/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ HTML, Cited string }
		err = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if err != nil || got.HTML != want[0] || got.Cited != want[1] {
			t.Errorf("revision %s = %+v, %v, want %q", name, got, err, want)
		}
	}
}

// Claim IDs go from the cited report whatever markup they are in, and stay in
// code. One that was a link's whole label left nothing to see or click: that
// link is named by its site. Other labels stay.
func TestCiteDropsClaimIDsAndNamesLinksLeftWithoutALabel(t *testing.T) {
	for _, tc := range []struct{ md, want string }{
		{"x ([[c1]](https://www.ice.example/a?b=1&c=2)).", `<p>x (<a href="https://www.ice.example/a?b=1&amp;c=2">ice.example</a>).</p>`},
		{"x ([**[c1, c2]**](https://ice.example \"T > (c1)\")).", `<p>x (<a href="https://ice.example" title="T &gt; (c1)">ice.example</a>).</p>`},
		{"x ([Ice [c1]](https://ice.example)).", `<p>x (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([`[c1]`](https://ice.example)).", `<p>x (<a href="https://ice.example"><code>[c1]</code></a>).</p>`},
		{"x ([[**c1**]](https://ice.example)).", `<p>x (<a href="https://ice.example">ice.example</a>).</p>`},
		{"x ([[**c1**, *c2* and ~~c3~~]](https://ice.example)).", `<p>x (<a href="https://ice.example">ice.example</a>).</p>`},
		{"x ([Ice [***c1***]](https://ice.example)).", `<p>x (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([c1](https://ice.example), [**c2**, c3](https://sea.example)).", `<p>x (<a href="https://ice.example">ice.example</a>, <a href="https://sea.example">sea.example</a>).</p>`},
		{"x ([c1 rocket](https://ice.example)).", `<p>x (<a href="https://ice.example">c1 rocket</a>).</p>`},
		{"x [**c1**] y [*c2*; c3].", `<p>x y.</p>`},
		{"x [ c1, c2 ] ( **c3** ) y [c1,\nc2].", `<p>x y.</p>`},
		{"x [c1, c2, and c3] (c1 & c2) [c1–c3; c5] (c1 c2) (c1 to c4) [c1-c3,].", `<p>x.</p>`},
		{"x [c1 or so] (c1 rocket) `[ c1, c2 ]`.", `<p>x [c1 or so] (c1 rocket) <code>[ c1, c2 ]</code>.</p>`},
		{"x ([c1–c3](https://ice.example)).", `<p>x (<a href="https://ice.example">ice.example</a>).</p>`},
		{"x [c1/c2] [c1 — c2] [c1, c2.] (c1 or c2) (c1 through c4) [c1‑c3].", `<p>x.</p>`},
		{"x\u00a0[\u00a0c1,\u00a0c2\u202f] (&nbsp;c3&nbsp;) [\u200bc4\u2060].", `<p>x.</p>`},
		// What joins an ID after a comma.
		{"x ([Ice](https://ice.example), c1, or c2) ([Ice](https://ice.example), or c1; & c2).", `<p>x (<a href="https://ice.example">Ice</a>) (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([Ice](https://ice.example), c1, to c4) ([Ice](https://ice.example), **c1**, through c4, / c5, and/or c6).", `<p>x (<a href="https://ice.example">Ice</a>) (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([Ice](https://ice.example) c1, to c4).", `<p>x (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([Ice](https://ice.example), c1, or [Sea](https://sea.example)) ([Ice](https://ice.example), c1, or rocket).",
			`<p>x (<a href="https://ice.example">Ice</a>, or <a href="https://sea.example">Sea</a>) (<a href="https://ice.example">Ice</a>, or rocket).</p>`},
		// What leads a phrase, in markup or not, is of the IDs after it.
		{"x ([Ice](https://ice.example), c1, **or c2**) ([Ice](https://ice.example), c1, **or** c2) ([Ice](https://ice.example), *c1*, ***to** c4*) ([Ice](https://ice.example), c1, ~~and/or c2~~).",
			"<p>x (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>).</p>"},
		{"x ([Ice](https://ice.example), c1, to c4 [Sea](https://sea.example)) ([Ice](https://ice.example), **or c2** [Sea](https://sea.example)) ([Ice](https://ice.example), c1, and, c2).",
			"<p>x (<a href=\"https://ice.example\">Ice</a>, <a href=\"https://sea.example\">Sea</a>) (<a href=\"https://ice.example\">Ice</a>, <strong>or </strong><a href=\"https://sea.example\">Sea</a>) (<a href=\"https://ice.example\">Ice</a>).</p>"},
		// Before prose it is of that, unless it joined it to IDs now gone.
		{"x (c1, to explain [Ice](https://ice.example)) (c1, **to explain** [Ice](https://ice.example)) (c1, through [Ice](https://ice.example)) ([c1] to explain [Ice](https://ice.example)).",
			"<p>x (to explain <a href=\"https://ice.example\">Ice</a>) (<strong>to explain</strong> <a href=\"https://ice.example\">Ice</a>) (through <a href=\"https://ice.example\">Ice</a>) (to explain <a href=\"https://ice.example\">Ice</a>).</p>"},
		{"x (c1, -5 degrees by [Ice](https://ice.example)) ([Ice](https://ice.example), c1, to explain [Sea](https://sea.example)) ([Ice](https://ice.example), or, as said, c1).",
			"<p>x (-5 degrees by <a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>, to explain <a href=\"https://sea.example\">Sea</a>) (<a href=\"https://ice.example\">Ice</a>, or, as said).</p>"},
		{"x (c1, and [Ice](https://ice.example)) (c1, **or** [Ice](https://ice.example)) (c1, and/or [Ice](https://ice.example)) (c1, and to explain [Ice](https://ice.example)).",
			"<p>x (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (to explain <a href=\"https://ice.example\">Ice</a>).</p>"},
		// What follows an ID, and is of the text after it or only joins the two.
		{"x ([c1] -5 degrees by [Ice](https://ice.example)) ([c1] to [explain Ice](https://ice.example)) (c1 to [explain Ice](https://ice.example)) ([c1] **through** [Ice](https://ice.example)).",
			"<p>x (-5 degrees by <a href=\"https://ice.example\">Ice</a>) (to <a href=\"https://ice.example\">explain Ice</a>) (to <a href=\"https://ice.example\">explain Ice</a>) (<strong>through</strong> <a href=\"https://ice.example\">Ice</a>).</p>"},
		{"x ([c1] – [Ice](https://ice.example)) ([c1] / [Ice](https://ice.example)) ([c1] and [Ice](https://ice.example)) ([c1]: [Ice](https://ice.example)) ([c1] and -5 degrees by [Ice](https://ice.example)) ([c1] -[Ice](https://ice.example)).",
			"<p>x (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (-5 degrees by <a href=\"https://ice.example\">Ice</a>) (-<a href=\"https://ice.example\">Ice</a>).</p>"},
		{"x ([Ice](https://ice.example), c1, and [c2] -5 degrees) ([Ice](https://ice.example) and [c1] -5 degrees).",
			"<p>x (<a href=\"https://ice.example\">Ice</a>, and -5 degrees) (<a href=\"https://ice.example\">Ice</a> -5 degrees).</p>"},
		{"x (c1: to [explain Ice](https://ice.example)) (**c1:** to [explain Ice](https://ice.example)) (**c1 and c2:** see [Ice](https://ice.example)) ([Ice](https://ice.example), c1: -5 degrees) ([c1]: to [explain Ice](https://ice.example)).",
			"<p>x (to <a href=\"https://ice.example\">explain Ice</a>) (to <a href=\"https://ice.example\">explain Ice</a>) (see <a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>, -5 degrees) (to <a href=\"https://ice.example\">explain Ice</a>).</p>"},
		{"x (c1:2 by [Ice](https://ice.example)) (constants c1: [Ice](https://ice.example)) ([Ice](https://ice.example), c1: c2 = 4).",
			"<p>x (c1:2 by <a href=\"https://ice.example\">Ice</a>) (constants c1: <a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>, c2 = 4).</p>"},
		{"x ([c1] **–** [Ice](https://ice.example)) ([c1] ~~–~~ [Ice](https://ice.example)) (c1 ***/*** [Ice](https://ice.example)) ([c1] **-**[Ice](https://ice.example)) ([c1] **-5** degrees by [Ice](https://ice.example)).",
			"<p>x (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<strong>-</strong><a href=\"https://ice.example\">Ice</a>) (<strong>-5</strong> degrees by <a href=\"https://ice.example\">Ice</a>).</p>"},
		// A hard line break is space, but for one before the brackets.
		{"x [c1,  \nc2] (**c1**\\\nand c2) ([Ice](https://ice.example),  \nc1,  \nor c2) ([Ice](https://ice.example)  \nand c1) ([c1,  \nc2](https://ice.example)).",
			"<p>x (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">Ice</a>) (<a href=\"https://ice.example\">ice.example</a>).</p>"},
		{"x  \n[c1] y  \n([A](/a)) z [a  \nb] ([Ice](https://ice.example),  \n[Sea](https://sea.example)).",
			"<p>x<br> y<br> z [a<br>\nb] (<a href=\"https://ice.example\">Ice</a>,<br>\n<a href=\"https://sea.example\">Sea</a>).</p>"},
		// In brackets of their own, with what joins them.
		{"x ([Ice](https://ice.example) and [c1] and [Sea](https://sea.example)) ([Ice](https://ice.example), (c1), and [Sea](https://sea.example)).",
			`<p>x (<a href="https://ice.example">Ice</a> and <a href="https://sea.example">Sea</a>) (<a href="https://ice.example">Ice</a>, and <a href="https://sea.example">Sea</a>).</p>`},
		{"x ([Ice](https://ice.example) and [**c1**, c2] & (c3) and rocket) ([c1]; [Ice](https://ice.example) or [c2]).",
			`<p>x (<a href="https://ice.example">Ice</a> and rocket) (<a href="https://ice.example">Ice</a>).</p>`},
		{"x (according to [c1] the [Ice](https://ice.example) and c2 [Sea](https://sea.example)).",
			`<p>x (according to the <a href="https://ice.example">Ice</a> and <a href="https://sea.example">Sea</a>).</p>`},
		{"x (**[Ice](https://ice.example) and [c1** and c2] and [Sea](https://sea.example)).",
			`<p>x (<strong><a href="https://ice.example">Ice</a></strong> and <a href="https://sea.example">Sea</a>).</p>`},
		// Math, and an ID within a phrase, whole.
		{"x (c1 = c2) (c1 + c2) (c1 < c2) (c1 c2x) (c1 \\* c2) (c1 ^ c2) (c1 · c2) (c1 − c2) (c1|c2) (c1:c2) (c1.c2) (c1 % c2).",
			`<p>x (c1 = c2) (c1 + c2) (c1 &lt; c2) (c1 c2x) (c1 * c2) (c1 ^ c2) (c1 · c2) (c1 − c2) (c1|c2) (c1:c2) (c1.c2) (c1 % c2).</p>`},
		{"x ([Ice](https://ice.example), c1 and c2 to 4, c1 * c2, c1 ^ c2, c3 & d, rocket and c4).",
			`<p>x (<a href="https://ice.example">Ice</a>, c1 and c2 to 4, c1 * c2, c1 ^ c2, c3 &amp; d, rocket and c4).</p>`},
		{"x ([Ice](https://ice.example) c1 and rocket) (c1 and d from [Ice](https://ice.example)) (rocket and c1 [Ice](https://ice.example)).",
			`<p>x (<a href="https://ice.example">Ice</a> c1 and rocket) (c1 and d from <a href="https://ice.example">Ice</a>) (rocket and c1 <a href="https://ice.example">Ice</a>).</p>`},
		{"x ([Ice](https://ice.example) and c1 and [Sea](https://sea.example)) (c1 and [Ice](https://ice.example) and c2, c3 & c4).",
			`<p>x (<a href="https://ice.example">Ice</a> and <a href="https://sea.example">Sea</a>) (<a href="https://ice.example">Ice</a>).</p>`},
		// Beside a link in the same brackets.
		{"x ([Ice](https://ice.example), c1/c2) ([Ice](https://ice.example), c1 to c4).", `<p>x (<a href="https://ice.example">Ice</a>) (<a href="https://ice.example">Ice</a>).</p>`},
		{"x (c1 / **c2** through c4: [Ice](https://ice.example); c5 or *c6*).", `<p>x (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([Ice](https://ice.example),\u00a0c1,\u00a0c2\u00a0) ([Ice](https://ice.example)&nbsp;c1).", `<p>x (<a href="https://ice.example">Ice</a>) (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([Ice](https://ice.example), c1/2, c1 to 4, c1 = c2, to c3, I/O).", `<p>x (<a href="https://ice.example">Ice</a>, c1/2, c1 to 4, c1 = c2, to c3, I/O).</p>`},
		{"x (\u00a0[A](/a),\u00a0c1\u00a0).", `<p>x.</p>`},
		{"x ([Ice](https://ice.example) & c1) ([Ice](https://ice.example), R&D, c1 – c3).", `<p>x (<a href="https://ice.example">Ice</a>) (<a href="https://ice.example">Ice</a>, R&amp;D).</p>`},
		{"x ([Ice](https://ice.example), &lt;c1, c2).", `<p>x (<a href="https://ice.example">Ice</a>, &lt;c1).</p>`},
		{"x ([Ice](https://ice.example), c1).", `<p>x (<a href="https://ice.example">Ice</a>).</p>`},
		// In brackets of their own in a list with no link, with what joins them;
		// a bare ID there is prose or math, and code is code.
		{"x (ice, [c1], steam) (ice and [c1] and steam) (ice; (c1); steam) (ice, [**c1**] and [c2], steam).",
			`<p>x (ice, steam) (ice and steam) (ice; steam) (ice, steam).</p>`},
		{"x ([c1], ice) (ice, [c1]) (ice [c1], steam) (ice, [c1], steam) ([Ice](https://ice.example)).",
			`<p>x (ice) (ice) (ice, steam) (ice, steam) (<a href="https://ice.example">Ice</a>).</p>`},
		{"x (see c1, the first [c2]) (c1, ice, [c2]) (c1 * c2 [c3]) `(ice, [c1], steam)`.",
			`<p>x (see c1, the first) (c1, ice) (c1 * c2) <code>(ice, [c1], steam)</code>.</p>`},
		// A bare ID joined straight to one in brackets stays as prose, and the
		// bracketed one goes with a single joiner.
		{"x (see c1 and [c2] and steam) (ice, c1 or [c2], steam) (ice and c1 [c2]).",
			`<p>x (see c1 and steam) (ice, c1, steam) (ice and c1).</p>`},
		// After a pointing word the ID was its object, and the conjunctions after
		// it go too; after any other word it cites that word, and they stay.
		{"x (see [c2] and steam) (cf. [c2] or c1) (Per [c2] and/or [c3] & steam) (ice [c1] and steam) (oversee [c2] and steam) (see [c2] to explain) (CF [c2] and asthma).",
			`<p>x (see steam) (cf. c1) (Per steam) (ice and steam) (oversee and steam) (see to explain) (CF and asthma).</p>`},
		// A pointing word with nothing but IDs to point at goes with them, and so
		// do its brackets, its place in a list and its sentence.
		{"x (see [c2]) (cf. [c2] and [c3]) (**see [c2]**) (see [c2], [c3]) (See [c2].) [per [c2]].", `<p>x.</p>`},
		{"x (ice; see [c2]) (see [c2]; ice) (see [c1]; see [c2]; ice) ([c1]; see [c2]) (a (see [c2])).", `<p>x (ice) (ice) (ice) (a).</p>`},
		{"x (see [c2], cf. [c3]) (see [c1], [c2], per [c3]; ice) (ice, see [c2], cf. [c3]) (see [c2], cf. [c3], steam). See [c1], cf. [c2]. Ice, see [c1], cf. [c2].",
			`<p>x (ice) (ice) (cf. steam). Ice.</p>`},
		{"x ([Ice](https://ice.example), see [c2]).", `<p>x (<a href="https://ice.example">Ice</a>).</p>`},
		{"Ice, see [c2]. Ice; per [c2]. Ice, cf. [c2]; steam. `x` melts, see [c2]. `x` (see [c2]).",
			`<p>Ice. Ice. Ice; steam. <code>x</code> melts. <code>x</code>.</p>`},
		{"See [c1]. Ice melts. See [c2] and [c3]. Cf. [c2]. [c1] See [c2]. **See [c2].** (See [c2].) (see [c2]). Is it? See [c3].",
			`<p>Ice melts. Is it?</p>`},
		{"Ice.  \nSee [c2]. Steam.  \nSee [c3].  \nSea.", "<p>Ice.<br>\nSteam.<br>\nSea.</p>"},
		{"- See [c2].\n- Ice", "<ul>\n<li></li>\n<li>Ice</li>\n</ul>"},
		// With more to point at after a comma and a conjunction, both go with the
		// IDs, as with no comma. Not with other text before the word, nor before
		// another such word, nor after any other.
		{"x (see [c2], and steam) (cf. [c2], or steam) (Per [c2], and/or steam) (see [c2] , & steam) (see [c2], [c3], and steam) (see [c1] and [c2], and steam) (see [c2], and [c3] steam).",
			`<p>x (see steam) (cf. steam) (Per steam) (see steam) (see steam) (see steam) (see steam).</p>`},
		{"See [c2], and steam rises. [c1] See **[c2]**, and **steam**. Ice, see [c2], and steam. Ice (see [c2], cf. [c3], and steam).",
			`<p>See steam rises. See <strong>steam</strong>. Ice, see steam. Ice (cf. steam).</p>`},
		{"x (see [c2], and [Ice](https://ice.example)). See [c2],  \nand steam.", "<p>x (see <a href=\"https://ice.example\">Ice</a>). See<br>\nsteam.</p>"},
		{"As we see [c2], and steam rises. x (see [c2], and see ice) (see [c2], and cf. ice) (see [c2], steam) (ice [c1], and steam) (ice [c1], steam). Per [c2], steam rises.",
			`<p>As we see, and steam rises. x (see ice) (cf. ice) (see steam) (ice, and steam) (ice, steam). Steam rises.</p>`},
		// Before another pointing word after a conjunction, with a comma or not,
		// the first goes with its IDs and what joins the two, the second taking
		// its place and capital; where that one too points only at IDs, both go.
		{"x (see [c2] and see ice) (see [c2], and see ice) (see [c2], and see [c3]) (see [c2] and see [c3]) (see [c2] or per ice) (see [c2], [c3], and cf. ice).",
			`<p>x (see ice) (see ice) (per ice) (cf. ice).</p>`},
		{"x (see [c2] and [c3] and see ice) (see [c2] and see [c3] and see ice) (see [c2], and see [c3], steam) (ice, see [c2], and see [c3]) (see [c2] and see [c3]; ice).",
			`<p>x (see ice) (see ice) (see steam) (ice) (ice).</p>`},
		{"x (see [c2], [c3] and see ice) (see [c2], [c3] and see [c4]) (see [c2], [c3], [c4] or cf. ice) (see [c2], and [c3] and see ice) (see [c2], [c3] and steam).",
			`<p>x (see ice) (cf. ice) (see ice) (see steam).</p>`},
		{"See [c2] and see ice. [c1] Cf. [c2], and see ice. Ice, see [c2], and see ice. See [c2], and see [c3]. Ice.",
			`<p>See ice. See ice. Ice, see ice. Ice.</p>`},
		{"x (**see [c2]** and see ice) (see **[c2]**, and *see* ice) (see [c2],  \nand see ice) (see [c2] and CF ice).\n\n- See [c2], and see ice\n- see [c2] and see [c3]",
			"<p>x (see ice) (<em>see</em> ice) (see ice) (see CF ice).</p>\n<ul>\n<li>See ice</li>\n<li></li>\n</ul>"},
		{"What we see [c2], and see ice. `(see [c2] and see ice)`",
			`<p>What we see, and see ice. <code>(see [c2] and see ice)</code></p>`},
		// With other text before it in its phrase the word may be a verb, whose
		// conjunction stays with no comma too. After a comma, or opening a list
		// item or a sentence within brackets, it points.
		{"As we see [c2] and steam rises. What we see [c2] and see ice. Smith et al. see [c2] and [c3] or steam. x (as we see [c2] and [Ice](https://ice.example)).",
			`<p>As we see and steam rises. What we see and see ice. Smith et al. see or steam. x (as we see and <a href="https://ice.example">Ice</a>).</p>`},
		{"Ice, see [c2] and steam. [c1] See **[c2]** and/or steam. x (ice; per [c2] and [c3] and steam) (ice. See [c2] and steam) (see [c2] and c3 and steam).",
			`<p>Ice, see steam. See steam. x (ice; per steam) (ice. See steam) (see c3 and steam).</p>`},
		{"- see [c2] and steam\n- we see [c2] and steam\n- See [c2]  \nand steam", "<ul>\n<li>see steam</li>\n<li>we see and steam</li>\n<li>See<br>\nsteam</li>\n</ul>"},
		// Gone before a semicolon, the word leaves the text after it nothing to be
		// joined to, so its conjunctions go too, unless other text is before.
		{"x (see [c2]; and steam) (see [c2]; cf. [c3]; and/or steam) (see [c2] and [c3]; & steam; or ice) ([c1]; see [c2]; or steam) (see [c2]; and [c3]; and steam).",
			`<p>x (steam) (steam) (steam; or ice) (steam) (steam).</p>`},
		{"x (ice; see [c2]; or steam) (ice; see [c2]; and steam) (see [c2]; and). Ice, see [c2]; and steam. As we see [c2]; and steam rises. `(see [c2]; and steam)`",
			`<p>x (ice; or steam) (ice; and steam) (and). Ice; and steam. As we see; and steam rises. <code>(see [c2]; and steam)</code></p>`},
		{"x (see [c2]; **and** steam) (see [c2]; **and steam**) (**see [c2]; and steam**) (see [c2];  \nand steam) (see [c2]; and [Ice](https://ice.example)).",
			`<p>x (steam) (<strong>steam</strong>) (<strong>steam</strong>) (steam) (<a href="https://ice.example">Ice</a>).</p>`},
		// A sentence or list item gives that text its capital, with a conjunction
		// or not, and so does a later sentence within brackets.
		{"See [c2]; and steam rises. See [c2]; steam rises. [c1] See [c2]; or **steam** rises. See [c2]; and `x` melts. x (ice. See [c2]; and steam).",
			`<p>Steam rises. Steam rises. <strong>Steam</strong> rises. <code>x</code> melts. x (ice. Steam).</p>`},
		{"See [c2]; [c3] and steam rises. See [c2]; and [c3] steam rises. See [c2]; [c3] to [c4] steam rises. See [c2]; and [c3](https://www.ice.example/a) melts.",
			`<p>Steam rises. Steam rises. Steam rises. <a href="https://www.ice.example/a">ice.example</a> melts.</p>`},
		{"- See [c2]; or steam\n- see [c2]; steam", "<ul>\n<li>Steam</li>\n<li>Steam</li>\n</ul>"},
		// A conjunction between the semicolon and the word goes with it, or stays
		// with it where it points at text too. Before any other word, and in code,
		// it is as written.
		{"x (see [c2]; and see [c3]; or steam) (see [c2]; and see [c3]) (ice; and see [c2]) (ice; and/or cf. [c2] and [c3]; steam) (ice; & per [c2], [c3]; or steam) (ice; [c1] and see [c2]).",
			`<p>x (steam) (ice) (ice; steam) (ice; or steam) (ice).</p>`},
		{"x (ice; and see [c2], steam) (ice; or cf. [c2] and steam) (ice; and see [c2], and see ice) (ice; and see ice [c2]) (ice; and we see [c2]) (ice; and CF [c2]).",
			`<p>x (ice; and see steam) (ice; or cf. steam) (ice; and see ice) (ice; and see ice) (ice; and we see) (ice; and CF).</p>`},
		{"x (see [c2]; **and see [c3]**; or steam) (see [c2];  \nand *see* [c3]; or steam). `(see [c2]; and see [c3]; or steam)`",
			`<p>x (steam) (steam). <code>(see [c2]; and see [c3]; or steam)</code></p>`},
		{"Ice melts; and see [c2]. See [c2]; and see [c3]. See [c2]; and see [c3]; and steam rises.", `<p>Ice melts. Steam rises.</p>`},
		// With a comma alone it goes too where the word opens brackets or follows
		// text; where it opens a sentence or list item, the comma is the
		// sentence's and the word goes with it, the text after taking a capital.
		{"x (see [c2], steam) (per [c2], steam) (cf. [c2], [c3], steam) (ice, see [c2], steam). Ice, see [c2], steam. As we see [c2], steam rises.",
			`<p>x (see steam) (per steam) (cf. steam) (ice, see steam). Ice, see steam. As we see, steam rises.</p>`},
		{"See [c2], steam rises. Per [c2], [c3], steam rises. Cf. [c2], steam rises. [c1] Per [c2], él sube. x (ice. See [c2], steam rises.)",
			`<p>Steam rises. Steam rises. Steam rises. Él sube. x (ice. Steam rises.)</p>`},
		{"**Per [c2]**, steam rises. Per [c2], **steam** rises. **Per [c2], steam** rises. Per [c2], [ice](https://ice.example) melts. Per [c2], `x` melts. Per [c2], c3 melts.",
			`<p>Steam rises. <strong>Steam</strong> rises. <strong>Steam</strong> rises. <a href="https://ice.example">Ice</a> melts. <code>x</code> melts. c3 melts.</p>`},
		{"- See [c2], steam rises\n- Per [c2],  \nsteam rises", "<ul>\n<li>Steam rises</li>\n<li>Steam rises</li>\n</ul>"},
		// A link labelled only with a claim ID keeps its label for its site's
		// name. Another pointing word after the comma may be prose and stays with
		// the first; the same word again takes the first's place and capital.
		{"Per [c2], [c3](https://www.ice.example/a) melts. x (see [c2], per capita) (see [c2], cf. ice) (see [c2], see ice) (Per [c2], per ice).",
			`<p><a href="https://www.ice.example/a">ice.example</a> melts. x (see per capita) (see cf. ice) (see ice) (Per ice).</p>`},
		{"x (cf. [c2], cf. ice) (see [c2], [c3], see ice) (see [c2] and [c3], see ice) (see [c2], see [c3], see ice) (ice, see [c2], see steam) (see [c2], see [c3]) (cf. [c2], CF ice). Ice, see [c2], see steam.",
			`<p>x (cf. ice) (see ice) (see ice) (see ice) (ice, see steam) (cf. CF ice). Ice, see steam.</p>`},
		{"See [c2], see ice. x (**see [c2]**, see ice) (see **[c2]**, *see* ice) (see [c2],  \nsee ice) (see [c2], see [Ice](https://ice.example)). As we see [c2], see ice. `(see [c2], see ice)`",
			`<p>See ice. x (see ice) (<em>see</em> ice) (see ice) (see <a href="https://ice.example">Ice</a>). As we see, see ice. <code>(see [c2], see ice)</code></p>`},
		// Not with other text before it, which may have it for a verb; and prose
		// and code with no ID stay.
		{"What we see [c2]. Smith et al. see [c2]. x (see also [c2]) (see c2) (see below).",
			`<p>What we see. Smith et al. see. x (see also) (see c2) (see below).</p>`},
		{"I see. You see, ice (see). See c2. `(see [c2])`", `<p>I see. You see, ice (see). See c2. <code>(see [c2])</code></p>`},
		{"```go\n(see [c2]). See [c3].\n```", "<pre><code class=\"language-go\">(see [c2]). See [c3].\n</code></pre>"},
		// Beside a link too, where prose after them keeps the run: a run that
		// goes whole, the link at one end and the brackets' end at the other,
		// still takes the bare ID with it.
		{"x ([Ice](https://ice.example), c1 and [c2] and steam) ([Ice](https://ice.example) c1 and [c2]).",
			`<p>x (<a href="https://ice.example">Ice</a>, c1 and steam) (<a href="https://ice.example">Ice</a>).</p>`},
		{"x ([Ice](https://ice.example), [c1] or c2, steam) ([Ice](https://ice.example), c1 [c2] and [c3] steam, c4 and [c5] and c6 ice).",
			`<p>x (<a href="https://ice.example">Ice</a>, steam) (<a href="https://ice.example">Ice</a>, c1 steam, c4 and c6 ice).</p>`},
		// The same in a sentence outside any brackets, its full stop kept.
		{"Water forms ice, [c1], steam. It melts ice and [c1] and steam. Ice; (c1); steam.",
			`<p>Water forms ice, steam. It melts ice and steam. Ice; steam.</p>`},
		{"Ice melts, [c1]. Steam rises [c2], fast. [c3], ice forms. Ice, [**c1**] and [c2], steam.",
			`<p>Ice melts. Steam rises, fast. ice forms. Ice, steam.</p>`},
		{"At 3.5, [c1], ice. E.g., [c1], steam. **Ice melts [c1].** Next.",
			`<p>At 3.5, ice. E.g., steam. <strong>Ice melts.</strong> Next.</p>`},
		{"- ice, [c1], steam\n- x and [c2] and y", "<ul>\n<li>ice, steam</li>\n<li>x and y</li>\n</ul>"},
		// There too a bare ID is prose or math, code is code, and a sentence with
		// no ID in brackets keeps every comma.
		{"See c1, the first, [c2], ice. c1 * c2, [c3], ice. Ice, , steam. `a, [c1], b` and x, [c2], y.",
			`<p>See c1, the first, ice. c1 * c2, ice. Ice, , steam. <code>a, [c1], b</code> and x, y.</p>`},
		{"See c1 and [c2] and steam. Ice, c1 or [c2], steam. Ice and c1 [c2].",
			`<p>See c1 and steam. Ice, c1, steam. Ice and c1.</p>`},
		{"See [c2] and steam. SEE [c2] and [Ice](https://ice.example). Water forms ice [c1] and steam [c2]. Ice [c1], steam.",
			`<p>See steam. SEE <a href="https://ice.example">Ice</a>. Water forms ice and steam. Ice, steam.</p>`},
		{"```go\nice, [c1], steam\n```\n\n```\nice, [c1], steam\n```",
			"<pre><code class=\"language-go\">ice, [c1], steam\n</code></pre>\n<pre><code>ice, [c1], steam\n</code></pre>"},
		// A full stop in a code block ends no sentence, and one before a claim ID
		// may be an abbreviation's.
		{"```go\n// First step.\n// Params: x, [c1], y\n# 1. a and [c2] and b\n```\n\nIce, [c3], steam.",
			"<pre><code class=\"language-go\">// First step.\n// Params: x, [c1], y\n# 1. a and [c2] and b\n</code></pre>\n<p>Ice, steam.</p>"},
		{"Both the U.S. [c1] and Europe, [c2], agree. Ice melts. [c3] Steam rises.",
			`<p>Both the U.S. and Europe, agree. Ice melts. Steam rises.</p>`},
		// Code before the list, or in it, closes where it opens.
		{"`x` (ice, [c1], steam) (`y`, [c1], steam).",
			`<p><code>x</code> (ice, steam) (<code>y</code>, steam).</p>`},
		{"x (c1; [Ice](https://ice.example), c2 and c3).", `<p>x (<a href="https://ice.example">Ice</a>).</p>`},
		{"x [[Ice](https://ice.example), **c1**, and [Sea](https://sea.example)].", `<p>x [<a href="https://ice.example">Ice</a>, and <a href="https://sea.example">Sea</a>].</p>`},
		{"x ([Ice](https://ice.example) c1, c2: [Sea](https://sea.example)).", `<p>x (<a href="https://ice.example">Ice</a>, <a href="https://sea.example">Sea</a>).</p>`},
		{"x (see [Ice (c1)](https://ice.example/(c2)), c3, 2024).", `<p>x (see <a href="https://ice.example/(c2)">Ice</a>, 2024).</p>`},
		{"x ([[c1]](https://ice.example), c1).", `<p>x (<a href="https://ice.example">ice.example</a>).</p>`},
		{"x ([Ice](https://ice.example), `c1`, constants c1 and d, Iceland).", `<p>x (<a href="https://ice.example">Ice</a>, <code>c1</code>, constants c1 and d, Iceland).</p>`},
		{"x ([Ice](https://ice.example) and [Sea](https://sea.example)), c1.", `<p>x (<a href="https://ice.example">Ice</a> and <a href="https://sea.example">Sea</a>), c1.</p>`},
		{"x [`c1`] `[c2]`.", `<p>x [<code>c1</code>] <code>[c2]</code>.</p>`},
		// No link in the group opens on the page.
		{"x ([[c1]](/a)).", `<p>x.</p>`},
		{"x ([A](/a), [B](javascript:alert(1))) y ([A](/a), [Ice](HTTPS://ice.example)).", `<p>x y (<a href="/a">A</a>, <a href="HTTPS://ice.example">Ice</a>).</p>`},
		{"x ([A](/a), c1).", `<p>x.</p>`},
		{"x ([A](/a), ***c1***; **c2**).", `<p>x.</p>`},
		{"x (c1: [A](/a)) ([c2], [A](/a)).", `<p>x.</p>`},
		{"x ([A](https:///a), [B](http:/b)) ([C](ftp://c.example)).", `<p>x.</p>`},
		{"x ([A](https:///a), [Ice](https://ice.example), c1).", `<p>x (<a href="https:///a">A</a>, <a href="https://ice.example">Ice</a>).</p>`},
		{"x (**[A](/a)**, c1) (*[A](/a)* and ~~[B](/b)~~).", `<p>x.</p>`},
		{"x ([Ice](https://ice.example) , c1 ) ([Ice](https://ice.example) and c2).", `<p>x (<a href="https://ice.example">Ice</a>) (<a href="https://ice.example">Ice</a>).</p>`},
		// Whether these open is the page's to say: the browser takes the first
		// and not the second. Go's parser has it the other way round.
		{"x ([A](https://%65xample.org/a)).", `<p>x (<a href="https://%65xample.org/a">A</a>).</p>`},
		{"x ([A](https://example.org:65536/a)).", `<p>x (<a href="https://example.org:65536/a">A</a>).</p>`},
		{"x ([[c1]](https://%65xample.org/a), [c2](https://me@www.Ice.example:8080/b)).", `<p>x (<a href="https://%65xample.org/a">example.org</a>, <a href="https://me@www.Ice.example:8080/b">ice.example</a>).</p>`},
		// Brackets within the brackets, paired or not.
		{"x ([Ice](https://ice.example), c1, revised (2024)).", `<p>x (<a href="https://ice.example">Ice</a>, revised (2024)).</p>`},
		{"x [c1, note (c2; [Ice](https://ice.example) (a (b))), c3].", `<p>x [note (<a href="https://ice.example">Ice</a> (a (b)))].</p>`},
		{"x ([Ice](https://ice.example), c1, [2024).", `<p>x (<a href="https://ice.example">Ice</a>, [2024).</p>`},
		{"1) x (a, c1\n\n[Ice](https://ice.example), c1)", "<ol>\n<li>x (a, c1</li>\n</ol>\n<p><a href=\"https://ice.example\">Ice</a>, c1)</p>"},
	} {
		rendered, err := Markdown(tc.md)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(cite(rendered)); got != tc.want {
			t.Errorf("cite(%q) = %q, want %q", tc.md, got, tc.want)
		}
	}
}

// What the cited report alone changes: the source links, each group marked.
// Without the mark the page kept the label of a link that does not open, as
// nothing else told a group from the prose. The plain report drops every group
// the cited one marks, a hard line break or markup in it or not. The claim IDs
// go from both alike, so a report whose only citations were IDs is sent once.
func TestRevisionSendsTheCitedReportForItsMarksAlone(t *testing.T) {
	const bad = `(<strong><a href="https://example.org:65536/source">Source</a></strong>)`
	for name, tc := range map[string]struct{ md, plain, cited, marked string }{
		"marked group": {"Ice floats (**[Source](https://example.org:65536/source)**).",
			"<p>Ice floats.</p>\n", "<p>Ice floats " + bad + ".</p>\n",
			`<p>Ice floats<span class="source-group"> ` + bad + "</span>.</p>\n"},
		"spaced IDs": {"Ice floats [ c1, c2 ]. Run `[ c1, c2 ]`.",
			"<p>Ice floats. Run <code>[ c1, c2 ]</code>.</p>\n", "<p>Ice floats. Run <code>[ c1, c2 ]</code>.</p>\n", ""},
		"arithmetic, and an ID in a phrase": {"Ice floats (c1 \\* c2) (c1 ^ c2) (see [Ice](https://ice.example), c1 and c2 to 4).",
			"<p>Ice floats (c1 * c2) (c1 ^ c2) (see <a href=\"https://ice.example\">Ice</a>, c1 and c2 to 4).</p>\n",
			"<p>Ice floats (c1 * c2) (c1 ^ c2) (see <a href=\"https://ice.example\">Ice</a>, c1 and c2 to 4).</p>\n", ""},
		"or after a comma": {"Ice floats ([Ice](https://ice.example), c1, or c2).",
			"<p>Ice floats.</p>\n",
			"<p>Ice floats (<a href=\"https://ice.example\">Ice</a>).</p>\n",
			"<p>Ice floats<span class=\"source-group\"> (<a href=\"https://ice.example\">Ice</a>)</span>.</p>\n"},
		"or in bold after a comma": {"Ice floats ([Ice](https://ice.example), c1, **or c2**).",
			"<p>Ice floats.</p>\n",
			"<p>Ice floats (<a href=\"https://ice.example\">Ice</a>).</p>\n",
			"<p>Ice floats<span class=\"source-group\"> (<a href=\"https://ice.example\">Ice</a>)</span>.</p>\n"},
		"prose after an ID": {"Ice floats (c1, to explain [Ice](https://ice.example)).",
			"<p>Ice floats (to explain <a href=\"https://ice.example\">Ice</a>).</p>\n",
			"<p>Ice floats (to explain <a href=\"https://ice.example\">Ice</a>).</p>\n", ""},
		"sign after a bracketed ID": {"Ice floats ([c1] -5 degrees by [Ice](https://ice.example)).",
			"<p>Ice floats (-5 degrees by <a href=\"https://ice.example\">Ice</a>).</p>\n",
			"<p>Ice floats (-5 degrees by <a href=\"https://ice.example\">Ice</a>).</p>\n", ""},
		"preposition after a bracketed ID": {"Ice floats ([c1] to [explain Ice](https://ice.example)).",
			"<p>Ice floats (to <a href=\"https://ice.example\">explain Ice</a>).</p>\n",
			"<p>Ice floats (to <a href=\"https://ice.example\">explain Ice</a>).</p>\n", ""},
		"ID as a label": {"Ice floats (c1: to [explain Ice](https://ice.example)).",
			"<p>Ice floats (to <a href=\"https://ice.example\">explain Ice</a>).</p>\n",
			"<p>Ice floats (to <a href=\"https://ice.example\">explain Ice</a>).</p>\n", ""},
		"dash in bold after a bracketed ID": {"Ice floats ([c1] **–** [Ice](https://ice.example)).",
			"<p>Ice floats.</p>\n",
			"<p>Ice floats (<a href=\"https://ice.example\">Ice</a>).</p>\n",
			"<p>Ice floats<span class=\"source-group\"> (<a href=\"https://ice.example\">Ice</a>)</span>.</p>\n"},
		"hard line break in a source group": {"Ice floats ([Ice](https://ice.example),  \n[Sea](https://sea.example)).",
			"<p>Ice floats.</p>\n", "<p>Ice floats (<a href=\"https://ice.example\">Ice</a>,<br>\n<a href=\"https://sea.example\">Sea</a>).</p>\n",
			"<p>Ice floats<span class=\"source-group\"> (<a href=\"https://ice.example\">Ice</a>,<br>\n<a href=\"https://sea.example\">Sea</a>)</span>.</p>\n"},
		"hard line break in a list": {"Ice floats [c1,  \nc2] ([Ice](https://ice.example)). Run `[c1, c2]`.  \nIt melts.",
			"<p>Ice floats. Run <code>[c1, c2]</code>.<br>\nIt melts.</p>\n",
			"<p>Ice floats (<a href=\"https://ice.example\">Ice</a>). Run <code>[c1, c2]</code>.<br>\nIt melts.</p>\n",
			"<p>Ice floats<span class=\"source-group\"> (<a href=\"https://ice.example\">Ice</a>)</span>. Run <code>[c1, c2]</code>.<br>\nIt melts.</p>\n"},
		"bracketed ID between links": {"Ice floats ([Ice](https://ice.example) and [c1] and [Sea](https://sea.example)).",
			"<p>Ice floats.</p>\n",
			"<p>Ice floats (<a href=\"https://ice.example\">Ice</a> and <a href=\"https://sea.example\">Sea</a>).</p>\n",
			"<p>Ice floats<span class=\"source-group\"> (<a href=\"https://ice.example\">Ice</a> and <a href=\"https://sea.example\">Sea</a>)</span>.</p>\n"},
		"joined IDs by a link, and nonbreaking spaces": {"Ice floats ([Ice](https://ice.example), c1/c2, c1 to c4) [\u00a0c1,\u00a0c2\u00a0].",
			"<p>Ice floats.</p>\n", "<p>Ice floats (<a href=\"https://ice.example\">Ice</a>).</p>\n",
			"<p>Ice floats<span class=\"source-group\"> (<a href=\"https://ice.example\">Ice</a>)</span>.</p>\n"},
	} {
		t.Run(name, func(t *testing.T) {
			data, err := json.Marshal(map[string]string{"version": "1", "question": "Q?", "timestamp": "2026-01-01T00:00:00Z", "report": tc.md})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(New(context.Background(), fstest.MapFS{"r.json": {Data: data}}, nil).Handler())
			defer srv.Close()
			if _, got := getReport(t, srv.URL, "r.json"); got != tc.plain {
				t.Errorf("report = %q, want %q", got, tc.plain)
			}
			if _, got := getReport(t, srv.URL, "r.json?citations=1"); got != tc.cited {
				t.Errorf("cited report = %q, want %q", got, tc.cited)
			}
			resp, err := http.Get(srv.URL + "/api/revision/r.json")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			var got struct{ HTML, Cited string }
			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || got.HTML != tc.plain || got.Cited != tc.marked {
				t.Errorf("revision = %+v, %v, want %q and %q", got, err, tc.plain, tc.marked)
			}
		})
	}
}

// markSources marks a group whatever markup is around its links: one it missed
// kept, on the page, the label of a link that does not open. A group that a run
// of markup starts or ends in is left, as a mark would part the tags.
func TestMarkSources(t *testing.T) {
	const a, b = `<a href="https://example.org:65536/source">Source</a>`, `<a href="https://b.example">B</a>`
	for md, want := range map[string]string{
		"x ([Source](https://example.org:65536/source)).":                                `<p>x<span class="source-group"> (` + a + `)</span>.</p>`,
		"x (**[Source](https://example.org:65536/source)**, c1).":                        `<p>x<span class="source-group"> (<strong>` + a + `</strong>)</span>.</p>`,
		"x (***[Source](https://example.org:65536/source)*, [B](https://b.example)**).":  `<p>x<span class="source-group"> (<strong><em>` + a + `</em>, ` + b + `</strong>)</span>.</p>`,
		"x (see [Source](https://example.org:65536/source)).":                            `<p>x (see ` + a + `).</p>`,
		"**x ([Source](https://example.org:65536/source)** and [B](https://b.example)).": `<p><strong>x (` + a + `</strong> and ` + b + `).</p>`,
	} {
		rendered, err := Markdown(md)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(markSources(cite(rendered))); got != want {
			t.Errorf("markSources(cite(%q)) = %q, want %q", md, got, want)
		}
	}
}

// The cleanup runs on every load of a report. It copied an item again for each
// character of it, and text again for each bracket around it, so that a long
// parenthesis with a link in it took gigabytes. Twice the text takes about twice
// the memory now, and took four times. It is the growth that is checked: the
// race detector adds a lot to each call.
func TestCiteCopiesLongTextOnce(t *testing.T) {
	const link = `<a href="https://ice.example">Ice</a>`
	used := func(rendered string) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got := markSources(cite(rendered))
		runtime.ReadMemStats(&after)
		if !strings.Contains(got, link) {
			t.Errorf("the link is gone from %.60q", rendered)
		}
		return after.TotalAlloc - before.TotalAlloc
	}
	for name, text := range map[string]func(n int) string{
		"one item":        func(n int) string { return "(" + link + " " + strings.Repeat("x", n) + ")" },
		"many items":      func(n int) string { return "(" + link + strings.Repeat(", x", n) + ")" },
		"nested":          func(n int) string { return strings.Repeat("(x ", n) + link + strings.Repeat(")", n) },
		"left open":       func(n int) string { return strings.Repeat("(x ", n) + link },
		"closing no pair": func(n int) string { return strings.Repeat("(", n) + link + strings.Repeat("]", n) },
		"hollow markup":   func(n int) string { return strings.Repeat("<em>", n) + strings.Repeat("</em>", n) + link },
	} {
		const n = 10_000
		if once, twice := used(text(n)), used(text(2*n)); twice > 3*once {
			t.Errorf("%s: %d bytes for a text and %d for one twice as long", name, once, twice)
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
	if code := discardRun(t, srv.URL, "q-1.json"); code != http.StatusNotImplemented {
		t.Errorf("delete of a report with no Delete hook = %d, want 501", code)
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
	var got struct {
		plan, key, value string
		caps             Caps
	}
	s.Plan = func(_ context.Context, plan json.RawMessage, key, value string, caps Caps) (any, error) {
		got.plan, got.key, got.value, got.caps = string(plan), key, value, caps
		return map[string]int{"per_topic": 5}, nil
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/api/plan", "application/json",
		strings.NewReader(`{"plan":{"question":"q"},"key":"mode","value":"deep","max_tokens":9000,"max_cost_usd":0.5}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]int
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if got.plan != `{"question":"q"}` || got.key != "mode" || got.value != "deep" || got.caps != (Caps{MaxTokens: 9000, MaxCostUSD: 0.5}) || out["per_topic"] != 5 {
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

// A check that failed after spending (the image check's probe) answers 422
// with its error and the plan carrying that cost, which the page keeps; a
// plain refusal stays a 400 in text.
func TestPlanCheckThatSpentAnswersWithItsCost(t *testing.T) {
	spentPlan := map[string]any{"cost": map[string]int{"model_calls": 3}}
	for _, tc := range []struct {
		name   string
		got    any
		status int
		want   string
	}{
		{"spent", PlanSpent{Plan: spentPlan, Cost: spentPlan["cost"]}, http.StatusUnprocessableEntity,
			`{"error":"probe failed","plan":{"cost":{"model_calls":3}}}`},
		{"refused", nil, http.StatusBadRequest, "probe failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(context.Background(), fstest.MapFS{}, nil)
			s.Plan = func(context.Context, json.RawMessage, string, string, Caps) (any, error) {
				return tc.got, errors.New("probe failed")
			}
			status, body := postPlan(t, s, "")
			if status != tc.status || body != tc.want {
				t.Errorf("answered %d %s; want %d %s", status, body, tc.status, tc.want)
			}
		})
	}
}

// The page removes an image check's error once images are accepted or off,
// and has to tell it from any other refusal: both can be a 400 in text.
func TestPlanSaysWhichRefusalIsTheImageChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		got    any
		err    error
		status int
		want   string
	}{
		{"check", nil, ImageCheckError{errors.New("cannot see")}, http.StatusBadRequest, "failed"},
		{"check that spent", PlanSpent{Plan: map[string]any{"per_topic": 3}, Cost: map[string]int{"model_calls": 3}},
			ImageCheckError{errors.New("cannot see")}, http.StatusUnprocessableEntity, "failed"},
		{"other", nil, errors.New("unknown setting"), http.StatusBadRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(context.Background(), fstest.MapFS{}, nil)
			s.Plan = func(context.Context, json.RawMessage, string, string, Caps) (any, error) { return tc.got, tc.err }
			req := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(`{"plan":{},"key":"mode","value":"deep"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			s.plan(w, req)
			if got := w.Header().Get(imageCheckHeader); got != tc.want || w.Code != tc.status {
				t.Errorf("answered %d with %s %q; want %d with %q", w.Code, imageCheckHeader, got, tc.status, tc.want)
			}
		})
	}
}

// postPlan sends an images-on edit of the plan made by run to s's /api/plan,
// and returns the status and the body.
func postPlan(t *testing.T, s *Server, run string) (int, string) {
	t.Helper()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	body, _ := json.Marshal(map[string]any{"plan": map[string]any{}, "key": "images", "value": "on", "run": run})
	resp, err := http.Post(srv.URL+"/api/plan", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

// What the review's check spent was kept by the tab that asked: a reload, or
// another tab, took the plan from the run's events with the cost from before
// it, and the model's vision, cached by then, spent nothing to bring it
// back. The cost goes into the stream after the plan's run, for every tab,
// and not into a run going meanwhile, whose stream it is not.
func TestReviewSpendingGoesIntoTheStream(t *testing.T) {
	s, stamp := reviewedPlan(t)
	s.Plan = func(context.Context, json.RawMessage, string, string, Caps) (any, error) {
		return PlanSpent{Plan: map[string]any{"per_topic": 3}, Cost: map[string]int{"model_calls": 3}}, nil
	}
	if status, body := postPlan(t, s, stamp); status != http.StatusOK || body != `{"per_topic":3}` {
		t.Fatalf("a check that spent answered %d %s; want the plan alone", status, body)
	}
	lines, _, _, _, _ := s.since(-1)
	want := `{"type":"review_cost","plan":"` + stamp + `","cost":{"model_calls":3}}`
	if len(lines) != 3 || string(lines[2]) != want {
		t.Fatalf("the stream after the check: %q; want the run's lines, then %s", lines, want)
	}

	// Another plan's spending is not this stream's.
	postPlan(t, s, "2026-01-02T03:04:05Z")
	if lines, _, _, _, _ := s.since(-1); len(lines) != 3 {
		t.Errorf("another plan's check went into the stream: %q", lines[3:])
	}

	// Nor does a check spend once another run has the slot; the plan's own,
	// still letting go of it, is no such run.
	s.mu.Lock()
	s.cancel = func() {}
	s.mu.Unlock()
	if status, body := postPlan(t, s, "2026-01-02T03:04:05Z"); status != http.StatusConflict {
		t.Errorf("a check during another run answered %d %s; want 409", status, body)
	}
	if status, body := postPlan(t, s, stamp); status != http.StatusOK {
		t.Errorf("a check as the plan's run lets go answered %d %s; want 200", status, body)
	}
}

// reviewedPlan is a server whose stream holds a finished planning run, and
// the start time that names its plan.
func reviewedPlan(t *testing.T) (*Server, string) {
	t.Helper()
	s := New(context.Background(), fstest.MapFS{}, func(_ context.Context, _ Request, w io.Writer) {
		_, _ = io.WriteString(w, `{"type":"done","status":"complete"}`+"\n")
	})
	launchAndWait(t, s, Request{PlanOnly: true})
	return s, s.stamp
}

// launchAndWait launches req on s and waits for the run to let go.
func launchAndWait(t *testing.T, s *Server, req Request) {
	t.Helper()
	b, _ := json.Marshal(req)
	r := httptest.NewRequest("POST", "http://localhost/api/run", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.launch(rec, r)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("launch answered %d %s", rec.Code, rec.Body)
	}
	for idle := false; !idle; runtime.Gosched() {
		s.mu.Lock()
		idle = s.cancel == nil
		s.mu.Unlock()
	}
}

// Each launch from a review takes what the review spent from the server,
// over the older cost its tab had: the plan's, and the answers' of a new
// reading. A change's run says it again under its own name, since a change
// that fails puts the same plan back; a launch from another plan takes none.
func TestLaunchesFromAReviewTakeItsSpending(t *testing.T) {
	old, spent := json.RawMessage(`{"cost":{"model_calls":2}}`), `{"cost":{"model_calls":3}}`
	for _, tc := range []struct {
		name          string
		req           Request
		other         bool
		plan, answers string
		lines         int
	}{
		{"plan", Request{Plan: old}, false, spent, "", 2},
		{"answers", Request{Answers: old, PlanOnly: true}, false, "", spent, 2},
		{"change", Request{Plan: old, Refine: "more"}, false, spent, "", 3},
		{"another plan", Request{Plan: old, Refine: "more"}, true, string(old), "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, stamp := reviewedPlan(t)
			s.reviewSpent(stamp, map[string]int{"model_calls": 3})
			var got Request
			run := s.run
			s.run = func(ctx context.Context, r Request, w io.Writer) { got = r; run(ctx, r, w) }
			tc.req.Reviewed = stamp
			if tc.other {
				tc.req.Reviewed = "2026-01-02T03:04:05Z"
			}
			launchAndWait(t, s, tc.req)
			if string(got.Plan) != tc.plan || string(got.Answers) != tc.answers {
				t.Errorf("ran plan %s, answers %s; want %s, %s", got.Plan, got.Answers, tc.plan, tc.answers)
			}
			if lines, _, _, _, _ := s.since(-1); len(lines) != tc.lines {
				t.Errorf("the run's stream: %q; want %d lines", lines, tc.lines)
			}
		})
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
	if !strings.Contains(pageSource(t), "if (!charts.has(src) && !images.has(key)) { img.remove(); continue; }") {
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
	for _, u := range []string{"/api/kb/search?q=glacier", "/api/kb/show?id=abc12345", "/api/kb/check?q=glacier", "/api/kb/capture?run=a.json&url=u"} {
		assertGETStatus(t, srv.URL+u, http.StatusNotImplemented)
	}

	var gotQuery string
	var gotLimit int
	var gotFilter KBFilter
	s.KBSearch = func(_ context.Context, q string, limit int, f KBFilter) (any, error) {
		gotQuery, gotLimit, gotFilter = q, limit, f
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

	s.KBCapture = func(_ context.Context, run, url string) (any, error) {
		if url == "missing" {
			return nil, &StatusError{Code: http.StatusNotFound, Err: errors.New("not found")}
		}
		return map[string]string{"id": run + " " + url}, nil
	}

	// Missing parameters, bad limits, StatusError mappings, and happy paths.
	for _, tc := range []struct {
		url  string
		want int
	}{
		{"/api/kb/search", http.StatusBadRequest},
		{"/api/kb/search?latest=false", http.StatusBadRequest},
		{"/api/kb/search?cited=true", http.StatusBadRequest},
		{"/api/kb/search?q=ok&latest=maybe", http.StatusBadRequest},
		{"/api/kb/search?latest=true&limit=0", http.StatusBadRequest},
		{"/api/kb/search?q=ok&limit=0", http.StatusBadRequest},
		{"/api/kb/search?q=ok&limit=101", http.StatusBadRequest},
		{"/api/kb/show", http.StatusBadRequest},
		{"/api/kb/check", http.StatusBadRequest},
		{"/api/kb/check?q=ok&limit=abc", http.StatusBadRequest},
		{"/api/kb/search?q=bad", http.StatusBadRequest},
		{"/api/kb/search?q=ok&cited=maybe", http.StatusBadRequest},
		{"/api/kb/search?q=ok&full_text=maybe", http.StatusBadRequest},
		{"/api/kb/search?q=ok&since=lately", http.StatusBadRequest},
		{"/api/kb/search?q=ok&until=2026-02-30", http.StatusBadRequest},
		{"/api/kb/search?q=ok&since=2026-03-11&until=2026-03-10", http.StatusBadRequest},
		{"/api/kb/show?id=missing", http.StatusNotFound},
		{"/api/kb/show?id=stale", http.StatusConflict},
		{"/api/kb/show?id=abcd1234", http.StatusOK},
		{"/api/kb/check?q=how+do+glaciers+move", http.StatusOK},
		{"/api/kb/capture?run=a.json", http.StatusBadRequest},
		{"/api/kb/capture?url=u", http.StatusBadRequest},
		{"/api/kb/capture?run=a.json&url=missing", http.StatusNotFound},
		{"/api/kb/capture?run=a.json&url=u", http.StatusOK},
	} {
		assertGETStatus(t, srv.URL+tc.url, tc.want)
	}

	assertGETStatus(t, srv.URL+"/api/kb/search?q=fjords&limit=15", http.StatusOK)
	if gotQuery != "fjords" || gotLimit != 15 {
		t.Errorf("search got (%q, %d), want (fjords, 15)", gotQuery, gotLimit)
	}
	for query, want := range map[string]KBFilter{
		"":                           {},
		"&cited=true":                {Cited: true},
		"&full_text=1":               {FullText: true},
		"&cited=false&full_text=0":   {},
		"&latest=true":               {Latest: true},
		"&domains=":                  {Domains: []string{""}},
		"&domains=a.example&cited=1": {Domains: []string{"a.example"}, Cited: true},
		"&since=&until=+":            {},
		"&since=2026-03-10T12:00:00Z&until=2026-03-11T12:00:00Z": {
			Since: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC), Until: time.Date(2026, 3, 11, 12, 0, 0, 0, time.UTC)},
	} {
		assertGETStatus(t, srv.URL+"/api/kb/search?q=fjords"+query, http.StatusOK)
		if !reflect.DeepEqual(gotFilter, want) {
			t.Errorf("%q: filter = %#v, want %#v", query, gotFilter, want)
		}
	}
	assertGETStatus(t, srv.URL+"/api/kb/search?latest=true&q=+", http.StatusOK)
	if gotQuery != "" || !gotFilter.Latest {
		t.Errorf("latest list got (%q, %+v), want an empty query and Latest", gotQuery, gotFilter)
	}
}

// The page drops a capture of a run written over the one it shows, which it
// tells by the run the response names.
func TestKBCaptureSaysWhichRunItIsOf(t *testing.T) {
	s := New(context.Background(), fstest.MapFS{"a/a.json": {Data: []byte("run one")}}, nil)
	s.RunID = func(data []byte) string { return "id of " + string(data) }
	s.KBCapture = func(context.Context, string, string) (any, error) { return map[string]string{"id": "x"}, nil }
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/kb/capture?run=a%2Fa.json&url=u")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("X-Drsh-Run"); got != "id of run one" {
		t.Errorf("X-Drsh-Run = %q", got)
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

// A newer question, even in replay/, follows all exact matches.
func TestCompareAcrossQuestions(t *testing.T) {
	get := compareGet(t, map[string][2]string{
		"a.json": {"Tides?"}, "b/b.json": {"Tides?", "incomplete research: thin"},
		"c.json": {"tides?"}, "replay/d.json": {"Tides? "}, "replay/e.json": {"Tides?"},
	})
	code, body := get("/api/compare/a.json")
	var got []struct{ Name, Question string }
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusOK {
		t.Fatal(code, body)
	}
	want := []struct{ Name, Question string }{
		{"replay/e.json", "Tides?"}, {"b/b.json", "Tides?"}, {"replay/d.json", "Tides? "}, {"c.json", "tides?"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCompareRecordedModel(t *testing.T) {
	fsys := fstest.MapFS{
		"a.json":        {Data: []byte(`{"question":"Tides?","report":"One"}`)},
		"b.json":        {Data: []byte(`{"question":"Tides?","report":"Two"}`)},
		"replay/a.json": {Data: []byte(`{"question":"Tides?","timestamp":"2026-01-01T00:00:00Z","model":"maker/second","report":"Three"}`)},
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://localhost/api/compare/a.json", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	New(context.Background(), fsys, nil).Handler().ServeHTTP(w, req)
	var got []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || len(got) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, candidate := range got {
		model, present := candidate["model"]
		switch candidate["name"] {
		case "b.json":
			if present {
				t.Errorf("unexpected model for older report: %v", model)
			}
		case "replay/a.json":
			if model != "maker/second" {
				t.Errorf("replay model = %v", model)
			}
		default:
			t.Errorf("unexpected candidate: %v", candidate)
		}
	}
}

func TestCompareRequiresBodyOnBothSides(t *testing.T) {
	fsys := fstest.MapFS{}
	for name, body := range map[string]string{"a.json": "Answer", "b.json": " ", "c.json": "", "d.json": "Answer"} {
		data, err := json.Marshal(map[string]any{"question": "Tides?", "citations": []string{}, "report": body})
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: data}
	}
	srv := New(context.Background(), fsys, nil).Handler()
	for name, want := range map[string]string{"a.json": "d.json", "b.json": "", "c.json": ""} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "http://localhost/api/compare/"+name, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		srv.ServeHTTP(w, req)
		var got []run
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || got[0].Name != want) {
			t.Errorf("%s: %s", name, w.Body.String())
		}
	}
}

func TestCompareListsExactQuestionsFirst(t *testing.T) {
	q := "q" + compareHash
	get := compareGet(t, map[string][2]string{
		q + ".json": {"q"}, q + "-2.json": {"q"}, "other" + compareHash + ".json": {"other"},
		"replay/" + q + ".json": {"q"}, "replay/" + q + "-2.json": {"q"}, "replay/" + q + ".trace.json": {"q"},
	})
	// Newest first: the runs' hours follow their names.
	got := compared(t, get, q+".json")
	want := []string{"replay/" + q + ".json 1 true", "replay/" + q + "-2.json 2 true", q + "-2.json 2 false", "other" + compareHash + ".json 0 false"}
	if !slices.Equal(got, want) {
		t.Errorf("compared with %v, want %v", got, want)
	}
	if got := compared(t, get, "other"+compareHash+".json"); len(got) != 4 {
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
		rescued + "-2.json": {thin + ".json 1 false", thin + "-3.json 3 false"}, rescued + ".json": nil,
		thin + ".json": {thin + "-3.json 3 false", rescued + "-2.json 2 false"}, thin + "-3.json": {thin + ".json 1 false", rescued + "-2.json 2 false"},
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

// Opening the reports directory without waiting on a pipe keeps what it
// served: a range of a report, a chart's type and headers, a PDF's type, a
// file in a subdirectory, the listing, and a link to a report inside the
// directory.
func TestReportFilesServeAsBefore(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "replay"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"r.md": "# report", "c.svg": "<svg/>", "r.pdf": "%PDF-1.4", "replay/q.md": "# q"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linked := os.Symlink("r.md", filepath.Join(dir, "linked.md")) == nil
	s, closeRoot, err := NewDir(context.Background(), dir, nil, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	if resp, body := getRange(t, srv.URL+"/reports/r.md", "bytes=2-7"); resp.StatusCode != http.StatusPartialContent || body != "report" {
		t.Errorf("range of r.md = %d %q, want 206 \"report\"", resp.StatusCode, body)
	}
	checkSVGHeaders(t, srv.URL+"/reports/c.svg")
	if resp, _ := getRange(t, srv.URL+"/reports/r.pdf", ""); resp.Header.Get("Content-Type") != "application/pdf" {
		t.Errorf("r.pdf type = %q, want application/pdf", resp.Header.Get("Content-Type"))
	}
	want := map[string]string{"/reports/replay/q.md": "# q"}
	if linked {
		want["/reports/linked.md"] = "# report"
	}
	for path, w := range want {
		if resp, body := getRange(t, srv.URL+path, ""); resp.StatusCode != 200 || body != w {
			t.Errorf("GET %s = %d %q, want 200 %q", path, resp.StatusCode, body, w)
		}
	}
	if resp, body := getRange(t, srv.URL+"/reports/", ""); resp.StatusCode != 200 || !strings.Contains(body, "r.md") || !strings.Contains(body, "replay/") {
		t.Errorf("listing = %d %q, want r.md and replay/", resp.StatusCode, body)
	}
}

// checkSVGHeaders fails t unless the chart at url keeps its type and the
// headers that hold it to drawing.
func checkSVGHeaders(t *testing.T, url string) {
	t.Helper()
	resp, _ := getRange(t, url, "")
	if ct := resp.Header.Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("%s type = %q, want image/svg+xml", url, ct)
	}
	if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%s lost its headers: %v", url, resp.Header)
	}
}

// getRange GETs url, asking for rng when it is set, and returns the
// response with its body read.
func getRange(t *testing.T, url, rng string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// deleteServer serves a finished run, a plan and a checkpoint, with del as
// its Delete hook; its runs wait for release.
func deleteServer(t *testing.T, del DeleteFunc) (url string, s *Server, release chan struct{}) {
	t.Helper()
	release = make(chan struct{})
	s = New(context.Background(), fstest.MapFS{
		"q-1.json":  {ModTime: time.Now(), Data: sampleRunJSON},
		"plan.json": {ModTime: time.Now(), Data: []byte(`{"question":"q","sub_topics":[]}`)},
	}, func(context.Context, Request, io.Writer) { <-release })
	s.Delete = del
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv.URL, s, release
}

// A delete names a finished run by its bare name: a path, a checkpoint, a
// trace or a helper file never reaches the hook, nor another site's request.
func TestDeleteTakesOnlyAFinishedRun(t *testing.T) {
	var got []string
	url, _, _ := deleteServer(t, func(_ *os.Root, run, loaded string, written time.Time) error {
		got = append(got, run+" "+loaded+" "+written.UTC().Format(time.RFC3339Nano))
		return nil
	})
	for name, want := range map[string]int{
		"..%2Fq-1.json": http.StatusBadRequest, "sub%2Fq-1.json": http.StatusBadRequest, "replay%2Fq-1.json": http.StatusBadRequest,
		"..%5Cq-1.json": http.StatusBadRequest, "q-1.md": http.StatusBadRequest, "q-1.trace.json": http.StatusBadRequest,
		"plan.json": http.StatusBadRequest, "gone.json": http.StatusNotFound, "q-1.json?written=yesterday": http.StatusBadRequest,
	} {
		if code := discardRun(t, url, name); code != want {
			t.Errorf("delete %s = %d, want %d", name, code, want)
		}
	}
	req, _ := http.NewRequest("DELETE", url+"/api/runs/q-1.json", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("another site's delete = %d, want 403", resp.StatusCode)
	}
	if len(got) != 0 {
		t.Fatalf("the hook was asked to delete %v", got)
	}
	if code := discardRun(t, url, "q-1.json?loaded=ab12&written=2026-01-02T03:04:05.000000006Z"); code != http.StatusNoContent {
		t.Errorf("delete = %d, want 204", code)
	}
	if want := []string{"q-1.json ab12 2026-01-02T03:04:05.000000006Z"}; !slices.Equal(got, want) {
		t.Errorf("the hook got %v, want %v", got, want)
	}
}

// Neither a run and a delete nor two deletes go at once, and a delete that
// waits does not hold the streams.
func TestDeleteAndARunHoldEachOtherOff(t *testing.T) {
	deleting, finish := make(chan struct{}), make(chan struct{})
	url, s, release := deleteServer(t, func(*os.Root, string, string, time.Time) error {
		deleting <- struct{}{}
		<-finish
		return &StatusError{Code: http.StatusConflict, Err: errors.New("busy")}
	})
	code := make(chan int, 1)
	go func() { code <- discardRun(t, url, "q-1.json") }()
	<-deleting
	if got := launch(t, url); got != http.StatusConflict {
		t.Errorf("launch during a delete = %d, want 409", got)
	}
	if got := discardRun(t, url, "q-1.json"); got != http.StatusConflict {
		t.Errorf("second delete = %d, want 409", got)
	}
	s.since(-1) // takes the lock the streams take
	close(finish)
	if got := <-code; got != http.StatusConflict {
		t.Errorf("a refused delete = %d, want the hook's 409", got)
	}
	// Refused or not, it lets launches go again.
	if got := launch(t, url); got != http.StatusAccepted {
		t.Fatalf("launch after the delete = %d", got)
	}
	if got := discardRun(t, url, "q-1.json"); got != http.StatusConflict {
		t.Errorf("delete during a run = %d, want 409", got)
	}
	close(release)
}

// A question in another script is saved under its own letters now
// ("Что-такое-<digest>.json", ui's slug), where it was only
// "research-<digest>": such a name must list, number its reruns, and open
// through the page's encoded links as an ASCII one does.
func TestRunsWithUnicodeNames(t *testing.T) {
	hash := strings.Repeat("cd", 16)
	first, second := "Что-такое-"+hash+".json", "Что-такое-"+hash+"-2.json"
	now := time.Now()
	reports := fstest.MapFS{
		first:                  {ModTime: now.Add(-time.Hour), Data: sampleRunJSON},
		second:                 {ModTime: now, Data: sampleRunJSON},
		"量子-" + hash + ".json": {ModTime: now, Data: sampleRunJSON},
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	defer srv.Close()
	numbers := map[string]int{}
	for _, r := range listRuns(t, srv.URL+"/api/runs") {
		numbers[r.Name] = r.Number
	}
	if len(numbers) != 3 || numbers[first] != 1 || numbers[second] != 2 {
		t.Fatalf("runs listed as %v", numbers)
	}
	for _, path := range []string{"/reports/" + url.PathEscape(second), "/api/report/" + url.PathEscape(second), "/reports/" + url.PathEscape("量子-"+hash+".json")} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s: %d", path, resp.StatusCode)
		}
	}
}

// A launch's caps reach the run and its start event, from which the page
// launches the next step; one no run can take is refused before any run.
func TestLaunchTakesTheCaps(t *testing.T) {
	ran := make(chan Request, 1)
	s := New(t.Context(), fstest.MapFS{}, func(_ context.Context, r Request, _ io.Writer) { ran <- r })
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	post := func(path, body string) (int, string) {
		t.Helper()
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for _, tc := range []struct{ path, body, want string }{
		{"/api/run", `{"question":"q","max_tokens":-1}`, "max_tokens -1: want 0 or more"},
		{"/api/run", `{"question":"q","max_cost_usd":-0.5}`, "max_cost_usd -0.5: want 0 or more"},
		{"/api/run", `{"question":"q","max_tokens":"lots"}`, "max_tokens"},
		{"/api/run", `{"reshape":"a.json","max_tokens":5}`, "reshape takes no spending cap"},
		{"/api/plan", `{"plan":{},"max_tokens":-1}`, "max_tokens -1: want 0 or more"},
	} {
		if code, msg := post(tc.path, tc.body); code != http.StatusBadRequest || !strings.Contains(msg, tc.want) {
			t.Errorf("%s %s: %d %q, want 400 with %q", tc.path, tc.body, code, msg, tc.want)
		}
	}
	if code, msg := post("/api/run", `{"question":"q","max_tokens":40000,"max_cost_usd":0.5}`); code != http.StatusAccepted {
		t.Fatalf("launch: %d %s", code, msg)
	}
	if r := <-ran; r.Caps != (Caps{MaxTokens: 40000, MaxCostUSD: 0.5}) {
		t.Errorf("the run got %+v", r.Caps)
	}
	s.mu.Lock()
	start := string(s.lines[0])
	s.mu.Unlock()
	if !strings.Contains(start, `"max_tokens":40000,"max_cost_usd":0.5`) {
		t.Errorf("the start event lacks the caps: %s", start)
	}
}
