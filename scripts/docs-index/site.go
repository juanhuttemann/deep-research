package main

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

const origin = "https://drsh.app"
const output = "dist/site"
const example = "/examples/moe/"

type guide struct{ source, url, title, description string }

var guides = []guide{
	{"README.md", "/docs/getting-started/", "Getting started", "Install drsh, choose a model and run your first question."},
	{"docs/usage.md", "/docs/usage/", "CLI usage", "Find commands, flags, report formats and examples."},
	{"docs/configuration.md", "/docs/configuration/", "Configuration", "Set defaults, model credentials, reasoning effort and budgets."},
	{"docs/services.md", "/docs/services/", "Search and scraping", "Configure SearXNG, Firecrawl and other tools for reading pages."},
	{"docs/architecture.md", "/docs/architecture/", "Architecture", "Follow a question from planning through fact-checking and reporting."},
	{"docs/evaluation.md", "/docs/evaluation/", "Evaluation", "Review evidence and reproduce research quality tests."},
	{"docs/surfaces.md", "/docs/surfaces/", "Terminal and web UI", "Compare the terminal and browser experiences."},
}

func read(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		fail(err)
	}
	return string(b)
}
func write(path, content string) error {
	dest := filepath.Join(output, path)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	return os.WriteFile(dest, []byte(content), 0644)
}

func git(args ...string) string {
	b, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func build() error {
	// Copy only public assets. A local site build must never pick up unrelated files.
	assets := []string{"apple-touch-icon.png", "demo.mp4", "favicon.ico", "favicon.svg", "fonts/Geist.woff2", "fonts/GeistMono.woff2", "fonts/OFL.txt", "og.png", "og.svg", "poster.jpg", "robots.txt", "web-audit.webp", "web-live.jpg", "web-plan.jpg", "examples/moe/report.pdf", "examples/moe/report.json", "examples/moe/report.md"}
	for _, file := range assets {
		if err := write(file, read("site/"+file)); err != nil {
			return err
		}
	}
	for _, file := range []string{"install.sh", "install.ps1"} {
		if err := write(file, read("scripts/"+file)); err != nil {
			return err
		}
	}
	home := read("site/index.html")
	version := strings.TrimPrefix(git("describe", "--tags", "--abbrev=0", "--match", "v[0-9]*"), "v")
	field := ""
	if version != "" {
		b, _ := json.Marshal(version)
		field = `"softwareVersion":` + string(b) + ","
	}
	home = strings.Replace(home, `"softwareVersion":"VERSION",`, field, 1)
	if err := write("index.html", home); err != nil {
		return err
	}
	if err := buildGuides(home); err != nil {
		return err
	}
	if err := buildReport(home); err != nil {
		return err
	}
	return metadata()
}

func metadata() error {
	var sitemap, llms strings.Builder
	sitemap.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
`)
	add := func(url, source string) {
		date := git("log", "-1", "--format=%cs", "--", source, "scripts/docs-index")
		fmt.Fprintf(&sitemap, "<url><loc>%s%s</loc>", origin, url)
		if date != "" {
			fmt.Fprintf(&sitemap, "<lastmod>%s</lastmod>", date)
		}
		sitemap.WriteString("</url>\n")
	}
	add("/", "site/index.html")
	add("/docs/", "scripts/docs-index")
	llms.WriteString("# drsh\n\n> Free, open-source deep research CLI with cited reports and a browser interface.\n\n## Documentation\n\n")
	for _, d := range guides {
		add(d.url, d.source)
		fmt.Fprintf(&llms, "- [%s](%s%s): %s\n", d.title, origin, d.url, d.description)
	}
	add(example, "site/examples/moe")
	fmt.Fprintf(&llms, "\n## Examples\n\n- [MoE and quantization](%s%s): A research report with claim verdicts.\n", origin, example)
	if err := write("llms.txt", llms.String()); err != nil {
		return err
	}
	return write("sitemap.xml", sitemap.String()+"</urlset>\n")
}

// Share the landing page's styles, navigation and search without its install JS.
func between(s, start, end string) string {
	_, tail, ok := strings.Cut(s, start)
	body, _, found := strings.Cut(tail, end)
	if !ok || !found {
		fail(fmt.Errorf("missing page markers %q and %q", start, end))
	}
	return start + body
}

func page(home, url, title, desc, body string) error {
	var nav strings.Builder
	item := func(path, label string) {
		current := ""
		if path == url {
			current = `aria-current="page"`
		}
		fmt.Fprintf(&nav, `<a href="%s" %s>%s</a>`, path, current, label)
	}
	item("/docs/", "Documentation")
	for _, d := range guides {
		item(d.url, d.title)
	}
	item(example, "Sample report")
	head := between(home, "<!doctype html>", "<title>") + fmt.Sprintf(`<title>%[1]s · drsh</title>
<meta name="description" content="%[2]s">
<link rel="canonical" href="%[3]s">
<meta property="og:title" content="%[1]s · drsh">
<meta property="og:description" content="%[2]s">
<meta property="og:image" content="https://drsh.app/og.png">
<link rel="icon" href="/favicon.svg">
`, html.EscapeString(title), html.EscapeString(desc), origin+url)
	head += strings.ReplaceAll(between(home, "<style>", "<main"), "url(fonts", "url(/fonts")
	tail := between(home, "<footer>", "<script>") + between(home, `<script src="docs-index`, "</html>") + "</html>\n"
	tail = strings.Replace(tail, `src="docs-index`, `src="/docs-index`, 1)
	return write(url+"index.html", head+`<main class="wrap guide"><aside>`+nav.String()+"</aside><article>"+body+"</article></main>"+tail)
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

func render(md string) string {
	var b strings.Builder
	if err := markdown.Convert([]byte(md), &b); err != nil {
		fail(err)
	}
	return b.String()
}

var headings = regexp.MustCompile(`<h([234])>(.*?)</h[234]>`)
var relative = regexp.MustCompile(`href="([^"]+)"`)

func localLink(attr string) string {
	href := strings.TrimSuffix(strings.TrimPrefix(attr, `href="`), `"`)
	if strings.Contains(href, ":") || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "/") {
		return attr
	}
	file, fragment, has := strings.Cut(strings.TrimPrefix(href, "../"), "#")
	for _, d := range guides {
		if file == d.source || "docs/"+file == d.source {
			dest := d.url
			if has {
				dest += "#" + fragment
			}
			return `href="` + dest + `"`
		}
	}
	return `href="` + base + strings.TrimPrefix(href, "../") + `"`
}

func guideHTML(title, md string) string {
	body := render(md)
	body = regexp.MustCompile(`<h1>.*?</h1>`).ReplaceAllString(body, "")
	body = relative.ReplaceAllStringFunc(body, localLink)
	var toc []string
	body = headings.ReplaceAllStringFunc(body, func(h string) string {
		parts := headings.FindStringSubmatch(h)
		label := parts[2]
		id := slug(html.UnescapeString(tag.ReplaceAllString(label, "")))
		if parts[1] == "2" {
			toc = append(toc, `<a href="#`+id+`">`+label+"</a>")
		}
		return strings.Replace(h, ">", ` id="`+id+`">`, 1)
	})
	return `<div class="tag">DRSH / DOCS</div><h1>` + title + `</h1><details><summary>On this page</summary>` + strings.Join(toc, "<br>") + "</details>" + body
}

func buildGuides(home string) error {
	var all []entry
	var cards strings.Builder
	for _, d := range guides {
		md := read(d.source)
		if d.source == "README.md" {
			_, intro, ok := strings.Cut(md, "## Quick install")
			if !ok {
				return fmt.Errorf("missing README Quick install section")
			}
			md = "## Quick install" + image.ReplaceAllString(intro, "")
		}
		all = append(all, sections(md, d.url, d.title)...)
		if err := page(home, d.url, d.title, d.description, guideHTML(d.title, md)); err != nil {
			return err
		}
		fmt.Fprintf(&cards, `<a class="entry" href="%s">%s →<span>%s</span></a>`, d.url, d.title, d.description)
	}
	if err := writeSearch(all); err != nil {
		return err
	}
	return page(home, "/docs/", "Documentation", "Learn to install, configure and run the drsh deep research CLI.", `<div class="tag">DRSH / DOCS</div><h1>Documentation</h1><p>New to drsh? Start with a question in your terminal or run <code>drsh serve</code> to work in a browser.</p>`+cards.String())
}
