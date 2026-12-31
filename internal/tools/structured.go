package tools

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// A page a script builds often carries its text beside the empty markup: the
// linked data it describes itself with to search engines (JSON-LD), and the
// data its framework renders from (Next.js's __NEXT_DATA__, Nuxt's
// __NUXT_DATA__ or window.__NUXT__). Without a browser that data is the
// page's only text, so a page that reads as empty is read from it instead
// of going to its snippet. It is read only then: a page with text of its own
// is read as it shows it.

// dataTextFields are the JSON-LD properties that hold a page's text, in the
// order they are written: its headline above the summary above the body.
var dataTextFields = []string{"headline", "alternativeHeadline", "description", "abstract", "articleBody", "reviewBody", "text"}

// dataHeadingFields are the dataTextFields that name a page rather than say
// something: a reading of a headline alone is a title, not a page.
var dataHeadingFields = map[string]bool{"headline": true, "alternativeHeadline": true}

// siteTypes are the JSON-LD types that describe the site, its owner or its
// furniture rather than the page: a publisher's blurb would read as the
// article's text.
var siteTypes = map[string]bool{
	"Organization": true, "Corporation": true, "NewsMediaOrganization": true,
	"EducationalOrganization": true, "GovernmentOrganization": true,
	"WebSite": true, "BreadcrumbList": true, "SiteNavigationElement": true,
	"SearchAction": true, "ImageObject": true, "Person": true, "Brand": true,
	"ContactPoint": true, "PostalAddress": true,
}

// dataPart is one text read from a page's data.
type dataPart struct {
	text    string
	heading bool
}

// dataReading is what a reading from a page's data collects, at most
// hostedContentLimit bytes of it.
type dataReading struct {
	parts []dataPart
	seen  map[string]bool
	size  int
}

func (r *dataReading) add(s string, heading bool) {
	s = dataString(s)
	if s == "" || r.seen[s] || r.size > hostedContentLimit {
		return
	}
	r.seen[s] = true
	r.size += len(s)
	r.parts = append(r.parts, dataPart{text: s, heading: heading})
}

// readPageData reads the page in body from its data, when the page shows no
// text: its title, then its linked data, then its framework's data. It is
// nil when the data holds no text either, or only a headline.
func readPageData(body string) *ScrapedContent {
	root, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil
	}
	page := &ScrapedContent{fromData: true, DOI: metaDOI(root), PageDates: pageDates(root, time.Now())}
	if n := firstElement(root, "title"); n != nil {
		page.Title = strings.Join(strings.Fields(nodeText(n)), " ")
	}
	// The title is written above the reading already, and the page's data
	// repeating it is no text of the page's.
	linked := &dataReading{seen: map[string]bool{page.Title: true}}
	framework := &dataReading{seen: linked.seen}
	eachScript(root, func(n *html.Node) {
		src := nodeText(n)
		switch {
		case strings.EqualFold(strings.TrimSpace(attr(n, "type")), "application/ld+json"):
			readLinkedData(src, linked)
		case attr(n, "id") == "__NEXT_DATA__":
			readNextData(src, framework)
		case attr(n, "id") == "__NUXT_DATA__":
			readNuxtData(src, framework)
		case strings.HasPrefix(strings.TrimSpace(src), "window.__NUXT__"):
			readNuxt2State(src, framework)
		}
	})
	parts := append(linked.parts, framework.parts...)
	if !slices.ContainsFunc(parts, func(p dataPart) bool { return !p.heading }) {
		return nil
	}
	var b strings.Builder
	if page.Title != "" {
		b.WriteString("# " + page.Title + "\n\n")
	}
	for _, p := range parts {
		if p.heading {
			b.WriteString("## ")
		}
		b.WriteString(p.text + "\n\n")
	}
	page.Content = cleanPageText(b.String())
	return page
}

func eachScript(n *html.Node, visit func(*html.Node)) {
	if n.Type == html.ElementNode && n.Data == "script" {
		visit(n)
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		eachScript(c, visit)
	}
}

// readLinkedData collects the text fields of the JSON-LD in src.
func readLinkedData(src string, r *dataReading) {
	var v any
	if json.Unmarshal([]byte(src), &v) == nil {
		linkedText(v, r)
	}
}

// linkedText walks one JSON-LD value: an object's text fields in
// dataTextFields' order, a question's name, then its other properties in
// key order, so a page reads the same every time.
func linkedText(v any, r *dataReading) {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			linkedText(e, r)
		}
	case map[string]any:
		types := linkedTypes(v["@type"])
		if slices.ContainsFunc(types, func(t string) bool { return siteTypes[t] }) {
			return
		}
		if name, ok := v["name"].(string); ok && slices.Contains(types, "Question") {
			r.add(name, false)
		}
		for _, key := range dataTextFields {
			if s, ok := v[key].(string); ok {
				r.add(s, dataHeadingFields[key])
			}
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if _, isString := v[k].(string); !isString {
				linkedText(v[k], r)
			}
		}
	}
}

func linkedTypes(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var types []string
		for _, e := range v {
			if s, ok := e.(string); ok {
				types = append(types, s)
			}
		}
		return types
	}
	return nil
}

// dataString is a string from a page's data as page text: HTML a CMS stored
// (an article body) read as the reader reads a page, plain text with its
// entities decoded, and nothing for code or styles.
func dataString(s string) string {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, "{}") || strings.Contains(s, "=>") {
		return ""
	}
	if !strings.Contains(s, "</") && !strings.Contains(s, "<br") {
		return cleanPageText(html.UnescapeString(s))
	}
	md, err := htmlFragmentText(s)
	if err != nil {
		return ""
	}
	return md
}

// htmlFragmentText reads an HTML fragment as the reader reads a page.
func htmlFragmentText(s string) (string, error) {
	root, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return "", err
	}
	body := firstElement(root, "body")
	if body == nil {
		return "", errors.New("no body")
	}
	prunePage(body)
	md, err := pageConverter.ConvertNode(body)
	if err != nil {
		return "", err
	}
	return cleanPageText(string(md)), nil
}
