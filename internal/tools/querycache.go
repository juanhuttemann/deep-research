package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// queryCache keeps the engine's results for the searches a run already made.
// SearchTools is made anew for each run, so it never outlives one: a later run
// always asks the engine again.
//
// Only what the engine returned is kept. Ranking, the budget, the pages to
// skip and their fetches are each search's own, so two sub-topics that send
// one query still read different pages of its results.
type queryCache struct {
	mu   sync.Mutex
	kept map[string]*engineAnswer
}

// engineAnswer is one query's answer, or the wait for it.
type engineAnswer struct {
	done    chan struct{}
	results []SearchResult
	engine  Searcher
	err     error
	// stopped is set when the search that asked was itself stopped: its error
	// says nothing of the engine to the searches that waited on it.
	stopped bool
}

// queryKey is what makes two searches the same one: the same sites, and the
// same text but for letter case and spacing. Word order and punctuation stay,
// as quotes and a leading "-" change what an engine finds, and so do the
// uppercase AND, OR and NOT that engines read as operators.
func queryKey(query string, domains []string) string {
	words := strings.Fields(query)
	for i, w := range words {
		switch strings.TrimFunc(w, unicode.IsPunct) {
		case "AND", "OR", "NOT":
		default:
			words[i] = strings.ToLower(w)
		}
	}
	sites := make([]string, len(domains))
	for i, d := range domains {
		sites[i] = strings.ToLower(strings.TrimSpace(d))
	}
	slices.Sort(sites)
	return strings.Join(words, " ") + "\x00" + strings.Join(slices.Compact(sites), "\x1f")
}

// begin returns key's answer, and whether the caller is the one to fetch it.
func (c *queryCache) begin(key string) (a *engineAnswer, mine bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a := c.kept[key]; a != nil {
		return a, false
	}
	if c.kept == nil {
		c.kept = map[string]*engineAnswer{}
	}
	a = &engineAnswer{done: make(chan struct{})}
	c.kept[key] = a
	return a, true
}

// drop forgets a, so the next search asks the engine.
func (c *queryCache) drop(key string, a *engineAnswer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kept[key] == a {
		delete(c.kept, key)
	}
}

// forget drops the answer kept for a query whose results were all off the
// subject: another instance of the engine can still do better.
func (c *queryCache) forget(query string, domains []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.kept, queryKey(query, domains))
}

// engineSearch is every query to the engine, behind the run's search limit. A
// query the run already made is answered from its results, and one being made
// is waited for. A failure or an empty answer is not kept: asked again later,
// the engine may have recovered.
func (s *SearchTools) engineSearch(ctx context.Context, query string, domains []string) ([]SearchResult, Searcher, error) {
	key := queryKey(query, domains)
	for {
		a, mine := s.queries.begin(key)
		if mine {
			return s.answerQuery(ctx, key, a, query, domains)
		}
		select {
		case <-a.done:
		case <-ctx.Done():
			return nil, s.Engine, ctx.Err()
		}
		if a.stopped {
			if err := ctx.Err(); err != nil {
				return nil, s.Engine, err
			}
			continue
		}
		if a.err == nil {
			s.logIn(ctx, fmt.Sprintf("  %-9s same search as before: reusing its %d results", a.engine.Name(), len(a.results)))
		}
		return slices.Clone(a.results), a.engine, a.err
	}
}

// answerQuery asks the engine for a, and settles it for those waiting.
func (s *SearchTools) answerQuery(ctx context.Context, key string, a *engineAnswer, query string, domains []string) ([]SearchResult, Searcher, error) {
	// A panic leaves it stopped, so no search waits forever.
	a.stopped = true
	defer func() {
		if a.stopped || a.err != nil || len(a.results) == 0 {
			s.queries.drop(key, a)
		}
		close(a.done)
	}()
	res, engine, err := s.askEngine(ctx, query, domains)
	a.results, a.engine, a.err = slices.Clone(res), engine, err
	a.stopped = err != nil && ctx.Err() != nil
	return res, engine, err
}
