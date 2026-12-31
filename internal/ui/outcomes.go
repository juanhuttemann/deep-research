package ui

import (
	"strings"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// PageRead is how one attempt of a saved run to read a page went.
type PageRead struct {
	URL string
	// Read is whether the page's text was read. A page kept from its search
	// snippet or a paper's abstract was not.
	Read bool
	// Code is why it was not, as the reader gave it ("403", "empty"), and ""
	// where the run did not keep it.
	Code string
}

// ReadOutcomes are the page reads m's timeline records, in order. A result
// that was never fetched (off-topic in the search), a page another sub-topic
// already had, and a read that drsh itself refused or was stopped in are no
// attempt at the site. The row of a paper cited by less than its text is one
// only where the page at that address failed (FetchCode): its code is
// otherwise that of a copy elsewhere, which has a row of its own.
func ReadOutcomes(m *Meta) []PageRead {
	var out []PageRead
	for _, e := range m.Timeline {
		if e.Type != string(Verify) || e.URL == "" {
			continue
		}
		if e.FetchCode != "" {
			if askedSite("dropped", e.FetchCode) {
				out = append(out, PageRead{URL: e.URL, Code: e.FetchCode})
			}
			continue
		}
		if paperRow(e.Line) {
			continue
		}
		status, code := readStatus(e)
		switch status {
		case "ok":
			out = append(out, PageRead{URL: e.URL, Read: true})
		case "degraded", "dropped", "unverified":
			if askedSite(status, code) {
				out = append(out, PageRead{URL: e.URL, Code: code})
			}
		}
	}
	return out
}

// paperRow reports a line readLabel wrote for a paper not read in full.
func paperRow(line string) bool {
	if !strings.HasPrefix(line, "! ") {
		return false
	}
	line = strings.TrimSuffix(line, spareNote)
	return strings.HasSuffix(line, " "+coverageWords(tools.CoverageAbstract)) || strings.HasSuffix(line, " "+coverageWords(tools.CoverageInaccessible))
}

// askedSite reports whether an unread page was asked for at its site.
func askedSite(status, code string) bool {
	switch code {
	case "noservice", "blocked", tools.CodeTargetRejected, tools.CodeOffScope, tools.CodeCancelled, "noreader":
		return false
	case tools.CoverageAbstract, tools.CoverageInaccessible:
		return false // a page that loaded and does not hold its paper's text
	case "":
		return status != "unverified" // a URL no reader was asked for
	}
	return true
}

// readStatus is how e's read went and its code. A run from before statuses
// were kept has none: the line verifyLabel or readLabel wrote says it.
func readStatus(e TimelineEntry) (status, code string) {
	if e.Fetch != "" {
		return e.Fetch, e.Code
	}
	if e.Status != "" {
		return e.Status, e.Code
	}
	return readLine(e.Line)
}

func readLine(line string) (status, code string) {
	line = strings.TrimSuffix(line, spareNote)
	mark, rest, _ := strings.Cut(line, " ")
	switch mark {
	case "✓":
		return "ok", ""
	case "!":
		return "degraded", ""
	case "✗":
		return "dropped", strings.TrimSpace(strings.TrimSuffix(rest, "dropped"))
	case "~":
		if _, why, ok := strings.Cut(rest, " unverified ("); ok {
			return "unverified", strings.TrimSuffix(why, ")")
		}
		return "unverified", ""
	}
	return "", ""
}
