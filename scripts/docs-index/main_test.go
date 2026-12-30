package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSlugIsGitHubs(t *testing.T) {
	for in, want := range map[string]string{
		"Quick install":                 "quick-install",
		"`drsh kb search`":              "drsh-kb-search",
		"2. Point deep-research at it":  "2-point-deep-research-at-it",
		"Hosted search: Exa, Tavily":    "hosted-search-exa-tavily",
		"DEEP_RESEARCH_MODIFY_PATH (1)": "deep_research_modify_path-1",
	} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSectionsSkipCodeComments pins that a shell comment in a code block is
// not taken for a heading, and that the block's text stays searchable.
func TestSectionsSkipCodeComments(t *testing.T) {
	md := "## Setup\n\nRun it:\n\n```sh\n## not a heading\ndrsh setup --engine searxng\n```\n\n## Empty\n\n## Next\n\nMore.\n"
	got := sections(numbered("", md), "/docs/x/", "X")
	if len(got) != 2 {
		t.Fatalf("got %d sections, want 2 (the empty one dropped): %+v", len(got), got)
	}
	if got[0].Title != "Setup" || got[0].URL != "/docs/x/#setup" {
		t.Errorf("first section = %+v", got[0])
	}
	if want := "Run it: ## not a heading drsh setup --engine searxng"; got[0].Text != want {
		t.Errorf("text = %q, want %q", got[0].Text, want)
	}
}

// TestSectionsKeepAllTheirText pins that a word is searchable however far into
// its section it is, and past a < that opens no tag: both once hid the rest.
func TestSectionsKeepAllTheirText(t *testing.T) {
	md := "## Keys\n\nUnder a cent it shows `<$0.01`.\n\n```sh\ncat <<YAML > a.yml\nport: 1\nYAML\n```\n\n" +
		strings.Repeat("filler ", 1000) + "\n\n| Key | Meaning |\n|---|---|\n| `last_key` | set `LAST_<KEY>`, see [more](x.md) |\n"
	got := sections(numbered("", md), "/docs/x/", "X")
	if len(got) != 1 {
		t.Fatalf("got %d sections, want 1", len(got))
	}
	for _, want := range []string{"shows <$0.01.", "cat <<YAML > a.yml port: 1 YAML", "last_key set LAST_<KEY>, see more"} {
		if !strings.Contains(got[0].Text, want) {
			t.Errorf("missing %q in the indexed text", want)
		}
	}
}

func TestGuideLinksMatchSearch(t *testing.T) {
	md := "## A `flag` & setup\n\nRead [services](services.md#search) and [license](LICENSE)."
	rows := sections(numbered("", md), "/docs/usage/", "CLI usage")
	if len(rows) != 1 || rows[0].URL != "/docs/usage/#a-flag--setup" {
		t.Fatalf("search rows: %+v", rows)
	}
	got := guideHTML("Usage", numbered("", md))
	for _, want := range []string{`id="a-flag--setup"`, `href="#a-flag--setup"`, `href="/docs/services/#search"`, `href="` + base + `LICENSE"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

// TestRepeatedHeadingsAreNumberedAsOnGitHub pins that headings with the same
// words get their own ids, that the search index has those ids, and that the
// page title, an empty section and the part a guide leaves out all count.
func TestRepeatedHeadingsAreNumberedAsOnGitHub(t *testing.T) {
	md := "## Setup\n\none\n\n## Check\n\n### Setup\n\ntwo\n\n## Check\n\nthree\n\n## Check 1\n\nfour\n\n## Notes\n\nfive\n\n## Check\n\nsix\n"
	body := numbered("# Notes\n\n## Setup\n", md)
	want := []string{"setup-1 one", "setup-2 two", "check-1 three", "check-1-1 four", "notes-1 five", "check-2 six"}
	var got []string
	for _, e := range sections(body, "/docs/x/", "X") {
		id := strings.TrimPrefix(e.URL, "/docs/x/#")
		got = append(got, id+" "+e.Text)
	}
	if !slices.Equal(got, want) {
		t.Errorf("search entries = %q, want %q", got, want)
	}
	page := guideHTML("X", body)
	for _, s := range []string{`<h2 id="check">`, `<h3 id="setup-2">`, `<a href="#check-1">Check</a>`, `<a href="#check-1-1">Check 1</a>`} {
		if !strings.Contains(page, s) {
			t.Errorf("missing %q in %s", s, page)
		}
	}
}

// TestGuideAddressesAreUnique builds the guides in the tree and pins that no
// page has an id twice, and that each search entry has its own address, which
// is an id on its page: a repeated heading once opened the first of its name.
func TestGuideAddressesAreUnique(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	for _, dir := range []string{"README.md", "docs"} {
		if err := os.Symlink(filepath.Join(root, dir), dir); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
	if err := buildGuides(read(filepath.Join(root, "site/index.html"))); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, d := range guides {
		for _, m := range regexp.MustCompile(`<[^>]* id="([^"]*)"`).FindAllStringSubmatch(read(output+d.url+"index.html"), -1) {
			if ids[d.url+"#"+m[1]] {
				t.Errorf("%s has the id %q twice", d.url, m[1])
			}
			ids[d.url+"#"+m[1]] = true
		}
	}
	var entries []entry
	js := strings.TrimPrefix(read(output+"/docs-index.js"), "window.DOCS=")
	if err := json.Unmarshal([]byte(strings.TrimSuffix(js, ";\n")), &entries); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if !ids[e.URL] {
			t.Errorf("%s is not on its page", e.URL)
		}
		if seen[e.URL] {
			t.Errorf("two search entries open %s", e.URL)
		}
		seen[e.URL] = true
	}
}

func TestAuditMatchesClaimByIDAndEscapesEvidence(t *testing.T) {
	var s sample
	err := json.Unmarshal([]byte(`{"analysis":{"claims":[{"id":"b","claim":"other"},{"id":"a","claim":"first <claim>"}]},"fact_check":{"verdicts":[{"id":"a","status":"supported","evidence":[{"source":"https://example.org","quote":"<script>"},{"source":"javascript:alert(1)"}]}]}}`), &s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.audit()
	if err != nil || !strings.Contains(got, "first &lt;claim&gt;") || !strings.Contains(got, "&lt;script&gt;") || strings.Contains(got, "javascript:") {
		t.Fatalf("audit: %s, %v", got, err)
	}
	s.Analysis.Claims = nil
	if _, err := s.audit(); err == nil {
		t.Fatal("verdict without claim accepted")
	}
}

// TestGuideMetadataFitsASearchResult pins the lengths past which search
// results cut a title or description off.
func TestGuideMetadataFitsASearchResult(t *testing.T) {
	for _, d := range guides {
		if n := len([]rune(d.headTitle)); n > 60 {
			t.Errorf("%s: title is %d characters", d.url, n)
		}
		if n := len([]rune(d.description)); n > 155 {
			t.Errorf("%s: description is %d characters", d.url, n)
		}
	}
}

func TestExampleMetadataFitsASearchResult(t *testing.T) {
	for _, e := range examples {
		if n := len([]rune(e.headTitle)); n > 60 {
			t.Errorf("%s: title is %d characters", e.slug, n)
		}
		if n := len([]rune(e.description)); n > 155 {
			t.Errorf("%s: description is %d characters", e.slug, n)
		}
	}
	if n := len([]rune(evalTestHeadTitle)); n > 60 {
		t.Errorf("%s: title is %d characters", evalTestURL, n)
	}
	if n := len([]rune(evalTestDesc)); n > 155 {
		t.Errorf("%s: description is %d characters", evalTestURL, n)
	}
	if n := len([]rune(defaultTrialHeadTitle)); n > 60 {
		t.Errorf("%s: title is %d characters", defaultTrialURL, n)
	}
	if n := len([]rune(defaultTrialDesc)); n > 155 {
		t.Errorf("%s: description is %d characters", defaultTrialURL, n)
	}
	if n := len([]rune(crossModelHeadTitle)); n > 60 {
		t.Errorf("%s: title is %d characters", crossModelURL, n)
	}
	if n := len([]rune(crossModelDesc)); n > 155 {
		t.Errorf("%s: description is %d characters", crossModelURL, n)
	}
}

func TestReleaseVersionPrefersTheWorkflows(t *testing.T) {
	t.Setenv("DRSH_VERSION", "v9.8.7")
	if got := releaseVersion(); got != "9.8.7" {
		t.Fatalf("releaseVersion() = %q", got)
	}
}

// TestCaughtShowsTheRewrite pins that a blocked conclusion is shown with the
// statement that replaced it, and that a run that blocked none shows nothing.
func TestCaughtShowsTheRewrite(t *testing.T) {
	var s sample
	if got := s.caught("a note"); got != "" {
		t.Fatalf("nothing blocked, got %q", got)
	}
	err := json.Unmarshal([]byte(`{"analysis":{"conclusions":[{"statement":"kept"},{"statement":"too <far>","blocked":"does not follow","claims":["a"]},{"statement":"narrower","revises":"k2"}]},"fact_check":{"verdicts":[{"id":"a","evidence":[{"source":"https://example.org","quote":"the passage"}]}]}}`), &s)
	if err != nil {
		t.Fatal(err)
	}
	got := s.caught("a <note>")
	for _, want := range []string{"too &lt;far&gt;", "the passage", "does not follow", "Rewritten as:</strong> narrower", "a &lt;note&gt;"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

// TestBreadcrumbsAreValidJSON pins the trail of a docs page, and that a page
// outside the docs claims none.
func TestBreadcrumbsAreValidJSON(t *testing.T) {
	for _, d := range guides {
		body := strings.TrimSuffix(strings.TrimPrefix(breadcrumbs(d.url), `<script type="application/ld+json">`), "</script>\n")
		var got struct {
			Type  string `json:"@type"`
			Items []struct {
				Position   int
				Name, Item string
			} `json:"itemListElement"`
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("%s: %v in %s", d.url, err, body)
		}
		if got.Type != "BreadcrumbList" || len(got.Items) != 3 {
			t.Fatalf("%s: trail = %+v", d.url, got)
		}
		if last := got.Items[2]; last.Position != 3 || last.Name != d.title || last.Item != origin+d.url {
			t.Errorf("%s: last crumb = %+v", d.url, last)
		}
	}
	if got := breadcrumbs("/examples/moe/"); got != "" {
		t.Errorf("sample page has breadcrumbs: %s", got)
	}
}

// TestLastmodIgnoresTheGenerator pins that a commit to the site generator does
// not date the pages, whose dates come from their own sources.
func TestLastmodIgnoresTheGenerator(t *testing.T) {
	t.Chdir(t.TempDir())
	commit := func(file, day string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(day), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"add", file}, {"-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false", "commit", "-qm", file}} {
			cmd := exec.Command("git", args...)
			cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+day+"T12:00:00Z", "GIT_AUTHOR_DATE="+day+"T12:00:00Z")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	commit("a.md", "2026-01-02")
	commit("b.md", "2026-02-03")
	commit("site.go", "2026-03-04")
	if got := lastmod("a.md"); got != "2026-01-02" {
		t.Errorf("lastmod(a) = %q", got)
	}
	if got := lastmod("a.md", "b.md"); got != "2026-02-03" {
		t.Errorf("lastmod(a, b) = %q, want the newest", got)
	}
}

// TestNotFoundPageWorksAtAnyDepth pins that nothing on the 404 page is
// addressed relative to the missing page's own address.
func TestNotFoundPageWorksAtAnyDepth(t *testing.T) {
	home := read("../../site/index.html")
	t.Chdir(t.TempDir())
	if err := buildNotFound(home); err != nil {
		t.Fatal(err)
	}
	got := read(output + "/404.html")
	// The search script's template ("${d.u}") is an address from the index,
	// which starts at the root too.
	for _, m := range regexp.MustCompile(`(?:href|src)="([^"]*)"|url\(([^)]*)\)`).FindAllStringSubmatch(got, -1) {
		if u := m[1] + m[2]; !strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "#") && u != "${d.u}" {
			t.Errorf("relative address %q", u)
		}
	}
	for _, want := range []string{`href="/"`, `href="/docs/"`, `href="/docs/getting-started/"`, `content="noindex"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(got, "canonical") {
		t.Error("the 404 page has a canonical address")
	}
}

// TestExampleDownloadsAgree pins that a sample's Markdown holds the JSON's
// report byte for byte, that the main sample's files are the ones drsh saved,
// and that its JSON lacks exactly the fields its page says it does.
func TestExampleDownloadsAgree(t *testing.T) {
	t.Chdir("../..")
	fields := map[string]map[string]json.RawMessage{}
	for _, e := range examples {
		got := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(read(e.source()+"/report.json")), &got); err != nil {
			t.Fatal(err)
		}
		fields[e.slug] = got
		var report string
		if err := json.Unmarshal(got["report"], &report); err != nil {
			t.Fatal(err)
		}
		if report == "" || !strings.Contains(read(e.source()+"/report.md"), report) {
			t.Errorf("%s: report.md does not hold the JSON's report", e.slug)
		}
	}
	for file, want := range map[string]string{
		"report.md":  "9ced9b895c4f087aeae9815872a3366bde0d496fd6ff5a395959e0550e03f841",
		"report.pdf": "697c25577240ef1798a4d9768eede07ad9dc35da64cd004941ea5b14e7aafdf1",
	} {
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(read("site/examples/moe/"+file)))); got != want {
			t.Errorf("moe %s is not the file drsh saved: %s", file, got)
		}
	}
	// The fields of the run's saved file, less pages and timeline.
	want := strings.Fields("analysis citations clarifications confidence cost_usd depth executive_summary fact_check model passages pdf_pages provider question replay report served_by source_clusters sources stages sub_agent_notes timestamp title tokens version")
	if got := slices.Sorted(maps.Keys(fields["moe"])); !slices.Equal(got, want) {
		t.Errorf("moe fields = %v, want %v", got, want)
	}
	// Full scraped page text is stripped from every published run JSON.
	for _, slug := range []string{"copilot-55-percent", "moe", "gpt4-bar-exam"} {
		if _, hasPages := fields[slug]["pages"]; hasPages {
			t.Errorf("%s report.json still contains full page text (pages)", slug)
		}
	}
	if _, ok := fields["copilot-55-percent"]["timeline"]; !ok {
		t.Error("copilot-55-percent report.json missing timeline")
	}
	for _, r := range evalRuns {
		got := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(read("site/eval/runs/"+r.file)), &got); err != nil {
			t.Fatalf("%s: %v", r.file, err)
		}
		if _, hasPages := got["pages"]; hasPages {
			t.Errorf("site/eval/runs/%s still contains full page text (pages)", r.file)
		}
	}
}

// TestMissedFailureShowsPrimaryPaper pins that the Copilot sample is labeled as
// a known failure ("What the fact-check missed"), links the primary paper and
// the 20-run test, and carries no "real catch" wording.
func TestMissedFailureShowsPrimaryPaper(t *testing.T) {
	t.Chdir("../..")
	s, _, _, err := loadSample(examples[0])
	if err != nil {
		t.Fatal(err)
	}
	got := s.caughtSection(examples[0])
	for _, want := range []string{
		"What the fact-check missed",
		"https://demirermert.github.io/Papers/Demirer_AI_productivity.pdf",
		evalTestURL,
		"Blocked conclusion 1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in copilot section", want)
		}
	}
	for _, bad := range []string{"real catch", "5 real catches", "3 false alarms"} {
		if strings.Contains(strings.ToLower(got), bad) {
			t.Errorf("copilot section still contains %q", bad)
		}
	}
}

func TestRoundPct(t *testing.T) {
	for _, tc := range [][3]int{{16, 23, 70}, {17, 28, 61}, {17, 24, 71}, {0, 28, 0}, {0, 0, 0}} {
		if got := roundPct(tc[0], tc[1]); got != tc[2] {
			t.Errorf("roundPct(%d, %d) = %d, want %d", tc[0], tc[1], got, tc[2])
		}
	}
}

// TestEvalTestTotalsAndCases pins the computed counts across all 20 runs and
// 28 flagged items, the correction notice, and the SQLite and IARC walkthroughs.
func TestEvalTestTotalsAndCases(t *testing.T) {
	t.Chdir("../..")
	c := computeEvalCounts()
	want := evalCounts{runs: 20, total: 28, real: 0, minor: 7, unclear: 4, falseAlarms: 17}
	if c != want {
		t.Fatalf("eval counts = %+v, want %+v", c, want)
	}
	runs, err := loadEvalRuns()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := renderFlaggedTable(runs); err != nil {
		t.Fatal(err)
	}
	worse := renderWorseCases(runs)
	for _, s := range []string{
		"In at least four runs (B1-Q7, B2-Q1, B2-Q2 and B2-Q8)",
		"two clearest examples",
		"SQLite defaults",
		"b2-q08.json",
		"IARC processed meat risk",
		"b2-q01.json",
		"A secondary commentary",
		"Some parts of the question remain unresolved",
	} {
		if !strings.Contains(worse, s) {
			t.Errorf("worse cases missing %q", s)
		}
	}
}

// TestEvalItemsCoverEveryFlaggedItemInThe20Runs scans all 20 saved run JSONs
// for every non-supported claim (by governed claim status or raw checker
// verdict) and every blocked conclusion or recommendation, failing if any is
// missing from evalItems or if evalItems lists an item not in the JSONs.
func TestEvalItemsCoverEveryFlaggedItemInThe20Runs(t *testing.T) {
	t.Chdir("../..")
	runs, err := loadEvalRuns()
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, it := range evalItems {
		k := it.runID + " " + it.kind + " " + it.itemID
		if listed[k] {
			t.Errorf("duplicate evalItem %q", k)
		}
		listed[k] = true
	}
	found := flaggedKeysInRuns(runs)
	for k := range found {
		if !listed[k] {
			t.Errorf("missing from evalItems: %s", k)
		}
	}
	for k := range listed {
		if !found[k] {
			t.Errorf("evalItems lists %q, which is not flagged in the 20 JSONs", k)
		}
	}
}

func flaggedKeysInRuns(runs map[string]evalRunData) map[string]bool {
	found := map[string]bool{}
	for _, m := range evalRuns {
		r := runs[m.id]
		for _, cl := range r.sample.Analysis.Claims {
			v := r.verds[cl.ID]
			if cl.Status != "supported" || (v.Status != "" && v.Status != "supported") {
				found[m.id+" claim "+cl.ID] = true
			}
		}
		collectBlockedKeys(found, m.id, "conclusion", "k", r.sample.Analysis.Conclusions)
		collectBlockedKeys(found, m.id, "recommendation", "r", r.sample.Analysis.Recommendations)
	}
	return found
}

func collectBlockedKeys(out map[string]bool, runID, kind, prefix string, list []conclusion) {
	for i, c := range list {
		if c.Blocked != "" {
			out[fmt.Sprintf("%s %s %s%d", runID, kind, prefix, i+1)] = true
		}
	}
}

// TestRunDetailsComeFromTheRun pins what each sample page says of its run, and
// that a value the run lacks is said to be missing.
func TestRunDetailsComeFromTheRun(t *testing.T) {
	t.Chdir("../..")
	missing := map[string]int{"copilot-55-percent": 0, "moe": 1, "gpt4-bar-exam": 4}
	for _, e := range examples {
		s, _, _, err := loadSample(e)
		if err != nil {
			t.Fatal(err)
		}
		got := s.details(e)
		if n := strings.Count(got, "<td>"+notRecorded+"</td>"); n != missing[e.slug] {
			t.Errorf("%s: %d values not recorded, want %d: %s", e.slug, n, missing[e.slug], got)
		}
		if clean := s.clean() != ""; clean != (e.slug == "moe") {
			t.Errorf("%s: says nothing was rejected or blocked = %v", e.slug, clean)
		}
		if e.slug == "copilot-55-percent" {
			for _, want := range []string{
				"<td>2 min 51 s, ",
				"<td>0.87.0</td>",
				"<td>deepseek/deepseek-v4.1-flash-1214</td>",
				"<code>OPENAI_MODEL=deepseek/deepseek-v4.1-flash-1214 drsh --mode standard --clarify=off --silent -p",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("copilot-55-percent details miss %q: %s", want, got)
				}
			}
		}
		if e.slug != "moe" {
			continue
		}
		for _, want := range []string{
			"<td>4 min 33 s, ",
			// The question as saved, then as typed.
			"<td>How Do Mixture-of-Experts LLMs Cut Inference Cost?</td>",
			"<code>How do mixture-of-experts LLMs cut inference cost?</code> the question",
			"<code>compare with quantization too</code> as a change to the plan",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("moe details miss %q: %s", want, got)
			}
		}
	}
}

// TestCleanNeedsEveryClaimSupported pins that a page never says nothing was
// rejected when a claim did not pass.
func TestCleanNeedsEveryClaimSupported(t *testing.T) {
	var s sample
	if err := json.Unmarshal([]byte(`{"fact_check":{"verdicts":[{"id":"a","status":"supported"},{"id":"b","status":"contradicted"}]}}`), &s); err != nil {
		t.Fatal(err)
	}
	if got := s.clean(); got != "" {
		t.Errorf("clean() = %q", got)
	}
}

// TestReportArticleJSONLD pins that every sample report carries valid Article
// structured data with the project author and verified publication dates
// distinct from the run timestamp.
func TestReportArticleJSONLD(t *testing.T) {
	t.Chdir("../..")
	wantPublished := map[string]string{
		"copilot-55-percent": "2026-12-27T23:30:00-03:00",
		"moe":                "2026-12-22T01:52:29-03:00",
		"gpt4-bar-exam":      "2026-12-22T02:21:26-03:00",
	}
	wantModified := map[string]string{
		"copilot-55-percent": "2026-12-28",
		"moe":                "2026-12-27",
		"gpt4-bar-exam":      "2026-12-27",
	}
	for _, e := range examples {
		s, _, _, err := loadSample(e)
		if err != nil {
			t.Fatalf("%s: %v", e.slug, err)
		}
		raw := strings.TrimSuffix(strings.TrimPrefix(articleJSONLD(e), `<script type="application/ld+json">`), "</script>\n")
		var got struct {
			Context       string `json:"@context"`
			Type          string `json:"@type"`
			Headline      string `json:"headline"`
			URL           string `json:"url"`
			DatePublished string `json:"datePublished"`
			DateModified  string `json:"dateModified"`
			Author        struct {
				Type string `json:"@type"`
				Name string `json:"name"`
				URL  string `json:"url"`
			} `json:"author"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("%s: %v in %s", e.slug, err, raw)
		}
		if got.Context != "https://schema.org" || got.Type != "Article" || got.Headline != e.title || got.URL != origin+e.url() {
			t.Errorf("%s: unexpected metadata %+v", e.slug, got)
		}
		if got.Author.Type != "Person" || got.Author.Name != "Juan Huttemann" || got.Author.URL != "https://github.com/juanhuttemann" {
			t.Errorf("%s: unexpected author %+v", e.slug, got.Author)
		}
		if got.DatePublished != wantPublished[e.slug] {
			t.Errorf("%s: datePublished = %q, want %q", e.slug, got.DatePublished, wantPublished[e.slug])
		}
		if got.DatePublished == s.Timestamp.Format(time.RFC3339) {
			t.Errorf("%s: datePublished %q matches run timestamp", e.slug, got.DatePublished)
		}
		if got.DateModified != wantModified[e.slug] {
			t.Errorf("%s: dateModified = %q, want %q", e.slug, got.DateModified, wantModified[e.slug])
		}
	}
}

// TestReportArticleJSONLDIgnoresGitDepth pins that Article dates stay exact
// outside a full git history, such as in shallow CI checkouts.
func TestReportArticleJSONLDIgnoresGitDepth(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, e := range examples {
		raw := strings.TrimSuffix(strings.TrimPrefix(articleJSONLD(e), `<script type="application/ld+json">`), "</script>\n")
		var got struct {
			DatePublished string `json:"datePublished"`
			DateModified  string `json:"dateModified"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("%s: %v", e.slug, err)
		}
		if got.DatePublished != e.published || got.DateModified != e.modified {
			t.Errorf("%s outside git: published=%q modified=%q", e.slug, got.DatePublished, got.DateModified)
		}
	}
}

// TestPageHeadSocialTags pins custom Open Graph and Twitter image tags and
// the default fallback when no page-specific image is set.
func TestPageHeadSocialTags(t *testing.T) {
	def := pageHead("/docs/x/", "Title", "Desc", "", "")
	for _, want := range []string{
		`<meta property="og:image" content="https://drsh.app/og.png">`,
		`<meta name="twitter:image" content="https://drsh.app/og.png">`,
		`<meta property="og:image:width" content="1200">`,
		`<meta property="og:image:height" content="632">`,
	} {
		if !strings.Contains(def, want) {
			t.Errorf("default head missing %s", want)
		}
	}
	custom := pageHead("/docs/claude-code/", "Title", "Desc", "og-claude-code.png", "")
	for _, want := range []string{
		`<meta property="og:image" content="https://drsh.app/og-claude-code.png">`,
		`<meta name="twitter:image" content="https://drsh.app/og-claude-code.png">`,
	} {
		if !strings.Contains(custom, want) {
			t.Errorf("custom head missing %s", want)
		}
	}
}

func TestDefaultTrialRunsAreStrippedAndValid(t *testing.T) {
	t.Chdir("../..")
	runs, tot, err := loadDefaultTrialRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 10 || tot.complete != 10 || tot.incomplete != 0 {
		t.Fatalf("unexpected default trial totals: runs=%d complete=%d incomplete=%d", len(runs), tot.complete, tot.incomplete)
	}
	for _, m := range defaultTrialRuns {
		var raw map[string]any
		if err := json.Unmarshal([]byte(read("site/eval/default-trial/"+m.file)), &raw); err != nil {
			t.Fatalf("%s: %v", m.file, err)
		}
		if _, hasPages := raw["pages"]; hasPages {
			t.Errorf("%s still contains full scraped pages field", m.file)
		}
	}
	ld := strings.TrimSuffix(strings.TrimPrefix(defaultTrialJSONLD(), `<script type="application/ld+json">`), "</script>\n")
	var doc map[string]any
	if err := json.Unmarshal([]byte(ld), &doc); err != nil {
		t.Fatalf("invalid JSON-LD: %v", err)
	}
	if doc["url"] != origin+defaultTrialURL {
		t.Errorf("JSON-LD url = %v, want %s", doc["url"], origin+defaultTrialURL)
	}
}

func TestCrossModelEvalLoadsAndValidates(t *testing.T) {
	t.Chdir("../..")
	res, items, tot, err := loadCrossModelEval()
	if err != nil {
		t.Fatal(err)
	}
	if res.DrshVersion != "0.93.0" || len(res.Runs) != 20 || tot.complete != 18 || len(items) != 144 {
		t.Fatalf("unexpected cross-model eval summary: version=%s runs=%d complete=%d sample=%d",
			res.DrshVersion, len(res.Runs), tot.complete, len(items))
	}
	ld := strings.TrimSuffix(strings.TrimPrefix(crossModelJSONLD(), `<script type="application/ld+json">`), "</script>\n")
	var doc map[string]any
	if err := json.Unmarshal([]byte(ld), &doc); err != nil {
		t.Fatalf("invalid JSON-LD: %v", err)
	}
	if doc["url"] != origin+crossModelURL {
		t.Errorf("JSON-LD url = %v, want %s", doc["url"], origin+crossModelURL)
	}
}

func TestLLMsTxtLinksExistingMarkdownFiles(t *testing.T) {
	t.Chdir("../..")
	if err := build(); err != nil {
		t.Fatalf("build: %v", err)
	}
	raw := read("dist/site/llms.txt")
	linkRe := regexp.MustCompile(`\((https://drsh\.app/[^)]+)\)`)
	matches := linkRe.FindAllStringSubmatch(raw, -1)
	if len(matches) < len(guides)+len(examples)+2 {
		t.Fatalf("llms.txt has %d links, want at least %d", len(matches), len(guides)+len(examples)+2)
	}
	for _, m := range matches {
		u := m[1]
		if !strings.HasSuffix(u, ".md") {
			t.Errorf("llms.txt link %q does not point to a .md file", u)
		}
		rel := strings.TrimPrefix(u, origin+"/")
		if _, err := os.Stat("dist/site/" + rel); err != nil {
			t.Errorf("llms.txt target dist/site/%s missing: %v", rel, err)
		}
	}
	if _, err := os.Stat("dist/site/llms-full.txt"); err != nil {
		t.Errorf("dist/site/llms-full.txt missing: %v", err)
	}
}
