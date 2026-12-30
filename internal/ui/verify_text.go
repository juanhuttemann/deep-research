package ui

import (
	"fmt"
	"strings"
)

// checkTags are a status's mark and tone, in the order counts are given.
var checkTags = []struct{ status, tone, mark string }{
	{CheckVerified, "ok", "✓"},
	{CheckOffsetChanged, "warn", "~"},
	{CheckMismatch, "bad", "✗"},
	{CheckUnreachable, "bad", "✗"},
	{CheckNotComparable, "warn", "~"},
	{CheckSkipped, "off", "∅"},
}

// VerifyText is r, the receipt of the run m, for a terminal: the counts, and
// each quote and citation that did not plainly verify. The rest are in the
// receipt's JSON.
func VerifyText(m *Meta, r *Receipt, o AuditOptions) string {
	w := newAuditWriter(m, o)
	w.raw(0, w.t.bold("VERIFY"))
	head, sub := ReportTitle(m.Title, m.Question)
	w.line(2, onScreen(head), w.t.bold)
	if sub != "" {
		w.line(2, onScreen(sub), w.t.dim)
	}
	against := "the text the run saved; --live reads the pages again"
	if r.Mode == "live" {
		against = "the saved text, then the live pages as read by " + r.Reader
	}
	w.line(2, "checked against "+against, w.t.dim)
	if o.Edited {
		w.line(2, "The report was edited after the run: this check covers the original.", w.t.yellow)
	}
	w.heading("QUOTES", len(r.Quotes), "the fact-check's")
	w.checkCounts(r.Counts.Quotes, "This run saved no quotes to check.")
	for _, q := range r.Quotes {
		if q.Status == CheckVerified && q.Reason == "" {
			continue
		}
		w.line(4, "“"+onScreen(q.Quote)+"”", nil)
		w.check(q.CheckResult, q.Page, offsetWords(q))
	}
	w.heading("CITED SOURCES", len(r.Citations), "")
	w.checkCounts(r.Counts.Citations, "The report links to no page.")
	for _, c := range r.Citations {
		if c.Status == CheckVerified && c.Reason == "" && c.ReadURL == "" && (c.Text == "" || c.Text == TextSame) {
			continue
		}
		w.check(c.CheckResult, c.URL, textLine(RevisitOutcome{Text: c.Text, TextReason: c.TextReason, Reader: c.Reader, SavedReader: c.SavedReader}))
	}
	return w.sb.String()
}

// checkCounts writes how many checks came to each status, or none when
// there was nothing to check.
func (w *auditWriter) checkCounts(c CheckCounts, none string) {
	counts := []int{c.Verified, c.OffsetChanged, c.Mismatch, c.Unreachable, c.NotComparable, c.Skipped}
	var parts []string
	for i, n := range counts {
		if n > 0 {
			parts = append(parts, w.tone(checkTags[i].tone, fmt.Sprintf("%d %s", n, spaced(checkTags[i].status))))
		}
	}
	if len(parts) == 0 {
		w.line(2, none, w.t.dim)
		return
	}
	w.raw(2, strings.Join(parts, w.t.dim(" · ")))
}

// check writes one result: its status, why, and the page.
func (w *auditWriter) check(c CheckResult, page, more string) {
	tag, tone := "", ""
	for _, t := range checkTags {
		if t.status == c.Status {
			tag, tone = t.mark+" "+spaced(t.status), t.tone
		}
	}
	var why []string
	for _, s := range []string{c.Reason, c.Code} {
		if s != "" {
			why = append(why, spaced(s))
		}
	}
	if len(why) > 0 {
		tag += " (" + strings.Join(why, ", ") + ")"
	}
	rest := ""
	if page != "" {
		rest = " · " + onScreen(page)
	}
	if c.ReadURL != "" {
		rest += ", now at " + onScreen(c.ReadURL)
	}
	w.tagged(6, tag, w.toner(tone), rest+more, w.t.dim)
}

// onScreen is s, from a file or a page, on one line and without the control
// characters a terminal would act on.
func onScreen(s string) string { return readerName(OneLine(s)) }

func spaced(s string) string { return strings.ReplaceAll(s, "_", " ") }

// offsetWords is how far a quote moved, "" for one that did not.
func offsetWords(q QuoteCheck) string {
	if q.Status != CheckOffsetChanged {
		return ""
	}
	return fmt.Sprintf(": from character %d to %d", *q.SavedOffset, *q.LiveOffset)
}
