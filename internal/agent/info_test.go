package agent

import "testing"

// The page names the model by provider host and the search by engine and page
// source; a base URL's credentials never reach it.
func TestDescribe(t *testing.T) {
	cases := []struct {
		cfg  Config
		want Setup
	}{
		{Config{OpenAIModel: "openrouter/free", OpenAIBaseURL: "https://u:p@openrouter.ai/api/v1", SearXNGURL: "auto", Scraper: "none"},
			Setup{"openrouter/free", "openrouter.ai", "searxng (public instances), then degoog (public instances)", "snippets only", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "openrouter/free", OpenAIBaseURL: "https://u:p@openrouter.ai/api/v1", SearXNGURL: "auto", SearchFallbackOff: true, Scraper: "none"},
			Setup{"openrouter/free", "openrouter.ai", "searxng (public instances)", "snippets only", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "degoog", DegoogURL: "auto", SearXNGURL: "auto"},
			Setup{"m", "x.example", "degoog (public instances)", "direct", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "http://localhost:8000/v1", SearXNGURL: "http://a:8888, http://b",
			FirecrawlURL: "http://localhost:3002"},
			Setup{"m", "", "searxng (a:8888, b)", "firecrawl (localhost:3002)", "", "", "", 0, 0, ""}},
		{Config{Provider: "claude", ClaudeModel: "claude-opus-5-5", AnthropicBaseURL: "https://api.anthropic.com",
			SearchEngine: "exa", ExaAPIKey: "k"},
			Setup{"claude-opus-5-5", "Claude Code, else api.anthropic.com", "exa", "page text included", "", "", "", 0, 0, ""}},
		{Config{Provider: "claude", ClaudeAPIOnly: true, ClaudeModel: "c", AnthropicBaseURL: "https://api.anthropic.com",
			SearchEngine: "tavily", TavilyAPIKey: "k", Scraper: "firecrawl", FirecrawlURL: "https://api.firecrawl.dev"},
			Setup{"c", "api.anthropic.com", "tavily", "firecrawl (api.firecrawl.dev)", "", "", "", 0, 0, ""}},
		// Brave brings snippets: the default reader reads the pages.
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "brave", BraveAPIKey: "k", SearXNGURL: "auto"},
			Setup{"m", "x.example", "brave", "direct", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "degoog", DegoogURL: "http://u:p@box:4444", SearXNGURL: "auto"},
			Setup{"m", "x.example", "degoog (box:4444)", "direct", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "openserp", OpenSERPURL: "http://u:p@box:7000", SearXNGURL: "auto"},
			Setup{"m", "x.example", "openserp (box:7000)", "direct", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "searxng", SearXNGURL: "auto", Scraper: "exa", ExaAPIKey: "k"},
			Setup{"m", "x.example", "searxng (public instances), then degoog (public instances)", "exa", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "off", SearXNGURL: "auto"},
			Setup{"m", "x.example", "off (model suggests URLs)", "direct", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "off", Scraper: "none"},
			Setup{"m", "x.example", "off (model suggests URLs)", "direct", "", "", "", 0, 0, ""}},
		// A fallback with snippets needs a reader, whatever the first engine brings.
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "exa", ExaAPIKey: "k", SearchFallback: "degoog,searxng", DegoogURL: "http://box:4444", SearXNGURL: "http://a:8888"},
			Setup{"m", "x.example", "exa, then degoog (box:4444), then searxng (a:8888)", "direct", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearXNGURL: "auto", SearchFallback: "degoog"},
			Setup{"m", "x.example", "not usable: search setting: search_fallback degoog: set DEGOOG_URL", "none", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearchEngine: "bing"},
			Setup{"m", "x.example", `not usable: search setting: search_engine: unknown "bing" (want searxng, degoog, openserp, exa, tavily, brave or off)`, "none", "", "", "", 0, 0, ""}},
		{Config{OpenAIModel: "m", OpenAIBaseURL: "https://x.example", SearXNGURL: "auto", Scraper: "firecrawl"},
			Setup{"m", "x.example", "searxng (public instances), then degoog (public instances)", "not usable: search setting: scraper firecrawl: set FIRECRAWL_URL", "", "", "", 0, 0, ""}},
	}
	for i, c := range cases {
		got := c.cfg.Describe()
		got.Harness, got.Line = "", "" // TestModelLine's
		got.CostCapNote = ""           // TestDescribeSaysTheCaps's
		if got != c.want {
			t.Errorf("case %d: got %+v, want %+v", i, got, c.want)
		}
	}
}

// The setup says the caps in force, and what a dollar cap would be warned
// with before one is set: a page has to warn when one is typed.
func TestDescribeSaysTheCaps(t *testing.T) {
	c := Config{OpenAIModel: "m", OpenAIBaseURL: "http://127.0.0.1:1/v1", Budget: Budget{MaxTokens: 40000}}
	if s := c.Describe(); s.MaxTokens != 40000 || s.MaxCostUSD != 0 || s.CostNote != "" || s.CostCapNote != UnpricedCapNotice {
		t.Errorf("unpriced, no dollar cap: %+v", s)
	}
	c.Budget.MaxCostUSD, c.Pricing = 0.5, Pricing{InPer1M: 1, OutPer1M: 1}
	if s := c.Describe(); s.MaxCostUSD != 0.5 || s.CostNote != "" || s.CostCapNote != "" {
		t.Errorf("priced: %+v", s)
	}
}

// The Pi extension decided its local-search offer from a full doctor, whose
// query against public instances took up to 40s before the offer showed.
// SearchSource says where searches go from the configuration alone.
func TestSearchSource(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"off", Config{SearchEngine: "off", SearXNGURL: "auto"}, SearchOff},
		{"no url", Config{}, SearchOff},
		{"public", Config{SearXNGURL: "auto"}, SearchPublic},
		{"public, any case", Config{SearchEngine: "SearXNG", SearXNGURL: "AUTO"}, SearchPublic},
		{"configured", Config{SearXNGURL: "http://localhost:8888"}, SearchConfigured},
		{"hosted", Config{SearchEngine: "exa", ExaAPIKey: "k"}, SearchHosted},
		{"brave", Config{SearchEngine: "brave", BraveAPIKey: "k"}, SearchHosted},
		{"degoog", Config{SearchEngine: "degoog", DegoogURL: "http://localhost:4444", SearXNGURL: "auto"}, SearchDegoog},
		{"public degoog", Config{SearchEngine: "degoog", DegoogURL: "auto", SearXNGURL: "auto"}, SearchPublicDegoog},
		{"openserp", Config{SearchEngine: "openserp", OpenSERPURL: "http://localhost:7000", SearXNGURL: "auto"}, SearchOpenSERP},
		{"openserp without its address", Config{SearchEngine: "openserp"}, SearchInvalid},
		{"degoog without its address", Config{SearchEngine: "degoog"}, SearchInvalid},
		{"brave without its key", Config{SearchEngine: "brave"}, SearchInvalid},
		{"hosted without its key", Config{SearchEngine: "tavily"}, SearchInvalid},
		{"unknown engine", Config{SearchEngine: "bing"}, SearchInvalid},
	}
	for _, tc := range cases {
		if got := tc.cfg.SearchSource(); got != tc.want {
			t.Errorf("%s: SearchSource() = %q, want %q", tc.name, got, tc.want)
		}
	}
}
