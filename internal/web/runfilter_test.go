package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

// newFilterServer serves runs of every kind a filter tells apart, all older
// than the 60 fillers that take up the 50 listed.
func newFilterServer(t *testing.T) string {
	t.Helper()
	now := time.Now()
	reports := fstest.MapFS{}
	for i, r := range []struct{ name, fields string }{
		{"deep-low", `"model":"Lab/Atlas-1","depth":"deep","confidence":"low","report":"r","analysis":{"conclusions":[{"statement":"a","blocked":"c1 contradicted"}]}`},
		{"deep-high", `"model":"Lab/Atlas-2","depth":"deep","confidence":"high","report":"r","analysis":{"conclusions":[{"statement":"a"}]}`},
		{"quick-failed", `"model":"Lab/Spruce","depth":"quick","confidence":"low","report":"r","error":"summarize: timed out"`},
		{"instant", `"depth":"instant","confidence":"unchecked","report":"r","instant":true`},
		{"instant-no-tier", `"depth":"","confidence":"unchecked","report":"r","instant":true`},
		{"older", `"report":"r"`},
	} {
		reports[r.name+".json"] = &fstest.MapFile{
			ModTime: now.Add(-time.Duration(100+i) * time.Hour),
			Data:    []byte(`{"version":"1","question":"About ` + r.name + `?","timestamp":"2026-01-01T00:00:00Z",` + r.fields + `,"citations":[]}`),
		}
	}
	for i := range 60 {
		reports[fmt.Sprintf("filler-%02d.json", i)] = &fstest.MapFile{
			ModTime: now.Add(-time.Duration(i) * time.Minute),
			Data:    []byte(`{"version":"1","question":"Filler?","timestamp":"2026-01-01T00:00:00Z","depth":"standard","confidence":"medium","report":"r","citations":[]}`),
		}
	}
	reports["stopped.ab12.partial.json"] = &fstest.MapFile{ModTime: now.Add(time.Minute), Data: sampleCheckpointJSON}
	s := New(context.Background(), reports, nil)
	s.RunFilters = RunFilters{
		Modes:       []string{"quick", "standard", "deep", "instant"},
		Confidences: []string{"high", "medium", "low", "unchecked", "unknown"},
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

// The filters cover every run in the directory, not the 50 listed, combine
// with each other and the search, and mean what `drsh list`'s flags do.
func TestRunsFilterFindsRunsPastTheCut(t *testing.T) {
	url := newFilterServer(t)
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"model=%20aTlAs%20", []string{"deep-low", "deep-high"}},
		{"model=lab&mode=deep&confidence=low&blocked=true&q=deep", []string{"deep-low"}},
		{"model=lab&incomplete=true", []string{"quick-failed"}},
		{"model=atlas&incomplete=true", nil},
		{"model=spruce&q=deep", nil},
		{"model=atlas&confidence=unknown", nil},
		{"mode=deep", []string{"deep-low", "deep-high"}},
		{"mode=%20DEEP%20", []string{"deep-low", "deep-high"}},
		{"mode=instant", []string{"instant", "instant-no-tier"}},
		{"confidence=low", []string{"deep-low", "quick-failed"}},
		{"confidence=unchecked", []string{"instant", "instant-no-tier"}},
		{"confidence=unknown", []string{"older"}},
		{"blocked=true", []string{"deep-low"}},
		{"incomplete=true", []string{"quick-failed"}},
		{"mode=deep&confidence=high", []string{"deep-high"}},
		{"confidence=low&incomplete=1", []string{"quick-failed"}},
		{"mode=quick&blocked=true", nil},
		{"q=deep&confidence=low", []string{"deep-low"}},
		{"q=failed&mode=deep", nil},
	} {
		var names []string
		for _, r := range listRuns(t, url+"/api/runs?"+c.query) {
			names = append(names, strings.TrimSuffix(r.Name, ".json"))
		}
		if !slices.Equal(names, c.want) {
			t.Errorf("%s = %v, want %v", c.query, names, c.want)
		}
	}
	// A filter many runs pass is cut to 50 as the full list is.
	if got := listRuns(t, url+"/api/runs?mode=standard"); len(got) != 50 {
		t.Errorf("mode=standard lists %d runs, want 50", len(got))
	}
	// A filtered run still says its confidence and blocked count.
	got := listRuns(t, url+"/api/runs?blocked=true")
	if len(got) != 1 || got[0].Model != "Lab/Atlas-1" || got[0].Confidence != "low" || got[0].Blocked == nil || *got[0].Blocked != 1 {
		t.Errorf("blocked run = %+v, want Lab/Atlas-1, low confidence and 1 blocked", got)
	}
	// Empty and false filters are none: the full list, its checkpoint too.
	got = listRuns(t, url+"/api/runs?model=%20&mode=&confidence=&blocked=&incomplete=false")
	if len(got) != 50 || !got[0].Interrupted {
		t.Errorf("empty filters list %d runs, want the full list of 50", len(got))
	}
}

// An unknown value is refused with those taken: ignored, it would list every
// run as if they had matched.
func TestRunsRefuseUnknownFilters(t *testing.T) {
	url := newFilterServer(t)
	for query, want := range map[string]string{
		"mode=slow":        `unknown mode "slow" (want quick | standard | deep | instant)`,
		"confidence=great": `unknown confidence "great" (want high | medium | low | unchecked | unknown)`,
		"blocked=maybe":    `unknown blocked "maybe" (want true | false)`,
		"incomplete=2":     `unknown incomplete "2" (want true | false)`,
		"since=lately":     `invalid since "lately" (want YYYY-MM-DD, an RFC 3339 time such as 2026-01-31T15:04:05Z, or an age such as 24h or 7d)`,
		"until=2026-02-30": `invalid until "2026-02-30" (want YYYY-MM-DD, an RFC 3339 time such as 2026-01-31T15:04:05Z, or an age such as 24h or 7d)`,

		"since=2026-03-11&until=2026-03-10": "since 2026-03-11 is after until 2026-03-10",
		"since=1h&until=2h":                 "since 1h is after until 2h",
	} {
		resp, err := http.Get(url + "/api/runs?" + query)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if got := strings.TrimSpace(string(body)); resp.StatusCode != http.StatusBadRequest || got != want {
			t.Errorf("%s = %d %q, want 400 %q", query, resp.StatusCode, got, want)
		}
	}
}

// since and until go by the time a run recorded, not its file's, over every
// run in the directory, and combine with the search and the other filters.
func TestRunsFilterByPeriod(t *testing.T) {
	now := time.Now()
	reports := fstest.MapFS{}
	add := func(name, timestamp, fields string, modified time.Time) {
		reports[name+".json"] = &fstest.MapFile{ModTime: modified, Data: []byte(
			`{"version":"1","question":"About ` + name + `?",` + timestamp + `"depth":"deep",` + fields + `"report":"r","citations":[]}`)}
	}
	at := func(when time.Time) string { return `"timestamp":"` + when.Format(time.RFC3339Nano) + `",` }
	day := func(d, hour, minute int) time.Time { return time.Date(2025, 3, d, hour, minute, 0, 0, time.Local) }
	low := `"model":"Lab/Atlas","confidence":"low","error":"timed out","analysis":{"conclusions":[{"statement":"a","blocked":"c1"}]},`
	add("first", at(day(9, 23, 59)), low, now.Add(-100*time.Hour))
	add("second", at(day(10, 0, 0)), low, now.Add(-101*time.Hour))
	add("third", at(day(10, 23, 59)), `"confidence":"high",`, now.Add(-102*time.Hour))
	add("fresh", at(now.Add(-time.Hour)), "", now.Add(-103*time.Hour))
	add("undated", "", "", now.Add(-104*time.Hour))
	for i := range 60 {
		add(fmt.Sprintf("filler-%02d", i), at(day(1, 12, 0)), "", now.Add(-time.Duration(i)*time.Minute))
	}
	reports["stopped.ab12.partial.json"] = &fstest.MapFile{ModTime: now.Add(time.Minute), Data: sampleCheckpointJSON}
	s := New(context.Background(), reports, nil)
	s.RunFilters = RunFilters{Modes: []string{"quick", "deep"}, Confidences: []string{"high", "low"}}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	utc := func(when time.Time) string { return when.UTC().Format(time.RFC3339) }
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"since=2025-03-10&until=2025-03-10", []string{"second", "third"}},
		{"since=%202025-03-09%20&until=2025-03-10", []string{"first", "second", "third"}},
		{"since=2025-03-10", []string{"second", "third", "fresh"}},
		{"since=" + utc(day(9, 23, 59)) + "&until=" + utc(day(10, 0, 0)), []string{"first", "second"}},
		{"since=24h", []string{"fresh"}},
		{"since=7d&until=", []string{"fresh"}},
		{"since=7d&until=2h", nil},
		{"until=2025-02-01", nil},
		{"since=2025-03-09&q=second", []string{"second"}},
		{"since=2025-03-09&confidence=high", []string{"third"}},
		{"since=2025-03-10&q=about&model=atlas&mode=deep&confidence=low&blocked=true&incomplete=true", []string{"second"}},
		{"since=2025-03-10&mode=quick", nil},
	} {
		var names []string
		for _, r := range listRuns(t, srv.URL+"/api/runs?"+c.query) {
			names = append(names, strings.TrimSuffix(r.Name, ".json"))
		}
		if !slices.Equal(names, c.want) {
			t.Errorf("%s = %v, want %v", c.query, names, c.want)
		}
	}
	if got := listRuns(t, srv.URL+"/api/runs?until=2025-03-01"); len(got) != 50 {
		t.Errorf("until=2025-03-01 lists %d runs, want 50", len(got))
	}
	// Empty bounds are none: the full list, its checkpoint too.
	if got := listRuns(t, srv.URL+"/api/runs?since=&until=%20"); len(got) != 50 || !got[0].Interrupted {
		t.Errorf("empty bounds list %d runs, want the full list of 50", len(got))
	}
}

func TestRunFiltersServesTheValues(t *testing.T) {
	resp, err := http.Get(newFilterServer(t) + "/api/run-filters")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	want := `{"modes":["quick","standard","deep","instant"],"confidences":["high","medium","low","unchecked","unknown"]}`
	if got := strings.TrimSpace(string(body)); got != want {
		t.Errorf("run-filters = %s, want %s", got, want)
	}
}

// countingFS counts the bytes read of the files opened through it.
type countingFS struct {
	fs.FS
	read *atomic.Int64
}

type countingFile struct {
	fs.File
	read *atomic.Int64
}

func (c countingFS) Open(name string) (fs.File, error) {
	f, err := c.FS.Open(name)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || info.IsDir() {
		return f, err
	}
	return countingFile{f, c.read}, nil
}

func (f countingFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	f.read.Add(int64(n))
	return n, err
}

// A file another program rewrote can have its model after the sources or the
// pages: its row missed the model and the model filter left the run out.
func TestRunsFindTheModelInAnyKeyOrder(t *testing.T) {
	// More than a listing reads of a file's head.
	pages := `"pages":{"https://tides.example":"` + strings.Repeat("a", maxHeadBytes) + `"}`
	reports := fstest.MapFS{}
	for name, fields := range map[string]string{
		"before":     `"model":"Lab/Atlas","citations":[]`,
		"after":      `"citations":[],"model":"Lab/Atlas"`,
		"past-facts": `"fact_check":{"model":"Lab/Spruce"},"model":"Lab/Atlas"`,
		"past-pages": pages + `,"model":"Lab/Atlas"`,
		"none":       `"citations":[],"topics":[{"model":"Lab/Atlas"}]`,
		"null":       `"citations":[],"model":null`,
		"other":      `"citations":[],"model":"Lab/Spruce"`,
	} {
		reports[name+".json"] = &fstest.MapFile{Data: []byte(
			`{"version":"1","question":"How do tides change?","report":"Tides rise.",` + fields + `}`)}
	}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	t.Cleanup(srv.Close)

	want := map[string]any{
		"before.json": "Lab/Atlas", "after.json": "Lab/Atlas", "past-facts.json": "Lab/Atlas",
		"past-pages.json": "Lab/Atlas", "none.json": nil, "null.json": nil, "other.json": "Lab/Spruce",
	}
	for query, match := range map[string]string{"": "", "?model=aTLa": "Lab/Atlas", "?model=spruce": "Lab/Spruce"} {
		resp, err := http.Get(srv.URL + "/api/runs" + query)
		if err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		err = json.NewDecoder(resp.Body).Decode(&rows)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		got, expected := map[string]any{}, map[string]any{}
		for _, r := range rows {
			model, present := r["model"]
			if present && model == "" {
				t.Errorf("%q: %v has an empty model, want none", query, r["name"])
			}
			got[r["name"].(string)] = model
		}
		for name, model := range want {
			if match == "" || model == match {
				expected[name] = model
			}
		}
		if !maps.Equal(got, expected) {
			t.Errorf("%q lists %v, want %v", query, got, expected)
		}
	}
}

// A run in drsh's own key order is listed and filtered without reading its
// pages, which are most of the file.
func TestRunsListWithoutReadingThePages(t *testing.T) {
	var read atomic.Int64
	reports := countingFS{fstest.MapFS{"tides.json": &fstest.MapFile{Data: []byte(
		`{"version":"1","question":"How do tides change?","timestamp":"2026-01-01T00:00:00Z","depth":"deep","model":"Lab/Atlas",` +
			`"confidence":"high","tokens":10,"report":"Tides rise.","citations":[],"pages":{"https://tides.example":"` +
			strings.Repeat("a", 1<<20) + `"},"sub_agent_notes":[],"timeline":[]}`)}}, &read}
	srv := httptest.NewServer(New(context.Background(), reports, nil).Handler())
	t.Cleanup(srv.Close)
	for _, query := range []string{"", "?model=atlas"} {
		read.Store(0)
		if got := listRuns(t, srv.URL+"/api/runs"+query); len(got) != 1 || got[0].Model != "Lab/Atlas" {
			t.Errorf("%q lists %+v, want the one run of Lab/Atlas", query, got)
		}
		if n := read.Load(); n == 0 || n > 64<<10 {
			t.Errorf("%q read %d bytes of a 1 MB run, want only its head", query, n)
		}
	}
}
