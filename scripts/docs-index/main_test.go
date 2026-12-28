package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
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
	got := sections(md, "/docs/x/", "X")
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
	got := sections(md, "/docs/x/", "X")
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
	rows := sections(md, "/docs/usage/", "CLI usage")
	if len(rows) != 1 || rows[0].URL != "/docs/usage/#a-flag--setup" {
		t.Fatalf("search rows: %+v", rows)
	}
	got := guideHTML("Usage", md)
	for _, want := range []string{`id="a-flag--setup"`, `href="#a-flag--setup"`, `href="/docs/services/#search"`, `href="` + base + `LICENSE"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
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
	// The real-catch sample keeps the original run JSON intact, including pages and timeline.
	for _, keep := range []string{"pages", "timeline"} {
		if _, ok := fields["copilot-55-percent"][keep]; !ok {
			t.Errorf("copilot-55-percent report.json missing %q", keep)
		}
	}
}

// TestCaughtClaimShowsRequiredOrder pins that a claim-level catch renders in
// the exact order: claim, verdict, source passage, why wrong, final answer.
func TestCaughtClaimShowsRequiredOrder(t *testing.T) {
	t.Chdir("../..")
	s, _, _, err := loadSample(examples[0])
	if err != nil {
		t.Fatal(err)
	}
	got := s.caughtSection(examples[0])
	markers := []string{
		"10 public test runs",
		"5 real catches and 3 false alarms",
		"<strong>Claim:</strong>",
		"<strong>Verdict:</strong> <code>disputed</code>",
		"<strong>Exact source passage:</strong>",
		"we recruited 243 developers",
		"<strong>Why the claim was wrong:</strong>",
		"<strong>What the final answer said instead:</strong>",
		"Blocked conclusion 1",
	}
	pos := -1
	for _, m := range markers {
		idx := strings.Index(got, m)
		if idx <= pos {
			t.Errorf("marker %q missing or out of order (at %d after %d)", m, idx, pos)
		}
		pos = idx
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
		"copilot-55-percent": "2026-12-27",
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
