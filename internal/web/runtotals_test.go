package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// The totals cover every matching finished run, those past the 50 listed
// included and interrupted ones not, and the body stays the bare array.
func TestRunsTotalsCoverRunsPastTheCut(t *testing.T) {
	now := time.Now()
	reports := fstest.MapFS{}
	add := func(name, fields string, age time.Duration) {
		reports[name+".json"] = &fstest.MapFile{ModTime: now.Add(-age), Data: []byte(
			`{"version":"1","question":"About ` + name + `?","timestamp":"2026-01-01T00:00:00Z","depth":"deep",` + fields + `"sources":3,"report":"r","citations":[]}`)}
	}
	for i := range 60 {
		add(fmt.Sprintf("filler-%02d", i), `"model":"Lab/Atlas","confidence":"high","tokens":1000,"cost_usd":0.25,`, time.Duration(i)*time.Minute)
	}
	add("moss-one", `"model":"Lab/Spruce","confidence":"low","tokens":500,`, 100*time.Hour)
	add("moss-two", `"model":"Lab/Spruce","confidence":"low",`, 101*time.Hour)
	add("tide-search", `"model":"Lab/Tide","confidence":"unchecked","tokens":10,"cost_usd":0.5,"search_cost_usd":0.5,`, 102*time.Hour)
	reports["stopped.ab12.partial.json"] = &fstest.MapFile{ModTime: now.Add(time.Minute), Data: sampleCheckpointJSON}
	s := New(context.Background(), reports, nil)
	s.RunFilters = RunFilters{Confidences: []string{"high", "low"}}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	for _, c := range []struct {
		query                       string
		listed                      int
		count, tokens, priced, cost string
	}{
		{"", 50, "63", "60510", "60", "15.5"},
		{"q=about", 50, "63", "60510", "60", "15.5"},
		// Paid searches of an unpriced model cost, and leave it unpriced.
		{"model=tide", 1, "1", "10", "0", "0.5"},
		{"model=atlas", 50, "60", "60000", "60", "15"},
		{"q=filler-07&confidence=high", 1, "1", "1000", "1", "0.25"},
		// No known price is no cost header, never a cost of 0.
		{"confidence=low", 2, "2", "500", "0", ""},
		{"q=kelp", 0, "0", "0", "0", ""},
	} {
		resp, err := http.Get(srv.URL + "/api/runs?" + strings.ReplaceAll(c.query, "filler-07", "filler%2007"))
		if err != nil {
			t.Fatal(err)
		}
		var listed []run
		err = json.NewDecoder(resp.Body).Decode(&listed)
		_ = resp.Body.Close()
		if err != nil || listed == nil || len(listed) != c.listed {
			t.Errorf("%q lists %d runs (%v), want an array of %d", c.query, len(listed), err, c.listed)
		}
		for name, want := range map[string]string{
			"X-Total-Count": c.count, "X-Total-Tokens": c.tokens, "X-Priced-Runs": c.priced, "X-Total-Cost-USD": c.cost,
		} {
			if got := resp.Header.Get(name); got != want {
				t.Errorf("%q: %s = %q, want %q", c.query, name, got, want)
			}
		}
		if _, sent := resp.Header[http.CanonicalHeaderKey("X-Total-Cost-USD")]; sent && c.cost == "" {
			t.Errorf("%q sends a cost header with no run priced", c.query)
		}
	}
}

func TestReadSpend(t *testing.T) {
	for in, want := range map[string]spend{
		`{"tokens":7,"cost_usd":0.5,"search_cost_usd":0.2,"sources":1}`: {tokens: 7, costUSD: 0.5, searchUSD: 0.2},
		`{"tokens":7,"cost_usd":0.5,"sources":1}`:                       {tokens: 7, costUSD: 0.5},
		`{"tokens":7,"sources":1,"report":"r"}`:                         {tokens: 7, costUSD: 0},
		`{"report":"r","tokens":7}`:                                     {tokens: 7, costUSD: 0},
		`{"tokens":"many","cost_usd":0.5}`:                              {tokens: 0, costUSD: 0.5},
		`{"report":"r"}`:                                                {},
		`{"tokens":7,"cost_usd":`:                                       {tokens: 7, costUSD: 0},
		`[]`:                                                            {},
	} {
		if got := readSpend(strings.NewReader(in)); got != want {
			t.Errorf("readSpend(%s) = %+v, want %+v", in, got, want)
		}
	}
}

// A sum of counts read from files is held at the largest exact one: wrapped,
// it would come out negative.
func TestRunTotalsHoldTheTokenSum(t *testing.T) {
	reports := fstest.MapFS{}
	for name, tokens := range map[string]string{"a.json": "9223372036854775807", "b.json": "9223372036854775807", "c.json": "-5"} {
		reports[name] = &fstest.MapFile{Data: []byte(`{"tokens":` + tokens + `}`)}
	}
	h := http.Header{}
	New(context.Background(), reports, nil).setRunTotals(h, []run{{Name: "a.json"}, {Name: "b.json"}, {Name: "c.json"}})
	if got := h.Get("X-Total-Tokens"); got != "9007199254740991" {
		t.Errorf("tokens = %s, want them held at 2^53-1", got)
	}
}
