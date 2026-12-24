package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// misread is an answer with status 200 that is not the search's own. It reads
// as err, which is all a search of one engine makes of it. A search with
// fallbacks has to tell more (inChain): a bot challenge has the next engine
// asked, another server's page is an address to fix, and asked on, every query
// went to an engine meant for outages.
type misread struct {
	err  error
	kind answerKind
	// chained is err as a search with fallbacks takes it, nil for err itself.
	chained error
}

func (e *misread) Error() string { return e.err.Error() }
func (e *misread) Unwrap() error { return e.err }

// at is e as the error of the service at address, which a search of one engine
// shows as shown; wrong is the service's error for an answer not its own.
func (e *misread) at(address string, shown, wrong error) *misread {
	m := &misread{err: shown, kind: e.kind, chained: e.err}
	switch e.kind {
	case outageAnswer:
		m.chained = fmt.Errorf("%s: %w", address, errOutage)
	case challengeAnswer:
		m.chained = fmt.Errorf("%s: %w", address, errChallenge)
	case othersAnswer:
		m.chained = fmt.Errorf("%s: %w (another page or service answers there)", address, wrong)
	}
	return m
}

// inChain is err as a search with fallbacks takes it, with whose failure it is
// kept for its fix. A pool's is each instance's.
func inChain(err error) error {
	if pe, ok := errors.AsType[*poolError](err); ok {
		out := *pe
		out.errs = make([]error, len(pe.errs))
		for i, e := range pe.errs {
			out.errs[i] = inChain(e)
		}
		return &out
	}
	m, ok := errors.AsType[*misread](err)
	if !ok || m.chained == nil {
		return err
	}
	if de, ok := errors.AsType[*degoogError](err); ok {
		return &degoogError{err: m.chained, keyed: de.keyed}
	}
	if oe, ok := errors.AsType[*openserpError](err); ok {
		return &openserpError{err: m.chained, empty: oe.empty}
	}
	return m.chained
}

// answerKind is what a body that is not a search's answer is.
type answerKind int

const (
	// brokenAnswer can be the service's own: JSON cut short, or a page that
	// says nothing.
	brokenAnswer answerKind = iota
	// outageAnswer is a proxy's page for a service that is down or too busy.
	outageAnswer
	challengeAnswer
	othersAnswer
)

var errOutage = errors.New("a page that says the service is down or too busy")

// kindOfBody is the kind of b, which failed to decode as JSON with err.
func kindOfBody(b []byte, err error) answerKind {
	if _, shape := errors.AsType[*json.UnmarshalTypeError](err); shape {
		return othersAnswer
	}
	if !bytes.HasPrefix(bytes.TrimSpace(b), []byte("<")) {
		return brokenAnswer
	}
	return kindOfPage(b)
}

// challengeTitles are what a challenge or a block page is titled.
var challengeTitles = []string{"just a moment", "access denied", "verify you are human"}

// challengeWords are what one says on it, in its title or its little text.
var challengeWords = append([]string{"you are human", "not a bot", "not a robot", "are you a robot", "captcha", "checking your browser",
	"unusual traffic", "attention required", "security check", "enable javascript and cookies"}, challengeTitles...)

// blockWords are what a filter or a firewall says when it refuses a request.
var blockWords = []string{"request blocked", "access blocked", "page blocked", "site blocked", "website blocked", "been blocked", "is blocked",
	"was blocked", "blocked by", "forbidden", "request rejected", "access is denied", "permission denied"}

// outageWords are what a proxy's own page says for a service that is down or
// too busy, in its title or its little text. "Maintenance" alone is not one: an
// app can be about it.
var outageWords = []string{"service unavailable", "temporarily unavailable", "bad gateway", "gateway time-out", "gateway timeout",
	"internal server error", "too many requests", "under maintenance", "down for maintenance", "undergoing maintenance",
	"scheduled maintenance", "planned maintenance", "site maintenance", "maintenance mode", "be back soon", "be back shortly"}

// challengeMarks are in the markup of Cloudflare's, Anubis' and DataDome's
// pages, whatever language they are in. Cloudflare's script path is not one: it
// is added to ordinary pages too.
var challengeMarks = []string{"_cf_chl_opt", "/.within.website/", "captcha-delivery.com"}

// kindOfPage tells a challenge, a block or an outage from another server's
// page. The words count in the text of a page with a challenge's few lines only:
// an app's documentation can hold them. A page with no title and no text is neither, since a challenge can be
// a script alone.
func kindOfPage(b []byte) answerKind {
	low := strings.ToLower(string(b))
	if containsAny(low, challengeMarks) {
		return challengeAnswer
	}
	root, err := html.Parse(strings.NewReader(low))
	if err != nil {
		return brokenAnswer
	}
	title := ""
	if n := firstElement(root, "title"); n != nil {
		title = strings.Join(strings.Fields(nodeText(n)), " ")
	}
	text := ""
	if n := firstElement(root, "body"); n != nil {
		text = strings.Join(strings.Fields(shownText(n)), " ")
	}
	if len(text) >= softNotFoundText {
		text = "long"
	}
	switch {
	case refuses(title), refuses(text):
		return challengeAnswer
	case outage(title, text):
		return outageAnswer
	case title == "" && text == "":
		return brokenAnswer
	}
	return othersAnswer
}

// outage reports whether a page says its service is down. A not-found page
// does not: IIS's says that what was asked for can be temporarily unavailable.
func outage(title, text string) bool {
	if title == "maintenance" || containsAny(title, outageWords) {
		return true
	}
	missing := strings.Contains(title, "404") || containsAny(title+" "+text, []string{"not found", "error 404"})
	return !missing && containsAny(text, outageWords)
}

func refuses(s string) bool { return containsAny(s, challengeWords) || containsAny(s, blockWords) }

// searxngPage reports whether b is a page SearXNG made, by the generator it
// names in its head. The word alone is no proof: another server's not-found
// page repeats the path asked for, and that can be /searxng/search.
func searxngPage(b []byte) bool {
	root, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return false
	}
	for n := range root.Descendants() {
		if n.Type == html.ElementNode && n.Data == "meta" && strings.EqualFold(attr(n, "name"), "generator") {
			return strings.HasPrefix(strings.ToLower(attr(n, "content")), "searx")
		}
	}
	return false
}

func containsAny(s string, parts []string) bool {
	return slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(s, p) })
}

// shownText is n's text without its scripts and styles. What it says to a
// reader without scripts stays: some challenges say nothing else.
func shownText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if n.Type == html.ElementNode && slices.Contains([]string{"script", "style", "template"}, n.Data) {
		return ""
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(shownText(c))
		b.WriteByte(' ')
	}
	return b.String()
}
