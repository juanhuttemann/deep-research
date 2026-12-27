package kb

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Run states in a check, a closed set.
const (
	// StateComplete is a run that finished and saved its report.
	StateComplete = "complete"
	// StateFailed is a run saved with an error: its report is incomplete.
	StateFailed = "failed"
	// StateStopped is a run interrupted before its report, left as a
	// checkpoint that --resume continues.
	StateStopped = "stopped"
)

// Head is what a check reads of a run's file: the keys at its head.
type Head struct {
	Question string
	Title    string
	// RunDate is when the run finished; zero when the file has none.
	RunDate time.Time
	State   string
	// Origin is Record's: one run of each is listed.
	Origin string
	// Model is the recorded model name, empty when absent.
	Model string
	// Depth, Confidence and Blocked are what the run's .json says of its
	// tier, its confidence and how many of its conclusions and
	// recommendations the fact-check blocked; ""/nil where it does not say
	// (a checkpoint, an instant or older run).
	Depth      string
	Confidence string
	Blocked    *int
}

// HeadReader reads a Head from the start of a run's .json, or of a
// checkpoint when checkpoint is set, returns ErrIgnored for a known helper
// file, or rejects it (see Rejected). It is the CLI's, which knows the files'
// schemas. It should stop reading once it has what it needs: the pages come
// long after.
type HeadReader func(r io.Reader, checkpoint bool) (Head, error)

// CheckResult is the answer to a check, the JSON envelope as printed.
type CheckResult struct {
	KB       int     `json:"kb"`
	Question string  `json:"question"`
	Root     string  `json:"root"`
	Runs     []Asked `json:"runs"`
	// Total counts every run of the question, Runs only the first limit.
	Total int `json:"total"`
	// Related lists non-exact runs whose question and title cover at least
	// half of the query's distinctive terms, ranked by overlap then recency,
	// capped at limit.
	Related []Asked `json:"related"`
	Skipped []Skip  `json:"skipped"`
	// Unread counts the skipped files that may be runs (see unread).
	Unread int    `json:"unread"`
	Error  *Error `json:"error"`
}

// Asked is one saved run, as a check or a list shows it.
type Asked struct {
	Path     string     `json:"path"`
	Question string     `json:"question"`
	Title    *string    `json:"title"`
	RunDate  *time.Time `json:"run_date"`
	State    string     `json:"state"`
	Model    *string    `json:"model,omitempty"`
	// Depth and Confidence are null where the run's file does not say.
	Depth      *string `json:"depth"`
	Confidence *string `json:"confidence"`
	// Blocked counts the run's conclusions and recommendations the
	// fact-check did not approve; null without an analysis to count.
	Blocked *int `json:"blocked"`
}

const checkpointSuffix = ".partial.json"

// checkFile is a file a check reads: a run's .json, or a checkpoint.
func checkFile(name string) bool {
	return runFile(name) || strings.HasSuffix(name, checkpointSuffix) && !strings.HasPrefix(name, ".")
}

// SameQuestion reports whether two questions are the same one asked again:
// equal once Unicode case is folded and runs of white space are one space.
// Punctuation, numbers and wording count. "cheaper than" and "more
// expensive than" share nearly every word and ask the opposite, so a
// question reworded is not an exact match; Check surfaces close paraphrases
// separately under Related with their verbatim questions.
func SameQuestion(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// Check finds the saved runs of question under the root, newest first, at
// most limit; finished, failed and stopped ones alike. Non-exact runs whose
// question and title overlap the query's distinctive terms are returned in
// Related, ranked by overlap coverage then recency, also capped at limit.
// It reads only each file's head, never the index. A missing root has none.
func (a Base) Check(ctx context.Context, question string, limit int) (*CheckResult, error) {
	res := &CheckResult{KB: Version, Question: question, Root: a.Root, Runs: []Asked{}, Related: []Asked{}, Skipped: []Skip{}}
	qTerms := foldTokens(question)
	var all []Asked
	var related []relatedRun
	skips, err := a.eachHead(ctx, func(rel string, h Head) {
		if SameQuestion(h.Question, question) {
			all = append(all, asked(rel, h))
			return
		}
		if score := relatedScore(qTerms, h); score >= minCoverage {
			related = append(related, relatedRun{run: asked(rel, h), score: score})
		}
	})
	if err != nil {
		return failedHeads(res, err)
	}
	res.Skipped = append(res.Skipped, skips...)
	sortNewest(all)
	res.Total = len(all)
	res.Unread = unread(res.Skipped)
	res.Runs = append(res.Runs, all[:min(limit, len(all))]...)
	res.Related = topRelated(related, limit)
	return res, nil
}

// eachHead calls each with every run under the root, in file order, one of
// each Origin, and returns the files it passed over. A missing root has
// none. An unreadable root is an *Error; any other error is ctx's.
func (a Base) eachHead(ctx context.Context, each func(rel string, h Head)) ([]Skip, error) {
	root, err := os.OpenRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
	files, skips, err := listFiles(root, checkFile)
	if err != nil {
		return nil, errorf(CodeRootUnreadable, "cannot list %s: %v", a.Root, err)
	}
	origins := map[string]bool{}
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := a.readHead(root, rel)
		if errors.Is(err, ErrIgnored) {
			continue
		}
		if err != nil {
			skips = append(skips, Skip{Path: rel, Reason: headSkip(err)})
			continue
		}
		if h.Origin != "" && origins[h.Origin] {
			continue
		}
		origins[h.Origin] = true
		each(rel, h)
	}
	return skips, nil
}

// failedHeads is the answer when eachHead failed: res, to carry the error in
// its envelope, or none when the caller cancelled.
func failedHeads[T any](res *T, err error) (*T, error) {
	var e *Error
	if errors.As(err, &e) {
		return res, err
	}
	return nil, err
}

// sortNewest orders runs newest first, the undated last, then by path.
func sortNewest(runs []Asked) {
	slices.SortFunc(runs, func(x, y Asked) int {
		return cmp.Or(newerFirst(deref(x.RunDate), deref(y.RunDate)), strings.Compare(x.Path, y.Path))
	})
}

type relatedRun struct {
	run   Asked
	score float64
}

func topRelated(related []relatedRun, limit int) []Asked {
	slices.SortFunc(related, func(x, y relatedRun) int {
		return cmp.Or(
			cmp.Compare(y.score, x.score),
			newerFirst(deref(x.run.RunDate), deref(y.run.RunDate)),
			strings.Compare(x.run.Path, y.run.Path),
		)
	})
	n := min(limit, len(related))
	out := make([]Asked, 0, n)
	for _, r := range related[:n] {
		out = append(out, r.run)
	}
	return out
}

func relatedScore(qTerms []string, h Head) float64 {
	if len(qTerms) == 0 {
		return 0
	}
	cTerms := foldTokens(h.Question + " " + h.Title)
	return overlapCoverage(qTerms, cTerms)
}

// foldTokens splits s into unique case- and accent-folded alphanumeric tokens
// with common English stop words dropped, staying pure Go so Check never
// touches SQLite.
func foldTokens(s string) []string {
	var buf strings.Builder
	seen := map[string]bool{}
	var out []string
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		tok := buf.String()
		buf.Reset()
		if !stopWords[tok] && !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			buf.WriteRune(unicode.ToLower(r))
			continue
		}
		flush()
	}
	flush()
	return out
}

func overlapCoverage(qTerms, cTerms []string) float64 {
	if len(qTerms) == 0 || len(cTerms) == 0 {
		return 0
	}
	hits := 0
	for _, q := range qTerms {
		for _, c := range cTerms {
			if termMatch(q, c) {
				hits++
				break
			}
		}
	}
	return float64(hits) / float64(len(qTerms))
}

// termMatch reports whether two folded tokens are equal or one is a prefix of
// the other with the shorter token at least minPrefixRunes long, so singular
// and plural forms ("glacier"/"glaciers") match in either direction without
// short words ("ice"/"ai") over-matching.
func termMatch(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return utf8.RuneCountInString(a) >= minPrefixRunes && strings.HasPrefix(b, a)
}

// readHead reads rel's head. A checkpoint records no finishing time, so
// its date is when it was last written.
func (a Base) readHead(root *os.Root, rel string) (Head, error) {
	root, name, done, err := openParent(root, rel)
	if err != nil {
		return Head{}, err
	}
	defer done()
	f, info, err := openEntry(root, name)
	if err != nil {
		return Head{}, err
	}
	defer func() { _ = f.Close() }()
	if info.Size() > maxArtifact {
		return Head{}, errTooLarge
	}
	stopped := strings.HasSuffix(name, checkpointSuffix)
	h, err := a.Head(io.LimitReader(f, maxArtifact), stopped)
	if err != nil {
		return Head{}, err
	}
	if stopped {
		h.State, h.RunDate = StateStopped, info.ModTime()
	}
	return h, nil
}

// headSkip is the Skip reason for a head that could not be read: the
// reader's rejection, or the read's failure.
func headSkip(err error) string {
	var r *Reject
	if errors.As(err, &r) {
		return r.Reason
	}
	return skipReason(err)
}

func asked(rel string, h Head) Asked {
	out := Asked{Path: rel, Question: h.Question, Title: optional(h.Title), State: h.State,
		Model: optional(h.Model), Depth: optional(h.Depth), Confidence: optional(h.Confidence), Blocked: h.Blocked}
	out.RunDate = datePtr(h.RunDate)
	return out
}

func deref(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
