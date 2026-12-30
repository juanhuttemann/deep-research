package kb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestMain points the search index at a folder of the test run's own:
// never the user's cache.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "kb-cache-")
	if err != nil {
		panic(err)
	}
	// A second process of the lock test shares its parent's cache.
	if parent := os.Getenv("KB_HELPER_CACHE"); parent != "" {
		dir = parent
	}
	cacheDir = func() (string, error) { return dir, nil }
	code := m.Run()
	if os.Getenv("KB_HELPER_CACHE") == "" {
		_ = os.RemoveAll(dir)
	}
	os.Exit(code)
}

// testDecode reads a Record written as JSON by writeRun; objects carrying
// {"helper":true} are silently ignored via ErrIgnored, and anything else is
// not a run. The CLI's decoder, which reads ui.Meta, is tested in cli.
func testDecode(data []byte) (Record, error) {
	var marker struct {
		Helper bool `json:"helper"`
	}
	if json.Unmarshal(data, &marker) == nil && marker.Helper {
		return Record{}, ErrIgnored
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil || r.Question == "" {
		return Record{}, Rejected(SkipNotARun, errors.New("not a test run"))
	}
	return r, nil
}

func writeRun(t *testing.T, path string, r Record) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func day(d int) time.Time { return time.Date(2026, 1, d, 12, 0, 0, 0, time.UTC) }

// run is a record with one source per url, each with page text text.
func run(q string, date time.Time, text string, urls ...string) Record {
	r := Record{Question: q, RunDate: date, FactChecked: true, Pages: map[string]string{}, HasPassages: true}
	for _, u := range urls {
		r.Citations = append(r.Citations, Citation{URL: u, Title: "Page " + u, Status: "ok"})
		r.Pages[u] = text
	}
	return r
}

func search(t *testing.T, root, q string, limit int) *SearchResult {
	t.Helper()
	res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(context.Background(), q, limit, Filter{})
	if err != nil {
		t.Fatalf("search %q: %v", q, err)
	}
	return res
}

func TestSearchCoversRootAndChildDirectoriesOnly(t *testing.T) {
	root := t.TempDir()
	text := "zircon crystals date the crust"
	writeRun(t, filepath.Join(root, "a.json"), run("q1", day(1), text, "https://a.example/1"))
	writeRun(t, filepath.Join(root, "pi-run-1", "b.json"), run("q2", day(2), text, "https://b.example/1"))
	writeRun(t, filepath.Join(root, "pi-run-1", "deeper", "c.json"), run("q3", day(3), text, "https://c.example/1"))
	writeRun(t, filepath.Join(root, "replay", "d.json"), run("q4", day(4), text, "https://d.example/1"))
	writeRun(t, filepath.Join(root, "a.edits", "e.json"), run("q5", day(5), text, "https://e.example/1"))
	writeRun(t, filepath.Join(root, "x.partial.json"), run("q6", day(6), text, "https://f.example/1"))
	writeRun(t, filepath.Join(root, "x.trace.json"), run("q7", day(7), text, "https://g.example/1"))
	writeRun(t, filepath.Join(root, "x.verify.json"), run("q8", day(7), text, "https://g.example/1"))
	if err := os.WriteFile(filepath.Join(root, "pi-run-1", "plan2.json"), []byte(`{"helper":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res := search(t, root, "zircon crust", 10)
	var got []string
	for _, g := range res.Results {
		got = append(got, g.Best.Run.Path)
	}
	want := []string{"pi-run-1/b.json", "a.json"} // newest first on equal scores
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	if len(res.Skipped) != 0 {
		t.Errorf("skipped = %v, want none: excluded files are not failures", res.Skipped)
	}
}

func TestMissingRootIsAnEmptyKnowledgeBase(t *testing.T) {
	res := search(t, filepath.Join(t.TempDir(), "none"), "anything", 10)
	if res.Results == nil || len(res.Results) != 0 || res.Skipped == nil {
		t.Fatalf("results %v skipped %v: want empty, non-nil arrays", res.Results, res.Skipped)
	}
}

func TestLimitCountsPagesAfterGrouping(t *testing.T) {
	root := t.TempDir()
	text := "basalt columns form as lava cools"
	// One page in eight runs, plus a page of each run's own: the limit is
	// pages. The URLs have as many words each, so BM25's length
	// normalisation (FTS5 counts the whole row) ties them.
	for i := 1; i <= 8; i++ {
		writeRun(t, filepath.Join(root, "r"+string(rune('0'+i))+".json"),
			run("q", day(i), text, "https://same.example/page/", "https://own"+string(rune('0'+i))+".example/page/"))
	}
	res := search(t, root, "basalt lava", 2)
	if len(res.Results) != 2 {
		t.Fatalf("got %d results, want 2", len(res.Results))
	}
	g := res.Results[0]
	if g.URL == nil || *g.URL != "https://same.example/page" {
		t.Fatalf("first group %v, want the shared page", g.URL)
	}
	if g.CapturesTotal != 8 || len(g.Others) != maxOthers {
		t.Errorf("captures %d others %d, want 8 and %d", g.CapturesTotal, len(g.Others), maxOthers)
	}
	if g.Best.Run.Path != "r8.json" {
		t.Errorf("best is %s, want the newest run", g.Best.Run.Path)
	}
	if g.Others[0].Path != "r7.json" {
		t.Errorf("others start at %s, want the next newest", g.Others[0].Path)
	}
}

func TestShortTermsMatchWholeWords(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "she said it again", "https://a.example/"))
	writeRun(t, filepath.Join(root, "b.json"), run("q", day(2), "AI models", "https://b.example/"))
	res := search(t, root, "AI", 10)
	if len(res.Results) != 1 || *res.Results[0].Best.URL != "https://b.example/" {
		t.Fatalf("results %+v, want only the page that says AI", res.Results)
	}
}

func TestParseQueryTokenisesAsThePages(t *testing.T) {
	ctx := context.Background()
	for _, q := range []string{"?! the of", strings.Repeat("x", maxQueryBytes+1), "a\x00b", strings.Repeat("w ", 0) + manyWords(maxQueryTerms+1)} {
		var qe *QueryError
		if _, err := ParseQuery(ctx, q); !errors.As(err, &qe) {
			t.Errorf("ParseQuery(%.40q) = %v, want a query error", q, err)
		}
	}
	got, err := ParseQuery(ctx, "Énergie, the ENERGIE a\u0301i sync.RWMutex")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "energie ai sync rwmutex" {
		t.Errorf("terms = %v", got)
	}
}

func manyWords(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("w" + strconv.Itoa(i) + " ")
	}
	return b.String()
}

func TestCoverageFloorRejectsOneWordOfThree(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "granite only", "https://a.example/"))
	if res := search(t, root, "granite quartz feldspar", 10); len(res.Results) != 0 {
		t.Fatalf("results %+v, want none for one term of three", res.Results)
	}
	if res := search(t, root, "granite quartz", 10); len(res.Results) != 0 {
		t.Fatalf("one term of two must not match: got %d results", len(res.Results))
	}
}

func TestSnippetTextIsLabelledAsSnippet(t *testing.T) {
	root := t.TempDir()
	r := run("q", day(1), "obsidian snippet", "https://a.example/")
	r.Citations[0].Status = "degraded"
	r.Citations = append(r.Citations, Citation{URL: "https://b.example/obsidian", Status: "ok"})
	writeRun(t, filepath.Join(root, "a.json"), r)
	res := search(t, root, "obsidian", 10)
	if len(res.Results) != 2 {
		t.Fatalf("got %d results", len(res.Results))
	}
	for _, g := range res.Results {
		switch *g.Best.URL {
		case "https://a.example/":
			if g.Best.TextKind == nil || *g.Best.TextKind != TextSnippet {
				t.Errorf("degraded source kind %v, want snippet", g.Best.TextKind)
			}
		default:
			if g.Best.TextKind != nil || g.Best.Excerpt != nil {
				t.Errorf("source with no saved text: kind %v excerpt %v, want nil", g.Best.TextKind, g.Best.Excerpt)
			}
		}
	}
}

func TestURLLessSourceIsFoundButHasNoID(t *testing.T) {
	root := t.TempDir()
	r := Record{Question: "q", Citations: []Citation{{Title: "Pumice notes"}, {URL: "go.dev/pumice", Title: "x"}}}
	writeRun(t, filepath.Join(root, "a.json"), r)
	res := search(t, root, "pumice", 10)
	if len(res.Results) != 2 {
		t.Fatalf("got %d results, want 2", len(res.Results))
	}
	for _, g := range res.Results {
		if g.Best.ID != nil || g.URL != nil {
			t.Errorf("non-web source got id %v url %v", g.Best.ID, g.URL)
		}
		if g.Best.Run.RunDate != nil {
			t.Errorf("undated run shows date %v", g.Best.Run.RunDate)
		}
	}
}

func showID(t *testing.T, root, id string) (*ShowResult, error) {
	t.Helper()
	return Base{Root: root, Decode: testDecode}.Show(context.Background(), id)
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestShowResolvesAndInvalidatesIDs(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "pi", "a.json")
	r := run("q", day(1), "slate page", "https://a.example/slate")
	r.Verdicts = []Verdict{{ID: "c1", Status: "supported"}}
	r.Claims = []Claim{{ID: "c1", Text: "slate splits", Status: "supported"}}
	r.Passages = []Passage{{Verdict: 0, Page: "https://a.example/slate", Quote: "slate", Located: true},
		{Verdict: 9, Page: "https://a.example/slate", Quote: "out of range"}}
	writeRun(t, path, r)
	res := search(t, root, "slate", 10)
	id := *res.Results[0].Best.ID
	if again := search(t, root, "slate", 10); *again.Results[0].Best.ID != id {
		t.Fatal("ID changed between two scans of the same knowledge base")
	}
	got, err := showID(t, root, id)
	if err != nil {
		t.Fatal(err)
	}
	c := got.Capture
	if c.Path != "pi/a.json" || c.Text == nil || *c.Text != "slate page" || c.TextSHA256 == nil || c.Reader != nil {
		t.Fatalf("capture %+v", c)
	}
	if len(c.Passages) != 2 || c.Passages[0].Claim == nil || c.Passages[0].Claim.Text != "slate splits" {
		t.Fatalf("passages %+v", c.Passages)
	}
	if c.Passages[1].Verdict != nil {
		t.Errorf("out-of-range verdict index resolved to %+v", c.Passages[1].Verdict)
	}

	r.Question = "rerun"
	writeRun(t, path, r)
	if _, err := showID(t, root, id); code(err) != CodeStaleCapture {
		t.Errorf("after replacement: %v, want stale_capture", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := showID(t, root, id); code(err) != CodeNotFound {
		t.Errorf("after deletion: %v, want not_found", err)
	}
}

// Find names the very capture a search of the same runs does, so a page
// staged from a run's audit and from the search is one page.
func TestFindNamesTheCaptureSearchDoes(t *testing.T) {
	root := t.TempDir()
	const url = "https://a.example/slate"
	writeRun(t, filepath.Join(root, "a", "a.json"), run("q", day(1), "slate page", url, "slate handbook"))
	writeRun(t, filepath.Join(root, "replay", "a.json"), run("q", day(1), "slate page", url))
	writeRun(t, filepath.Join(root, "other.json"), run("q2", day(2), "granite page", "https://a.example/granite"))
	if err := os.WriteFile(filepath.Join(root, "notes.json"), []byte(`{"n":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	base := Base{Root: root, Decode: testDecode}
	got, err := base.Find("a/a.json", url)
	if err != nil {
		t.Fatal(err)
	}
	var best Hit
	for _, g := range search(t, root, "slate", 10).Results {
		if g.Best.URL != nil && *g.Best.URL == url {
			best = g.Best
		}
	}
	if best.ID == nil || got.ID != *best.ID || got.ShortID != *best.ShortID {
		t.Fatalf("found %+v, search has %+v", got, best)
	}
	if res, err := showID(t, root, got.ID); err != nil || res.Capture.URL != url {
		t.Errorf("show of the found ID: %+v, %v", res, err)
	}
	for name, at := range map[string][2]string{
		"another run's source": {"other.json", url},
		"no web address":       {"a/a.json", "slate handbook"},
		"a replay":             {"replay/a.json", url},
		"outside the root":     {"../a.json", url},
		"no such run":          {"gone.json", url},
		"not a run":            {"notes.json", url},
	} {
		if ref, err := base.Find(at[0], at[1]); code(err) != CodeNotFound {
			t.Errorf("%s: %+v, %v, want not_found", name, ref, err)
		}
	}
	if _, err := (Base{Root: filepath.Join(root, "none"), Decode: testDecode}).Find("a.json", url); code(err) != CodeNotFound {
		t.Errorf("no root: %v, want not_found", err)
	}
}

func TestShowRejectsMalformedAndOutOfScopeIDs(t *testing.T) {
	root := t.TempDir()
	sum := strings.Repeat("a", 64)
	for _, id := range []string{
		"bogus",
		captureID("../a.json", sum, "https://a.example/"),
		captureID("/etc/a.json", sum, "https://a.example/"),
		captureID("a/b/c.json", sum, "https://a.example/"),
		captureID("replay/a.json", sum, "https://a.example/"),
		captureID("a.partial.json", sum, "https://a.example/"),
		captureID("a.json", sum, "ftp://a.example/"),
		captureID("a.json", "abc", "https://a.example/"),
	} {
		if _, err := showID(t, root, id); code(err) != CodeInvalidID {
			t.Errorf("%s: %v, want invalid_id", id, err)
		}
	}
}

func TestSkippedFilesAreReported(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "junk.json"), []byte(`{"not":"a run"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, maxArtifact+1)
	if err := os.WriteFile(filepath.Join(root, "big.json"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	res := search(t, root, "anything", 10)
	reasons := map[string]string{}
	for _, s := range res.Skipped {
		reasons[s.Path] = s.Reason
	}
	if reasons["junk.json"] != SkipNotARun || reasons["big.json"] != SkipTooLarge || res.Unread != 1 {
		t.Fatalf("skipped = %v, unread %d", res.Skipped, res.Unread)
	}
}

func TestSearchStopsWhenCancelled(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "chalk", "https://a.example/"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(ctx, "chalk", 10, Filter{})
	if res != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v; want no result and the cancellation", res, err)
	}
}

// Show resolves in a fixed order: a changed file is stale before it is
// decoded, a file that hashes right but is no run is unreadable, and a run
// without the URL is not found.
func TestShowResolutionOrder(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "t", "https://a.example/"))
	data, err := os.ReadFile(filepath.Join(root, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := showID(t, root, captureID("a.json", digest(data), "https://missing.example/")); code(err) != CodeNotFound {
		t.Errorf("absent URL: %v, want not_found", err)
	}
	junk := []byte(`{"not":"a run"}`)
	if err := os.WriteFile(filepath.Join(root, "b.json"), junk, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := showID(t, root, captureID("b.json", digest(junk), "https://a.example/")); code(err) != CodeCaptureUnreadable {
		t.Errorf("matching digest, not a run: %v, want capture_unreadable", err)
	}
	if _, err := showID(t, root, captureID("b.json", digest(data), "https://a.example/")); code(err) != CodeStaleCapture {
		t.Errorf("changed and not a run: %v, want stale_capture", err)
	}
	if _, err := showID(t, filepath.Join(root, "none"), captureID("a.json", digest(data), "https://a.example/")); code(err) != CodeNotFound {
		t.Errorf("missing root: %v, want not_found", err)
	}
}

// The same bytes at two paths are two captures: an ID names a file.
func TestIdenticalRunsAtTwoPathsHaveDistinctIDs(t *testing.T) {
	root := t.TempDir()
	r := run("q", day(1), "travertine", "https://a.example/")
	writeRun(t, filepath.Join(root, "a.json"), r)
	writeRun(t, filepath.Join(root, "copy", "a.json"), r)
	res := search(t, root, "travertine", 10)
	g := res.Results[0]
	if g.CapturesTotal != 2 || len(g.Others) != 1 || g.Others[0].ID == *g.Best.ID {
		t.Fatalf("group %+v, want two captures with distinct IDs", g)
	}
	for _, id := range []string{*g.Best.ID, g.Others[0].ID} {
		if _, err := showID(t, root, id); err != nil {
			t.Errorf("show %s: %v", id, err)
		}
	}
}

// Every ID search lists must be one show resolves.
func TestEveryListedIDResolves(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "dir with space", "r.json"), run("q", day(1), "gneiss", "https://a.example/x?y=1", "https://A.example/x/"))
	writeRun(t, filepath.Join(root, "ünï.json"), run("q", day(2), "gneiss", "https://b.example/"))
	res := search(t, root, "gneiss", 10)
	n := 0
	for _, g := range res.Results {
		ids := []string{*g.Best.ID}
		for _, o := range g.Others {
			ids = append(ids, o.ID)
		}
		for _, id := range ids {
			n++
			if _, err := showID(t, root, id); err != nil {
				t.Errorf("show %s: %v", id, err)
			}
		}
	}
	if n != 3 {
		t.Errorf("checked %d IDs, want 3", n)
	}
}

// tools.ExcerptFor drops two-letter words, and an "AI" match deep in a
// long page showed the page's opening, which said nothing of it.
func TestShortTermExcerptShowsTheMatch(t *testing.T) {
	root := t.TempDir()
	text := strings.Repeat("Opening paragraph about rocks.\n\n", 100) + "The AI model maps strata."
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), text, "https://a.example/"))
	res := search(t, root, "AI", 10)
	if len(res.Results) != 1 || res.Results[0].Best.Excerpt == nil || !strings.Contains(*res.Results[0].Best.Excerpt, "AI model") {
		t.Fatalf("results %+v, want the passage that says AI", res.Results)
	}
}

// Files are scanned in parallel; the answer must not depend on which
// finished first.
func TestParallelScanIsDeterministic(t *testing.T) {
	root := t.TempDir()
	for i := range 40 {
		dir := filepath.Join(root, "run-"+strconv.Itoa(i%7))
		writeRun(t, filepath.Join(dir, "r"+strconv.Itoa(i)+".json"), run("q", day(1+i%3), "dolomite", "https://same.example/", "https://p"+strconv.Itoa(i)+".example/"))
	}
	if err := os.WriteFile(filepath.Join(root, "run-3", "junk.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal(search(t, root, "dolomite", 50))
	for range 5 {
		if again, _ := json.Marshal(search(t, root, "dolomite", 50)); string(again) != string(first) {
			t.Fatal("two searches of the same knowledge base differ")
		}
	}
}

// One long paragraph with the word past the excerpt's length: the cut
// starts near the word, not at the paragraph's start.
func TestShortTermExcerptInOneLongParagraph(t *testing.T) {
	root := t.TempDir()
	text := strings.Repeat("rocks and more rocks ", 80) + "then A\u0301I maps the strata " + strings.Repeat("and so on ", 80)
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), text, "https://a.example/"))
	res := search(t, root, "AI", 10)
	if e := res.Results[0].Best.Excerpt; e == nil || !strings.Contains(*e, "A\u0301I maps") {
		t.Fatalf("excerpt %v, want the passage around AI", e)
	}
}

// A query is words, never FTS5 syntax: quotes, operators and column
// filters are searched for as text, and none is an error.
func TestQuerySyntaxIsNotInterpreted(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "near and title notes on schist", "https://a.example/"))
	for _, q := range []string{`schist"`, `schist*`, `NEAR(schist`, `-schist`, `schist AND`, `title:schist`, `"schist" OR near`, `^schist`} {
		res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(context.Background(), q, 10, Filter{})
		if err != nil {
			t.Errorf("%q: %v", q, err)
			continue
		}
		if len(res.Results) != 1 {
			t.Errorf("%q: %d results, want the page that says schist", q, len(res.Results))
		}
	}
}

// Token matching, a deliberate change from substring matching: a long
// word finds its longer forms, never a word it is buried in, and a short
// one only itself.
func TestTokenMatchingDifferences(t *testing.T) {
	root := t.TempDir()
	for i, text := range []string{"glaciers retreat", "subglacier lakes", "iceberg calving", "sea ice extent"} {
		writeRun(t, filepath.Join(root, "r"+strconv.Itoa(i)+".json"), run("q", day(1), text, "https://p"+strconv.Itoa(i)+".example/"))
	}
	for q, want := range map[string]string{"glacier": "https://p0.example/", "ice": "https://p3.example/"} {
		res := search(t, root, q, 10)
		if len(res.Results) != 1 || *res.Results[0].Best.URL != want {
			var got []string
			for _, g := range res.Results {
				got = append(got, *g.Best.URL)
			}
			t.Errorf("%q found %v, want only %s", q, got, want)
		}
	}
}

// Several runs on one subject: every page says the words, and the old
// coverage score tied them all. BM25 ranks the page about the query above
// a newer page that only mentions it.
func TestOverlappingRunsRankByRelevanceNotDate(t *testing.T) {
	root := t.TempDir()
	about := Record{Question: "q", RunDate: day(1), FactChecked: true, HasPassages: true,
		Citations: []Citation{{URL: "https://old.example/", Title: "Moraine formation", Status: "ok"}},
		Pages:     map[string]string{"https://old.example/": "Moraine formation: a moraine forms where a glacier deposits till. Moraine types."}}
	writeRun(t, filepath.Join(root, "old.json"), about)
	for i := 2; i <= 4; i++ {
		u := "https://new" + strconv.Itoa(i) + ".example/"
		writeRun(t, filepath.Join(root, "new"+strconv.Itoa(i)+".json"), Record{Question: "q", RunDate: day(i), FactChecked: true,
			Citations: []Citation{{URL: u, Title: "Alpine travel notes", Status: "ok"}},
			Pages:     map[string]string{u: "A long day of walking past lakes, villages and one moraine, then a glacier view, then dinner and more walking."}})
	}
	res := search(t, root, "moraine glacier", 10)
	if len(res.Results) != 4 || *res.Results[0].Best.URL != "https://old.example/" {
		t.Fatalf("first result %v of %d, want the older page about moraines", res.Results[0].Best.URL, len(res.Results))
	}
}

// Grouping comes before the limit: two hundred and more captures of one
// page cannot crowd out a second page, and alternates that do not match
// are counted and marked.
func TestManyCapturesOfOnePageDoNotHideAnother(t *testing.T) {
	root := t.TempDir()
	for i := range 210 {
		r := run("q", day(1+i%28), "slate quarry slate", "https://busy.example/page/")
		if i%10 == 0 {
			r.Pages["https://busy.example/page/"] = "nothing here"
		}
		writeRun(t, filepath.Join(root, "run-"+strconv.Itoa(i%9), "r"+strconv.Itoa(i)+".json"), r)
	}
	writeRun(t, filepath.Join(root, "z.json"), run("q", day(1), "a slate roof", "https://second.example/"))
	res := search(t, root, "slate", 2)
	if len(res.Results) != 2 {
		t.Fatalf("got %d results, want both pages", len(res.Results))
	}
	busy := res.Results[0]
	if *busy.URL != "https://busy.example/page" {
		busy = res.Results[1]
	}
	if busy.CapturesTotal != 210 || len(busy.Others) != maxOthers {
		t.Errorf("busy page: %d captures, %d others, want 210 and %d", busy.CapturesTotal, len(busy.Others), maxOthers)
	}
}

// Half the terms must be in one field group: one in the title and one in
// the text of a three-word query is not a match.
func TestTermsSplitAcrossFieldsDoNotAddUp(t *testing.T) {
	root := t.TempDir()
	r := Record{Question: "q", RunDate: day(1), Citations: []Citation{{URL: "https://a.example/", Title: "Gneiss", Status: "ok"}},
		Pages: map[string]string{"https://a.example/": "about feldspar"}}
	writeRun(t, filepath.Join(root, "a.json"), r)
	if res := search(t, root, "gneiss feldspar quartz", 10); len(res.Results) != 0 {
		t.Fatalf("got %d results, want none", len(res.Results))
	}
}

// snippet() counts tokens, and one huge token before the match made a cut
// from the start drop the only matching word.
func TestExcerptKeepsTheMatchAfterAHugeToken(t *testing.T) {
	root := t.TempDir()
	// \x01 is the excerpt's own match marker: one in the page is not a match.
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "\x01 "+strings.Repeat("x", 650)+" glacier ice", "https://a.example/"))
	res := search(t, root, "glacier", 10)
	e := res.Results[0].Best.Excerpt
	if e == nil || !strings.Contains(*e, "glacier") || utf8.RuneCountInString(*e) > excerptRunes+2 {
		t.Fatalf("excerpt %v, want one under the cap that keeps glacier", e)
	}
}

// The same question asked again, and only that: a question reworded, or
// one word changed, is another question.
func TestSameQuestion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"Why do glaciers move?", "why do  GLACIERS move?", true},
		{" Why do glaciers move?\n", "Why do glaciers move?", true},
		{"Straße im Winter?", "STRASSE im Winter?", false}, // simple folding only
		{"Ölpreis 2025?", "ölpreis 2025?", true},
		{"Why do glaciers move?", "Why do glaciers move", false},
		{"Is A cheaper than B?", "Is A more expensive than B?", false},
		{"Top 3 lakes", "Top 5 lakes", false},
	} {
		if got := SameQuestion(c.a, c.b); got != c.same {
			t.Errorf("SameQuestion(%q, %q) = %v, want %v", c.a, c.b, got, c.same)
		}
	}
}

func TestCheckSilentlyIgnoresErrIgnored(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("How do fjords form?", day(1), "ice", "https://a.example/"))
	if err := os.WriteFile(filepath.Join(root, "plan-refined.json"), []byte(`{"helper":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "junk.json"), []byte(`{"other":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	head := func(r io.Reader, _ bool) (Head, error) {
		data, err := io.ReadAll(r)
		if err != nil {
			return Head{}, err
		}
		rec, err := testDecode(data)
		if err != nil {
			return Head{}, err
		}
		return Head{Question: rec.Question, RunDate: rec.RunDate, State: StateComplete}, nil
	}
	res, err := Base{Root: root, Head: head}.Check(context.Background(), "How do fjords form?", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || len(res.Runs) != 1 || res.Unread != 0 {
		t.Fatalf("check = %+v", res)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Path != "junk.json" || res.Skipped[0].Reason != SkipNotARun {
		t.Errorf("skipped = %+v, want only junk.json", res.Skipped)
	}
}

func TestShortIDDeterministicAndResolvedByShow(t *testing.T) {
	root := t.TempDir()
	path1 := filepath.Join(root, "a.json")
	path2 := filepath.Join(root, "b.json")
	writeRun(t, path1, run("q1", day(1), "shale beds", "https://a.example/shale"))
	writeRun(t, path2, run("q2", day(2), "shale cliffs", "https://a.example/shale"))

	res := search(t, root, "shale", 10)
	if len(res.Results) != 1 || len(res.Results[0].Others) != 1 {
		t.Fatalf("search results = %+v", res.Results)
	}
	best := res.Results[0].Best
	other := res.Results[0].Others[0]
	if best.ID == nil || best.ShortID == nil || len(*best.ShortID) != shortIDLen || *best.ShortID != shortID(*best.ID) {
		t.Fatalf("best ID=%v ShortID=%v", best.ID, best.ShortID)
	}
	if len(other.ShortID) != shortIDLen || other.ShortID != shortID(other.ID) {
		t.Fatalf("other ID=%q ShortID=%q", other.ID, other.ShortID)
	}

	// Full 12-char short ID, 8-char prefix, and uppercase hex prefix all resolve to the full capture.
	for _, query := range []string{*best.ShortID, (*best.ShortID)[:minShortIDPrefix], strings.ToUpper((*best.ShortID)[:minShortIDPrefix])} {
		got, err := showID(t, root, query)
		if err != nil {
			t.Fatalf("show %q: %v", query, err)
		}
		if got.Capture.ID != *best.ID || got.Capture.ShortID != *best.ShortID {
			t.Errorf("show %q = (%q, %q), want (%q, %q)", query, got.Capture.ID, got.Capture.ShortID, *best.ID, *best.ShortID)
		}
	}

	// Rewriting the run invalidates both: full a1.* stays stale_capture, old short_id is not_found.
	writeRun(t, filepath.Join(root, best.Run.Path), run("rewritten", day(3), "limestone", "https://a.example/shale"))
	if _, err := showID(t, root, *best.ID); code(err) != CodeStaleCapture {
		t.Errorf("rewritten full ID: %v, want stale_capture", err)
	}
	if _, err := showID(t, root, *best.ShortID); code(err) != CodeNotFound {
		t.Errorf("rewritten short ID: %v, want not_found", err)
	}
}

func TestShortIDNilWhenSourceHasNoWebURL(t *testing.T) {
	root := t.TempDir()
	r := Record{
		Question:  "q",
		RunDate:   day(1),
		Citations: []Citation{{URL: "not-a-web-url", Title: "dolomite note"}},
	}
	writeRun(t, filepath.Join(root, "a.json"), r)
	res := search(t, root, "dolomite", 10)
	if len(res.Results) != 1 {
		t.Fatalf("results = %+v", res.Results)
	}
	if res.Results[0].Best.ID != nil || res.Results[0].Best.ShortID != nil {
		t.Fatalf("non-web source got ID=%v ShortID=%v, want both nil", res.Results[0].Best.ID, res.Results[0].Best.ShortID)
	}
}

func TestShowShortIDValidationAndNotFound(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "slate", "https://a.example/"))

	for _, bad := range []string{"", "deadbee", "deadbeef01234", "deadbeefzz", "deadbeef-123"} {
		if _, err := showID(t, root, bad); code(err) != CodeInvalidID {
			t.Errorf("show %q: %v, want invalid_id", bad, err)
		}
	}
	for _, missing := range []string{"00000000", "000000000000", "FFFFFFFF"} {
		if _, err := showID(t, root, missing); code(err) != CodeNotFound {
			t.Errorf("show %q: %v, want not_found", missing, err)
		}
	}
	if _, err := showID(t, filepath.Join(root, "missing-root"), "deadbeef"); code(err) != CodeNotFound {
		t.Errorf("missing root short ID: %v, want not_found", err)
	}
}

func TestShowShortIDStopsWhenCancelled(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "chalk", "https://a.example/"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Base{Root: root, Decode: testDecode}.Show(ctx, "deadbeef")
	if res != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v; want nil result and context.Canceled", res, err)
	}
}

func TestPickShortMatchFormatting(t *testing.T) {
	if _, err := pickShortMatch("deadbeef", "/r", nil); code(err) != CodeNotFound {
		t.Errorf("0 matches: %v, want not_found", err)
	}
	got, err := pickShortMatch("deadbeef", "/r", []shortMatch{{fullID: "a1.one", shortID: "deadbeef1111"}})
	if err != nil || got != "a1.one" {
		t.Fatalf("1 match: got %q, %v", got, err)
	}
	_, err = pickShortMatch("deadbeef", "/r", []shortMatch{
		{fullID: "a1.one", shortID: "deadbeef1111"},
		{fullID: "a1.two", shortID: "deadbeef2222"},
	})
	if code(err) != CodeAmbiguousID || !strings.Contains(err.Error(), "deadbeef1111, deadbeef2222") {
		t.Errorf("2 distinct matches: %v", err)
	}
	_, err = pickShortMatch("deadbeef", "/r", []shortMatch{
		{fullID: "a1.one", shortID: "deadbeef1111"},
		{fullID: "a1.two", shortID: "deadbeef2222"},
		{fullID: "a1.three", shortID: "deadbeef3333"},
	})
	if code(err) != CodeAmbiguousID || !strings.Contains(err.Error(), "deadbeef1111, deadbeef2222, …") {
		t.Errorf("3 matches: %v", err)
	}
	_, err = pickShortMatch("deadbeef1111", "/r", []shortMatch{
		{fullID: "a1.one", shortID: "deadbeef1111"},
		{fullID: "a1.two", shortID: "deadbeef1111"},
	})
	if code(err) != CodeAmbiguousID || !strings.Contains(err.Error(), "use the full a1.* ID") {
		t.Errorf("identical short_id collision: %v", err)
	}
}

func writeHeadFile(t *testing.T, path string, h Head) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func jsonHeadReader(r io.Reader, _ bool) (Head, error) {
	var h Head
	if err := json.NewDecoder(r).Decode(&h); err != nil {
		return Head{}, Rejected(SkipInvalidJSON, err)
	}
	return h, nil
}

func TestCheckRelatedMatchesParaphrasesAndRanking(t *testing.T) {
	root := t.TempDir()
	// Exact match: must stay in Runs, never duplicated in Related.
	writeHeadFile(t, filepath.Join(root, "exact.json"), Head{
		Question: "How do glaciers carve fjords?", Title: "Glacial fjords", RunDate: day(1), State: StateComplete,
	})
	// Full-coverage paraphrase (word swap + punctuation change), older date.
	writeHeadFile(t, filepath.Join(root, "swap-old.json"), Head{
		Question: "Fjords: how glaciers carve them", RunDate: day(2), State: StateComplete,
	})
	// Full-coverage paraphrase, newer date, failed run -> ranks above swap-old.
	writeHeadFile(t, filepath.Join(root, "swap-new.json"), Head{
		Question: "Carve fjords with glaciers", RunDate: day(5), State: StateFailed,
	})
	// Full-coverage via Question + Title combination ("carved" matches "carve"), undated -> ranks after dated full-coverage matches.
	writeHeadFile(t, filepath.Join(root, "title-match.json"), Head{
		Question: "Coastal valley carved", Title: "Glacier fjord formation", State: StateComplete,
	})
	// 2/3 coverage stopped checkpoint -> ranks after 3/3 matches.
	cp := filepath.Join(root, "partial.abc1.partial.json")
	writeHeadFile(t, cp, Head{
		Question: "Glacier fjord depth overview", State: StateComplete,
	})
	// 1/3 coverage -> below 0.5 threshold, excluded.
	writeHeadFile(t, filepath.Join(root, "low.json"), Head{
		Question: "How do rivers carve canyons?", RunDate: day(9), State: StateComplete,
	})

	base := Base{Root: root, Head: jsonHeadReader}
	res, err := base.Check(context.Background(), "How do glaciers carve fjords?", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || len(res.Runs) != 1 || res.Runs[0].Path != "exact.json" {
		t.Fatalf("exact runs = %+v (total %d), want only exact.json", res.Runs, res.Total)
	}
	var got []string
	for _, r := range res.Related {
		got = append(got, r.Path+":"+r.State)
	}
	want := []string{
		"swap-new.json:failed",
		"swap-old.json:complete",
		"title-match.json:complete",
		"partial.abc1.partial.json:stopped",
	}
	if !slices.Equal(got, want) {
		t.Errorf("related = %v, want %v", got, want)
	}

	// Limit caps Related independently.
	capped, err := base.Check(context.Background(), "How do glaciers carve fjords?", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(capped.Related) != 2 || capped.Related[0].Path != "swap-new.json" || capped.Related[1].Path != "swap-old.json" {
		t.Errorf("capped related = %+v, want top 2", capped.Related)
	}

	// Missing root still returns non-nil empty Related slice.
	missing, err := Base{Root: filepath.Join(root, "missing"), Head: jsonHeadReader}.Check(context.Background(), "glacier", 10)
	if err != nil || missing.Related == nil || len(missing.Related) != 0 {
		t.Errorf("missing root related = %#v (%v), want []Asked{}", missing.Related, err)
	}
}

func TestCheckRelatedTokenizationPrefixAndNonMatches(t *testing.T) {
	root := t.TempDir()
	for _, f := range []struct {
		name string
		head Head
	}{
		{"accent.json", Head{Question: "Énergie solaire en France", RunDate: day(1), State: StateComplete}},
		{"plural.json", Head{Question: "Glaciers and fjords", RunDate: day(2), State: StateComplete}},
		{"singular.json", Head{Question: "Glacier fjord study", RunDate: day(3), State: StateComplete}},
		{"short-trap.json", Head{Question: "Iceberg aim study", RunDate: day(4), State: StateComplete}},
		{"opposite.json", Head{Question: "Is wind more expensive than solar?", RunDate: day(5), State: StateComplete}},
		{"unit.json", Head{Question: "Best 4K monitors under 500", RunDate: day(6), State: StateComplete}},
	} {
		writeHeadFile(t, filepath.Join(root, f.name), f.head)
	}
	base := Base{Root: root, Head: jsonHeadReader}

	cases := []struct {
		name      string
		query     string
		wantPaths []string
	}{
		{"accent folding", "Energie solaire en France", []string{"accent.json"}},
		{"singular query matches plural and singular", "glacier fjord", []string{"singular.json", "plural.json"}},
		{"plural query matches singular and plural", "glaciers fjords", []string{"singular.json", "plural.json"}},
		{"short tokens do not prefix-match", "ice ai", nil},
		{"dropped unit still matches", "Best 4K monitors under 500 USD", []string{"unit.json"}},
		{"opposite meaning surfaces verbatim", "Is wind cheaper than solar?", []string{"opposite.json"}},
		{"stopword-only query", "What is it?", nil},
		{"stopword-only overlap", "What is the deepest trench in the ocean?", nil},
	}
	for _, tc := range cases {
		res, err := base.Check(context.Background(), tc.query, 10)
		if err != nil {
			t.Fatalf("%s (%q): %v", tc.name, tc.query, err)
		}
		if len(res.Runs) != 0 {
			t.Errorf("%s (%q): unexpected exact runs %+v", tc.name, tc.query, res.Runs)
		}
		var got []string
		for _, r := range res.Related {
			got = append(got, r.Path)
		}
		if !slices.Equal(got, tc.wantPaths) {
			t.Errorf("%s (%q): related paths = %v, want %v", tc.name, tc.query, got, tc.wantPaths)
		}
	}
}

// drsh saves each run in a folder named after it, and a harness that gives
// each of its runs a reports directory (the Pi extension) puts that folder
// one level down: both are read, and their IDs resolve. Any other folder two
// levels down is not, nor a run's folder that is a link.
func TestSearchRunKeepsOnlySelectedCaptures(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "first.json")
	url := "https://example.org/ice"
	writeRun(t, file, run("first", day(1), "glacier", url, url+"#top"))
	writeRun(t, filepath.Join(root, "second.json"), run("second", day(2), "moraine", url))
	base := Base{Root: root, Decode: testDecode}
	for query, want := range map[string]int{"": 2, "glacier": 2, "moraine": 0} {
		res, err := base.SearchFiltered(t.Context(), query, 10, Filter{Run: file, FullText: true})
		if err != nil || len(res.Results) != want {
			t.Fatalf("%q: %v %+v", query, err, res)
		}
		for _, g := range res.Results {
			if g.Best.Run.Path != "first.json" || g.CapturesTotal != 1 || len(g.Others) != 0 {
				t.Errorf("%q: %+v", query, g)
			}
		}
	}
}

func TestRunFoldersAreRead(t *testing.T) {
	root := t.TempDir()
	text := "basalt columns cool slowly"
	writeRun(t, filepath.Join(root, "s", "s.json"), run("q1", day(1), text, "https://a.example/1"))
	writeRun(t, filepath.Join(root, "pi-run-1", "s-2", "s-2.json"), run("q2", day(2), text, "https://b.example/1"))
	writeRun(t, filepath.Join(root, "pi-run-1", "other", "x.json"), run("q3", day(3), text, "https://c.example/1"))
	writeRun(t, filepath.Join(root, "pi-run-1", "s-3", "s-3", "s-3.json"), run("q4", day(4), text, "https://d.example/1"))
	outside := t.TempDir()
	writeRun(t, filepath.Join(outside, "out.json"), run("q5", day(5), text, "https://e.example/1"))
	if err := os.Symlink(outside, filepath.Join(root, "pi-run-1", "out")); err != nil {
		t.Skip("no symlinks here")
	}
	res := search(t, root, "basalt columns", 10)
	var got []string
	for _, g := range res.Results {
		got = append(got, g.Best.Run.Path)
		if _, err := showID(t, root, *g.Best.ID); err != nil {
			t.Errorf("show %s: %v", g.Best.Run.Path, err)
		}
	}
	if want := []string{"pi-run-1/s-2/s-2.json", "s/s.json"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	for rel, want := range map[string]bool{
		"s/s.json": true, "p/s/s.json": true, "p/s/t.json": false, "p/s/s/s.json": false,
		"p/../s.json": false, "replay/s/s.json": false, "p/.s/.s.json": false, "p/s/s.trace.json": false,
	} {
		if validPath(rel) != want {
			t.Errorf("validPath(%q) = %v, want %v", rel, !want, want)
		}
	}
}

func TestSearchRejectsIncidentalMatches(t *testing.T) {
	root := t.TempDir()
	for i, body := range []string{
		"The world's tallest buildings",
		"Tallest [gallery](https://example.org/cedars) ![photo](images/cedars.jpg)",
		"Tallest " + manyWords(31) + "cedars",
		"cedars " + manyWords(100),
	} {
		r := run("q", day(i+1), body, "https://example.org/"+strconv.Itoa(i))
		if i == 0 {
			r.Citations[0].Title = "Tallest in the world"
		}
		writeRun(t, filepath.Join(root, strconv.Itoa(i)+".json"), r)
	}
	for _, query := range []string{"tallest cedars in the world", "tallest cedars"} {
		if res := search(t, root, query, 10); len(res.Results) != 0 {
			t.Errorf("%q: got %d unrelated pages", query, len(res.Results))
		}
	}
}

func TestSearchRanksCoverageBeforeBM25(t *testing.T) {
	root := t.TempDir()
	partial := run("q", day(2), "notes", "https://short.example/")
	partial.Citations[0].Title = "Tallest cedars"
	writeRun(t, filepath.Join(root, "partial.json"), partial)
	full := run("q", day(1), "The world's tallest "+manyWords(30)+"cedars", "https://long.example/")
	writeRun(t, filepath.Join(root, "full.json"), full)
	res := search(t, root, "tallest cedar world", 10)
	if len(res.Results) != 2 || res.Results[0].Best.Run.Path != "full.json" || res.Results[1].Best.Match.Coverage != 2.0/3 ||
		!slices.Equal(res.Results[1].Best.Match.Missing, []string{"world"}) {
		t.Fatalf("want full body match before partial title match, got %+v", res.Results)
	}
}

// One page saved at http by one run and at https by another took two of the
// results, each saying no other run had it.
func TestSearchGroupsHTTPAndHTTPSCaptures(t *testing.T) {
	root := t.TempDir()
	text := "gneiss bands fold under pressure"
	writeRun(t, filepath.Join(root, "a.json"), run("q1", day(1), text, "http://rock.example/gneiss"))
	writeRun(t, filepath.Join(root, "b.json"), run("q2", day(2), text, "https://rock.example/gneiss"))
	writeRun(t, filepath.Join(root, "c.json"), run("q3", day(3), text, "http://rock.example:8080/gneiss"))
	if res := search(t, root, "gneiss", 10); len(res.Results) != 2 {
		t.Errorf("%d results, want the page once and the other port's", len(res.Results))
	}
}
