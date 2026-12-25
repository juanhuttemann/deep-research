package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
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
