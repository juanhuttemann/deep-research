package setup

import (
	"context"
	"errors"
	"maps"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/juanhuttemann/deep-research/internal/auth"
)

// Services is what setup asks about web search: the engine and the page
// scraper, in config.yaml's words, plus what config.yaml does not hold.
type Services struct {
	Engine     string // searxng, degoog, openserp, exa, tavily, brave or off
	SearXNGURL string // "auto", or one or more URLs
	// Fallback is the engines asked when Engine fails, comma-separated, ""
	// for none (or automatic public degoog on public SearXNG unless
	// FallbackOff is set).
	Fallback    string
	FallbackOff bool
	// SearXNGUnset is set when SearXNGURL is only the default, or off.
	SearXNGUnset bool
	// DegoogURL and OpenSERPURL are one URL each.
	DegoogURL, OpenSERPURL string
	// Docker is a local SearXNG that setup writes the Docker files for.
	Docker       bool
	Scraper      string // direct, none, firecrawl, exa or tavily; "" when nothing chose one
	FirecrawlURL string
	// Keys are the keys typed here, by service ("exa"), each with the
	// address it was typed for: a hosted Firecrawl key typed before an edit
	// moved Firecrawl to another server is not that server's key. A service
	// whose stored or environment key was kept has none.
	Keys map[string]auth.Credential
	// SearchAsked and ScraperAsked say which steps were shown: only what was
	// asked is saved, so a setting nobody looked at is not rewritten.
	SearchAsked, ScraperAsked bool
	// FallbackAsked is set once a fallback was chosen, or none in place of
	// one, and FallbackURL when an address was typed for it.
	FallbackAsked, FallbackURL bool
}

// Asked reports whether anything about search or pages was.
func (s Services) Asked() bool { return s.SearchAsked || s.ScraperAsked || s.FallbackAsked }

// ServiceOptions configure one run of the search steps.
type ServiceOptions struct {
	Current Services
	// Search and Scraper are the steps to ask. Search alone goes on to the
	// scraper when the new engine leaves it nothing that works, or when a
	// hosted engine could read the pages too and nothing reads them now.
	Search, Scraper bool
	// Fallback has the search step followed by one that picks an engine to
	// ask when the first fails.
	Fallback bool
	// KeyMark says where a service's key for baseURL comes from now
	// ("✓ key stored"), or "" when there is none.
	KeyMark func(service, baseURL string) string
	// The addresses the choices stand for.
	LocalSearXNG, ExaURL, TavilyURL, BraveURL, FirecrawlURL string
}

type svcStep int

const (
	svcEngine svcStep = iota
	svcSearXNGURL
	svcDegoogURL
	svcOpenSERPURL
	svcFallback
	svcScraper
	svcFirecrawlURL
	svcKey
	svcDone
)

// ServicesModel is the Bubble Tea model of the search steps. Exported for
// tests that drive it with key messages; callers use RunServices.
type ServicesModel struct {
	opts      ServiceOptions
	st        styles
	s         Services
	step      svcStep
	list      list
	input     textinput.Model
	keyFor    string // the service whose key is asked
	inScraper bool   // past the engine: a finished step ends the run
	// inFallback is set from the fallback's step on: an address or key asked
	// then is the fallback's, not the engine's.
	inFallback bool
	err        error
	quit       bool
	refused    bool // the key is asked because the service refused a search
	// width is the terminal's, from its size message; 0 until one comes,
	// when the sentence under the title is left on one line.
	width int
}

// NewServices returns the search steps, on the first one asked.
func NewServices(opts ServiceOptions) ServicesModel {
	if opts.KeyMark == nil {
		opts.KeyMark = func(string, string) string { return "" }
	}
	m := ServicesModel{opts: opts, st: newStyles(), s: opts.Current}
	// Keys typed before the review sent the reader back to edit stay typed.
	m.s.Keys = maps.Clone(opts.Current.Keys)
	if m.s.Keys == nil {
		m.s.Keys = map[string]auth.Credential{}
	}
	if opts.Search {
		return m.engineStep()
	}
	next, _ := m.scraperStep()
	return next.(ServicesModel)
}

// Result is the finished choice; ok is false when the user quit.
func (m ServicesModel) Result() (Services, bool) {
	return m.s, m.step == svcDone && !m.quit
}

// inline reports whether an engine brings each result's page text.
func inline(engine string) bool { return engine == "exa" || engine == "tavily" }

func serviceName(id string) string {
	switch id {
	case "exa":
		return "Exa"
	case "tavily":
		return "Tavily"
	case "brave":
		return "Brave"
	case "degoog":
		return "degoog"
	}
	return "Firecrawl"
}

// baseURL is the address a service's key goes to.
func (m ServicesModel) baseURL(service string) string {
	switch service {
	case "exa":
		return m.opts.ExaURL
	case "tavily":
		return m.opts.TavilyURL
	case "brave":
		return m.opts.BraveURL
	case "degoog":
		return m.s.DegoogURL
	}
	return m.s.FirecrawlURL
}

// typedKey reports whether a key was typed here for service at the address
// it now has.
func (m ServicesModel) typedKey(service string) bool {
	c, ok := m.s.Keys[service]
	return ok && auth.SameEndpoint(c.BaseURL, m.baseURL(service))
}

func (m ServicesModel) hasKey(service string) bool {
	return m.typedKey(service) || m.opts.KeyMark(service, m.baseURL(service)) != ""
}

func (m ServicesModel) publicSearXNG() bool {
	return (m.s.Engine == "" || m.s.Engine == "searxng") && strings.EqualFold(strings.TrimSpace(m.s.SearXNGURL), "auto")
}

func (m ServicesModel) engineItems() []item {
	publicDetail := "free; falls back to public degoog on challenges; third parties see queries"
	if m.s.FallbackOff {
		publicDetail = "free; third parties see the queries, and often refuse a run partway"
	}
	return []item{
		{id: "public", title: "public SearXNG instances", detail: publicDetail},
		{id: "docker", title: "local SearXNG in Docker",
			detail: "free and private; setup writes the files, you start it with one command"},
		{id: "own", title: "my own SearXNG", detail: "one address, or several separated by commas"},
		{id: "degoog", title: "my own degoog",
			detail: "self-hosted, free; asks several engines at once; to set up: docs/services.md"},
		{id: "openserp", title: "my own OpenSERP",
			detail: "self-hosted, free; searches in a real browser; to set up: docs/services.md"},
		{id: "exa", title: "Exa", mark: m.opts.KeyMark("exa", m.opts.ExaURL),
			detail: "hosted, about $0.007 a search, page text included; needs a key"},
		{id: "tavily", title: "Tavily", mark: m.opts.KeyMark("tavily", m.opts.TavilyURL),
			detail: "hosted, one credit a search, page text included; needs a key"},
		{id: "brave", title: "Brave", mark: m.opts.KeyMark("brave", m.opts.BraveURL),
			detail: "hosted, its own index, about $0.005 a search, snippets only; needs a key"},
		{id: "off", title: "no web search", detail: "the model suggests URLs and drsh fetches them; weaker than a search"},
	}
}

func (m ServicesModel) currentEngine() string {
	switch {
	case m.s.Engine != "searxng":
		return m.s.Engine
	case m.s.Docker:
		return "docker"
	case strings.EqualFold(m.s.SearXNGURL, "auto"):
		return "public"
	}
	return "own"
}

func (m ServicesModel) engineStep() ServicesModel {
	m.step, m.inScraper, m.inFallback, m.s.SearchAsked = svcEngine, false, false, true
	m.list = newPlainList(m.engineItems())
	m.list.selectID(m.currentEngine())
	return m
}

func (m ServicesModel) engineChosen(id string) (tea.Model, tea.Cmd) {
	switch id {
	case "public":
		m.s.Engine, m.s.SearXNGURL, m.s.Docker = "searxng", "auto", false
	case "docker":
		m.s.Engine, m.s.SearXNGURL, m.s.Docker = "searxng", m.opts.LocalSearXNG, true
	case "own":
		prefill := m.s.SearXNGURL
		if strings.EqualFold(prefill, "auto") || m.s.Engine != "searxng" {
			prefill = ""
		}
		return m.ask(svcSearXNGURL, "address: ", "http://localhost:8888", false, prefill)
	case "degoog":
		// Its key is asked only once it refuses a search (RunDegoogKey): most
		// have none.
		return m.ask(svcDegoogURL, "address: ", "http://localhost:4444", false, m.s.DegoogURL)
	case "openserp":
		return m.ask(svcOpenSERPURL, "address: ", "http://localhost:7000", false, m.s.OpenSERPURL)
	case "off":
		m.s.Engine, m.s.Docker = "off", false
		return m.finish()
	default:
		// A hosted engine: a local SearXNG chosen before is no longer used,
		// and its Docker files are not written.
		m.s.Engine, m.s.Docker = id, false
		return m.askKey(id)
	}
	return m.afterEngine()
}

// afterEngine goes on to the scraper when it is asked for, or when the new
// engine needs it.
//
// The fallback is asked first: an engine added with it needs no scraper that
// the first one does not.
func (m ServicesModel) afterEngine() (tea.Model, tea.Cmd) {
	if m.opts.Fallback && !m.inFallback {
		return m.fallbackStep(), nil
	}
	if m.needScraper() {
		return m.scraperStep()
	}
	return m.finish()
}

// keepFallback is the row that leaves a list of several fallbacks, which the
// step cannot make, as it is. autoFallback picks public SearXNG's automatic
// public degoog fallback.
const (
	keepFallback = "keep"
	autoFallback = "auto"
)

func (m ServicesModel) fallbackItems() []item {
	var items []item
	if m.publicSearXNG() {
		items = append(items, item{id: autoFallback, title: "automatic (public degoog)",
			detail: "default for public SearXNG; switches to public degoog on challenges"})
	}
	items = append(items, item{id: "", title: "no fallback", detail: "a failed search has the model suggest URLs"})
	if strings.Contains(m.s.Fallback, ",") {
		items = append(items, item{id: keepFallback, title: "keep " + strings.ReplaceAll(m.s.Fallback, ",", ", then "),
			detail: "the search_fallback you have now"})
	}
	for _, it := range m.engineItems() {
		switch it.id {
		case "public", "docker", "off":
			continue
		case "own":
			// The public instances are typed as auto, not a row of their own:
			// queries go to third parties only when that is written.
			it = item{id: "searxng", title: "SearXNG", detail: "your own address or addresses, or auto for public instances"}
		}
		if it.id != m.s.Engine {
			items = append(items, it)
		}
	}
	return items
}

func (m ServicesModel) fallbackStep() ServicesModel {
	m.step, m.inFallback = svcFallback, true
	m.list = newPlainList(m.fallbackItems())
	switch {
	case strings.Contains(m.s.Fallback, ","):
		m.list.selectID(keepFallback)
	case m.publicSearXNG() && m.s.Fallback == "" && !m.s.FallbackOff:
		m.list.selectID(autoFallback)
	default:
		m.list.selectID(m.s.Fallback)
	}
	return m
}

func (m ServicesModel) fallbackChosen(id string) (tea.Model, tea.Cmd) {
	if id == keepFallback {
		return m.afterEngine()
	}
	if handled := m.applyPublicFallback(id); handled {
		return m.afterEngine()
	}
	m.s.FallbackAsked = m.s.FallbackAsked || id != m.s.Fallback
	m.s.Fallback, m.s.FallbackOff = id, false
	switch id {
	case "":
		return m.afterEngine()
	case "searxng":
		prefill := m.s.SearXNGURL
		if strings.EqualFold(prefill, "auto") && m.s.SearXNGUnset {
			prefill = ""
		}
		return m.ask(svcSearXNGURL, "address: ", "http://localhost:8888", false, prefill)
	case "degoog":
		return m.ask(svcDegoogURL, "address: ", "http://localhost:4444", false, m.s.DegoogURL)
	case "openserp":
		return m.ask(svcOpenSERPURL, "address: ", "http://localhost:7000", false, m.s.OpenSERPURL)
	}
	return m.askKey(id)
}

func (m *ServicesModel) applyPublicFallback(id string) bool {
	if id == autoFallback {
		m.s.FallbackAsked = m.s.FallbackAsked || m.s.Fallback != "" || m.s.FallbackOff
		m.s.Fallback, m.s.FallbackOff = "", false
		return true
	}
	if id == "" && m.publicSearXNG() {
		m.s.FallbackAsked = m.s.FallbackAsked || !m.s.FallbackOff || m.s.Fallback != ""
		m.s.Fallback, m.s.FallbackOff = "", true
		return true
	}
	return false
}

// fallbackAddress takes the address typed for the fallback.
func (m ServicesModel) fallbackAddress(v string) (tea.Model, tea.Cmd) {
	switch m.step {
	case svcSearXNGURL:
		m.s.SearXNGURL, m.s.SearXNGUnset, m.s.Docker = v, false, false
	case svcDegoogURL:
		m.s.DegoogURL = v
	default:
		m.s.OpenSERPURL = v
	}
	m.s.FallbackAsked, m.s.FallbackURL = true, true
	return m.afterEngine()
}

func (m ServicesModel) needScraper() bool {
	if m.s.Engine == "off" {
		return false
	}
	if m.opts.Scraper {
		return true
	}
	switch m.s.Scraper {
	case "", "none":
		return inline(m.s.Engine)
	case "direct":
		// The built-in reader needs nothing: taken for a hosted service
		// with no key, it reopened the reader picker on every engine change.
		return false
	case "firecrawl":
		// A self-hosted Firecrawl needs no key; the hosted one does.
		return m.s.FirecrawlURL == "" || (m.hostedFirecrawl() && !m.hasKey("firecrawl"))
	}
	return !m.hasKey(m.s.Scraper)
}

func (m ServicesModel) hostedFirecrawl() bool {
	return m.s.FirecrawlURL != "" && strings.EqualFold(strings.TrimRight(m.s.FirecrawlURL, "/"), m.opts.FirecrawlURL)
}

func (m ServicesModel) scraperItems() []item {
	none := item{id: "none", title: "no page extraction",
		detail: "claims are checked against search snippets, never the full page"}
	if inline(m.s.Engine) {
		none.title = "no additional page extraction"
		none.detail = serviceName(m.s.Engine) + "'s results bring their pages' text; one without it stays a snippet"
	}
	return []item{
		{id: "direct", title: "built-in page reader", detail: "free; reads HTML and text-based PDFs; JavaScript pages keep their snippets"},
		none,
		{id: "firecrawl", title: "Firecrawl, self-hosted",
			detail: "free; adds JavaScript pages and complex PDFs; to set up: docs/services.md"},
		{id: "firecrawl-hosted", title: "Firecrawl, hosted", mark: m.opts.KeyMark("firecrawl", m.opts.FirecrawlURL),
			detail: "firecrawl.dev; needs a key"},
		{id: "exa", title: "Exa", mark: m.opts.KeyMark("exa", m.opts.ExaURL),
			detail: "hosted, about $0.001 a page; needs a key"},
		{id: "tavily", title: "Tavily", mark: m.opts.KeyMark("tavily", m.opts.TavilyURL),
			detail: "hosted, one credit per five pages; needs a key"},
	}
}

// currentScraper is the row to highlight: what reads pages now, or with
// nothing chosen and a hosted engine, that engine.
func (m ServicesModel) currentScraper() string {
	switch m.s.Scraper {
	case "":
		if inline(m.s.Engine) {
			return m.s.Engine
		}
		return "direct"
	case "firecrawl":
		if m.hostedFirecrawl() {
			return "firecrawl-hosted"
		}
	}
	return m.s.Scraper
}

func (m ServicesModel) scraperStep() (tea.Model, tea.Cmd) {
	m.step, m.inScraper, m.s.ScraperAsked = svcScraper, true, true
	m.list = newPlainList(m.scraperItems())
	m.list.selectID(m.currentScraper())
	return m, nil
}

func (m ServicesModel) scraperChosen(id string) (tea.Model, tea.Cmd) {
	switch id {
	case "none", "direct":
		m.s.Scraper = id
		return m.finish()
	case "firecrawl":
		prefill := m.s.FirecrawlURL
		if m.currentScraper() == "firecrawl-hosted" {
			prefill = ""
		}
		m.s.Scraper = "firecrawl"
		return m.ask(svcFirecrawlURL, "address: ", "http://localhost:3002", false, prefill)
	case "firecrawl-hosted":
		m.s.Scraper, m.s.FirecrawlURL = "firecrawl", m.opts.FirecrawlURL
		return m.askKey("firecrawl")
	}
	m.s.Scraper = id
	return m.askKey(id)
}

// askKey asks for a service's key, unless one was typed for it already
// (Exa as engine, then as scraper). A stored or environment key is kept by
// pressing Enter; a new one replaces it.
func (m ServicesModel) askKey(service string) (tea.Model, tea.Cmd) {
	if m.typedKey(service) {
		return m.next()
	}
	m.keyFor = service
	hint := "paste your " + serviceName(service) + " API key"
	switch mark := m.opts.KeyMark(service, m.baseURL(service)); mark {
	case "":
	case MarkEnv:
		hint = "Enter uses the key from your environment, or paste a new one"
	default:
		hint = "Enter keeps the stored key, or paste a new one"
	}
	return m.ask(svcKey, "key: ", hint, true, "")
}

func (m ServicesModel) ask(s svcStep, prompt, placeholder string, secret bool, value string) (tea.Model, tea.Cmd) {
	in := newInput()
	in.Prompt, in.Placeholder = prompt, placeholder
	in.SetWidth(inputWidth)
	if secret {
		in.EchoMode, in.EchoCharacter = textinput.EchoPassword, '*'
	}
	in.SetValue(value)
	m.step, m.input, m.err = s, in, nil
	return m, m.input.Focus()
}

// next is the step after a finished one.
func (m ServicesModel) next() (tea.Model, tea.Cmd) {
	if m.inScraper {
		return m.finish()
	}
	return m.afterEngine()
}

func (m ServicesModel) finish() (tea.Model, tea.Cmd) {
	m.step = svcDone
	return m, tea.Quit
}

// Init implements tea.Model.
func (m ServicesModel) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m ServicesModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && (k.String() == "ctrl+c" || k.String() == "esc") {
		m.quit = true
		return m, tea.Quit
	}
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.width = ws.Width
		return m, nil
	}
	switch m.step {
	case svcEngine, svcFallback, svcScraper:
		if !enter(msg) {
			var cmd tea.Cmd
			m.list, cmd = m.list.update(msg)
			return m, cmd
		}
		it, ok := m.list.selected()
		if !ok {
			return m, nil
		}
		switch m.step {
		case svcEngine:
			return m.engineChosen(it.id)
		case svcFallback:
			return m.fallbackChosen(it.id)
		}
		return m.scraperChosen(it.id)
	case svcSearXNGURL, svcDegoogURL, svcOpenSERPURL, svcFirecrawlURL, svcKey:
		if !enter(msg) {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		return m.entered(strings.TrimSpace(m.input.Value()))
	}
	return m, nil
}

func (m ServicesModel) entered(v string) (tea.Model, tea.Cmd) {
	switch m.step {
	case svcSearXNGURL:
		if m.inFallback && strings.EqualFold(v, "auto") {
			return m.fallbackAddress("auto")
		}
		if err := checkURLs(v); err != nil {
			m.err = err
			return m, nil
		}
		if m.inFallback {
			return m.fallbackAddress(v)
		}
		m.s.Engine, m.s.SearXNGURL, m.s.Docker = "searxng", v, false
		return m.afterEngine()
	case svcDegoogURL, svcOpenSERPURL:
		if err := checkOneURL(v); err != nil {
			m.err = err
			return m, nil
		}
		v = strings.TrimRight(v, "/")
		if m.inFallback {
			return m.fallbackAddress(v)
		}
		m.s.Docker = false
		if m.step == svcDegoogURL {
			m.s.Engine, m.s.DegoogURL = "degoog", v
		} else {
			m.s.Engine, m.s.OpenSERPURL = "openserp", v
		}
		return m.afterEngine()
	case svcFirecrawlURL:
		if err := checkOneURL(v); err != nil {
			m.err = err
			return m, nil
		}
		m.s.FirecrawlURL = strings.TrimRight(v, "/")
		return m.finish()
	}
	if v == "" && !m.hasKey(m.keyFor) {
		m.err = errors.New(serviceName(m.keyFor) + " needs a key")
		return m, nil
	}
	if v != "" {
		m.s.Keys[m.keyFor] = auth.Credential{Key: v, BaseURL: m.baseURL(m.keyFor)}
	}
	return m.next()
}

func checkOneURL(v string) error {
	if checkURLs(v) != nil || strings.Contains(v, ",") {
		return errors.New("want one http:// or https:// address")
	}
	return nil
}

// checkURLs accepts one http(s) address or several separated by commas.
func checkURLs(v string) error {
	if v == "" {
		return errors.New("want an http:// or https:// address")
	}
	for u := range strings.SplitSeq(v, ",") {
		u = strings.TrimSpace(u)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return errors.New("want http:// or https:// addresses, separated by commas")
		}
	}
	return nil
}

// View implements tea.Model.
func (m ServicesModel) View() tea.View {
	if m.step == svcDone || m.quit {
		return tea.NewView("")
	}
	var b strings.Builder
	title, about := m.heading()
	b.WriteString(m.st.title.Render("deep-research · " + title))
	b.WriteString("\n")
	if about != "" {
		// The terminal cuts a line wider than itself, and these sentences
		// are longer than 80 columns.
		if m.width > 0 {
			about = Hang(about, m.width, 0)
		}
		b.WriteString(m.st.dim.Render(about))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	switch m.step {
	case svcEngine, svcFallback, svcScraper:
		b.WriteString(m.list.view(m.st, m.width))
	case svcKey:
		b.WriteString(m.input.View())
		b.WriteString("\n")
		b.WriteString(m.st.dim.Render("  saved to auth.json, readable only by you"))
		b.WriteString("\n")
	default:
		b.WriteString(m.input.View())
		b.WriteString("\n")
	}
	if m.err != nil {
		b.WriteString("\n")
		b.WriteString(m.st.err.Render(m.err.Error()))
		b.WriteString("\n")
	}
	help := "enter confirm · esc quit"
	if m.step == svcEngine || m.step == svcFallback || m.step == svcScraper {
		help = "↑/↓ move · enter select · esc quit"
	}
	b.WriteString("\n")
	b.WriteString(m.st.dim.Render(help))
	b.WriteString("\n")
	return tea.NewView(b.String())
}

func (m ServicesModel) heading() (title, about string) {
	switch m.step {
	case svcEngine:
		return "web search", "Where research looks for sources."
	case svcFallback:
		return "when that search fails", "An engine to ask when the first is refused, rate-limited or down. Optional."
	case svcScraper:
		return "page extraction", "What reads each search result's page, so a claim is checked against the page itself."
	case svcSearXNGURL:
		if m.inFallback {
			return "SearXNG as the fallback", "Your instance's address, or auto for public ones, where third parties see the queries."
		}
		return "your SearXNG", "Its JSON API should be on; an instance without it is read through its result page."
	case svcDegoogURL:
		return "your degoog", "It needs at least one web engine, installed from its own store."
	case svcOpenSERPURL:
		return "your OpenSERP", "It asks DuckDuckGo, then Google; openserp_engines in config.yaml changes that."
	case svcFirecrawlURL:
		return "your Firecrawl", ""
	}
	if m.refused {
		return serviceName(m.keyFor) + " API key", "It refused the search without a valid key. Copy it from degoog's Settings, Server, API key."
	}
	return serviceName(m.keyFor) + " API key", ""
}

// NewDegoogKey asks for the key of the degoog at s's address, which refused
// a search: a key typed or stored for it before is not one to keep.
func NewDegoogKey(s Services) ServicesModel {
	keys := maps.Clone(s.Keys)
	delete(keys, "degoog")
	s.Keys = keys
	m := NewServices(ServiceOptions{Current: s})
	// NewServices opened the scraper step, which marks it asked: a scraper
	// the environment set for this shell was then saved with the key.
	m.s.SearchAsked, m.s.ScraperAsked = s.SearchAsked, s.ScraperAsked
	m.inScraper, m.refused, m.keyFor = true, true, "degoog"
	next, _ := m.ask(svcKey, "key: ", "paste your degoog API key", true, "")
	return next.(ServicesModel)
}

// RunDegoogKey is NewDegoogKey on the terminal; ok is false when the user
// quit.
func RunDegoogKey(ctx context.Context, s Services) (Services, bool, error) {
	return runServices(ctx, NewDegoogKey(s))
}

// RunServices shows the search steps on the terminal and returns what was
// chosen; ok is false when the user quit.
func RunServices(ctx context.Context, opts ServiceOptions) (Services, bool, error) {
	return runServices(ctx, NewServices(opts))
}

func runServices(ctx context.Context, m ServicesModel) (Services, bool, error) {
	final, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	if err != nil {
		return Services{}, false, err
	}
	s, ok := final.(ServicesModel).Result()
	return s, ok, nil
}
