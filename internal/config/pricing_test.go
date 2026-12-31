package config

import (
	"fmt"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

func TestPricingKeys(t *testing.T) {
	cfg := loadIn(t, "")
	if len(cfg.ModelPricing) != 0 || cfg.SearchPricing[tools.EngineExa] != (tools.PaidRates{Search: 0.007, Page: 0.001}) {
		t.Errorf("defaults: %+v, %+v", cfg.ModelPricing, cfg.SearchPricing)
	}
	const yaml = `
model_pricing:
  Lab/Atlas-5.3: {input: 1, output: 2.5, cached_input: 0}
  custom:atlas: {input: 3, output: 4}
search_pricing:
  brave: {search: 0}
  exa: {page: 0.002}
`
	cfg = loadIn(t, yaml)
	if got := cfg.ModelPricing["lab/atlas-5.3"]; got != (agent.Pricing{InPer1M: 1, OutPer1M: 2.5, CachedKnown: true}) {
		t.Errorf("a model ID with dots and capitals: %+v", got)
	}
	if got := cfg.ModelPricing["custom:atlas"]; got != (agent.Pricing{InPer1M: 3, OutPer1M: 4}) {
		t.Errorf("provider:model: %+v", got)
	}
	if s := cfg.SearchPricing; s["brave"].Search != 0 || s["exa"] != (tools.PaidRates{Search: 0.007, Page: 0.002}) || s["tavily"].Search != 0.008 {
		t.Errorf("search rates = %+v", s)
	}
	// The variable replaces the file's map whole. A name viper could take for
	// a phase model's variable is not one.
	t.Setenv("DEEP_RESEARCH_MODEL_PRICING", `{"Other": {"input": 7, "output": 8}}`)
	t.Setenv("DEEP_RESEARCH_SEARCH_PRICING", `{"tavily": {"search": 0.005}}`)
	cfg = loadIn(t, yaml)
	if len(cfg.ModelPricing) != 1 || cfg.ModelPricing["other"].InPer1M != 7 {
		t.Errorf("environment: %+v", cfg.ModelPricing)
	}
	if s := cfg.SearchPricing; s["tavily"].Search != 0.005 || s["brave"].Search != 0.005 {
		t.Errorf("environment: %+v", s)
	}
}

func TestPricingKeysRefuseNonsense(t *testing.T) {
	for _, c := range []struct{ key, json string }{
		{"model_pricing", `{"m": {"input": -1, "output": 2}}`},
		{"model_pricing", `{"m": {"input": 1}}`},
		{"model_pricing", `{"m": {"input": 1, "output": 2, "cached": 1}}`},
		{"model_pricing", `{"m": {"input": "1", "output": 2}}`},
		{"model_pricing", `{"m": 3}`},
		{"model_pricing", `[1]`},
		{"model_pricing", `m=1/2`},
		{"search_pricing", `{"brave": {"page": 0.1}}`},
		{"search_pricing", `{"bing": {"search": 0.1}}`},
		{"search_pricing", `{"exa": {"search": -0.1}}`},
	} {
		t.Run(c.key+" "+c.json, func(t *testing.T) {
			inspectDir(t)
			t.Setenv(envVar(c.key), c.json)
			_, err := LoadSettings()
			if err == nil || !strings.Contains(err.Error(), c.key) || !strings.Contains(err.Error(), envVar(c.key)) {
				t.Errorf("err = %v, want one naming the key and its variable", err)
			}
		})
	}
}

// The user's price wins over the catalog's, and holds where a plan pays; the
// one that names the provider wins over the model's.
func TestPriceOf(t *testing.T) {
	ps := []catalog.Provider{
		{ID: "router", BaseURL: "https://router.example/v1", Models: []catalog.Model{{ID: "M", CostIn: 1, CostOut: 4}}},
		{ID: "minimax", BaseURL: "https://plan.example/v1", Models: []catalog.Model{{ID: "M", CostIn: 1, CostOut: 4}}},
	}
	set := map[string]agent.Pricing{"m": {InPer1M: 7, OutPer1M: 7}, "router:m": {InPer1M: 8, OutPer1M: 8}, "custom:m": {InPer1M: 9, OutPer1M: 9}}
	idOnly := map[string]agent.Pricing{"m": set["m"]}
	for _, c := range []struct {
		name     string
		set      map[string]agent.Pricing
		url, key string
		want     float64
	}{
		{"catalog", nil, "https://router.example/v1", "", 1},
		{"model ID", idOnly, "https://router.example/v1", "", 7},
		{"provider:model", set, "https://router.example", "", 8},
		{"custom endpoint", set, "http://localhost:1234/v1", "", 9},
		{"uncatalogued", idOnly, "http://localhost:1234/v1", "", 7},
		{"plan's key", nil, "https://plan.example/v1", "sk-cp-x", 0},
		{"plan's key, priced", idOnly, "https://plan.example/v1", "sk-cp-x", 7},
	} {
		if got := PriceOf(c.set, ps, c.url, "M", c.key); got.InPer1M != c.want {
			t.Errorf("%s: %+v, want %v in", c.name, got, c.want)
		}
	}
}

// drsh config shows each rate in force and what set it.
func TestInspectShowsPricing(t *testing.T) {
	dir := inspectDir(t)
	writeFile(t, dir+"/config.yaml", "model_pricing:\n  m: {input: 1, output: 2}\nsearch_pricing:\n  brave: {search: 0}\n")
	t.Setenv("DEEP_RESEARCH_SEARCH_PRICING", `{"exa": {"search": 0.006}}`)
	in, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]string{}
	for _, s := range in.Settings {
		shown[s.Key] = fmt.Sprint(s.Value)
	}
	if got := shown["model_pricing"]; got != "m $1 in, $2 out per 1M tokens (config.yaml)" {
		t.Errorf("model_pricing = %q", got)
	}
	for _, want := range []string{"exa $0.006/search (DEEP_RESEARCH_SEARCH_PRICING), $0.001/page (default)", "brave $0.005/search (default)", "firecrawl $0.002/page (default)"} {
		if !strings.Contains(shown["search_pricing"], want) {
			t.Errorf("search_pricing = %q, lacks %q", shown["search_pricing"], want)
		}
	}
	for _, e := range in.Environment {
		if e.Setting == "search_pricing" && (e.Replaces == nil || !strings.Contains(e.Replaces.Value, "brave")) {
			t.Errorf("the file's rates it replaces are not named: %+v", e)
		}
	}
}
