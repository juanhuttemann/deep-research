package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// latest=true searches the run `drsh kb search --latest` does, and lists it in
// citation order with no query. Without it a query is still required.
func TestWebKBSearchLatest(t *testing.T) {
	const fjord, snow = "https://ice.example/fjord", "https://snow.example/x"
	serve := func(root string) string {
		s, closeRoot, err := web.NewDir(context.Background(), root, nil, web.Hooks{KBSearch: webKBSearch(webKBBase(root))})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(s.Handler())
		t.Cleanup(func() { srv.Close(); _ = closeRoot() })
		return srv.URL + "/api/kb/search"
	}
	root, _, _, _ := twoKBRuns(t)
	url := serve(root)
	for query, want := range map[string][]string{
		"?latest=true":                      {fjord, snow},
		"?latest=true&q=+":                  {fjord, snow},
		"?latest=true&limit=1":              {fjord},
		"?latest=true&cited=true":           {fjord},
		"?latest=true&full_text=true":       {fjord},
		"?latest=true&domains=snow.example": {snow},
		"?latest=true&q=valley":             {fjord},
		"?latest=true&q=glacier":            {snow, fjord},
		"?latest=true&q=glacier&cited=true": {fjord},
		"?latest=true&q=moss":               nil,
		"?latest=false&q=moss":              {"https://moss.example/glacier"},
	} {
		var res kb.SearchResult
		getJSON(t, url+query, &res)
		var got []string
		for _, g := range res.Results {
			got = append(got, deref(g.Best.URL))
			if strings.HasPrefix(query, "?latest=true") && g.Best.Run.Path != "ice/ice.json" {
				t.Errorf("%q: source of %q, want ice/ice.json", query, g.Best.Run.Path)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
	for _, query := range []string{"", "?latest=false", "?cited=true", "?latest=maybe", "?latest=true&q=%3F%21", "?latest=true&domains=localhost"} {
		assertHTTPStatus(t, url+query, http.StatusBadRequest)
	}

	// A folder with only a reshape has no run to search, as an empty one.
	unusable := t.TempDir()
	reshaped := sidecar()
	reshaped.ReshapedFrom = &ui.ReshapeSource{Run: "ice"}
	writeJSON(t, filepath.Join(unusable, "ice-2.json"), reshaped)
	for _, dir := range []string{t.TempDir(), unusable} {
		url := serve(dir)
		assertHTTPStatus(t, url+"?latest=true", http.StatusNotFound)
		assertHTTPStatus(t, url+"?latest=true&q=fjord", http.StatusNotFound)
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

// kbSession is a session over root whose pickers are answered in turn: each
// step gets the picker's options and returns its answer. A picker past the
// last step is backed out of.
func kbSession(t *testing.T, root string, home bool, steps ...func(ui.PickOptions) ui.PickResult) (*session, *bytes.Buffer) {
	t.Helper()
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetContext(context.Background())
	_ = cmd.Flags().Set("reports", root)
	cmd.SetOut(&bytes.Buffer{})
	var errOut bytes.Buffer
	cmd.SetErr(&errOut)
	s := newSession(cmd, Deps{}, home)
	calls := 0
	s.pickKB = func(o ui.PickOptions) ui.PickResult {
		calls++
		if calls > len(steps) {
			return ui.PickResult{Row: -1}
		}
		return steps[calls-1](o)
	}
	t.Cleanup(func() {
		if calls < len(steps) {
			t.Errorf("%d pickers opened, want at least %d", calls, len(steps))
		}
	})
	return s, &errOut
}

// expectRows answers a picker with row after checking its rows' titles, in order.
func expectRows(t *testing.T, row int, want ...string) func(ui.PickOptions) ui.PickResult {
	return func(o ui.PickOptions) ui.PickResult {
		t.Helper()
		var got []string
		for _, r := range o.Rows {
			got = append(got, strings.TrimSpace(r.Title))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s (%s): rows %q, want %q", o.Title, o.Lead, got, want)
		}
		return ui.PickResult{Row: row, OK: row >= 0}
	}
}

// twoKBRuns saves an older run on moss and a newer one, sidecar's, whose
// second source is the better match for "glacier": citation order and
// relevance differ. A still newer reshape is one the knowledge base refuses.
func twoKBRuns(t *testing.T) (root, older, newer, reshape string) {
	t.Helper()
	root = t.TempDir()
	const moss = "https://moss.example/glacier"
	old := sidecar()
	old.Question, old.Title = "Where does moss grow?", "Moss"
	old.Citations = []ui.MetaCitation{{URL: moss, Title: "Glacier moss", Status: "ok", Cited: true}}
	old.Pages = map[string]string{moss: "Moss grows beside a glacier."}
	old.FactCheck, old.Analysis, old.Passages = nil, nil, nil
	newest := sidecar()
	newest.Citations[1].Title = "Glacier glacier"
	copied := sidecar()
	copied.ReshapedFrom = &ui.ReshapeSource{Run: "ice"}
	for i, r := range []struct {
		name string
		m    ui.Meta
		path *string
	}{{"moss", old, &older}, {"ice", newest, &newer}, {"ice-2", copied, &reshape}} {
		*r.path = filepath.Join(root, r.name, r.name+".json")
		writeJSON(t, *r.path, r.m)
		at := time.Date(2026, 3, 1+i, 10, 0, 0, 0, time.UTC)
		if err := os.Chtimes(*r.path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	return root, older, newer, reshape
}

func TestSessionKBLatestListsAndStages(t *testing.T) {
	root, _, _, _ := twoKBRuns(t)
	s, _ := kbSession(t, root, true,
		func(o ui.PickOptions) ui.PickResult {
			if !strings.Contains(o.Lead, "2 source(s) of the latest run, in citation order") {
				t.Errorf("lead = %q", o.Lead)
			}
			return expectRows(t, 0, "Fjord formation", "Glacier glacier")(o)
		},
		expectRows(t, 0, "Stage for revisit", "Back"),
		expectRows(t, 0, "[✓] Fjord formation", "Glacier glacier"),
		expectRows(t, 0, "Unstage from revisit", "Back"),
		expectRows(t, 1, "Fjord formation", "Glacier glacier"),
		expectRows(t, 0, "Stage for revisit", "Back"),
	)
	s.browseKB("--latest")
	if len(s.revisits) != 1 || s.revisits[0].URL != "https://snow.example/x" || s.revisits[0].ID == "" {
		t.Errorf("staged %+v, want the second source alone", s.revisits)
	}
}

func TestSessionKBLatestSearchesOnlyThatRun(t *testing.T) {
	root, _, _, _ := twoKBRuns(t)
	s, _ := kbSession(t, root, true, expectRows(t, -1, "Fjord formation"))
	s.browseKB("--latest  valley")

	// The older run's page is found across runs, not in the latest.
	s, _ = kbSession(t, root, true, expectRows(t, -1, "Glacier moss"))
	s.browseKB("moss")
	s, _ = kbSession(t, root, true)
	s.browseKB("--latest moss")
	if want := `no source of the latest run mentions "moss"`; s.note != want {
		t.Errorf("note = %q, want %q", s.note, want)
	}
}

func TestSessionKBLatestErrorsAreNotes(t *testing.T) {
	root, _, _, _ := twoKBRuns(t)
	bare := t.TempDir()
	m := sidecar()
	m.Citations, m.Pages, m.FactCheck, m.Passages = nil, nil, nil, nil
	writeJSON(t, filepath.Join(bare, "bare.json"), m)
	for _, tc := range []struct{ root, arg, want string }{
		{t.TempDir(), "--latest", "no finished runs to search in"},
		{filepath.Join(root, "missing"), "--latest fjord", "no finished runs to search in"},
		{root, "--latest ?!", "kb search: "},
		{root, "?!", "kb search: "},
		{bare, "--latest", "the latest run saved no sources"},
	} {
		s, _ := kbSession(t, tc.root, true)
		s.pickKB = func(o ui.PickOptions) ui.PickResult {
			t.Errorf("/kb %s opened a picker: %+v", tc.arg, o)
			return ui.PickResult{Row: -1}
		}
		s.browseKB(tc.arg)
		if !strings.Contains(s.note, tc.want) {
			t.Errorf("/kb %s: note = %q, want %q", tc.arg, s.note, tc.want)
		}
	}
	// With a report open, the note is printed instead.
	s, errOut := kbSession(t, t.TempDir(), true)
	s.run = "open.json"
	s.browseKB("--latest")
	if !strings.Contains(errOut.String(), "no finished runs to search in") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

// Bare /kb lists the open report's sources and the latest run's, once when
// they are the same run, and leaves out a report the knowledge base refuses.
func TestSessionKBOffersRunSources(t *testing.T) {
	const this, latest = "This report's sources", "Latest run's sources"
	root, older, newer, reshape := twoKBRuns(t)
	outside := filepath.Join(t.TempDir(), "away.json")
	writeJSON(t, outside, sidecar())
	for _, tc := range []struct {
		name, root, run string
		want            []string
	}{
		{"research box", root, "", []string{latest}},
		{"older report", root, older, []string{this, latest}},
		{"latest report", root, newer, []string{this}},
		{"reshaped report", root, reshape, []string{latest}},
		{"report outside --reports", root, outside, []string{latest}},
		{"no runs", t.TempDir(), "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := kbSession(t, tc.root, true, expectRows(t, -1, tc.want...))
			s.run = tc.run
			s.browseKB("")
		})
	}
}

// The run rows come before the staged pages, so each row still acts on what
// it names.
func TestSessionKBRunRowsBeforeStagedPages(t *testing.T) {
	const this, latest, clearAll = "This report's sources", "Latest run's sources", "Clear all staged revisits (1)"
	root, older, _, _ := twoKBRuns(t)
	s, _ := kbSession(t, root, true,
		expectRows(t, 0, this, latest),
		expectRows(t, 0, "Glacier moss"),
		expectRows(t, 0, "Stage for revisit", "Back"),
		expectRows(t, -1, "[✓] Glacier moss"),
		expectRows(t, 1, this, latest, "[✓] Glacier moss", clearAll),
		expectRows(t, -1, "Fjord formation", "Glacier glacier"),
		expectRows(t, 2, this, latest, "[✓] Glacier moss", clearAll),
		expectRows(t, 1, "Unstage from revisit", "Back"),
		expectRows(t, 3, this, latest, "[✓] Glacier moss", clearAll),
		expectRows(t, -1, this, latest),
	)
	s.run = older
	s.browseKB("")
	if len(s.revisits) != 0 {
		t.Errorf("staged %+v after clearing", s.revisits)
	}
}

// expectSearchRow answers bare /kb's picker with got after checking that it
// says want above its own lead ("" for nothing) and opens on text.
func expectSearchRow(t *testing.T, want, text string, got ui.PickResult) func(ui.PickOptions) ui.PickResult {
	return func(o ui.PickOptions) ui.PickResult {
		t.Helper()
		said, _, two := strings.Cut(o.Lead, "\n")
		if o.PromptRow != "search" || o.Text != text || two != (want != "") || !strings.Contains(said, want) {
			t.Errorf("picker %q: lead %q, text %q; want it to say %q over text %q", o.PromptRow, o.Lead, o.Text, want, text)
		}
		return got
	}
}

func searchFor(query string) ui.PickResult { return ui.PickResult{Row: -1, Typed: query, OK: true} }

// A search from bare /kb that listed nothing reopened the same picker with
// an empty box, and said why only on the start screen, after Esc.
func TestSessionKBFailedSearchSaidInPicker(t *testing.T) {
	root, _, _, _ := twoKBRuns(t)
	back := ui.PickResult{Row: -1}
	for _, run := range []string{"", "open.json"} { // the start screen, then ask ▸
		s, errOut := kbSession(t, root, true,
			expectSearchRow(t, "", "", searchFor("zzqqxx")),
			expectSearchRow(t, `mentions "zzqqxx"`, "zzqqxx", searchFor("the")),
			expectSearchRow(t, "kb search: ", "the", searchFor("moss")),
			expectRows(t, -1, "Glacier moss"),
			expectSearchRow(t, "", "", searchFor("yywwvv")),
			expectSearchRow(t, `mentions "yywwvv"`, "yywwvv", back),
		)
		s.run = run
		s.browseKB("")
		if s.note != "" || errOut.Len() != 0 {
			t.Errorf("run %q: said again after /kb: note %q, stderr %q", run, s.note, errOut)
		}
	}
}

// What goes wrong under a list is said in the next picker, not after /kb.
func TestSessionKBMessagesUnderAListSaidInPicker(t *testing.T) {
	root, _, _, _ := twoKBRuns(t)
	var s *session
	s, _ = kbSession(t, root, true,
		expectRows(t, 0, "Glacier moss"),
		func(o ui.PickOptions) ui.PickResult {
			// The limit is reached with "Stage for revisit" on screen.
			s.revisits = make([]stagedRevisit, ui.MaxRevisits)
			return ui.PickResult{Row: 0, OK: true}
		},
		func(o ui.PickOptions) ui.PickResult {
			if !strings.HasPrefix(o.Lead, "revisit limit reached") || !strings.Contains(o.Lead, `source(s) for "moss"`) {
				t.Errorf("lead = %q, want the limit over the list's lead", o.Lead)
			}
			return ui.PickResult{Row: -1}
		},
	)
	s.browseKB("moss")
	if s.note != "" {
		t.Errorf("note = %q after the picker said it", s.note)
	}

	// A staged page whose run is gone.
	s, _ = kbSession(t, root, true,
		expectSearchRow(t, "", "", ui.PickResult{Row: 1, OK: true}),
		expectSearchRow(t, "kb show: ", "", ui.PickResult{Row: -1}),
	)
	s.revisits = []stagedRevisit{{ID: "deadbeef1234", Title: "Gone"}}
	s.browseKB("")
	if s.note != "" {
		t.Errorf("note = %q after the picker said it", s.note)
	}
}

// The page's since and until find what `drsh kb search`'s flags do.
func TestWebKBSearchFiltersByRunDate(t *testing.T) {
	root := periodKBRuns(t)
	s, closeRoot, err := web.NewDir(context.Background(), root, nil, web.Hooks{KBSearch: webKBSearch(webKBBase(root))})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	const search = "/api/kb/search?q=glacier"
	for query, want := range map[string]string{
		"&since=&until=":                     "eve first last next recent undated",
		"&since=2026-03-10":                  "first last next recent",
		"&since=2026-03-10&until=2026-03-10": "first last",
		"&since=24h":                         "recent",
		"&since=24h&cited=true":              "",
	} {
		var res kb.SearchResult
		getJSON(t, srv.URL+search+query, &res)
		var urls []string
		for _, g := range res.Results {
			urls = append(urls, deref(g.Best.URL))
		}
		if got := pageNames(urls); got != want {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
	for _, query := range []string{"&since=lately", "&until=2026-02-30", "&since=2026-03-11&until=2026-03-10", "&since=1h&until=2h"} {
		assertHTTPStatus(t, srv.URL+search+query, http.StatusBadRequest)
	}
}
