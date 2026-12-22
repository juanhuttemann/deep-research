package main

import (
	"encoding/json"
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
	if want := "Run it: not a heading drsh setup --engine searxng"; got[0].Text != want {
		t.Errorf("text = %q, want %q", got[0].Text, want)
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
	if got := s.caught(); got != "" {
		t.Fatalf("nothing blocked, got %q", got)
	}
	err := json.Unmarshal([]byte(`{"analysis":{"conclusions":[{"statement":"kept"},{"statement":"too <far>","blocked":"does not follow","claims":["a"]},{"statement":"narrower","revises":"k2"}]},"fact_check":{"verdicts":[{"id":"a","evidence":[{"source":"https://example.org","quote":"the passage"}]}]}}`), &s)
	if err != nil {
		t.Fatal(err)
	}
	got := s.caught()
	for _, want := range []string{"too &lt;far&gt;", "the passage", "does not follow", "Rewritten as:</strong> narrower"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}
