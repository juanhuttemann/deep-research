package kb

import "context"

// States are the run states List filters by.
var States = []string{StateComplete, StateFailed, StateStopped}

// ListResult is the saved runs under a root, the JSON envelope as printed.
type ListResult struct {
	KB   int     `json:"kb"`
	Root string  `json:"root"`
	Runs []Asked `json:"runs"`
	// Total counts every run in the state asked for, Runs only the first
	// limit.
	Total int `json:"total"`
	// Saved counts the runs in any state, so that an empty list can say
	// whether the state or the folder has none.
	Saved int `json:"-"`
	// Skipped and Unread are of the whole root, whatever the state: a file
	// that could not be read has none.
	Skipped []Skip `json:"skipped"`
	Unread  int    `json:"unread"`
	Error   *Error `json:"error"`
}

// List is the saved runs under the root in state, or in any when it is "",
// newest first, at most limit. It finds and reads files as Check does.
func (a Base) List(ctx context.Context, state string, limit int) (*ListResult, error) {
	res := &ListResult{KB: Version, Root: a.Root, Runs: []Asked{}, Skipped: []Skip{}}
	var all []Asked
	skips, err := a.eachHead(ctx, func(rel string, h Head) {
		res.Saved++
		if state == "" || h.State == state {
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
