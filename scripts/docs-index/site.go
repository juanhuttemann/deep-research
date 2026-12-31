package main

import (
	"cmp"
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

// description is the one the README and the plugin manifest give too.
const description = "Free, open-source deep research CLI that checks claims against the pages it read and saves a cited report."

// guide is one docs page. title is its navigation label, and its H1 when h1
// is empty; headTitle and description are what search results and link
// previews show. ogImage is the path under site/ for Open Graph and Twitter
// cards, defaulting to og.png when empty.
type guide struct{ source, url, title, h1, headTitle, description, ogImage string }

func (d guide) heading() string { return cmp.Or(d.h1, d.title) }
func (d guide) mdURL() string   { return strings.TrimSuffix(d.url, "/") + ".md" }

var guides = []guide{
	{"README.md", "/docs/getting-started/", "Getting started", "Install the drsh deep research CLI", "Install drsh: deep research CLI setup", "Install drsh on Linux, macOS or Windows, choose a free or paid model and run your first cited, fact-checked research question.", ""},
	{"docs/claude-code.md", "/docs/claude-code/", "Claude Code", "Deep research in Claude Code with drsh", "Use drsh with Claude Code: plugin and skill setup", "Install the drsh plugin so Claude Code can run web research and answer with a fact-checked, cited report.", ""},
	{"docs/pi.md", "/docs/pi/", "Pi", "Deep research in Pi with drsh", "Deep research in Pi: fact-checked web research with drsh", "Install @juanhuttemann/pi-deep-research in Pi to run fact-checked web research on Pi's own model and save cited Markdown, PDF and JSON reports.", ""},
	{"docs/local-models.md", "/docs/local-models/", "Local models", "Run deep research with local models", "Run drsh with local models: llama.cpp, vLLM, Ollama", "Point the drsh research CLI at llama.cpp, vLLM, LM Studio or Ollama, with context, timeout and troubleshooting advice.", ""},
	{"docs/ollama.md", "/docs/ollama/", "Ollama", "Run deep research locally with Ollama", "Run deep research locally with Ollama and drsh", "Set up Ollama with drsh step by step: pull a model, raise the context window, choose a search and run a first question.", ""},
	{"docs/usage.md", "/docs/usage/", "CLI usage", "", "drsh commands and flags: CLI reference", "Every drsh command and flag, with report formats, JSONL events, the web UI, the knowledge base and keyboard shortcuts.", ""},
	{"docs/configuration.md", "/docs/configuration/", "Configuration", "", "Configure drsh: config.yaml and environment variables", "Set drsh's model, API keys, reasoning effort, concurrency, spending caps and other defaults.", ""},
	{"docs/services.md", "/docs/services/", "Search and scraping", "", "Set up SearXNG and Firecrawl for drsh", "Self-host SearXNG, degoog, OpenSERP and Firecrawl for drsh with Docker, or use Exa, Tavily or Brave, and read PDFs and JavaScript pages.", ""},
	{"docs/architecture.md", "/docs/architecture/", "Architecture", "", "How drsh works: research and fact-check pipeline", "How drsh plans a question, searches in parallel, analyzes pages, fact-checks claims and writes the report.", ""},
	{"docs/fact-checking.md", "/docs/fact-checking/", "Fact-checking", "How drsh fact-checks AI research", "How drsh fact-checks AI research", "How drsh checks claims against fetched pages, what each verdict means, how to inspect the audit and where the check has limits.", ""},
	{"docs/evaluation.md", "/docs/evaluation/", "Evaluation", "", "Test drsh research quality and fact-checking", "Review a drsh run's evidence, label checker mistakes and replay research quality tests reproducibly.", ""},
	{"docs/surfaces.md", "/docs/surfaces/", "Terminal and web UI", "", "drsh terminal UI and web UI compared", "What the drsh terminal UI and browser interface each show of a research run, and where they differ on purpose.", ""},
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

// releaseVersion is the latest published release, which the Pages workflow
// passes in DRSH_VERSION: a pushed tag is not a release until its draft is
// published. A local build falls back to the latest tag.
func releaseVersion() string {
	v := os.Getenv("DRSH_VERSION")
	if v == "" {
		v = git("describe", "--tags", "--abbrev=0", "--match", "v[0-9]*")
	}
	return strings.TrimPrefix(v, "v")
}

func copyAssets() error {
	// Copy only public assets. A local site build must never pick up unrelated files.
	assets := []string{"apple-touch-icon.png", "demo.mp4", "eval/checker-replay-2026-12-27.json", "favicon.ico", "favicon.svg", "fonts/Geist.woff2", "fonts/GeistMono.woff2", "fonts/OFL.txt", "og.png", "og.svg", "poster.jpg", "robots.txt", "web-audit.webp", "web-live.webp", "web-plan.webp"}
	for _, e := range examples {
		for _, ext := range []string{"pdf", "json", "md"} {
			assets = append(assets, "examples/"+e.slug+"/report."+ext)
		}
	}
	for _, r := range evalRuns {
		assets = append(assets, "eval/runs/"+r.file)
	}
	for _, r := range defaultTrialRuns {
		assets = append(assets, "eval/default-trial/"+r.file)
	}
	for _, f := range []string{"drsh-config.yaml", "labelled.json", "prompt-claim.md", "prompt-statement.md", "questions.json", "results.json", "sample.json"} {
		assets = append(assets, "eval/fact-check-results/"+f)
	}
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
	return nil
}

func build() error {
	if err := copyAssets(); err != nil {
		return err
	}
	home := read("site/index.html")
	version := releaseVersion()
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
	for _, e := range examples {
		if err := buildReport(home, e); err != nil {
			return err
		}
	}
	if err := buildEvalTest(home); err != nil {
		return err
	}
	if err := buildDefaultTrial(home); err != nil {
		return err
	}
	if err := buildCrossModelEval(home); err != nil {
		return err
	}
	if err := buildNotFound(home); err != nil {
		return err
	}
	return metadata()
}

// lastmod is the day the newest of a page's own sources was last committed. A
// commit to this generator is not one: it would date every page at once, and a
// search engine stops trusting dates that move with no change to the page.
func lastmod(sources ...string) string {
	return git(append([]string{"log", "-1", "--format=%cs", "--"}, sources...)...)
}

func metadata() error {
	var sitemap, llms strings.Builder
	sitemap.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
`)
	add := func(url string, sources ...string) {
		date := lastmod(sources...)
		fmt.Fprintf(&sitemap, "<url><loc>%s%s</loc>", origin, url)
		if date != "" {
			fmt.Fprintf(&sitemap, "<lastmod>%s</lastmod>", date)
		}
		sitemap.WriteString("</url>\n")
	}
	add("/", "site/index.html")
	var docs []string
	for _, d := range guides {
		docs = append(docs, d.source)
	}
	add("/docs/", docs...)
	llms.WriteString("# drsh\n\n> " + description + "\n\nFull documentation in one file: " + origin + "/llms-full.txt\n\n## Documentation\n\n")
	var full strings.Builder
	full.WriteString("# drsh\n\n> " + description + "\n\n")
	for _, d := range guides {
		add(d.url, d.source)
		fmt.Fprintf(&llms, "- [%s](%s%s): %s\n", d.title, origin, d.mdURL(), d.description)
		full.WriteString("\n---\n\n")
		full.WriteString(strings.TrimSpace(read(d.source)))
		full.WriteString("\n")
	}
	llms.WriteString("\n## Examples\n\n")
	add(evalTestURL, "site/eval/runs")
	fmt.Fprintf(&llms, "- [%s](%s%s): %s\n", evalTestTitle, origin, evalTestMDURL, evalTestDesc)
	add(defaultTrialURL, "site/eval/default-trial")
	fmt.Fprintf(&llms, "- [%s](%s%s): %s\n", defaultTrialTitle, origin, defaultTrialMDURL, defaultTrialDesc)
	add(crossModelURL, "site/eval/fact-check-results")
	fmt.Fprintf(&llms, "- [%s](%s%s): %s\n", crossModelTitle, origin, crossModelMDURL, crossModelDesc)
	for _, e := range examples {
		add(e.url(), e.source())
		fmt.Fprintf(&llms, "- [%s](%s%s): %s\n", e.title, origin, e.mdURL(), e.summary)
	}
	if err := write("llms.txt", llms.String()); err != nil {
		return err
	}
	if err := write("llms-full.txt", full.String()); err != nil {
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

// breadcrumbs is a docs page's place in the site, as the structured data
// search engines read. A page outside the docs has none.
func breadcrumbs(url string) string {
	if !strings.HasPrefix(url, "/docs/") {
		return ""
	}
	type crumb struct {
		Type     string `json:"@type"`
		Position int    `json:"position"`
		Name     string `json:"name"`
		Item     string `json:"item"`
	}
	trail := []crumb{{"ListItem", 1, "drsh", origin + "/"}, {"ListItem", 2, "Documentation", origin + "/docs/"}}
	for _, d := range guides {
		if d.url == url {
			trail = append(trail, crumb{"ListItem", 3, d.title, origin + url})
		}
	}
	b, err := json.Marshal(map[string]any{"@context": "https://schema.org", "@type": "BreadcrumbList", "itemListElement": trail})
	if err != nil {
		fail(err)
	}
	return `<script type="application/ld+json">` + string(b) + "</script>\n"
}

func page(home, url, title, desc, body string) error {
	return pageWith(home, url, title, desc, "", "", body)
}

func pageWith(home, url, title, desc, ogImage, extraHead, body string) error {
	return write(url+"index.html", document(home, url, pageHead(url, title, desc, ogImage, extraHead), body))
}

func pageHead(url, title, desc, ogImage, extraHead string) string {
	img := origin + "/" + strings.TrimPrefix(cmp.Or(ogImage, "og.png"), "/")
	head := fmt.Sprintf(`<title>%[1]s</title>
<meta name="description" content="%[2]s">
<link rel="canonical" href="%[3]s">
<meta property="og:type" content="article">
<meta property="og:url" content="%[3]s">
<meta property="og:title" content="%[1]s">
<meta property="og:description" content="%[2]s">
<meta property="og:image" content="%[4]s">
<meta property="og:image:width" content="1200">
<meta property="og:image:height" content="632">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:title" content="%[1]s">
<meta name="twitter:description" content="%[2]s">
<meta name="twitter:image" content="%[4]s">
`, html.EscapeString(title), html.EscapeString(desc), origin+url, html.EscapeString(img))
	return head + breadcrumbs(url) + extraHead
}

// buildNotFound writes the page GitHub Pages serves for any missing address,
// at whatever depth it was asked for: every link and asset on it starts at the
// root. It has no address of its own, so no canonical, and is not indexed.
func buildNotFound(home string) error {
	return write("404.html", document(home, "", `<title>Page not found | drsh</title>
<meta name="robots" content="noindex">
`, `<div class="tag">404</div><h1>Page not found</h1><p>There is no page at this address. It may have moved, or the link may be mistyped.</p>
<a class="entry" href="/">Home →<span>What drsh does, with a recorded run.</span></a>
<a class="entry" href="/docs/getting-started/">Install drsh →<span>Install it on Linux, macOS or Windows and ask a first question.</span></a>
<a class="entry" href="/docs/">Documentation →<span>All the guides. Press / to search them.</span></a>`))
}

// document is a whole page around body, with url's link marked current in the
// sidebar. head is what differs between pages' heads.
func document(home, url, head, body string) string {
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
	item(evalTestURL, evalTestNavLabel)
	item(defaultTrialURL, defaultTrialNavLabel)
	item(crossModelURL, crossModelNavLabel)
	for _, e := range examples {
		item(e.url(), e.navLabel)
	}
	head = between(home, "<!doctype html>", "<title>") + head + `<link rel="icon" href="/favicon.svg">
`
	head += strings.ReplaceAll(between(home, "<style>", "<main"), "url(fonts", "url(/fonts")
	tail := between(home, "<footer>", "<script>") + between(home, `<script src="docs-index`, "</html>") + "</html>\n"
	tail = strings.Replace(tail, `src="docs-index`, `src="/docs-index`, 1)
	return head + `<main class="wrap guide"><aside>` + nav.String() + "</aside><article>" + body + "</article></main>" + tail
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

func render(md string) string {
	var b strings.Builder
	if err := markdown.Convert([]byte(md), &b); err != nil {
		fail(err)
	}
	return b.String()
}

var headings = regexp.MustCompile(`<h[1-6]>(.*?)</h[1-6]>`)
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

// numbered renders a guide with an id on every heading: GitHub's anchor, where
// a repeat of an earlier one gets -1, -2 and so on, so that a link to it works
// on both. The page and the search index are both made from this. before is
// what the guide leaves out of its source's start; its headings count too, as
// they do on GitHub.
func numbered(before, md string) string {
	next := map[string]int{}
	number := func(h string) string {
		anchor := slug(plain(h))
		id := anchor
		// A numbered anchor can be a heading's own words ("Step 1").
		for _, taken := next[id]; taken; _, taken = next[id] {
			next[anchor]++
			id = fmt.Sprintf("%s-%d", anchor, next[anchor])
		}
		next[id] = 0
		return strings.Replace(h, ">", ` id="`+id+`">`, 1)
	}
	headings.ReplaceAllStringFunc(render(before), number)
	return headings.ReplaceAllStringFunc(render(md), number)
}

var pageTitle = regexp.MustCompile(`<h1 id="[^"]*">.*?</h1>`)

// guideHTML is a guide's article, from its numbered page.
func guideHTML(title, body string) string {
	body = pageTitle.ReplaceAllString(body, "")
	body = relative.ReplaceAllStringFunc(body, localLink)
	var toc []string
	for _, m := range section.FindAllStringSubmatch(body, -1) {
		if strings.HasPrefix(m[0], "<h2") {
			toc = append(toc, `<a href="#`+m[1]+`">`+m[2]+"</a>")
		}
	}
	return `<div class="tag">DRSH / DOCS</div><h1>` + title + `</h1><details><summary>On this page</summary>` + strings.Join(toc, "<br>") + "</details>" + body
}

func buildGuides(home string) error {
	var all []entry
	var cards strings.Builder
	for _, d := range guides {
		rawMD := read(d.source)
		if err := write(strings.TrimPrefix(d.mdURL(), "/"), rawMD); err != nil {
			return err
		}
		before, md := "", rawMD
		if d.source == "README.md" {
			top, intro, ok := strings.Cut(md, "## Quick install")
			if !ok {
				return fmt.Errorf("missing README Quick install section")
			}
			before, md = top, "## Quick install"+image.ReplaceAllString(intro, "")
		}
		body := numbered(before, md)
		all = append(all, sections(body, d.url, d.title)...)
		if err := pageWith(home, d.url, d.headTitle, d.description, d.ogImage, "", guideHTML(d.heading(), body)); err != nil {
			return err
		}
		fmt.Fprintf(&cards, `<a class="entry" href="%s">%s →<span>%s</span></a>`, d.url, d.title, d.description)
	}
	if err := writeSearch(all); err != nil {
		return err
	}
	return page(home, "/docs/", "drsh docs: install, configure and run the CLI", "Guides for installing, configuring and running the drsh deep research CLI, from Claude Code to local models.", `<div class="tag">DRSH / DOCS</div><h1>Documentation</h1><p>New to drsh? Start with a question in your terminal or run <code>drsh serve</code> to work in a browser.</p>`+cards.String())
}
