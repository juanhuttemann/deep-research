package tools

import (
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Governments register under suffixes only they can have: .gov, or one of
// governmentLabels under a country's (gov.uk, gob.mx, gouv.fr).
var (
	governmentLabels = []string{"gov", "gob", "gouv", "gub", "govt", "gv", "gc", "mil"}
	// goCountries are where "go" is the government's; in Italy it is Gorizia.
	goCountries = []string{"jp", "kr", "th", "id", "ke", "tz", "ug", "cr"}
	// publicSites are governments' and intergovernmental bodies' domains that
	// no suffix tells.
	publicSites = []string{"europa.eu", "un.org", "oecd.org", "worldbank.org", "imf.org", "wto.org", "canada.ca",
		"admin.ch", "bund.de", "unesco.org", "unicef.org"}
)

// PublicBody is the host of a URL on a government's or an intergovernmental
// body's own domain, "" for any other. It goes by the domain alone: a body it
// does not know is not told apart from any other site.
func PublicBody(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	labels := strings.Split(host, ".")
	top := labels[len(labels)-1]
	if len(labels) < 2 {
		return ""
	}
	if top == "gov" || top == "mil" || top == "int" {
		return host
	}
	if site, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil && slices.Contains(publicSites, site) {
		return host
	}
	// Only where the registry lists it: anybody can own "gov" under a country
	// that keeps no such suffix.
	suffix, icann := publicsuffix.PublicSuffix(host)
	parts := strings.Split(suffix, ".")
	if !icann || len(parts) < 2 {
		return ""
	}
	label := parts[len(parts)-2]
	if slices.Contains(governmentLabels, label) || label == "go" && slices.Contains(goCountries, top) {
		return host
	}
	return ""
}
