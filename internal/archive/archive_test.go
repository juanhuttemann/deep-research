package archive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// testDecode reads a Record written as JSON by writeRun; anything else is
// not a run. The CLI's decoder, which reads ui.Meta, is tested in cli.
func testDecode(data []byte) (Record, error) {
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
	res, err := Archive{Root: root, Decode: testDecode}.Search(context.Background(), q, limit)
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
	writeRun(t, filepath.Join(root, "pi-run-1", "plan.json"), run("q8", day(8), text, "https://h.example/1"))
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

func TestMissingRootIsAnEmptyArchive(t *testing.T) {
	res := search(t, filepath.Join(t.TempDir(), "none"), "anything", 10)
	if res.Results == nil || len(res.Results) != 0 || res.Skipped == nil {
		t.Fatalf("results %v skipped %v: want empty, non-nil arrays", res.Results, res.Skipped)
	}
}

func TestLimitCountsPagesAfterGrouping(t *testing.T) {
	root := t.TempDir()
	text := "basalt columns form as lava cools"
	// One page in eight runs, plus two other pages: the limit is pages.
	for i := 1; i <= 8; i++ {
		writeRun(t, filepath.Join(root, "r"+string(rune('0'+i))+".json"),
			run("q", day(i), text, "https://same.example/page/", "https://other"+string(rune('0'+i))+".example/"))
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

func TestTermsDropStopWordsAndPunctuation(t *testing.T) {
	if got := Terms("?! the of"); len(got) != 0 {
		t.Errorf("Terms = %v, want none", got)
	}
	if got := Terms("Énergie, the ENERGIE"); strings.Join(got, " ") != "energie" {
		t.Errorf("Terms = %v, want [energie]", got)
	}
}

func TestCoverageFloorRejectsOneWordOfThree(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "granite only", "https://a.example/"))
	if res := search(t, root, "granite quartz feldspar", 10); len(res.Results) != 0 {
		t.Fatalf("results %+v, want none for one term of three", res.Results)
	}
	if res := search(t, root, "granite quartz", 10); len(res.Results) != 1 {
		t.Fatalf("one term of two matches: got %d results", len(res.Results))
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
	return Archive{Root: root, Decode: testDecode}.Show(context.Background(), id)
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
		t.Fatal("ID changed between two scans of the same archive")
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
	if reasons["junk.json"] != SkipNotARun || reasons["big.json"] != SkipTooLarge {
		t.Fatalf("skipped = %v", res.Skipped)
	}
}

func TestSearchStopsWhenCancelled(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "chalk", "https://a.example/"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Archive{Root: root, Decode: testDecode}.Search(ctx, "chalk", 10)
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
			t.Fatal("two searches of the same archive differ")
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
