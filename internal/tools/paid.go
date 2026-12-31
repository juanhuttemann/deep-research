package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// PaidRates is what one hosted service charges, in US dollars: per search
// request it answers and per page it reads. 0 is not counted.
type PaidRates struct{ Search, Page float64 }

// DefaultPaidRates are the services' list prices (search_pricing), checked
// December 2026: Tavily's $0.008 credit pays for a search or five pages, and
// hosted Firecrawl sells 1,000 one-page credits for $2. Free monthly credits
// and cheaper plans are not known here, so a run's figure errs high.
func DefaultPaidRates() map[string]PaidRates {
	return map[string]PaidRates{
		EngineExa:        {Search: 0.007, Page: 0.001},
		EngineTavily:     {Search: 0.008, Page: 0.0016},
		EngineBrave:      {Search: 0.005},
		ScraperFirecrawl: {Page: 0.002},
	}
}

// PaidCall is one request a hosted service charges for: a page read, or with
// Page false a search.
type PaidCall struct {
	Service string
	Page    bool
}

// PaidMeter counts a run's paid requests. Calls made outside a run (doctor's
// checks) have none, and are not counted.
type PaidMeter interface {
	// AdmitPaid is why c may not be sent, nil when it may: the run is at its
	// spending cap.
	AdmitPaid(c PaidCall) error
	// PaidDone counts c, which the service answered. ctx names its stage.
	PaidDone(ctx context.Context, c PaidCall)
}

// ErrPaidRefused marks a paid request that was not sent, as the run's
// spending cap was reached.
var ErrPaidRefused = errors.New("paid request not sent")

type paidMeterKey struct{}

// metered is ctx with the paid requests made under it counted by the run's
// meter, if it has one.
func (s *SearchTools) metered(ctx context.Context) context.Context {
	if s.Meter == nil {
		return ctx
	}
	return context.WithValue(ctx, paidMeterKey{}, s.Meter)
}

func paidMeter(ctx context.Context) PaidMeter {
	m, _ := ctx.Value(paidMeterKey{}).(PaidMeter)
	return m
}

// admitPaid refuses c once the run may spend no more.
func admitPaid(ctx context.Context, c PaidCall) error {
	if m := paidMeter(ctx); m != nil {
		if err := m.AdmitPaid(c); err != nil {
			return fmt.Errorf("%w: %w", ErrPaidRefused, err)
		}
	}
	return nil
}

// paidDone counts c as answered.
func paidDone(ctx context.Context, c PaidCall) {
	if m := paidMeter(ctx); m != nil {
		m.PaidDone(ctx, c)
	}
}

// hostedFirecrawl reports whether base is Firecrawl's own service, which
// charges per page, and not a server of the user's.
func hostedFirecrawl(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return h == "firecrawl.dev" || strings.HasSuffix(h, ".firecrawl.dev")
}

// firecrawlCharged reports whether Firecrawl charges for a scrape whose page
// answered with status: an error page is a page read too, but for the
// refusals it lists as free.
func firecrawlCharged(status int) bool {
	return !slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests}, status)
}

// Pays reports whether a run on o can make a request that rates prices: a
// search with search on, or a page read. A setting that cannot work pays
// nothing, as no run starts on it.
func Pays(o Options, search bool, rates map[string]PaidRates) bool {
	if search {
		engines := append([]string{o.Engine}, FallbackNames(o.Fallback, o.Engine)...)
		for _, e := range engines {
			if rates[strings.ToLower(strings.TrimSpace(e))].Search > 0 {
				return true
			}
		}
	}
	s, err := NewScraper(o, 0)
	if err != nil || s == nil {
		return false
	}
	if s.Name() == ScraperFirecrawl && !hostedFirecrawl(o.FirecrawlURL) {
		return false
	}
	return rates[s.Name()].Page > 0
}
