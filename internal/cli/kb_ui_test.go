package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

func TestWebArgsRevisitHandling(t *testing.T) {
	cfg := config.Config{}
	// Clarify-only skips emitting --revisit (mutually exclusive with --clarify-only)
	// while still validating count, empty IDs and instant mode.
	args, _, err := webArgs(web.Request{
		Question:    "How do fjords form?",
		ClarifyOnly: true,
		Revisit:     []string{"abcd1234", "ef567890"},
	}, "my-reports", cfg)
	if err != nil {
		t.Fatalf("clarify_only with revisits: %v", err)
	}
	if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--revisit=") }) {
		t.Errorf("clarify_only emitted --revisit flags: %v", args)
	}

	// Plan-only emits repeated --revisit and --kb=<reports>.
	args, _, err = webArgs(web.Request{
		Question: "How do fjords form?",
		PlanOnly: true,
		Revisit:  []string{"abcd1234", "ef567890"},
	}, "my-reports", cfg)
	if err != nil {
		t.Fatalf("plan_only with revisits: %v", err)
	}
	for _, want := range []string{"--revisit=abcd1234", "--revisit=ef567890", "--kb=my-reports", "--plan-only"} {
		if !slices.Contains(args, want) {
			t.Errorf("args %v missing %q", args, want)
		}
	}

	// Instant mode + revisit is refused before launch.
	if _, _, err := webArgs(web.Request{
		Question: "How do fjords form?",
		Settings: map[string]string{ui.SettingMode: "instant"},
		Revisit:  []string{"abcd1234"},
	}, "my-reports", cfg); err == nil {
		t.Error("expected error for instant mode with revisit")
	}

	// More than ui.MaxRevisits is refused.
	tooMany := make([]string, ui.MaxRevisits+1)
	for i := range tooMany {
		tooMany[i] = "abcd1234"
	}
	if _, _, err := webArgs(web.Request{
		Question: "How do fjords form?",
		PlanOnly: true,
		Revisit:  tooMany,
	}, "my-reports", cfg); err == nil {
		t.Error("expected error for > MaxRevisits")
	}

	// Blank capture ID is refused.
	if _, _, err := webArgs(web.Request{
		Question: "How do fjords form?",
		PlanOnly: true,
		Revisit:  []string{"   "},
	}, "my-reports", cfg); err == nil {
		t.Error("expected error for blank revisit ID")
	}
}

func getJSON(t *testing.T, url string, dst any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
}

func assertHTTPStatus(t *testing.T, url string, want int) {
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

func TestWebKBHooksIntegration(t *testing.T) {
	root, fullID := oldCapture(t)
	base := webKBBase(root)
	s, closeRoot, err := web.NewDir(context.Background(), root, nil, web.Hooks{
		Info:     webInfo(func() (Deps, error) { return Deps{}, nil }),
		KBSearch: webKBSearch(base),
		KBShow:   webKBShow(base),
		KBCheck:  webKBCheck(base),

		KBCapture: webKBCapture(base),
		RunID:     webRunID,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	var info struct {
		MaxRevisits int `json:"max_revisits"`
	}
	getJSON(t, srv.URL+"/api/info", &info)
	if info.MaxRevisits != ui.MaxRevisits {
		t.Fatalf("max_revisits = %d, want %d", info.MaxRevisits, ui.MaxRevisits)
	}

	var searchRes kb.SearchResult
	getJSON(t, srv.URL+"/api/kb/search?q=fjord+valley&limit=5", &searchRes)
	if len(searchRes.Results) != 1 || searchRes.Results[0].Best.ID == nil || *searchRes.Results[0].Best.ID != fullID {
		t.Fatalf("search results = %+v, want %s", searchRes.Results, fullID)
	}
	shortID := deref(searchRes.Results[0].Best.ShortID)
	if shortID == "" {
		t.Fatalf("missing short_id in search result: %+v", searchRes.Results[0].Best)
	}

	var showRes kb.ShowResult
	getJSON(t, srv.URL+"/api/kb/show?id="+shortID, &showRes)
	if showRes.Capture == nil || showRes.Capture.ID != fullID || !strings.Contains(deref(showRes.Capture.Text), "glacier") {
		t.Fatalf("unexpected capture: %+v", showRes.Capture)
	}

	var ref kb.CaptureRef
	const capture = "/api/kb/capture?run=run-1%2Ffjords.json&url="
	getJSON(t, srv.URL+capture+"https%3A%2F%2Fice.example%2Ffjord", &ref)
	if ref.ID != fullID || ref.ShortID != shortID {
		t.Fatalf("capture = %+v, want %s (%s)", ref, fullID, shortID)
	}
	assertHTTPStatus(t, srv.URL+capture+"https%3A%2F%2Fice.example%2Fnone", http.StatusNotFound)

	assertHTTPStatus(t, srv.URL+"/api/kb/show?id=not-an-id", http.StatusBadRequest)
	assertHTTPStatus(t, srv.URL+"/api/kb/show?id=deadbeef1234", http.StatusNotFound)

	var checkRes kb.CheckResult
	getJSON(t, srv.URL+"/api/kb/check?q=glaciers+carve+fjords", &checkRes)
	if checkRes.Total == 0 && len(checkRes.Related) == 0 {
		t.Fatalf("expected exact or related run in check result: %+v", checkRes)
	}
}

// The page's filters find what `drsh kb search`'s flags do, and the limit
// counts only what passes them.
func TestWebKBSearchFilters(t *testing.T) {
	const fjord, moraine, snow = "https://ice.example/fjord", "https://docs.ice.example/moraine", "https://snow.example/x"
	root := t.TempDir()
	m := sidecar()
	m.Citations = append(m.Citations, ui.MetaCitation{URL: moraine, Title: "Moraines", Status: "ok"})
	m.Pages[moraine] = "A glacier leaves a moraine."
	writeJSON(t, filepath.Join(root, "a.json"), m)
	s, closeRoot, err := web.NewDir(context.Background(), root, nil, web.Hooks{KBSearch: webKBSearch(webKBBase(root))})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	const search = "/api/kb/search?q=glacier"
	for query, want := range map[string][]string{
		"":                     {moraine, fjord, snow},
		"&domains=ice.example": {moraine, fjord},
		"&domains=docs.ice.example%2C+snow.example": {moraine, snow},
		"&cited=true":  {fjord},
		"&full_text=1": {moraine, fjord},
		"&domains=ice.example&cited=1&full_text=true": {fjord},
		"&domains=snow.example&limit=1":               {snow},
		"&domains=none.example":                       nil,
	} {
		var res kb.SearchResult
		getJSON(t, srv.URL+search+query, &res)
		var got []string
		for _, g := range res.Results {
			got = append(got, deref(g.Best.URL))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
	for _, query := range []string{"&domains=", "&domains=%2C+%2C", "&domains=localhost", "&domains=ice.example,http%3A%2F%2F"} {
		assertHTTPStatus(t, srv.URL+search+query, http.StatusBadRequest)
	}
}

func stageFirstKBResult(t *testing.T, s *session, query string) string {
	t.Helper()
	step := 0
	var previewBody string
	s.pickKB = func(opts ui.PickOptions) ui.PickResult {
		step++
		switch step {
		case 1:
			if len(opts.Rows) != 1 || !strings.Contains(opts.Rows[0].Note, "ice.example") {
				t.Errorf("search rows = %+v, want ice.example hit", opts.Rows)
			}
			return ui.PickResult{Row: 0, OK: true}
		case 2:
			previewBody = strings.Join(opts.Body, "\n")
			if !opts.NoFilter || len(opts.Rows) < 2 || opts.Rows[0].Title != "Stage for revisit" {
				t.Errorf("inspect opts = %+v, want Stage for revisit", opts)
			}
			return ui.PickResult{Row: 0, OK: true}
		default:
			if len(opts.Rows) != 1 || !strings.HasPrefix(opts.Rows[0].Title, "[✓] ") {
				t.Errorf("search rows after staging = %+v, want [✓] prefix", opts.Rows)
			}
			return ui.PickResult{Row: -1}
		}
	}
	s.browseKB(query)
	return previewBody
}

func TestSessionKBStageInspectAndRun(t *testing.T) {
	root, fullID := oldCapture(t)
	a := &revisitStub{}
	deps := Deps{
		Assistant: func() (agent.Assistant, error) { return a, nil },
		Config:    config.Config{},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetContext(context.Background())
	_ = cmd.Flags().Set("reports", root)
	_ = cmd.Flags().Set("clarify", "off")
	_ = cmd.Flags().Set("silent", "true")
	_ = cmd.Flags().Set("no-color", "true")

	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	s := newSession(cmd, deps, true)

	previewBody := stageFirstKBResult(t, s, "fjord valley")
	if !strings.Contains(previewBody, "https://ice.example/fjord") || !strings.Contains(previewBody, "glacier") {
		t.Errorf("capture preview missing URL or saved text:\n%s", previewBody)
	}
	if len(s.revisits) != 1 || s.revisits[0].ID != fullID {
		t.Fatalf("staged revisits = %+v, want [%s]", s.revisits, fullID)
	}
	if note := s.revisitNote(); !strings.Contains(note, "1/10 page") || !strings.Contains(note, "ice.example") {
		t.Errorf("revisitNote = %q, want count and domain", note)
	}

	// Running a question passes the staged revisit into runResearch, reads it live,
	// clears staged revisits on completion, and restores the --revisit flag.
	outDir := t.TempDir()
	_ = cmd.Flags().Set("kb", root)
	_ = cmd.Flags().Set("reports", outDir)
	s.runPrompt("How do glaciers shape fjords?")
	if len(a.reads) != 1 || a.reads[0] != "https://ice.example/fjord" {
		t.Errorf("revisit reads = %v, want [https://ice.example/fjord]", a.reads)
	}
	if len(s.revisits) != 0 {
		t.Errorf("staged revisits not cleared after completed run: %+v", s.revisits)
	}
	if got, _ := cmd.Flags().GetStringArray("revisit"); len(got) != 0 {
		t.Errorf("--revisit flag leaked after run: %v", got)
	}
}

func TestSessionKBBareClearAndLimit(t *testing.T) {
	root, fullID := oldCapture(t)
	deps := Deps{Config: config.Config{}}
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetContext(context.Background())
	_ = cmd.Flags().Set("reports", root)
	_ = cmd.Flags().Set("no-color", "true")
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})

	s := newSession(cmd, deps, true)
	// Enforce MaxRevisits cap.
	for range ui.MaxRevisits + 2 {
		s.toggleStaged(&kb.Capture{ID: "a1.cap." + filepath.Base(t.TempDir()), ShortID: "abcd1234", URL: "https://example.org/p"})
	}
	if len(s.revisits) != ui.MaxRevisits {
		t.Fatalf("staged count = %d, want cap %d", len(s.revisits), ui.MaxRevisits)
	}

	// Bare /kb: row 1 is "Clear all staged revisits (1)"; second prompt exits.
	s.revisits = []stagedRevisit{{ID: fullID, ShortID: "abcd1234", URL: "https://ice.example/fjord", Title: "Fjord"}}
	calls := 0
	s.pickKB = func(opts ui.PickOptions) ui.PickResult {
		calls++
		if calls == 1 {
			if opts.PromptRow != "search" || len(opts.Rows) != 2 || !strings.Contains(opts.Rows[1].Title, "Clear all") {
				t.Errorf("bare /kb opts = %+v, want search prompt + staged + clear all", opts)
			}
			return ui.PickResult{Row: 1, OK: true}
		}
		if len(opts.Rows) != 0 {
			t.Errorf("bare /kb rows after clear = %+v, want empty", opts.Rows)
		}
		return ui.PickResult{Row: -1}
	}
	s.browseKB("")
	if len(s.revisits) != 0 {
		t.Fatalf("expected bare /kb clear all to empty revisits, got %+v", s.revisits)
	}
}
