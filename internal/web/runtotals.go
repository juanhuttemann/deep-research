package web

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
)

// maxCount is the largest token count summed, as agent.MaxCount: past it the
// page's numbers are no longer exact, and a wrapped sum would be negative.
const maxCount = 1<<53 - 1

// spend is what a finished run's .json says it used. costUSD is 0 when nothing
// it used had a known price, and searchUSD the part paid searches cost.
type spend struct {
	tokens             int64
	costUSD, searchUSD float64
}

// searchOnly is ui.SearchOnly: the run's model had no known price.
func (s spend) searchOnly() bool { return s.searchUSD > 0 && s.costUSD-s.searchUSD < 0.5e-6 }

// setRunTotals sets the headers of a listing: how many finished runs matched
// and what they used in all, as `drsh list --totals` counts them. Interrupted
// runs have their own list and are not counted. X-Priced-Runs is how many
// runs had a model with a known price; with no cost at all there is no cost
// header, as an unknown price must not read as free.
func (s *Server) setRunTotals(h http.Header, matched []run) {
	var runs, priced int
	var total spend
	for _, r := range matched {
		if r.Interrupted {
			continue
		}
		runs++
		used := s.runSpend(r.Name)
		total.tokens = min(total.tokens+min(max(used.tokens, 0), maxCount), maxCount)
		if used.costUSD > 0 {
			if !used.searchOnly() {
				priced++
			}
			total.costUSD += used.costUSD
			total.searchUSD += used.searchUSD
		}
	}
	h.Set("X-Total-Count", strconv.Itoa(runs))
	h.Set("X-Total-Tokens", strconv.FormatInt(total.tokens, 10))
	h.Set("X-Priced-Runs", strconv.Itoa(priced))
	if total.costUSD > 0 {
		h.Set("X-Total-Cost-USD", strconv.FormatFloat(total.costUSD, 'f', -1, 64))
	}
	if total.searchUSD > 0 {
		h.Set("X-Total-Search-Cost-USD", strconv.FormatFloat(total.searchUSD, 'f', -1, 64))
	}
}

func (s *Server) runSpend(name string) spend {
	f, err := s.reports.Open(name)
	if err != nil {
		return spend{}
	}
	defer func() { _ = f.Close() }()
	return readSpend(bufio.NewReader(io.LimitReader(f, maxHeadBytes)))
}

// readSpend reads a run's tokens and cost. Every listing asks it of every
// matching run, so it stops where they end: ui.Meta writes the costs right
// after the tokens, all ahead of the report.
func readSpend(r io.Reader) spend {
	var out spend
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return out
	}
	for seen := false; dec.More(); {
		key, err := dec.Token()
		if err != nil || (seen && key != "cost_usd" && key != "search_cost_usd") {
			return out
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return out
		}
		switch key {
		case "tokens":
			_ = json.Unmarshal(raw, &out.tokens)
			seen = true
		case "cost_usd":
			_ = json.Unmarshal(raw, &out.costUSD)
		case "search_cost_usd":
			_ = json.Unmarshal(raw, &out.searchUSD)
		}
	}
	return out
}
