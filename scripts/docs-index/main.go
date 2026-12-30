// Command docs-index builds the public site and its search index in dist/site.
package main

import (
	"encoding/json"
	"fmt"
	"html"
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
	section = regexp.MustCompile(`<h[234] id="([^"]*)">(.*?)</h[234]>`)
	image   = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	tag     = regexp.MustCompile(`<[^>]+>`)
	notSlug = regexp.MustCompile(`[^\p{L}\p{N}_\- ]`)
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

// sections splits a guide's numbered page (see numbered) at its headings, so
// that a result's address is the id its heading has there. Sections with no
// text are left out.
func sections(body, path, name string) []entry {
	var out []entry
	locs := section.FindAllStringSubmatchIndex(body, -1)
	for i, l := range locs {
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		text := plain(body[l[1]:end])
		if text == "" {
			continue
		}
		out = append(out, entry{name, plain(body[l[4]:l[5]]), path + "#" + body[l[2]:l[3]], text})
	}
	return out
}

// plain keeps the words of rendered HTML: code blocks' contents stay (flags
// and commands are what people search for), markup goes. A < of the text
// ("<$0.01", a heredoc) is escaped there; in the Markdown it would pass for a
// tag and hide all up to the next >.
func plain(body string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString(body, ""))), " ")
}

// slug is GitHub's heading anchor: lowercase, punctuation but - and _ dropped,
// spaces to hyphens.
func slug(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	return strings.ReplaceAll(notSlug.ReplaceAllString(h, ""), " ", "-")
}
