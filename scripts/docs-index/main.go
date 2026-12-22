// Command docs-index writes site/docs-index.js, the landing page's docs
// search: one entry per section (## to ####) of the README and the user docs,
// with its heading, its text as plain words and a link to it on GitHub. It is
// a script the page loads, not JSON it fetches, so the search also works when
// the page is opened from disk. The Pages workflow runs it on every deploy,
// so the index cannot drift from the docs; `make site` runs it locally.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const base = "https://github.com/juanhuttemann/deep-research/blob/main/"

// docs are the user's docs; architecture, evaluation and surfaces are for
// contributors and stay out of the search.
var docs = []struct{ path, name string }{
	{"README.md", "README"},
	{"docs/usage.md", "Usage"},
	{"docs/configuration.md", "Configuration"},
	{"docs/services.md", "Services"},
}

type entry struct {
	Doc   string `json:"d"`
	Title string `json:"t"`
	URL   string `json:"u"`
	Text  string `json:"x"`
}

var (
	heading  = regexp.MustCompile(`(?m)^#{2,4} (.+)$`)
	fence    = regexp.MustCompile("(?s)```[^\n]*\n(.*?)```")
	image    = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	link     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	tag      = regexp.MustCompile(`<[^>]+>`)
	markup   = regexp.MustCompile("[*`>|#]")
	notSlug  = regexp.MustCompile(`[^\p{L}\p{N}_\- ]`)
	fenceAny = regexp.MustCompile("(?s)```.*?```")
)

func main() {
	var all []entry
	for _, d := range docs {
		b, err := os.ReadFile(d.path)
		if err != nil {
			fail(err)
		}
		all = append(all, sections(string(b), d.path, d.name)...)
	}
	js, err := json.Marshal(all)
	if err == nil {
		err = os.WriteFile("site/docs-index.js", []byte("window.DOCS="+string(js)+";\n"), 0o644)
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	_, _ = fmt.Fprintln(os.Stderr, "docs-index:", err)
	os.Exit(1)
}

// sections splits a doc at its headings, skipping the # lines inside code
// blocks (shell comments) and sections with no text.
func sections(md, path, name string) []entry {
	hidden := fenceAny.ReplaceAllStringFunc(md, func(s string) string { return strings.ReplaceAll(s, "#", "\x00") })
	var out []entry
	locs := heading.FindAllStringSubmatchIndex(hidden, -1)
	for i, l := range locs {
		end := len(hidden)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		title := strings.ReplaceAll(hidden[l[2]:l[3]], "`", "")
		body := plain(strings.ReplaceAll(hidden[l[1]:end], "\x00", "#"))
		if body == "" {
			continue
		}
		if r := []rune(body); len(r) > 1200 {
			body = string(r[:1200])
		}
		out = append(out, entry{name, strings.TrimSpace(title), base + path + "#" + slug(title), body})
	}
	return out
}

// plain keeps a section's words: code blocks' contents stay (flags and
// commands are what people search for), markup goes.
func plain(md string) string {
	md = fence.ReplaceAllString(md, " $1 ")
	md = image.ReplaceAllString(md, " ")
	md = link.ReplaceAllString(md, "$1")
	md = tag.ReplaceAllString(md, " ")
	md = markup.ReplaceAllString(md, "")
	return strings.Join(strings.Fields(md), " ")
}

// slug is GitHub's heading anchor: lowercase, punctuation but - and _ dropped,
// spaces to hyphens.
func slug(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	return strings.ReplaceAll(notSlug.ReplaceAllString(h, ""), " ", "-")
}
