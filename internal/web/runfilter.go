package web

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/period"
)

// RunFilters are the values the past runs can be filtered by: the depth
// tiers and the confidence levels `drsh list` takes. They come from the
// caller, as web imports nothing of ui, and the page draws its menus from
// them.
type RunFilters struct {
	Modes       []string `json:"modes"`
	Confidences []string `json:"confidences"`
}

// unknownConfidence is the level a run that recorded none is filtered by, as
// in `drsh list`.
const unknownConfidence = "unknown"

// runFilter is what one listing asks for; the zero value keeps every run.
type runFilter struct {
	model, mode, confidence string
	blocked, incomplete     bool
	// since and until bound the time a run recorded, both included; zero is
	// none.
	since, until time.Time
}

// parseRunFilter reads the filters of a listing. An unknown value is refused
// rather than ignored: the whole list would read as if every run matched.
// Ages count back from now, and dates are days in now's time zone.
func parseRunFilter(q url.Values, known RunFilters, now time.Time) (runFilter, error) {
	f := runFilter{model: strings.ToLower(strings.TrimSpace(q.Get("model")))}
	var err error
	if f.mode, err = choiceParam(q, "mode", known.Modes); err != nil {
		return f, err
	}
	if f.confidence, err = choiceParam(q, "confidence", known.Confidences); err != nil {
		return f, err
	}
	if f.blocked, err = boolParam(q, "blocked"); err != nil {
		return f, err
	}
	if f.incomplete, err = boolParam(q, "incomplete"); err != nil {
		return f, err
	}
	f.since, f.until, err = periodParams(q, now)
	return f, err
}

// periodParams reads since and until, zero for one absent or empty.
func periodParams(q url.Values, now time.Time) (since, until time.Time, err error) {
	if since, err = timeParam(q, "since", now, false); err != nil {
		return since, until, err
	}
	if until, err = timeParam(q, "until", now, true); err != nil {
		return since, until, err
	}
	if !until.IsZero() && since.After(until) {
		err = fmt.Errorf("since %s is after until %s", strings.TrimSpace(q.Get("since")), strings.TrimSpace(q.Get("until")))
	}
	return since, until, err
}

func timeParam(q url.Values, name string, now time.Time, endOfDay bool) (time.Time, error) {
	given := q.Get(name)
	if strings.TrimSpace(given) == "" {
		return time.Time{}, nil
	}
	at, err := period.Parse(given, now, endOfDay)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid %s %q (want %s)", name, given, period.Forms)
	}
	return at, nil
}

func choiceParam(q url.Values, name string, choices []string) (string, error) {
	given := q.Get(name)
	value := strings.ToLower(strings.TrimSpace(given))
	if value != "" && !slices.Contains(choices, value) {
		return "", fmt.Errorf("unknown %s %q (want %s)", name, given, strings.Join(choices, " | "))
	}
	return value, nil
}

func boolParam(q url.Values, name string) (bool, error) {
	given := q.Get(name)
	value := strings.TrimSpace(given)
	if value == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("unknown %s %q (want true | false)", name, given)
	}
	return on, nil
}

// keeps reports whether a finished run of quality q passes the filter. A run
// that recorded no depth matches no mode: its tier is not guessed.
func (f runFilter) keeps(q quality) bool {
	switch {
	case f.model != "" && !strings.Contains(strings.ToLower(q.model), f.model),
		f.mode != "" && !strings.EqualFold(q.depth, f.mode),
		f.confidence != "" && !strings.EqualFold(cmp.Or(q.confidence, unknownConfidence), f.confidence),
		f.blocked && (q.blocked == nil || *q.blocked == 0),
		f.incomplete && !q.incomplete,
		!f.inPeriod(q.recorded):
		return false
	}
	return true
}

// inPeriod applies since and until to the time a run recorded, as `drsh list`
// does, not to the file's, which a copy or a later question changes. A run
// that recorded none is not known to be in any period.
func (f runFilter) inPeriod(at time.Time) bool {
	if f.since.IsZero() && f.until.IsZero() {
		return true
	}
	return !at.IsZero() && !at.Before(f.since) && (f.until.IsZero() || !at.After(f.until))
}

// filterRuns keeps the finished runs f does, setting what it read of each.
// Interrupted runs have their own list, which a filter, like a search,
// leaves alone.
func (s *Server) filterRuns(all []run, f runFilter) []run {
	out := []run{}
	for _, r := range all {
		if r.Interrupted {
			continue
		}
		if s.rate(&r); f.keeps(*r.quality) {
			out = append(out, r)
		}
	}
	return out
}

// rate sets a finished run's model, confidence and blocked count from its .json,
// read once however often it is asked for.
func (s *Server) rate(r *run) {
	if r.Interrupted || r.quality != nil {
		return
	}
	q := s.runQuality(r.Name)
	r.Model = q.model
	r.quality, r.Confidence, r.Blocked = &q, q.confidence, q.blocked
}

// runFilters serves the values the page's menus offer. They do not depend on
// the configuration, so past runs can be filtered while it is not usable.
func (s *Server) runFilters(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.RunFilters)
}
