package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/viper"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

const (
	modelPricingKey  = "model_pricing"
	searchPricingKey = "search_pricing"
	// rateDefault is the source of a rate no setting gives.
	rateDefault = "default"
)

const (
	wantModelPricing  = "want a price per model, each with input, output and optionally cached_input in US dollars per million tokens, 0 or more"
	wantSearchPricing = "want rates per service (exa and tavily: search, page; brave: search; firecrawl: page) in US dollars, 0 or more"
)

// loadPricing reads model_pricing and search_pricing. A value that is not a
// price is refused, not read as 0: a cap would silently count nothing.
func loadPricing(cfg *Config, v *viper.Viper) error {
	models, err := rateMap(v, modelPricingKey, wantModelPricing)
	if err != nil {
		return err
	}
	if cfg.ModelPricing, err = modelPrices(models); err != nil {
		return err
	}
	services, err := rateMap(v, searchPricingKey, wantSearchPricing)
	if err != nil {
		return err
	}
	cfg.SearchPricing, err = searchRates(services)
	cfg.searchRatesSet = services
	return err
}

// rateMap is key's map of named rates: the one in config.yaml, or the JSON of
// its variable, which replaces that whole. Names are in lower case, as viper
// has config.yaml's.
func rateMap(v *viper.Viper, key, want string) (map[string]map[string]float64, error) {
	raw := v.Get(key)
	if s, ok := raw.(string); ok {
		raw = nil
		if s = strings.TrimSpace(s); s != "" && json.Unmarshal([]byte(s), &raw) != nil {
			return nil, rejectedKey(key, "is not JSON", want)
		}
	}
	out, bad, ok := parseRates(raw)
	switch {
	case !ok && bad == "":
		return nil, rejectedKey(key, "is not a map", want)
	case !ok:
		return nil, rejectedKey(key, strconv.Quote(safeText(bad)), want)
	}
	return out, nil
}

// parseRates reads raw as a map of maps of numbers; bad names the entry that
// is not one.
func parseRates(raw any) (out map[string]map[string]float64, bad string, ok bool) {
	if raw == nil {
		return nil, "", true
	}
	entries, isMap := raw.(map[string]any)
	if !isMap {
		return nil, "", false
	}
	out = map[string]map[string]float64{}
	for name, val := range entries {
		fields, isMap := val.(map[string]any)
		key := strings.ToLower(strings.TrimSpace(name))
		if _, twice := out[key]; !isMap || key == "" || twice {
			return nil, name, false
		}
		rates := map[string]float64{}
		for f, n := range fields {
			usd, isRate := rate(n)
			if !isRate {
				return nil, name + "." + f, false
			}
			rates[strings.ToLower(f)] = usd
		}
		out[key] = rates
	}
	return out, "", true
}

// rate is v as an amount of money, false for one that is none.
func rate(v any) (float64, bool) {
	var n float64
	switch v := v.(type) {
	case float64:
		n = v
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	case uint64:
		n = float64(v)
	default:
		return 0, false
	}
	return n, n >= 0 && !math.IsInf(n, 0) // a NaN is not 0 or more
}

func modelPrices(models map[string]map[string]float64) (map[string]agent.Pricing, error) {
	if len(models) == 0 {
		return nil, nil
	}
	out := map[string]agent.Pricing{}
	for _, name := range slices.Sorted(maps.Keys(models)) {
		fields := models[name]
		_, in := fields["input"]
		_, outs := fields["output"]
		_, cached := fields["cached_input"]
		known := 2
		if cached {
			known++
		}
		if !in || !outs || len(fields) != known {
			return nil, rejectedKey(modelPricingKey, strconv.Quote(safeText(name)), wantModelPricing)
		}
		out[name] = agent.Pricing{InPer1M: fields["input"], OutPer1M: fields["output"],
			CachedPer1M: fields["cached_input"], CachedKnown: cached}
	}
	return out, nil
}

// searchRates is the default rates with the ones set over them.
func searchRates(set map[string]map[string]float64) (map[string]tools.PaidRates, error) {
	out := tools.DefaultPaidRates()
	for _, name := range slices.Sorted(maps.Keys(set)) {
		r, known := out[name]
		for f, usd := range set[name] {
			switch {
			case f == "search" && r.Search > 0:
				r.Search = usd
			case f == "page" && r.Page > 0:
				r.Page = usd
			default:
				known = false
			}
		}
		if !known {
			return nil, rejectedKey(searchPricingKey, strconv.Quote(safeText(name)), wantSearchPricing)
		}
		out[name] = r
	}
	return out, nil
}

// PriceOf is what model costs at baseURL: the user's own price for it
// (model_pricing), under provider:model before the model's ID alone, else the
// catalog's. One the user gave holds at an endpoint a plan pays for too, where
// the catalog's does not.
func PriceOf(set map[string]agent.Pricing, ps []catalog.Provider, baseURL, model, key string) agent.Pricing {
	name := strings.ToLower(strings.TrimSpace(model))
	if len(set) > 0 {
		for _, id := range catalog.IDsAt(ps, baseURL) {
			if p, ok := set[strings.ToLower(id)+":"+name]; ok {
				return p
			}
		}
		if p, ok := set[name]; ok {
			return p
		}
	}
	if catalog.PlanKey(ps, baseURL, key) {
		return agent.Pricing{}
	}
	if in, out, priced := catalog.Price(ps, baseURL, model); priced {
		return agent.Pricing{InPer1M: in, OutPer1M: out}
	}
	return agent.Pricing{}
}

// rateSource is where key's value comes from: its variable, or config.yaml.
func rateSource(key string) string {
	if strings.TrimSpace(os.Getenv(envVar(key))) != "" {
		return envVar(key)
	}
	return agent.KeyFromConfig
}

// ModelPrice is a model_pricing entry as drsh config shows it.
type ModelPrice struct {
	Input       float64  `json:"input"`
	Output      float64  `json:"output"`
	CachedInput *float64 `json:"cached_input,omitempty"`
	Source      string   `json:"source"`
}

// ModelPrices are the entries by model.
type ModelPrices map[string]ModelPrice

func (m ModelPrices) String() string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(m)) {
		p := m[name]
		line := fmt.Sprintf("%s %s in, %s out", name, dollars(p.Input), dollars(p.Output))
		if p.CachedInput != nil {
			line += ", " + dollars(*p.CachedInput) + " cached"
		}
		out = append(out, line+" per 1M tokens ("+p.Source+")")
	}
	return strings.Join(out, "; ")
}

// ServiceRate is one rate of search_pricing in force.
type ServiceRate struct {
	USD    float64 `json:"usd"`
	Source string  `json:"source"`
}

// ServiceRates are the rates by service, then by what is charged for: a
// search or a page.
type ServiceRates map[string]map[string]ServiceRate

func (m ServiceRates) String() string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(m)) {
		var rates []string
		for _, unit := range []string{"search", "page"} {
			r, ok := m[name][unit]
			switch {
			case !ok:
			case r.USD == 0:
				rates = append(rates, unit+" not counted ("+r.Source+")")
			default:
				rates = append(rates, dollars(r.USD)+"/"+unit+" ("+r.Source+")")
			}
		}
		out = append(out, name+" "+strings.Join(rates, ", "))
	}
	return strings.Join(out, "; ")
}

func dollars(usd float64) string { return "$" + strconv.FormatFloat(usd, 'f', -1, 64) }

func (c Config) shownModelPrices() ModelPrices {
	out := ModelPrices{}
	for name, p := range c.ModelPricing {
		shown := ModelPrice{Input: p.InPer1M, Output: p.OutPer1M, Source: rateSource(modelPricingKey)}
		if p.CachedKnown {
			shown.CachedInput = &p.CachedPer1M
		}
		out[safeText(name)] = shown
	}
	return out
}

func (c Config) shownSearchRates() ServiceRates {
	out := ServiceRates{}
	for name, def := range tools.DefaultPaidRates() {
		rates := map[string]ServiceRate{}
		add := func(unit string, def, usd float64) {
			if def == 0 {
				return // the service does not sell it
			}
			from := rateDefault
			if _, set := c.searchRatesSet[name][unit]; set {
				from = rateSource(searchPricingKey)
			}
			rates[unit] = ServiceRate{USD: usd, Source: from}
		}
		add("search", def.Search, c.SearchPricing[name].Search)
		add("page", def.Page, c.SearchPricing[name].Page)
		out[name] = rates
	}
	return out
}

// sameRates reports whether two values of a pricing key, each as JSON, say
// the same.
func sameRates(_ Config, a, b string) bool {
	read := func(s string) (map[string]map[string]float64, bool) {
		var raw any
		if s != "" && json.Unmarshal([]byte(s), &raw) != nil {
			return nil, false
		}
		out, _, ok := parseRates(raw)
		return out, ok
	}
	x, okX := read(strings.TrimSpace(a))
	y, okY := read(strings.TrimSpace(b))
	return okX && okY && maps.EqualFunc(x, y, maps.Equal[map[string]float64, map[string]float64])
}
