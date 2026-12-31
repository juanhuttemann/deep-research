package tools

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// PageDates are when a page says it was published and last modified, each
// YYYY-MM-DD, or as much of it as the page gives. "" is a date the page does
// not give, or one that cannot be right.
type PageDates struct {
	Published string `json:"published,omitempty"`
	Modified  string `json:"modified,omitempty"`
}

// or is d with what e has and d does not.
func (d PageDates) or(e PageDates) PageDates {
	return PageDates{cmp.Or(d.Published, e.Published), cmp.Or(d.Modified, e.Modified)}
}

// WithPaper is d for a page of paper p: the indexes know a paper's date better
// than the page of one copy of it does.
func (d PageDates) WithPaper(p *Paper) PageDates {
	if p != nil && p.Published != "" {
		d.Published = p.Published
	}
	return d
}

// pageDates reads a page's dates from what it declares about itself, never
// from its prose, where a date is as often an event's: its JSON-LD, then its
// meta tags, then its <time> elements. It reads the tree before it is pruned:
// bylines sit in headers, and scripts hold the JSON-LD.
func pageDates(root *html.Node, now time.Time) PageDates {
	d := linkedDates(root, now).or(metaDates(root, now)).or(timeDates(root, now))
	if d.Published != "" && d.Modified != "" {
		// A page is not modified before it is published: one of the two is
		// a template's.
		if _, to := dateSpan(d.Modified); to.Before(first(dateSpan(d.Published))) {
			d.Modified = ""
		}
	}
	return d
}

func first(a, _ time.Time) time.Time { return a }

// linkedDates are the dates of the page's own JSON-LD object: its article,
// or without one its page. Only the top level and @graph are read, since what
// is nested is about something else (a comment, a related article), and
// objects of one kind that disagree are a list of articles, none the page's.
func linkedDates(root *html.Node, now time.Time) PageDates {
	var articles, pages []PageDates
	var visit func(v any)
	visit = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, e := range v {
				visit(e)
			}
		case map[string]any:
			visit(v["@graph"])
			d := PageDates{datedField(v, "datePublished", now), datedField(v, "dateModified", now)}
			types := linkedTypes(v["@type"])
			switch {
			case d == PageDates{}:
			case slices.ContainsFunc(types, isArticleType):
				articles = append(articles, d)
			case slices.ContainsFunc(types, func(t string) bool { return strings.HasSuffix(t, "Page") }):
				pages = append(pages, d)
			}
		}
	}
	eachScript(root, func(n *html.Node) {
		var v any
		if strings.EqualFold(strings.TrimSpace(attr(n, "type")), "application/ld+json") && json.Unmarshal([]byte(nodeText(n)), &v) == nil {
			visit(v)
		}
	})
	return agreed(articles).or(agreed(pages))
}

func isArticleType(t string) bool {
	return strings.HasSuffix(t, "Article") || strings.HasSuffix(t, "Posting") && t != "JobPosting" || t == "Report" || t == "Dataset"
}

func datedField(v map[string]any, key string, now time.Time) string {
	s, _ := v[key].(string)
	return pageDate(s, now)
}

// agreed is what every one of ds that gives a date gives, "" where two differ.
func agreed(ds []PageDates) PageDates {
	one := func(of func(PageDates) string) string {
		var all []string
		for _, d := range ds {
			all = append(all, of(d))
		}
		return onlyDate(all)
	}
	return PageDates{one(func(d PageDates) string { return d.Published }), one(func(d PageDates) string { return d.Modified })}
}

// onlyDate is the one date in dates, "" when there is none or there are two.
func onlyDate(dates []string) string {
	found := ""
	for _, d := range dates {
		if d == "" {
			continue
		}
		if found != "" && found != d {
			return ""
		}
		found = d
	}
	return found
}

// The names pages give the meta tags of their dates, the most specific first.
// arXiv's citation_online_date is the last version's, years after the paper's.
var (
	publishedMeta = []string{"article:published_time", "og:published_time", "datepublished", "citation_publication_date",
		"citation_date", "citation_online_date", "dcterms.issued", "dc.date.issued", "dcterms.date", "dc.date",
		"parsely-pub-date", "sailthru.date", "publish-date", "publish_date", "publishdate", "publication_date", "pubdate", "date"}
	modifiedMeta = []string{"article:modified_time", "og:updated_time", "datemodified", "dcterms.modified", "dc.date.modified",
		"last-modified", "last_modified", "lastmod"}
)

func metaDates(root *html.Node, now time.Time) PageDates {
	found := map[string]string{}
	eachElement(root, "meta", func(n *html.Node) {
		name := strings.ToLower(strings.TrimSpace(cmp.Or(attr(n, "name"), attr(n, "property"), attr(n, "itemprop"))))
		if found[name] == "" {
			found[name] = pageDate(attr(n, "content"), now)
		}
	})
	pick := func(names []string) string {
		for _, name := range names {
			if found[name] != "" {
				return found[name]
			}
		}
		return ""
	}
	return PageDates{pick(publishedMeta), pick(modifiedMeta)}
}

// timeDates are the dates of the <time> elements marked as the page's. One
// that is not marked counts as the publication date only when it is the
// page's only one: beside others it can be a comment's or a related story's.
func timeDates(root *html.Node, now time.Time) PageDates {
	var published, modified, all []string
	n := 0
	eachElement(root, "time", func(t *html.Node) {
		n++
		d := pageDate(cmp.Or(attr(t, "datetime"), nodeText(t)), now)
		prop := strings.ToLower(attr(t, "itemprop"))
		switch {
		case strings.Contains(prop, "datemodified"), hasClass(t, "dt-updated"), hasClass(t, "updated") && !hasClass(t, "published"):
			modified = append(modified, d)
		case strings.Contains(prop, "datepublished"), hasAttr(t, "pubdate"), hasClass(t, "dt-published"), hasClass(t, "published"):
			published = append(published, d)
		default:
			all = append(all, d)
		}
	})
	d := PageDates{onlyDate(published), onlyDate(modified)}
	if n == 1 && len(all) == 1 {
		d.Published = all[0]
	}
	return d
}

func hasAttr(n *html.Node, key string) bool {
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == key })
}

func eachElement(n *html.Node, tag string, visit func(*html.Node)) {
	if n.Type == html.ElementNode && n.Data == tag {
		visit(n)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		eachElement(c, tag, visit)
	}
}

// dateForms are the forms pages write a machine-read date in, with the form
// each is kept in.
var dateForms = []struct{ in, out string }{
	{time.RFC3339, time.DateOnly}, {"2006-01-02T15:04:05Z0700", time.DateOnly}, {"2006-01-02T15:04Z07:00", time.DateOnly},
	{"2006-01-02T15:04:05", time.DateOnly}, {"2006-01-02T15:04", time.DateOnly},
	{"2006-01-02 15:04:05Z07:00", time.DateOnly}, {"2006-01-02 15:04:05 Z0700", time.DateOnly},
	{"2006-01-02 15:04:05", time.DateOnly}, {"2006-01-02 15:04", time.DateOnly},
	{time.DateOnly, time.DateOnly}, {"2006/1/2", time.DateOnly}, {"20060102", time.DateOnly},
	{"January 2, 2006", time.DateOnly}, {"Jan 2, 2006", time.DateOnly}, {"2 January 2006", time.DateOnly}, {"2 Jan 2006", time.DateOnly},
	{"2006 Jan 2", time.DateOnly}, {"2006 January 2", time.DateOnly},
	{time.RFC1123, time.DateOnly}, {time.RFC1123Z, time.DateOnly},
	{"2006-01", "2006-01"}, {"2006/1", "2006-01"}, {"January 2006", "2006-01"}, {"Jan 2006", "2006-01"},
	{"2006 Jan", "2006-01"}, {"2006 January", "2006-01"},
	{"2006", "2006"},
}

// earliestYear bounds what a page can be dated: a year before it is an unset
// field ("0001-01-01") or a typo.
const earliestYear = 1500

// pageDate is s as PageDates keeps a date, "" when it is not a date, is in the
// future, or is what an unset field prints. The day is the one the page
// writes, in its own time zone; now is allowed a day for the zones ahead.
func pageDate(s string, now time.Time) string {
	s = strings.Join(strings.Fields(s), " ")
	for _, f := range dateForms {
		t, err := time.Parse(f.in, s)
		if err != nil {
			continue
		}
		day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		if t.Year() < earliestYear || day.After(now.UTC().Add(24*time.Hour)) || f.out == time.DateOnly && t.Format(f.out) == "1970-01-01" {
			return ""
		}
		return t.Format(f.out)
	}
	return ""
}

// dateSpan is the first and last day a kept date can mean: "2024" is any day
// of that year. Both are zero for a date it cannot read.
func dateSpan(s string) (from, to time.Time) {
	for _, f := range []struct {
		in           string
		years, month int
		days         int
	}{{time.DateOnly, 0, 0, 1}, {"2006-01", 0, 1, 0}, {"2006", 1, 0, 0}} {
		if t, err := time.Parse(f.in, s); err == nil {
			return t, t.AddDate(f.years, f.month, f.days).AddDate(0, 0, -1)
		}
	}
	return time.Time{}, time.Time{}
}

// DaysBetween is how many days at least part two dates of PageDates or Paper,
// positive when b is the later. It is 0 when either cannot be read, or when
// they can be the same day, as "2024" and "2024-05-02" can.
func DaysBetween(a, b string) int {
	aFrom, aTo := dateSpan(a)
	bFrom, bTo := dateSpan(b)
	days := func(d time.Duration) int { return int(d.Hours() / 24) }
	switch {
	case aFrom.IsZero() || bFrom.IsZero():
		return 0
	case bFrom.After(aTo):
		return days(bFrom.Sub(aTo))
	case aFrom.After(bTo):
		return -days(aFrom.Sub(bTo))
	}
	return 0
}
