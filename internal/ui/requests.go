package ui

// The most model requests a run makes, which is what a free model's per-day
// cap is counted in. `drsh doctor` prints them, and TestMaxRunCalls holds
// them to a run that makes every one. Not counted: retries, asking again after
// an answer that held nothing, report images, and changes made to the plan
// before it runs.

// MaxRunCalls is the most model requests a checked run makes besides its
// searches: the clarifying check, plan, follow-ups, analyze, the fact-check's
// own calls, the quote rescue, the recheck with added premises, the repair
// pass's analyze and fact-check, and summarize. The clarifying check is on by
// default wherever someone can answer it (the terminal, the serve page): left
// out, the figure was one short of what a terminal run spends.
const MaxRunCalls = 9 + MaxCheckCalls

// RunCalls is MaxRunCalls for a run whose fact-check is held to checks calls
// (fact_check_max_calls, 0 for no cap), and with recheck one more, for the
// second opinion of models.recheck.
func RunCalls(checks int, recheck bool) int {
	s := splitFor(checks)
	return MaxRunCalls - MaxCheckCalls + s.claims + maxSweepChecks + s.inferences + btoi(recheck)
}

// maxTopicQueries is the most searches one sub-topic sends: its query and the
// fallback (see subQueries). A follow-up sends its query alone.
const maxTopicQueries = 2

// MaxSearches is the most searches a checked run at m sends. Each is a model
// request only when the model has to suggest its URLs: one when a web search
// failed or found nothing on the subject, and up to two with web search off,
// where pages that could not be read are replaced once (see replaceUnread).
// conflicts is whether the run resolves conflicts (ConflictsRun).
func (m DepthMode) MaxSearches(conflicts bool) int {
	return maxTopicQueries*m.SubTopics + MaxFollowUps + btoi(conflicts)*MaxConflictSearches
}

// ConflictCalls is what resolving conflicts adds to a run's RunCalls, its
// searches apart.
func ConflictCalls(conflicts bool) int { return btoi(conflicts) * conflictCalls }
