package kb

import (
	"database/sql/driver"
	"strings"
	"time"

	"modernc.org/sqlite"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Filter narrows the captures a search ranks: one must pass every condition
// set. The zero Filter passes them all.
type Filter struct {
	// Run selects one finished JSON file under Root. Only this search
	// accepts an empty query, to list the run's captures in source order.
	Run string
	// Domains are hosts as tools.ParseDomains returns them; a capture is on
	// one of them or a subdomain. A source without a web URL is on none.
	Domains []string
	// Cited keeps what the run's report cites. A record that did not say
	// is left out: unknown is not cited.
	Cited bool
	// FullText keeps captures whose saved text is the page's, not the
	// search engine's snippet.
	FullText bool
	// Since and Until bound the date of the capture's run, both included;
	// zero is none.
	Since time.Time
	Until time.Time
}

// inPeriod reports whether at is within since and until, both included, a zero
// bound being none. A run with no date is not known to be in any period, so
// either bound leaves it out.
func inPeriod(at, since, until time.Time) bool {
	if since.IsZero() && until.IsZero() {
		return true
	}
	return !at.IsZero() && !at.Before(since) && (until.IsZero() || !at.After(until))
}

// inDomainsFunc is tools.InDomains in SQL: the same rule that scopes a run's
// search, where a LIKE on the URL would take a look-alike host, or a host
// named in a path, for the site.
const inDomainsFunc = "kb_in_domains"

func init() {
	sqlite.MustRegisterDeterministicScalarFunction(inDomainsFunc, 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			canonical, _ := args[0].(string) // NULL without a web URL
			domains, _ := args[1].(string)
			return tools.InDomains(canonical, strings.Split(domains, ",")), nil
		})
}

// where is f as conditions on sources s, each opening with AND, and their
// arguments. Since and Until are not among them: run_date is text in the zone
// its run recorded, which SQL would compare as text, so candidates applies
// them to the time it reads.
func (f Filter) where() (string, []any) {
	var sql string
	var args []any
	if f.Cited {
		sql += " AND s.cited = 1"
	}
	if f.FullText {
		sql += " AND s.text_kind = ?"
		args = append(args, TextPage)
	}
	if len(f.Domains) > 0 {
		sql += " AND " + inDomainsFunc + "(s.canonical, ?)"
		args = append(args, strings.Join(f.Domains, ","))
	}
	return sql, args
}
