package tools

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// SourceCluster is the site or owner a source's URL names: its registrable
// domain, or on a host many publish on, the owner's part of it
// ("github.com/ana"). Two repositories of one owner, or two pages of one
// site, are then one cluster. It goes by the URL alone. Hosts are merged only
// where the one names the other's owner (ana.github.io is github.com/ana): a
// blog on a domain of its own is not matched to its author's repositories, as
// a similar name proves nothing. A URL on a shared host that names no owner
// is the host's own site. It is "" for a URL with no host.
func SourceCluster(raw string) string {
	u, err := url.Parse(CanonicalURL(raw))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii
	}
	host = strings.TrimPrefix(host, "www.")
	if p, ok := ownerPaths[host]; ok {
		if key := p.owner(strings.Split(strings.Trim(u.Path, "/"), "/")); key != "" {
			return key
		}
	}
	if key := subdomainOwner(host); key != "" {
		return key
	}
	// An IP address, a bare name and a public suffix itself have no
	// registrable domain: each is its own site.
	site, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		site = host
	}
	if same := siteAliases[site]; same != "" {
		return same
	}
	return site
}

// siteAliases are a site's other domains, for its pages that name no owner.
var siteAliases = map[string]string{
	"youtu.be":  "youtube.com",
	"npmjs.org": "npmjs.com",
	"hf.co":     "huggingface.co",
}

// ownerPath says where a shared host's paths name an owner.
type ownerPath struct {
	// prefix and suffix around the owner make the cluster's key.
	prefix, suffix string
	// via are first segments the owner follows (github.com/orgs/<owner>);
	// with viaOnly no other path names one.
	via     []string
	viaOnly bool
	// viaPage are like via, but the owner must have a page after it: alone
	// there, the segment is the host's own page (huggingface.co/blog/<post>).
	viaPage []string
	// skip are leading segments before a via or viaPage one: an API's route
	// to the same page (huggingface.co/api/resolve-cache/models/<owner>/…).
	skip []string
	// media is the subdomain an owner's uploads are under, after the
	// owner's own (<owner>.files.wordpress.com).
	media string
	// at is a host whose owners are only those written "@name".
	at bool
	// ids is a host whose first segment may be a page's ID instead
	// (gist.github.com/<id>), which names no owner.
	ids bool
	// site are segments that are the host's own pages, not owners.
	site []string
}

// ownerName is what an owner's segment may hold: a host's marker segment
// ("-", "_") or anything that is not a name is no owner.
var ownerName = regexp.MustCompile(`^@?[\p{L}\p{N}_][\p{L}\p{M}\p{N}._-]*$`)

// gistID is a gist's ID, numeric in old links, where an owner would stand.
var gistID = regexp.MustCompile(`^([0-9]+|[0-9a-f]{19,20}|[0-9a-f]{32})$`)

// blogLanguage is a translation of a host's own post
// (huggingface.co/blog/zh/<post>), where an owner would stand.
var blogLanguage = regexp.MustCompile(`^[a-z]{2}$`)

// owner is the cluster's key for the owner a path names, "" for none.
func (p ownerPath) owner(segs []string) string {
	name := strings.ToLower(p.named(segs))
	if !ownerName.MatchString(name) || name == "_" || slices.Contains(p.site, name) ||
		p.at && name[0] != '@' || p.ids && gistID.MatchString(name) {
		return ""
	}
	return p.prefix + name + p.suffix
}

// named is the segment that stands where an owner would, "" for none.
func (p ownerPath) named(segs []string) string {
	for len(segs) > 1 && slices.Contains(p.skip, strings.ToLower(segs[0])) {
		segs, p.viaOnly = segs[1:], true
	}
	first := strings.ToLower(segs[0])
	switch {
	case slices.Contains(p.via, first):
		if len(segs) > 1 {
			return segs[1]
		}
	case slices.Contains(p.viaPage, first):
		if len(segs) > 2 && (first != "blog" || !blogLanguage.MatchString(segs[1])) {
			return segs[1]
		}
	case !p.viaOnly:
		return segs[0]
	}
	return ""
}

// githubPages are GitHub's own pages: reservedGitHubPaths, and those a run
// cites that name no repository (an advisory's page).
var githubPages = func() []string {
	out := []string{"advisories", "solutions", "resources", "stars", "copilot", "blog", "contact", "team", "open-source", "newsroom", "mcp",
		"why-github", "platform", "partners", "trust-center", "services", "storytold", "newsletter", "mobile", "git-guides",
		"education", "signup", "sitemap", "get_started"}
	for p := range reservedGitHubPaths {
		out = append(out, p)
	}
	return out
}()

// gistPages are Gist's own pages, and "raw", which older links put before
// the gist's ID.
var gistPages = []string{"discover", "search", "starred", "forked", "raw"}

// ownerPaths are the shared hosts whose paths name an owner.
var ownerPaths = map[string]ownerPath{
	"github.com":                 {prefix: "github.com/", via: []string{"orgs", "users", "sponsors"}, site: githubPages},
	"api.github.com":             {prefix: "github.com/", via: []string{"repos", "orgs", "users"}, viaOnly: true},
	"raw.githubusercontent.com":  {prefix: "github.com/"},
	"gist.github.com":            {prefix: "github.com/", ids: true, site: gistPages},
	"gist.githubusercontent.com": {prefix: "github.com/", ids: true, site: gistPages},
	"gitlab.com": {prefix: "gitlab.com/", via: []string{"groups", "users"},
		site: []string{"explore", "help", "search", "dashboard", "api", "projects", "public"}},
	"medium.com": {prefix: "medium.com/", via: []string{"feed"},
		site: []string{"p", "s", "m", "me", "tag", "topic", "topics", "search", "about", "membership", "policy", "jobs-at-medium"}},
	"hub.docker.com": {prefix: "hub.docker.com/r/", via: []string{"r", "u", "layers", "extensions"}, viaOnly: true, site: []string{"library"}},
	"bitbucket.org": {prefix: "bitbucket.org/",
		site: []string{"product", "blog", "dashboard", "account", "support", "repo"}},
	"codeberg.org": {prefix: "codeberg.org/", via: []string{"org"},
		site: []string{"explore", "user", "api", "assets"}},
	"huggingface.co":     huggingFace,
	"hf.co":              huggingFace,
	"npmjs.com":          {prefix: "npmjs.com/", via: []string{"package"}, at: true},
	"registry.npmjs.org": {prefix: "npmjs.com/", at: true},
	"substack.com":       {prefix: "substack.com/", at: true},
	"open.substack.com":  {suffix: ".substack.com", via: []string{"pub"}, viaOnly: true},
	"tumblr.com": {suffix: ".tumblr.com",
		site: []string{"tagged", "search", "explore", "dashboard", "blog", "login", "register", "about", "policy", "help", "communities", "apps"}},
	"hashnode.com": {prefix: "hashnode.com/", at: true},
	"dev.to": {prefix: "dev.to/",
		site: []string{"t", "tags", "search", "about", "api", "settings", "top", "latest", "p", "pod", "videos", "help", "privacy",
			"terms", "code-of-conduct", "faq", "contact", "new", "listings", "challenges", "enter", "guidelines", "sponsors",
			"orgs", "organizations", "report-abuse", "advertise", "trending"}},
	"youtube.com":   {prefix: "youtube.com/", at: true},
	"m.youtube.com": {prefix: "youtube.com/", at: true},
}

// huggingFace's community articles, datasets, spaces and the like name their
// owner before the page. Its own posts, and datasets from before they had
// owners (datasets/squad), name none.
var huggingFace = ownerPath{prefix: "huggingface.co/", via: []string{"collections", "organizations", "posts"},
	viaPage: []string{"blog", "models", "datasets", "spaces", "buckets", "kernels"},
	skip:    []string{"api", "resolve-cache"},
	site: []string{"docs", "assets", "papers", "tasks", "learn", "pricing", "enterprise", "join", "login", "settings",
		"chat", "api", "inference", "inference-endpoints", "hardware", "storage", "containers", "languages", "brand", "front", "welcome", "sign-up", "new", "support", "terms-of-service", "privacy", "changelog", "search"}}

// ownerSubdomains are the shared hosts that give each owner a subdomain: the
// key's parts around the owner, and the subdomains that are the host's own.
// Other such hosts (blogspot.com, vercel.app) are public suffixes already.
var ownerSubdomains = map[string]ownerPath{
	"github.io":     {prefix: "github.com/"},
	"gitlab.io":     {prefix: "gitlab.com/"},
	"medium.com":    {prefix: "medium.com/@", site: []string{"help", "policy", "miro", "link", "api", "cdn-images-1"}},
	"substack.com":  {suffix: ".substack.com", site: []string{"open", "support", "on", "cdn"}},
	"wordpress.com": {suffix: ".wordpress.com", media: "files", site: []string{"en", "support", "developer", "files", "learn", "blog"}},
	"tumblr.com":    {suffix: ".tumblr.com", site: []string{"media", "assets", "api", "help", "support"}},
	"hashnode.dev":  {suffix: ".hashnode.dev"},
}

// gitlabUnique is a GitLab Pages site under its project's unique domain
// (project-1a2b3c.gitlab.io), which names the project and not its owner.
var gitlabUnique = regexp.MustCompile(`-[0-9a-f]{6}\.gitlab\.io$`)

func subdomainOwner(host string) string {
	if gitlabUnique.MatchString(host) {
		return ""
	}
	for parent, p := range ownerSubdomains {
		if sub, ok := strings.CutSuffix(host, "."+parent); ok {
			labels := strings.Split(sub, ".")
			if n := len(labels); n > 1 && p.media != "" && labels[n-1] == p.media {
				labels = labels[:n-1]
			}
			return p.owner(labels[len(labels)-1:])
		}
	}
	return ""
}
