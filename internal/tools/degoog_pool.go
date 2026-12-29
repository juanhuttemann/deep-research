package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// DegoogInstancesURL is the public degoog instance list "auto" discovers from.
const DegoogInstancesURL = "https://raw.githubusercontent.com/degoog-org/degoog/main/instances.json"

// maxAutoDegoogInstances bounds how many public degoog instances a query may try.
const maxAutoDegoogInstances = 12

// degoogProbeTimeout bounds one request to one public degoog instance so a
// dead or stalled instance fails fast and moves on to the next.
const degoogProbeTimeout = 15 * time.Second

// DegoogPool searches across a pool of public degoog instances discovered
// lazily from DegoogInstancesURL. It mirrors SearXNGClient's pool semantics:
// prefer the last working instance, bench refusing or protected (401)
// instances, and return a poolError if every candidate fails.
type DegoogPool struct {
	HTTPClient  *http.Client
	ResultLimit int
	Public      bool

	mu          sync.Mutex
	instances   []*degoogInstance
	now         func() time.Time
	discover    func(ctx context.Context) ([]string, error)
	discovering *discovery
}

type degoogInstance struct {
	url       string
	mu        sync.Mutex
	restUntil time.Time
	refusal   error
}

func (in *degoogInstance) resting(now time.Time) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	if now.Before(in.restUntil) {
		return in.refusal
	}
	return nil
}

func (in *degoogInstance) rest(now time.Time, err error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if now.Before(in.restUntil) {
		return
	}
	in.restUntil, in.refusal = now.Add(degoogRestFor(err)), err
}

func degoogRestFor(err error) time.Duration {
	if errors.Is(err, errNotDegoog) || errors.Is(err, errNoWebEngine) {
		return refusalRest
	}
	switch SearchStatus(err) {
	case "unauthorized", "blocked", "challenge", "unreachable":
		return refusalRest
	}
	return loadRest
}

// NewPublicDegoogClient creates a DegoogPool that discovers public instances
// from DegoogInstancesURL on first use.
func NewPublicDegoogClient(timeout time.Duration) *DegoogPool {
	if timeout <= 0 || timeout > degoogProbeTimeout {
		timeout = degoogProbeTimeout
	}
	c := &DegoogPool{
		HTTPClient:  &http.Client{Timeout: timeout},
		ResultLimit: 10,
		Public:      true,
	}
	c.discover = func(ctx context.Context) ([]string, error) {
		return DiscoverDegoogInstances(ctx, c.HTTPClient, DegoogInstancesURL)
	}
	return c
}

// Name is "degoog".
func (c *DegoogPool) Name() string { return EngineDegoog }

// Address is "auto" for the public pool, so saved limits key on it cleanly.
func (c *DegoogPool) Address() string { return "auto" }

// Preferred names the instance that last answered, for doctor's status line.
func (c *DegoogPool) Preferred() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.instances) == 0 {
		return "public degoog"
	}
	return "degoog at " + limit.Endpoint(c.instances[0].url)
}

func (c *DegoogPool) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Search queries public degoog instances in preference order until one returns
// results.
func (c *DegoogPool) Search(ctx context.Context, query string) ([]SearchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, maxQueryTimeout)
	defer cancel()
	insts, err := c.candidates(ctx)
	if err != nil {
		return nil, err
	}
	failed := &poolError{total: len(insts), public: c.Public, engine: EngineDegoog}
	var empty []SearchResult
	answered := false
	for _, in := range insts {
		if why := in.resting(c.clock()); why != nil {
			failed.skipped++
			failed.errs = append(failed.errs, fmt.Errorf("%s: %w", in.url, why))
			continue
		}
		res, err := c.searchOne(ctx, in, query)
		if err == nil && len(res) > 0 {
			c.prefer(in)
			return res, nil
		}
		if err == nil {
			empty, answered = res, true
			continue
		}
		if pe, paused := errors.AsType[*pausedError](err); paused {
			if answered {
				return empty, nil
			}
			pe.public = c.Public
			return nil, pe.afterPool(failed)
		}
		if be, benched := errors.AsType[*benchedError](err); benched {
			return nil, be
		}
		if ctx.Err() != nil {
			failed.errs = append(failed.errs, fmt.Errorf("%s: %w", in.url, err))
			break
		}
		// Match SearXNGClient.failed: do not bench an instance on
		// enginesDownError (0 results / upstream engines silent), so a niche
		// or unindexed query never benches the whole pool.
		if ed, down := errors.AsType[*enginesDownError](err); down {
			ed.public = c.Public
		} else {
			in.rest(c.clock(), err)
		}
		failed.errs = append(failed.errs, err)
	}
	if answered {
		return empty, nil
	}
	return nil, failed
}

func (c *DegoogPool) searchOne(ctx context.Context, in *degoogInstance, query string) ([]SearchResult, error) {
	// Do not wrap ctx in a per-instance timeout before admitRequest: waiting
	// in the rate limiter must not consume the instance's probe timeout.
	// Use a shallow copy of HTTPClient with Timeout and redirect refusal so
	// redirects are never followed to another host and only the HTTP round
	// trip is bounded by degoogProbeTimeout.
	hc := &http.Client{Timeout: degoogProbeTimeout}
	if c.HTTPClient != nil {
		cp := *c.HTTPClient
		if cp.Timeout <= 0 || cp.Timeout > degoogProbeTimeout {
			cp.Timeout = degoogProbeTimeout
		}
		hc = &cp
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client := NewDegoogClient(in.url, "", degoogProbeTimeout)
	client.HTTPClient = hc
	client.ResultLimit = cmp.Or(c.ResultLimit, 10)
	return client.Search(ctx, query)
}

func (c *DegoogPool) prefer(in *degoogInstance) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, cur := range c.instances {
		if cur == in {
			if i > 0 {
				copy(c.instances[1:i+1], c.instances[:i])
				c.instances[0] = in
			}
			return
		}
	}
}

func (c *DegoogPool) candidates(ctx context.Context) ([]*degoogInstance, error) {
	for {
		c.mu.Lock()
		if len(c.instances) > 0 {
			out := make([]*degoogInstance, len(c.instances))
			copy(out, c.instances)
			c.mu.Unlock()
			return out, nil
		}
		if c.discover == nil {
			c.mu.Unlock()
			return nil, errors.New("no public degoog instance available")
		}
		d := c.discovering
		if d == nil {
			d = &discovery{done: make(chan struct{})}
			c.discovering = d
			go c.runDiscovery(ctx, d)
		}
		c.mu.Unlock()
		select {
		case <-d.done:
		case <-ctx.Done():
			return nil, fmt.Errorf("discover public degoog instances: %w", ctx.Err())
		}
		if d.err != nil {
			if errors.Is(d.err, errDiscoveryCancelled) && ctx.Err() == nil {
				continue
			}
			return nil, fmt.Errorf("discover public degoog instances: %w", d.err)
		}
	}
}

func (c *DegoogPool) runDiscovery(ctx context.Context, d *discovery) {
	urls, err := c.discover(ctx)
	c.mu.Lock()
	c.discovering = nil
	if err != nil {
		if ctx.Err() != nil {
			d.err = fmt.Errorf("%w: %w", errDiscoveryCancelled, err)
		} else {
			d.err = err
		}
	} else {
		c.discover = nil
		for _, u := range urls {
			c.instances = append(c.instances, &degoogInstance{url: u})
		}
	}
	c.mu.Unlock()
	close(d.done)
}

// DiscoverDegoogInstances reads degoog's official instances.json and returns
// clearnet base URLs, placing non-Cloudflare instances ahead of Cloudflare ones.
func DiscoverDegoogInstances(ctx context.Context, client *http.Client, listURL string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "deep-research-agent/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, &discoveryError{source: "degoog instances list", code: resp.StatusCode}
	}
	var data struct {
		Instances []struct {
			Clearnet   []string `json:"clearnet"`
			Cloudflare bool     `json:"cloudflare"`
		} `json:"instances"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode degoog instance list: %w", err)
	}
	var direct, cloudflare []string
	seen := map[string]bool{}
	for _, in := range data.Instances {
		for _, raw := range in.Clearnet {
			u := strings.TrimRight(strings.TrimSpace(raw), "/")
			if !httpAddress(u) || seen[u] {
				continue
			}
			seen[u] = true
			if in.Cloudflare {
				cloudflare = append(cloudflare, u)
			} else {
				direct = append(direct, u)
			}
		}
	}
	out := append(direct, cloudflare...)
	if len(out) > maxAutoDegoogInstances {
		out = out[:maxAutoDegoogInstances]
	}
	if len(out) == 0 {
		return nil, errors.New("degoog instance list has no usable instance")
	}
	return out, nil
}
