package kb

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// RunReads is what Domains reads of one saved run.
type RunReads struct {
	RunDate time.Time
	Reads   []PageRead
	Papers  PaperCounts
}

// PageRead is how one attempt to read a page went; Code is why it failed, ""
// when the run did not keep it.
type PageRead struct {
	URL  string
	Read bool
	Code string
}

// PaperCounts are the cited academic papers by how much of each was read.
type PaperCounts struct {
	FullText      int `json:"full_text"`
	AbstractOnly  int `json:"abstract_only"`
	NotAccessible int `json:"not_accessible"`
}

// ReadsDecoder turns a saved run's bytes into its RunReads, or rejects them as
// a Decoder does. A run saved with an error is one too: the pages that failed
// can be why it ended so.
type ReadsDecoder func(data []byte) (RunReads, error)

// minFailures is how many of a site's pages must have failed for it to be
// listed: one page that did not load says little about its site.
const minFailures = 2

// Settings a fix names, as config.yaml spells them.
const (
	FixBrowser   = "browser_path"
	FixScraper   = "scraper"
	FixLiteParse = "liteparse_path"
)

// ReasonUnknown stands for a failure whose reason the run did not keep.
const ReasonUnknown = "unknown"

// DomainsResult is the sites that saved runs failed to read, the JSON
// envelope as printed.
type DomainsResult struct {
	KB      int      `json:"kb"`
	Root    string   `json:"root"`
	Domains []Domain `json:"domains"`
	// Total counts every site listed for its failures, Domains only the
	// first limit; Sites every site a run tried to read.
	Total int `json:"total"`
	Sites int `json:"sites"`
	// Runs counts the runs in the period.
	Runs   int         `json:"runs"`
	Papers PaperCounts `json:"papers"`
	// Skipped and Unread are of the whole root, as in a list.
	Skipped []Skip `json:"skipped"`
	Unread  int    `json:"unread"`
	Error   *Error `json:"error"`
}

// Domain is one site's reads over the saved runs. A page counts once for each
// run that tried it, and as read if any try read it.
type Domain struct {
	Domain string `json:"domain"`
	Runs   int    `json:"runs"`
	// Pages are the pages tried: Read, Failed, and those the site no longer
	// has (Gone) or asks robots not to read (Robots), which are no failure of
	// the reader's.
	Pages  int `json:"pages"`
	Read   int `json:"read"`
	Failed int `json:"failed"`
	Gone   int `json:"gone"`
	Robots int `json:"robots"`
	// FailureRate is Failed out of Pages, 0 to 1.
	FailureRate float64  `json:"failure_rate"`
	Reasons     []Reason `json:"reasons"`
	Fixes       []Fix    `json:"fixes"`
}

// Reason is how many of a site's pages were not read for one code.
type Reason struct {
	Code  string `json:"code"`
	Pages int    `json:"pages"`
}

// Fix is a setting that may read a site's failed pages, and how many of them.
type Fix struct {
	Setting string `json:"setting"`
	Pages   int    `json:"pages"`
}

// Domains adds up, over the saved runs dated from since to until (zero is no
// bound), the pages of each site that could not be read, most failures first.
// It reads each run's file whole, and no index: a run's reads are at its end.
func (a Base) Domains(ctx context.Context, decode ReadsDecoder, since, until time.Time, limit int) (*DomainsResult, error) {
	res := &DomainsResult{KB: Version, Root: a.Root, Domains: []Domain{}, Skipped: []Skip{}}
	sites := map[string]*siteReads{}
	skips, err := a.eachReads(ctx, decode, func(r RunReads) {
		if !inPeriod(r.RunDate, since, until) {
			return
		}
		res.Runs++
		res.Papers.FullText += r.Papers.FullText
		res.Papers.AbstractOnly += r.Papers.AbstractOnly
		res.Papers.NotAccessible += r.Papers.NotAccessible
		addReads(sites, r.Reads)
	})
	if err != nil {
		return failedHeads(res, err)
	}
	res.Skipped = append(res.Skipped, skips...)
	res.Unread, res.Sites = unread(res.Skipped), len(sites)
	var failing []Domain
	for name, s := range sites {
		if s.Failed >= minFailures {
			failing = append(failing, s.domain(name))
		}
	}
	slices.SortFunc(failing, func(x, y Domain) int {
		return cmp.Or(cmp.Compare(y.Failed, x.Failed), cmp.Compare(y.FailureRate, x.FailureRate), strings.Compare(x.Domain, y.Domain))
	})
	res.Total = len(failing)
	res.Domains = append(res.Domains, failing[:min(limit, len(failing))]...)
	return res, nil
}

// eachReads calls each with every finished run under the root, as eachHead
// does with their heads, and returns the files it passed over.
func (a Base) eachReads(ctx context.Context, decode ReadsDecoder, each func(RunReads)) ([]Skip, error) {
	root, err := os.OpenRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
	files, skips, err := listRuns(root)
	if err != nil {
		return nil, errorf(CodeRootUnreadable, "cannot list %s: %v", a.Root, err)
	}
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := readPath(root, rel)
		if err != nil {
			skips = append(skips, Skip{Path: rel, Reason: skipReason(err)})
			continue
		}
		r, err := decode(data)
		switch {
		case errors.Is(err, ErrIgnored):
			continue
		case err != nil:
			skips = append(skips, Skip{Path: rel, Reason: rejectReason(err)})
			continue
		}
		each(r)
	}
	return skips, nil
}

// siteReads adds up one site's reads.
type siteReads struct {
	Domain
	reasons, fixes map[string]int
}

// addReads adds one run's reads to sites, each page once: read if any try
// read it, else by its last failure whose reason is known.
func addReads(sites map[string]*siteReads, reads []PageRead) {
	pages := map[string]PageRead{}
	var order []string
	for _, r := range reads {
		key := tools.CanonicalURL(r.URL)
		old, seen := pages[key]
		if !seen {
			order = append(order, key)
		}
		if !seen || !old.Read && (r.Read || r.Code != "") {
			pages[key] = r
		}
	}
	ran := map[string]bool{}
	for _, key := range order {
		r := pages[key]
		name := strings.TrimPrefix(strings.ToLower(tools.DomainOf(r.URL)), "www.")
		if name == "" {
			continue
		}
		s := sites[name]
		if s == nil {
			s = &siteReads{reasons: map[string]int{}, fixes: map[string]int{}}
			sites[name] = s
		}
		if !ran[name] {
			ran[name] = true
			s.Runs++
		}
		s.add(r)
	}
}

func (s *siteReads) add(r PageRead) {
	s.Pages++
	if r.Read {
		s.Read++
		return
	}
	s.reasons[cmp.Or(r.Code, ReasonUnknown)]++
	switch r.Code {
	case "404", "410":
		s.Gone++
		return
	case tools.CodeRobots:
		s.Robots++
		return
	}
	s.Failed++
	if fix := fixFor(r); fix != "" {
		s.fixes[fix]++
	}
}

// fixFor is the setting that may read r's page, "" when none is known to.
func fixFor(r PageRead) string {
	switch r.Code {
	case "401", "403", "429", "451", "challenge":
		return FixScraper
	case "":
		return ""
	}
	if namesPDF(r.URL) {
		// The site gave the file, or an error of its own that no parser mends.
		if r.Code == "empty" || r.Code == "scrape_failed" {
			return FixLiteParse
		}
		return ""
	}
	if r.Code == "empty" {
		return FixBrowser
	}
	return ""
}

func namesPDF(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".pdf")
}

func (s *siteReads) domain(name string) Domain {
	d := s.Domain
	d.Domain, d.FailureRate = name, float64(d.Failed)/float64(d.Pages)
	d.Reasons, d.Fixes = []Reason{}, []Fix{}
	for code, n := range s.reasons {
		d.Reasons = append(d.Reasons, Reason{Code: code, Pages: n})
	}
	slices.SortFunc(d.Reasons, func(x, y Reason) int {
		return cmp.Or(cmp.Compare(y.Pages, x.Pages), strings.Compare(x.Code, y.Code))
	})
	for setting, n := range s.fixes {
		d.Fixes = append(d.Fixes, Fix{Setting: setting, Pages: n})
	}
	slices.SortFunc(d.Fixes, func(x, y Fix) int {
		return cmp.Or(cmp.Compare(y.Pages, x.Pages), strings.Compare(x.Setting, y.Setting))
	})
	return d
}
