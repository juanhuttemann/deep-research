package ui

import (
	"fmt"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// AuditClaims and AuditSources are the choices of the audit's filters, as the
// serve page's Audit has them; the first shows everything.
var (
	AuditClaims  = []string{"all", "unconfirmed", "supported"}
	AuditSources = []string{"all", "cited", "unread"}
)

// auditFilter is what a choice keeps of a list, and what the audit says when
// that is nothing. The zero value, for "all", keeps everything.
type auditFilter[T any] struct {
	keep func(T) bool
	none string
}

func (f auditFilter[T]) keeps(v T) bool { return f.keep == nil || f.keep(v) }

// claimFilters and sourceFilters are the page's AUDIT_FILTERS
// (web/static/js/audit.js). A status drsh does not know is neither supported
// nor read in full, so it is never passed off as good.
var (
	claimFilters = map[string]auditFilter[agent.Claim]{
		"unconfirmed": {func(c agent.Claim) bool { return c.Status != statusSupported }, "No unconfirmed claims: every claim is supported."},
		"supported":   {func(c agent.Claim) bool { return c.Status == statusSupported }, "No supported claims."},
	}
	sourceFilters = map[string]auditFilter[MetaCitation]{
		"cited":  {func(c MetaCitation) bool { return c.Cited }, "No source is cited in the report."},
		"unread": {func(c MetaCitation) bool { return c.Status != "ok" }, "Every source was read in full."},
	}
)

// filteredHeading writes a list's heading, with how many of it f keeps when f
// is a filter, and f's sentence when that is none. An empty list has nothing
// to filter: its heading and its own text stay as they are without one.
func filteredHeading[T any](w *auditWriter, title string, items []T, f auditFilter[T]) {
	if f.keep == nil || len(items) == 0 {
		w.heading(title, len(items), "")
		return
	}
	shown := 0
	for _, v := range items {
		if f.keep(v) {
			shown++
		}
	}
	w.headingOf(title, fmt.Sprintf("%d of %d", shown, len(items)), "")
	if shown == 0 {
		w.line(2, f.none, w.t.dim)
	}
}
