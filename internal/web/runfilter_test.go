package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
