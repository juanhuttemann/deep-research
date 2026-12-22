// Command docs-index builds the public site and its search index in dist/site.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const base = "https://github.com/juanhuttemann/deep-research/blob/main/"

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
	if err := build(); err != nil {
		fail(err)
	}
}

func writeSearch(all []entry) error {
	js, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return write("docs-index.js", "window.DOCS="+string(js)+";\n")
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
		out = append(out, entry{name, strings.TrimSpace(title), path + "#" + slug(title), body})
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
