package tools

import (
	"cmp"
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// PageLink is a page a fetched page links to, with the words around the link:
// what the follow-up round chooses a linked page by.
type PageLink struct {
	URL  string `json:"url"`
	Text string `json:"text,omitempty"`
	// Context is the list item, paragraph or cell the link is in, or the
	// heading it is under when that says no more than Text.
	Context string `json:"context,omitempty"`
}

// A page's links are bounded: they are stored with the page, and a
// reference index can link thousands.
const (
	maxPageLinks       = 100
	maxImageLinks      = 20
	maxLinkTextChars   = 120
	maxLinkContextChar = 160
)

// pageLinks are the links of the page read from at: the reader's own, or
// those its text spells out (a hosted scraper's Markdown, a PDF).
func pageLinks(at string, page *ScrapedContent) []PageLink {
	if len(page.Links) > 0 {
		return page.Links
	}
	return ExtractTextLinks(cmp.Or(strings.TrimSpace(page.FinalURL), at), page.Content)
}

func pageImageLinks(at string, page *ScrapedContent) []string {
	if len(page.ImageLinks) > 0 {
		return page.ImageLinks
	}
	return extractTextLinksSet(cmp.Or(strings.TrimSpace(page.FinalURL), at), page.Content).imageLinks
}

// linkSet collects a page's links, one per page linked to, in page order.
type linkSet struct {
	base       *url.URL
	self       string
	seen       map[string]bool
	seenImage  map[string]bool
	links      []PageLink
	imageLinks []string
}

func newLinkSet(base, page *url.URL) *linkSet {
	return &linkSet{
		base:      base,
		self:      CanonicalURL(page.String()),
		seen:      map[string]bool{},
		seenImage: map[string]bool{},
	}
}

// add keeps href when it names another page that could be read, and records
// Commons file-page URLs separately even when their extension is an image.
func (s *linkSet) add(href, text, context string) {
	u, err := s.base.Parse(strings.TrimSpace(href))
	if err != nil {
		return
	}
	u.Fragment, u.RawFragment = "", ""
	target := u.String()
	if !ReadableTarget(target) {
		return
	}
	key := CanonicalURL(target)
	if commonsFileLink(u) && len(s.imageLinks) < maxImageLinks && !s.seenImage[key] {
		s.seenImage[key] = true
		s.imageLinks = append(s.imageLinks, target)
	}
	if s.seen[key] && u.Scheme == "https" {
		s.preferHTTPS(key, target)
	}
	if len(s.links) >= maxPageLinks || key == s.self || s.seen[key] || notAPage(u) {
		return
	}
	s.seen[key] = true
	s.links = append(s.links, PageLink{URL: target, Text: clipLink(text, maxLinkTextChars),
		Context: clipLink(context, maxLinkContextChar)})
}

// preferHTTPS gives the link kept for key the https address the page also
// links it by: of the two, http is the one that may no longer answer.
func (s *linkSet) preferHTTPS(key, target string) {
	for i := range s.links {
		if l := &s.links[i]; strings.HasPrefix(l.URL, "http://") && CanonicalURL(l.URL) == key {
			l.URL = target
			return
		}
	}
}

func commonsFileLink(u *url.URL) bool {
	return strings.EqualFold(u.Hostname(), "commons.wikimedia.org") && strings.HasPrefix(u.Path, "/wiki/File:")
}

// ReadableTarget reports whether raw is a web address the readers may fetch.
func ReadableTarget(raw string) bool { return checkScrapeTarget(raw) == nil }

// assetExts are files that are no page of text. Source files are not among
// them: a code forge serves a script as a page.
var assetExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true, ".webp": true, ".ico": true, ".bmp": true,
	".mp3": true, ".mp4": true, ".mov": true, ".webm": true, ".wav": true, ".ogg": true,
	".zip": true, ".gz": true, ".tgz": true, ".tar": true, ".bz2": true, ".xz": true, ".7z": true, ".rar": true,
	".jar": true, ".exe": true, ".dmg": true, ".msi": true, ".deb": true, ".rpm": true, ".apk": true, ".iso": true,
	".whl": true, ".woff": true, ".woff2": true, ".ttf": true,
}

// badgeHosts serve status images' links, never evidence.
var badgeHosts = map[string]bool{"img.shields.io": true, "shields.io": true, "badge.fury.io": true, "badgen.net": true}

// sharePaths are the "share this page" addresses of social sites.
var sharePaths = []string{"twitter.com/intent/", "x.com/intent/", "facebook.com/sharer", "linkedin.com/share",
	"reddit.com/submit", "news.ycombinator.com/submitlink", "t.me/share", "api.whatsapp.com/send"}

// notAPage reports a link to an asset, a badge, a share button, or a wiki's
// editing and old-revision views, whose URLs repeat the page's own words.
func notAPage(u *url.URL) bool {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if assetExts[strings.ToLower(path.Ext(u.Path))] || badgeHosts[host] {
		return true
	}
	if q := u.Query(); q.Get("action") == "edit" || q.Has("oldid") {
		return true
	}
	at := host + u.Path
	for _, p := range sharePaths {
		if strings.HasPrefix(at, p) {
			return true
		}
	}
	return false
}

// clipLink is s on one line, cut to limit bytes on a rune boundary.
func clipLink(s string, limit int) string {
	return truncateUTF8Bare(strings.Join(strings.Fields(s), " "), limit)
}

// htmlLinks are the links of content, the part of the page at root that is
// read, resolved against the page's <base> or its address.
func htmlLinks(root, content *html.Node, at *url.URL) ([]PageLink, []string) {
	if at == nil {
		return nil, nil
	}
	base := at
	if n := firstElement(root, "base"); n != nil {
		if u, err := at.Parse(strings.TrimSpace(attr(n, "href"))); err == nil {
			base = u
		}
	}
	w := linkWalker{set: newLinkSet(base, at)}
	w.walk(content, "")
	return w.set.links, w.set.imageLinks
}

type linkWalker struct {
	set     *linkSet
	heading string
}

// walk visits n in document order; block is the text of the nearest list
// item, paragraph or cell around it.
func (w *linkWalker) walk(n *html.Node, block string) {
	if n.Type == html.ElementNode {
		switch n.Data {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			w.heading = nodeText(n)
		case "li", "p", "td", "dd":
			block = nodeText(n)
		case "a":
			w.add(n, block)
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c, block)
	}
}

func (w *linkWalker) add(a *html.Node, block string) {
	href := attr(a, "href")
	if href == "" {
		return
	}
	text := nodeText(a)
	w.set.add(href, text, linkContext(text, block, w.heading))
}

// linkContext is block, or heading when block adds nothing to text.
func linkContext(text, block, heading string) string {
	if strings.Join(strings.Fields(block), " ") == strings.Join(strings.Fields(text), " ") || strings.TrimSpace(block) == "" {
		return heading
	}
	return block
}

var (
	markdownImage = regexp.MustCompile(`!\[[^\]\n]*\]\([^)\n]*\)`)
	// A target may hold one level of parentheses, as encyclopedia URLs do.
	markdownLink = regexp.MustCompile(`\[([^\]\n]*)\]\(\s*<?((?:[^()\s<>]|\([^()\s]*\))+)>?(?:\s+"[^"\n]*")?\s*\)`)
	bareURL      = regexp.MustCompile("https?://[^\\s<>\"'`\\[\\]|]+")
)

// ExtractTextLinks are the links content spells out, Markdown links and bare
// URLs, relative ones resolved against baseURL.
func ExtractTextLinks(baseURL, content string) []PageLink {
	return extractTextLinksSet(baseURL, content).links
}

func extractTextLinksSet(baseURL, content string) *linkSet {
	at, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return &linkSet{}
	}
	set := newLinkSet(at, at)
	heading := ""
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(markdownImage.ReplaceAllString(line, ""))
		plain := markdownLink.ReplaceAllString(line, "$1")
		if strings.HasPrefix(line, "#") {
			heading = strings.TrimSpace(strings.TrimLeft(plain, "#"))
		}
		addLineLinks(set, line, plain, heading)
	}
	return set
}

func addLineLinks(set *linkSet, line, plain, heading string) {
	around := strings.TrimLeft(plain, "#-*+> ")
	for _, m := range markdownLink.FindAllStringSubmatch(line, -1) {
		set.add(m[2], m[1], linkContext(m[1], around, heading))
	}
	// Scanned with the Markdown links taken out, so a target is not taken
	// twice.
	for _, u := range bareURL.FindAllString(plain, -1) {
		u = trimURLEnd(u)
		set.add(u, "", linkContext(u, around, heading))
	}
}

// trimURLEnd drops the punctuation of the sentence a bare URL ends.
func trimURLEnd(u string) string {
	for {
		t := strings.TrimRight(u, ".,;:!?*_")
		if strings.HasSuffix(t, ")") && strings.Count(t, ")") > strings.Count(t, "(") {
			t = t[:len(t)-1]
		}
		if t == u {
			return u
		}
		u = t
	}
}
