package kb

import (
	"context"
	"strings"
	"time"
)

// States are the run states List filters by.
var States = []string{StateComplete, StateFailed, StateStopped}

// UnknownConfidence is the ListFilter confidence of a run that recorded none.
const UnknownConfidence = "unknown"

// ListFilter narrows a list to the runs that pass every field set; the zero
// value keeps them all.
type ListFilter struct {
	State string // one of States
	// Query's words must each appear in the run's title or question,
	// ignoring case.
	Query string
	Model string // case-insensitive substring of the recorded model name
	// Depth is the run's tier. A run that recorded none matches no tier:
	// it is not guessed.
	Depth      string
	Confidence string // a saved level, or UnknownConfidence
	Blocked    bool   // the fact-check blocked a conclusion or recommendation
	// Since and Until bound the run's date, both included; zero is none. A
	// stopped run's date is when its checkpoint was last written.
	Since time.Time
	Until time.Time
}

// keeps reports whether a run passes f, whose Query is given split into
// lower-case words.
func (f ListFilter) keeps(h Head, words []string) bool {
	confidence := h.Confidence
	if confidence == "" {
		confidence = UnknownConfidence
	}
	switch {
	case f.State != "" && h.State != f.State,
		f.Model != "" && !strings.Contains(strings.ToLower(h.Model), strings.ToLower(f.Model)),
		f.Depth != "" && !strings.EqualFold(h.Depth, f.Depth),
		f.Confidence != "" && !strings.EqualFold(confidence, f.Confidence),
		f.Blocked && (h.Blocked == nil || *h.Blocked == 0),
		!f.inPeriod(h.RunDate):
		return false
	}
	text := strings.ToLower(h.Title + " " + h.Question)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// inPeriod applies Since and Until. A run with no date is not known to be in
// any period, so either bound leaves it out.
func (f ListFilter) inPeriod(at time.Time) bool {
	if f.Since.IsZero() && f.Until.IsZero() {
		return true
	}
	return !at.IsZero() && !at.Before(f.Since) && (f.Until.IsZero() || !at.After(f.Until))
}

// ListResult is the saved runs under a root, the JSON envelope as printed.
type ListResult struct {
	KB   int     `json:"kb"`
	Root string  `json:"root"`
	Runs []Asked `json:"runs"`
	// Total counts every run that passes the filter, Runs only the first
	// limit.
	Total int `json:"total"`
	// Saved counts the runs before the filter, so that an empty list can
	// say whether the filter or the folder left none.
	Saved int `json:"-"`
	// Skipped and Unread are of the whole root, whatever the filter: a file
	// that could not be read has nothing to filter by.
	Skipped []Skip `json:"skipped"`
	Unread  int    `json:"unread"`
	Error   *Error `json:"error"`
}

// List is the saved runs under the root that pass filter, newest first, at
// most limit. It finds and reads files as Check does.
func (a Base) List(ctx context.Context, filter ListFilter, limit int) (*ListResult, error) {
	res := &ListResult{KB: Version, Root: a.Root, Runs: []Asked{}, Skipped: []Skip{}}
	words := strings.Fields(strings.ToLower(filter.Query))
	var all []Asked
	skips, err := a.eachHead(ctx, func(rel string, h Head) {
		res.Saved++
		if filter.keeps(h, words) {
			all = append(all, asked(rel, h))
		}
	})
	if err != nil {
		return failedHeads(res, err)
	}
	sortNewest(all)
	res.Total = len(all)
	res.Runs = append(res.Runs, all[:min(limit, len(all))]...)
	res.Skipped = append(res.Skipped, skips...)
	res.Unread = unread(res.Skipped)
	return res, nil
}
