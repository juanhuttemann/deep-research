package main

import "testing"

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
	got := sections(md, "docs/x.md", "X")
	if len(got) != 2 {
		t.Fatalf("got %d sections, want 2 (the empty one dropped): %+v", len(got), got)
	}
	if got[0].Title != "Setup" || got[0].URL != base+"docs/x.md#setup" {
		t.Errorf("first section = %+v", got[0])
	}
	if want := "Run it: not a heading drsh setup --engine searxng"; got[0].Text != want {
		t.Errorf("text = %q, want %q", got[0].Text, want)
	}
}
