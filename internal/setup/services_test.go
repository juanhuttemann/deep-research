package setup

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/juanhuttemann/deep-research/internal/auth"
)

func driveSvc(t *testing.T, m ServicesModel, msgs ...tea.Msg) ServicesModel {
	t.Helper()
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		m = next.(ServicesModel)
	}
	return m
}

func svcOpts(cur Services, search, scraper bool) ServiceOptions {
	return ServiceOptions{Current: cur, Search: search, Scraper: scraper,
		LocalSearXNG: "http://localhost:8888", ExaURL: "https://api.exa.ai", TavilyURL: "https://api.tavily.com", BraveURL: "https://api.search.brave.com/res/v1",
		FirecrawlURL: "https://api.firecrawl.dev"}
}

// moveTo goes to the top, then presses down until the highlighted row is id.
func moveTo(t *testing.T, m ServicesModel, id string) ServicesModel {
	t.Helper()
	for range 10 {
		m = driveSvc(t, m, tea.KeyPressMsg{Code: tea.KeyUp})
	}
	for range 10 {
		if it, ok := m.list.selected(); ok && it.id == id {
			return m
		}
		m = driveSvc(t, m, downKey)
	}
	t.Fatalf("no row %q", id)
	return m
}

var public = Services{Engine: "searxng", SearXNGURL: "auto"}

// TestSearchStartsOnTheCurrentChoice: a rerun is Enter to keep.
func TestSearchStartsOnTheCurrentChoice(t *testing.T) {
	m := NewServices(svcOpts(Services{Engine: "searxng", SearXNGURL: "http://box:8888"}, true, false))
	if it, _ := m.list.selected(); it.id != "own" {
		t.Errorf("highlighted %q, want own", it.id)
	}
	m = driveSvc(t, m, enterKey)
	if m.step != svcSearXNGURL || m.input.Value() != "http://box:8888" {
		t.Fatalf("step %d, address %q", m.step, m.input.Value())
	}
	m = driveSvc(t, m, enterKey)
	s, ok := m.Result()
	if !ok || s.SearXNGURL != "http://box:8888" || !s.SearchAsked || s.ScraperAsked {
		t.Errorf("result %+v, %v", s, ok)
	}
}

// TestHostedEngineOffersItsOwnScraper: switching search to Exa with nothing
// reading pages asks for the key once and goes on to page extraction, with
// Exa highlighted and its key not asked again.
func TestHostedEngineOffersItsOwnScraper(t *testing.T) {
	m := NewServices(svcOpts(public, true, false))
	m = driveSvc(t, moveTo(t, m, "exa"), enterKey)
	if m.step != svcKey || m.keyFor != "exa" {
		t.Fatalf("step %d for %q, want Exa's key", m.step, m.keyFor)
	}
	m = driveSvc(t, m, enterKey)
	if m.err == nil {
		t.Error("an empty key was taken for a service with none")
	}
	m = driveSvc(t, m, append(typed("exa-1"), enterKey)...)
	if m.step != svcScraper {
		t.Fatalf("step %d, want the scraper", m.step)
	}
	if it, _ := m.list.selected(); it.id != "exa" {
		t.Errorf("highlighted %q, want exa", it.id)
	}
	m = driveSvc(t, m, enterKey)
	s, ok := m.Result()
	if !ok || s.Engine != "exa" || s.Scraper != "exa" || s.Keys["exa"].Key != "exa-1" || !s.ScraperAsked {
		t.Errorf("result %+v, %v", s, ok)
	}
}

// TestBraveAsksOnlyItsKey: Brave brings no page text, so like SearXNG it
// leaves page reading to the scraper already set and does not ask about it;
// it is not offered as a scraper.
func TestBraveAsksOnlyItsKey(t *testing.T) {
	m := driveSvc(t, moveTo(t, NewServices(svcOpts(public, true, false)), "brave"), enterKey)
	if m.step != svcKey || m.keyFor != "brave" {
		t.Fatalf("step %d for %q, want Brave's key", m.step, m.keyFor)
	}
	m = driveSvc(t, m, append(typed("brave-1"), enterKey)...)
	s, ok := m.Result()
	if !ok || s.Engine != "brave" || s.ScraperAsked || s.Keys["brave"].Key != "brave-1" ||
		s.Keys["brave"].BaseURL != "https://api.search.brave.com/res/v1" {
		t.Errorf("result %+v, %v", s, ok)
	}
	for _, it := range NewServices(svcOpts(public, false, true)).scraperItems() {
		if it.id == "brave" {
			t.Error("Brave offered as a scraper")
		}
	}
}

// TestSearchLeavesAWorkingScraperAlone: a scraper that still works is not
// asked about when only search changes.
func TestSearchLeavesAWorkingScraperAlone(t *testing.T) {
	cur := Services{Engine: "searxng", SearXNGURL: "auto", Scraper: "firecrawl", FirecrawlURL: "http://fc:3002"}
	m := driveSvc(t, moveTo(t, NewServices(svcOpts(cur, true, false)), "docker"), enterKey)
	s, ok := m.Result()
	if !ok || !s.Docker || s.SearXNGURL != "http://localhost:8888" || s.ScraperAsked || s.Scraper != "firecrawl" {
		t.Errorf("result %+v, %v", s, ok)
	}
}

// TestEngineChangeKeepsTheBuiltInReader: the built-in reader works behind
// any engine and needs no key, so changing the engine does not ask about it.
func TestEngineChangeKeepsTheBuiltInReader(t *testing.T) {
	for _, id := range []string{"brave", "docker"} {
		cur := Services{Engine: "searxng", SearXNGURL: "auto", Scraper: "direct"}
		m := driveSvc(t, moveTo(t, NewServices(svcOpts(cur, true, false)), id), enterKey)
		if id == "brave" {
			m = driveSvc(t, m, append(typed("brave-1"), enterKey)...)
		}
		s, ok := m.Result()
		if !ok || s.ScraperAsked || s.Scraper != "direct" {
			t.Errorf("%s: result %+v, %v (step %d)", id, s, ok, m.step)
		}
	}
}

// The picker said the built-in reader leaves PDFs to their snippets after it
// had learned to read them, a reason to install Firecrawl that was not one.
// The line must also fit 80 columns: the picker does not wrap.
func TestBuiltInReaderSaysItReadsPDFs(t *testing.T) {
	m := moveTo(t, NewServices(svcOpts(Services{Engine: "searxng", SearXNGURL: "auto"}, false, true)), "direct")
	it, _ := m.list.selected()
	if want := "free; reads HTML and text-based PDFs; JavaScript pages keep their snippets"; it.detail != want {
		t.Errorf("built-in reader detail = %q, want %q", it.detail, want)
	}
	for line := range strings.SplitSeq(m.View().Content, "\n") {
		if strings.Contains(line, it.detail) && lipgloss.Width(line) > 80 {
			t.Errorf("built-in reader line is %d columns wide, want at most 80", lipgloss.Width(line))
		}
	}
}

// The picker sold self-hosted Firecrawl as "full page text", which the
// built-in reader above it gives too, so nothing said why to run it. The line
// must fit 80 columns, or the picker cuts the pointer to the guide at its end.
func TestSelfHostedFirecrawlSaysWhatItAdds(t *testing.T) {
	m := moveTo(t, NewServices(svcOpts(Services{Engine: "searxng", SearXNGURL: "auto"}, false, true)), "firecrawl")
	it, _ := m.list.selected()
	if want := "free; adds JavaScript pages and complex PDFs; to set up: docs/services.md"; it.detail != want {
		t.Errorf("self-hosted Firecrawl detail = %q, want %q", it.detail, want)
	}
	shown := false
	for line := range strings.SplitSeq(m.View().Content, "\n") {
		if !strings.Contains(line, it.detail) {
			continue
		}
		shown = true
		if lipgloss.Width(line) > 80 {
			t.Errorf("self-hosted Firecrawl line is %d columns wide, want at most 80", lipgloss.Width(line))
		}
	}
	if !shown {
		t.Error("the picker does not show the self-hosted Firecrawl detail on one line")
	}
}

// TestSearchOffSkipsTheScraper: with no search the URLs the model suggests
// are fetched by the scraper already set, the built-in reader by default, so the
// full setup does not ask, and the scraper setting is left as it was.
func TestSearchOffSkipsTheScraper(t *testing.T) {
	cur := Services{Engine: "searxng", SearXNGURL: "auto", Scraper: "firecrawl", FirecrawlURL: "http://fc:3002"}
	m := driveSvc(t, moveTo(t, NewServices(svcOpts(cur, true, true)), "off"), enterKey)
	s, ok := m.Result()
	if !ok || s.Engine != "off" || s.ScraperAsked || s.FirecrawlURL != "http://fc:3002" {
		t.Errorf("result %+v, %v", s, ok)
	}
}

// TestStoredKeyIsKeptWithEnter: a service with a key stored is chosen
// without typing it again.
func TestStoredKeyIsKeptWithEnter(t *testing.T) {
	opts := svcOpts(public, false, true)
	opts.KeyMark = func(service, _ string) string {
		if service == "tavily" {
			return MarkStored
		}
		return ""
	}
	m := driveSvc(t, moveTo(t, NewServices(opts), "tavily"), enterKey, enterKey)
	s, ok := m.Result()
	if !ok || s.Scraper != "tavily" || len(s.Keys) != 0 {
		t.Errorf("result %+v, %v", s, ok)
	}
}

func TestQuitChoosesNothing(t *testing.T) {
	m := driveSvc(t, NewServices(svcOpts(public, true, true)), tea.KeyPressMsg{Code: tea.KeyEscape})
	if _, ok := m.Result(); ok {
		t.Error("esc returned a choice")
	}
}

// TestKeepRowKeepsTheModel: setup's picker opens on the model runs use now,
// and Enter keeps it without a check or a save.
func TestKeepRowKeepsTheModel(t *testing.T) {
	checked := false
	opts := Options{Providers: providers, Keep: "localhost · qwen"}
	opts.Check = func(ctx context.Context, sel auth.Selection, key string) (string, error) {
		checked = true
		return "", nil
	}
	m := drive(t, New(opts), enterKey)
	res, ok := m.Result()
	if !ok || !res.Keep || res.Selection.Model != "" || checked {
		t.Errorf("result %+v, %v, checked %v", res, ok, checked)
	}
}

// TestHostedFirecrawlWithoutAKeyIsAsked: after `logout firecrawl` the hosted
// Firecrawl has no key, and setup search offers the step that takes one.
func TestHostedFirecrawlWithoutAKeyIsAsked(t *testing.T) {
	cur := Services{Engine: "searxng", SearXNGURL: "auto", Scraper: "firecrawl", FirecrawlURL: "https://api.firecrawl.dev"}
	m := driveSvc(t, NewServices(svcOpts(cur, true, false)), enterKey)
	if m.step != svcScraper {
		t.Errorf("step %d, want the scraper", m.step)
	}
	cur.FirecrawlURL = "http://localhost:3002"
	m = driveSvc(t, NewServices(svcOpts(cur, true, false)), enterKey)
	if _, ok := m.Result(); !ok {
		t.Error("a keyless self-hosted Firecrawl was asked about")
	}
}

// TestEditKeepsTypedKeys: going back from the review to edit does not lose
// a key typed the first time round.
func TestEditKeepsTypedKeys(t *testing.T) {
	cur := Services{Engine: "exa", Scraper: "exa", Keys: map[string]auth.Credential{"exa": {Key: "exa-1", BaseURL: "https://api.exa.ai"}},
		SearchAsked: true}
	m := driveSvc(t, NewServices(svcOpts(cur, true, false)), enterKey)
	s, ok := m.Result()
	if !ok || s.Keys["exa"].Key != "exa-1" {
		t.Errorf("result %+v, %v", s, ok)
	}
}

// TestHostedKeyIsNotMovedToAnotherServer: a hosted Firecrawl key typed
// before an edit stays bound to firecrawl.dev when the edit moves Firecrawl
// to a server of the reader's own, and choosing hosted again asks for no key.
func TestHostedKeyIsNotMovedToAnotherServer(t *testing.T) {
	m := NewServices(svcOpts(public, false, true))
	m = driveSvc(t, moveTo(t, m, "firecrawl-hosted"), enterKey)
	m = driveSvc(t, m, append(typed("fc-1"), enterKey)...)
	first, ok := m.Result()
	if !ok || first.Keys["firecrawl"].BaseURL != "https://api.firecrawl.dev" {
		t.Fatalf("first pass %+v, %v", first, ok)
	}
	// The review's edit: back to the scraper, now self-hosted.
	m = NewServices(svcOpts(first, false, true))
	m = driveSvc(t, moveTo(t, m, "firecrawl"), enterKey)
	m.input.SetValue("http://localhost:3002")
	m = driveSvc(t, m, enterKey)
	s, ok := m.Result()
	if !ok || s.FirecrawlURL != "http://localhost:3002" || s.Keys["firecrawl"].BaseURL != "https://api.firecrawl.dev" {
		t.Errorf("after edit %+v, %v", s, ok)
	}
	if m.typedKey("firecrawl") {
		t.Error("the hosted key counts as the self-hosted server's")
	}
}

// TestHostedEngineDropsTheLocalSearXNG: switching from a local SearXNG in
// Docker to Exa or to no search writes no Docker files.
func TestHostedEngineDropsTheLocalSearXNG(t *testing.T) {
	cur := Services{Engine: "searxng", SearXNGURL: "http://localhost:8888", Docker: true, Scraper: "none"}
	for _, id := range []string{"exa", "off"} {
		m := driveSvc(t, moveTo(t, NewServices(svcOpts(cur, true, false)), id), enterKey)
		if id == "exa" {
			m = driveSvc(t, m, append(typed("exa-1"), enterKey, enterKey)...)
		}
		if s, ok := m.Result(); !ok || s.Docker {
			t.Errorf("%s: %+v, %v", id, s, ok)
		}
	}
}

// TestSearchScreensFit80Columns: the sentence under a title was written as
// one line, and an 80-column terminal cut the scraper's at "the page its"
// and the SearXNG address's before its last word. Every line of every
// search and scraper screen must fit, and the sentence must be there whole.
func TestSearchScreensFit80Columns(t *testing.T) {
	size := tea.WindowSizeMsg{Width: 80, Height: 24}
	start := func(cur Services, search, scraper bool) ServicesModel {
		return driveSvc(t, NewServices(svcOpts(cur, search, scraper)), size)
	}
	ownSearXNG := Services{Engine: "searxng", SearXNGURL: "http://box:8888"}
	screens := map[string]ServicesModel{
		"engine":           start(public, true, false),
		"scraper":          start(public, false, true),
		"scraper with exa": start(Services{Engine: "exa"}, false, true),
		"searxng address":  driveSvc(t, start(ownSearXNG, true, false), enterKey),
		"degoog address":   driveSvc(t, moveTo(t, start(public, true, false), "degoog"), enterKey),
		"degoog key":       driveSvc(t, NewDegoogKey(Services{Engine: "degoog", DegoogURL: "http://box:4444"}), size),
		"exa key":          driveSvc(t, moveTo(t, start(public, true, false), "exa"), enterKey, enterKey),
		"firecrawl address": driveSvc(t, moveTo(t, start(public, false, true), "firecrawl"),
			enterKey),
		"fallback":         driveSvc(t, atFallback(t, ownSearXNG), size),
		"searxng fallback": driveSvc(t, atSearXNGFallback(t, Services{SearXNGURL: "auto"}), size),
	}
	for name, m := range screens {
		view := m.View().Content
		for line := range strings.SplitSeq(view, "\n") {
			if w := lipgloss.Width(line); w > 80 {
				t.Errorf("%s: line is %d columns wide, want at most 80: %q", name, w, line)
			}
		}
		_, about := m.heading()
		if got := strings.Join(strings.Fields(ansi.Strip(view)), " "); !strings.Contains(got, about) {
			t.Errorf("%s: the sentence under the title is not shown whole: %q", name, view)
		}
	}
}

// TestDegoogAsksOnlyItsAddress: most degoogs have no key, so the steps do
// not ask for one; the SearXNG address chosen before is left as it was.
func TestDegoogAsksOnlyItsAddress(t *testing.T) {
	m := driveSvc(t, moveTo(t, NewServices(svcOpts(Services{Engine: "searxng", SearXNGURL: "auto", Scraper: "direct"}, true, false)), "degoog"), enterKey)
	m = driveSvc(t, m, append(typed("box:4444"), enterKey)...)
	if m.err == nil {
		t.Error("an address without http:// was taken")
	}
	m.input.SetValue("http://box:4444/")
	m = driveSvc(t, m, enterKey)
	s, ok := m.Result()
	if !ok || s.Engine != "degoog" || s.DegoogURL != "http://box:4444" || s.SearXNGURL != "auto" || len(s.Keys) != 0 {
		t.Errorf("%+v, %v", s, ok)
	}
	// A rerun starts on it.
	again := NewServices(svcOpts(s, true, false))
	if it, _ := again.list.selected(); it.id != "degoog" {
		t.Errorf("rerun starts on %q", it.id)
	}
}

// TestDegoogKeyPromptAsksNoOtherSection: the prompt marked the scraper as
// asked, so saving the key wrote a scraper set only for this shell.
func TestDegoogKeyPromptAsksNoOtherSection(t *testing.T) {
	for _, scraper := range []bool{false, true} {
		m := NewDegoogKey(Services{SearchAsked: true, ScraperAsked: scraper, Engine: "degoog", DegoogURL: "http://box:4444", Scraper: "none"})
		s, ok := driveSvc(t, m, append(typed("k"), enterKey)...).Result()
		if !ok || !s.SearchAsked || s.ScraperAsked != scraper || s.Scraper != "none" {
			t.Errorf("scraper asked %v: %+v, %v", scraper, s, ok)
		}
	}
}

// TestRefusedDegoogKeyIsAskedAgain: once degoog refused a search, a key is
// typed for its address; the refused one is not kept with Enter.
func TestRefusedDegoogKeyIsAskedAgain(t *testing.T) {
	old := Services{Engine: "degoog", DegoogURL: "http://box:4444",
		Keys: map[string]auth.Credential{"degoog": {Key: "wrong", BaseURL: "http://box:4444"}}}
	m := driveSvc(t, NewDegoogKey(old), enterKey)
	if _, ok := m.Result(); ok || m.err == nil {
		t.Error("Enter kept the refused key")
	}
	m = driveSvc(t, m, append(typed("right"), enterKey)...)
	s, ok := m.Result()
	if !ok || s.Keys["degoog"] != (auth.Credential{Key: "right", BaseURL: "http://box:4444"}) {
		t.Errorf("%+v, %v", s.Keys, ok)
	}
	if old.Keys["degoog"].Key != "wrong" {
		t.Error("quitting would have lost the draft's key")
	}
}

// TestOpenSERPAsksOnlyItsAddress: it has no key, and the degoog address set
// before is left as it was.
func TestOpenSERPAsksOnlyItsAddress(t *testing.T) {
	m := driveSvc(t, moveTo(t, NewServices(svcOpts(Services{Engine: "degoog", DegoogURL: "http://dg:4444", SearXNGURL: "auto", Scraper: "direct"}, true, false)), "openserp"), enterKey)
	m = driveSvc(t, m, append(typed("http://a:1,http://b:2"), enterKey)...)
	if m.err == nil {
		t.Error("two addresses were taken")
	}
	m.input.SetValue("http://box:7000/")
	m = driveSvc(t, m, enterKey)
	s, ok := m.Result()
	if !ok || s.Engine != "openserp" || s.OpenSERPURL != "http://box:7000" || s.DegoogURL != "http://dg:4444" || len(s.Keys) != 0 {
		t.Errorf("%+v, %v", s, ok)
	}
	again := NewServices(svcOpts(s, true, false))
	if it, _ := again.list.selected(); it.id != "openserp" {
		t.Errorf("rerun starts on %q", it.id)
	}
}

// atFallback is the search step with cur's own SearXNG kept, on to the
// fallback's.
func atFallback(t *testing.T, cur Services) ServicesModel {
	t.Helper()
	o := svcOpts(cur, true, false)
	o.Fallback = true
	m := driveSvc(t, driveSvc(t, NewServices(o), enterKey), enterKey)
	if m.step != svcFallback {
		t.Fatalf("step %d, want the fallback's", m.step)
	}
	return m
}

// The optional fallback step: none by default, one engine with its address,
// and a longer list from config.yaml left alone by Enter.
func TestFallbackStep(t *testing.T) {
	own := Services{Engine: "searxng", SearXNGURL: "http://box:8888", Scraper: "direct"}
	if s, ok := driveSvc(t, atFallback(t, own), enterKey).Result(); !ok || s.Fallback != "" || s.FallbackAsked {
		t.Errorf("Enter chose %+v, %v", s, ok)
	}
	m := driveSvc(t, moveTo(t, atFallback(t, own), "degoog"), enterKey)
	if m.step != svcDegoogURL {
		t.Fatalf("step %d, want degoog's address", m.step)
	}
	m.input.SetValue("http://dg:4444/")
	s, ok := driveSvc(t, m, enterKey).Result()
	if !ok || s.Engine != "searxng" || s.Fallback != "degoog" || s.DegoogURL != "http://dg:4444" || !s.FallbackAsked || !s.FallbackURL {
		t.Errorf("degoog behind SearXNG: %+v, %v", s, ok)
	}
}

func TestFallbackStepKeepsALongerList(t *testing.T) {
	long := Services{Engine: "searxng", SearXNGURL: "http://box:8888", Scraper: "direct", Fallback: "degoog,openserp"}
	if s, ok := driveSvc(t, atFallback(t, long), enterKey).Result(); !ok || s.Fallback != "degoog,openserp" || s.FallbackAsked {
		t.Errorf("a list: %+v, %v", s, ok)
	}
	if s, ok := driveSvc(t, moveTo(t, atFallback(t, long), ""), enterKey).Result(); !ok || s.Fallback != "" || !s.FallbackAsked {
		t.Errorf("cleared: %+v, %v", s, ok)
	}
}

func TestFallbackStepPublicSearXNGNoFallbackTurnsAutoOff(t *testing.T) {
	pub := Services{Engine: "searxng", SearXNGURL: "auto", Scraper: "direct"}
	o := svcOpts(pub, true, false)
	o.Fallback = true
	// Pressing Enter on public SearXNG opens fallbackStep on "automatic (public degoog)".
	fb := driveSvc(t, NewServices(o), enterKey)
	if fb.step != svcFallback {
		t.Fatalf("step %d, want svcFallback", fb.step)
	}
	if s, ok := driveSvc(t, fb, enterKey).Result(); !ok || s.Fallback != "" || s.FallbackOff || s.FallbackAsked {
		t.Errorf("keeping auto: %+v, %v", s, ok)
	}
	// Choosing "no fallback" explicitly marks FallbackAsked and FallbackOff.
	if s, ok := driveSvc(t, moveTo(t, fb, ""), enterKey).Result(); !ok || s.Fallback != "" || !s.FallbackOff || !s.FallbackAsked {
		t.Errorf("turning auto off: %+v, %v", s, ok)
	}
	// Starting with FallbackOff=true and choosing automatic clears it and asks to save.
	off := Services{Engine: "searxng", SearXNGURL: "auto", Scraper: "direct", FallbackOff: true}
	oOff := svcOpts(off, true, false)
	oOff.Fallback = true
	fbOff := driveSvc(t, NewServices(oOff), enterKey)
	if s, ok := driveSvc(t, moveTo(t, fbOff, autoFallback), enterKey).Result(); !ok || s.Fallback != "" || s.FallbackOff || !s.FallbackAsked {
		t.Errorf("re-enabling auto: %+v, %v", s, ok)
	}
}

// atSearXNGFallback is the address of a SearXNG behind a degoog, with cur's
// SearXNG setting.
func atSearXNGFallback(t *testing.T, cur Services) ServicesModel {
	t.Helper()
	cur.Engine, cur.DegoogURL, cur.Scraper = "degoog", "http://dg:4444", "direct"
	m := driveSvc(t, moveTo(t, atFallback(t, cur), "searxng"), enterKey)
	if m.step != svcSearXNGURL {
		t.Fatalf("step %d, want SearXNG's address", m.step)
	}
	return m
}

// The public instances can be the fallback, but only where auto is written:
// the picker cleared one from config.yaml, and refused it typed. As the first
// engine they have their own row, and "my own SearXNG" still wants an address.
func TestSearXNGFallbackTakesAuto(t *testing.T) {
	written := atSearXNGFallback(t, Services{SearXNGURL: "auto"})
	if got := written.input.Value(); got != "auto" {
		t.Errorf("a written auto is offered as %q", got)
	}
	unset := atSearXNGFallback(t, Services{SearXNGURL: "auto", SearXNGUnset: true})
	if got := unset.input.Value(); got != "" {
		t.Errorf("an unset address is offered as %q", got)
	}
	if m := driveSvc(t, unset, enterKey); m.step != svcSearXNGURL || m.err == nil {
		t.Errorf("Enter on an empty address went on to step %d, %v", m.step, m.err)
	}
	unset.input.SetValue("AUTO")
	for name, m := range map[string]ServicesModel{"kept": written, "typed": unset} {
		s, ok := driveSvc(t, m, enterKey).Result()
		if !ok || s.Fallback != "searxng" || s.SearXNGURL != "auto" || s.SearXNGUnset || !s.FallbackAsked || !s.FallbackURL {
			t.Errorf("%s: %+v, %v", name, s, ok)
		}
	}
	own := driveSvc(t, moveTo(t, NewServices(svcOpts(public, true, false)), "own"), enterKey)
	own.input.SetValue("auto")
	if m := driveSvc(t, own, enterKey); m.step != svcSearXNGURL || m.err == nil {
		t.Errorf("my own SearXNG took auto: step %d, %v", m.step, m.err)
	}
}
