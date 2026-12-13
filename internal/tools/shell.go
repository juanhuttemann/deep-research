package tools

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// A shell is a page whose text a script fills in: what the server sent is its
// headings and controls. Read as it is, it counted as a source read in full.
// The rules judge the page, never its site, and lean towards reading it:
// refusing a short real page is worse than missing a shell.
const (
	// shellText is the most text, in bytes of Markdown, a shell can hold. A
	// file view's controls come to about 250.
	shellText = 500
	// shellData is the least JSON, in bytes, a page must carry for its
	// script to hold what the page does not show. A file view carries some
	// 18000 for a one-line file; analytics settings stay far below this.
	shellData = 8 << 10
	// shellWords is how many words outside headings, links and controls make
	// a text: "All systems operational" is one.
	shellWords = 3
)

// loadingOnly matches a page whose whole text is its loading indicator.
var loadingOnly = regexp.MustCompile(`(?i)^(?:(?:loading|please wait)[\s.…]*)+$`)

// looksLikeShell reports a page that holds next to no text of its own:
// nothing but a loading indicator, or nothing but headings, links and
// controls around a large block of script data.
func looksLikeShell(text string, hasText bool, data int) bool {
	if loadingOnly.MatchString(text) {
		return true
	}
	return len(text) <= shellText && data >= shellData && !hasText
}

// scriptData is the size of the JSON a page carries for its scripts. Linked
// data (application/ld+json) describes the page to search engines and is not
// counted.
func scriptData(n *html.Node) int {
	if n.Type == html.ElementNode && n.Data == "script" {
		if strings.EqualFold(strings.TrimSpace(attr(n, "type")), "application/json") {
			return len(nodeText(n))
		}
		return 0
	}
	size := 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		size += scriptData(c)
	}
	return size
}

// holdsText reports that a page has text beside its headings, links and
// controls: a paragraph, code, a table, or a few words anywhere.
func holdsText(content *html.Node) bool {
	var loose strings.Builder
	return hasTextBlock(content, &loose) || wordCount(loose.String()) >= shellWords
}

// hasTextBlock reports an element that only ever holds a page's text, and
// collects in loose the text outside one.
func hasTextBlock(n *html.Node, loose *strings.Builder) bool {
	switch n.Type {
	case html.TextNode:
		loose.WriteString(n.Data + " ")
	case html.ElementNode:
		switch n.Data {
		case "p", "pre", "code", "table", "blockquote", "dd":
			if strings.TrimSpace(nodeText(n)) != "" {
				return true
			}
		case "h1", "h2", "h3", "h4", "h5", "h6", "a", "button", "label", "select":
			return false
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if hasTextBlock(c, loose) {
			return true
		}
	}
	return false
}

// wordCount counts the words of s that are not a number's unit, so that a
// file view's "222 lines (194 loc) · 8.51 KB" has none. A script written
// without spaces counts by the character.
func wordCount(s string) int {
	words, afterNumber := 0, false
	for _, field := range strings.Fields(s) {
		number := strings.ContainsFunc(field, unicode.IsDigit)
		if !number && !afterNumber && strings.ContainsFunc(field, unicode.IsLetter) {
			words += max(1, unspacedLetters(field))
		}
		afterNumber = number
	}
	return words
}

func unspacedLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar) {
			n++
		}
	}
	return n
}

// pruneShell is prunePage for a shell's second reading. It keeps what is
// hidden only from screen readers, and removes what that brings back besides
// the text: the controls, their labels, pop-ups and line numbers.
func pruneShell(n *html.Node) {
	labels := map[string]bool{}
	labelIDs(n, labels)
	showAriaHidden(n, labels)
	prunePage(n)
}

// labelIDs collects the ids of the elements that name or describe another,
// such as a button's tooltip.
func labelIDs(n *html.Node, ids map[string]bool) {
	for _, key := range []string{"aria-labelledby", "aria-describedby"} {
		for _, id := range strings.Fields(attr(n, key)) {
			ids[id] = true
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		labelIDs(c, ids)
	}
}

func showAriaHidden(n *html.Node, labels map[string]bool) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		switch {
		case c.Type != html.ElementNode:
		case isPopup(c), isLineNumbers(c), attr(c, "aria-hidden") == "true" && labels[attr(c, "id")]:
			n.RemoveChild(c)
		default:
			c.Attr = slices.DeleteFunc(c.Attr, func(a html.Attribute) bool { return a.Key == "aria-hidden" })
			showAriaHidden(c, labels)
		}
		c = next
	}
}

// isPopup reports a control, or an element a script shows on demand: an
// aria-hidden dialog is one nobody has opened.
func isPopup(n *html.Node) bool {
	if n.Data == "button" || n.Data == "dialog" {
		return true
	}
	switch attr(n, "role") {
	case "button", "dialog", "alertdialog", "tooltip", "menu":
		return true
	}
	style := strings.ToLower(strings.Join(strings.Fields(attr(n, "style")), ""))
	return strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden")
}

// isLineNumbers reports a code view's column of line numbers: an element
// whose whole text counts up from 1. A long file's would take a good part of
// the page's cap. Below ten lines it costs nothing to leave.
func isLineNumbers(n *html.Node) bool {
	text := strings.Join(strings.Fields(nodeText(n)), "")
	if !strings.HasPrefix(text, "12345678910") {
		return false
	}
	for i := 1; text != ""; i++ {
		rest, ok := strings.CutPrefix(text, strconv.Itoa(i))
		if !ok {
			return false
		}
		text = rest
	}
	return true
}
