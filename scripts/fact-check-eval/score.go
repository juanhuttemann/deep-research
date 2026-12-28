package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// runCounts is what one question's run came to.
type runCounts struct {
	question
	// Outcome is complete, incomplete (the report says why in Error),
	// no_report, or interrupted: no report, and the script did not see the
	// launch end.
	Outcome  string   `json:"outcome"`
	Error    string   `json:"error,omitempty"`
	ExitCode int      `json:"exit_code"`
	Date     string   `json:"date,omitempty"`
	ServedBy []string `json:"served_by,omitempty"`
	// RightModel is false for a run another model answered part of: it is
	// left out of the sample.
	RightModel bool    `json:"right_model"`
	Confidence string  `json:"confidence,omitempty"`
	Seconds    float64 `json:"seconds"`
	Tokens     int     `json:"tokens"`
	CostUSD    float64 `json:"cost_usd"`

	Claims int `json:"claims"`
	// Computed claims are decided by arithmetic in code. Kept, Dropped and
	// Unchecked are the others.
	Computed int            `json:"computed"`
	Kept     int            `json:"kept"`
	Dropped  map[string]int `json:"dropped,omitempty"`
	// QuoteNotFound is how many of Dropped the checker had supported and code
	// rejected, its quote not being on the page.
	QuoteNotFound int `json:"quote_not_found"`
	Unchecked     int `json:"unchecked"`

	// Statements are the conclusions and recommendations as first written:
	// Approved, Rewritten (blocked, with an approved revision), Blocked
	// (without one) or StatementsUnchecked.
	Statements          int `json:"statements"`
	Approved            int `json:"approved"`
	Rewritten           int `json:"rewritten"`
	Blocked             int `json:"blocked"`
	StatementsUnchecked int `json:"statements_unchecked"`
}

func countRun(r finishedRun, usd float64) runCounts {
	c := runCounts{question: r.question, Outcome: "no_report", ExitCode: r.ExitCode, CostUSD: usd,
		Date: r.Started.Format(time.DateOnly), Dropped: map[string]int{}}
	if r.Finished.IsZero() {
		c.Outcome = "interrupted"
	} else {
		c.Seconds = math.Round(r.Finished.Sub(r.Started).Seconds())
	}
	if r.meta == nil {
		return c
	}
	m := r.meta
	c.Outcome, c.Error, c.Tokens, c.Confidence = "complete", m.Error, m.Tokens, m.Confidence
	c.ServedBy, c.RightModel = m.ServedBy, rightModel(m)
	if m.Error != "" {
		c.Outcome = "incomplete"
	}
	if m.Analysis != nil {
		c.countClaims(m.Analysis.Claims)
		c.countStatements(statements(m.Analysis))
	}
	return c
}

func (c *runCounts) countClaims(claims []agent.Claim) {
	c.Claims = len(claims)
	for _, cl := range claims {
		switch {
		case cl.Computed != "":
			c.Computed++
		case cl.Status == "" || unchecked(cl.Note):
			c.Unchecked++
		case cl.Status == supported:
			c.Kept++
		default:
			c.Dropped[cl.Status]++
			if strings.HasPrefix(cl.Note, "quote_not_located") {
				c.QuoteNotFound++
			}
		}
	}
}

func (c *runCounts) countStatements(sts []statement) {
	rewritten := map[string]bool{}
	for _, s := range sts {
		if s.Blocked == "" && s.Revises != "" {
			rewritten[s.Revises] = true
		}
	}
	for _, s := range sts {
		if s.Revises != "" {
			continue
		}
		c.Statements++
		switch {
		case s.Blocked == "":
			c.Approved++
		case rewritten[s.id]:
			c.Rewritten++
		case unchecked(s.Blocked):
			c.StatementsUnchecked++
		default:
			c.Blocked++
		}
	}
}

// tally is the reviewer's answers to one group of items.
type tally struct {
	Population int `json:"population,omitempty"`
	Asked      int `json:"asked"`
	// Supported and NotSupported count answers whose quote was found in the
	// text; the other fields are answers that decide nothing.
	Supported     int `json:"supported"`
	NotSupported  int `json:"not_supported"`
	CantTell      int `json:"cant_tell"`
	QuoteNotFound int `json:"quote_not_found"`
	Invalid       int `json:"invalid"`
	// Disagree is how many of Supported and NotSupported go against drsh (or
	// a case's label), with the rate's 95% Wilson interval.
	Disagree int       `json:"disagree"`
	Rate     *interval `json:"rate,omitempty"`
}

type interval struct {
	Rate float64 `json:"rate"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

func (t *tally) add(it item, r reply) {
	t.Asked++
	switch {
	case r.Outcome != outcomeAnswered:
		t.Invalid++
	case r.Answer == answerCantTell:
		t.CantTell++
	case !r.QuoteFound:
		t.QuoteNotFound++
	default:
		if r.Answer == answerSupported {
			t.Supported++
		} else {
			t.NotSupported++
		}
		if disagrees(it, r) {
			t.Disagree++
		}
	}
}

// disagrees reports whether a usable answer goes against what drsh did.
func disagrees(it item, r reply) bool {
	if r.Outcome != outcomeAnswered || r.Answer == answerCantTell || !r.QuoteFound {
		return false
	}
	switch it.Group {
	case groupKept, groupApproved, groupRewritten:
		return r.Answer == answerNotSupported
	case groupDropped, groupBlocked:
		return r.Answer == answerSupported
	}
	return false // see compared
}

// compared reports whether the reviewer's answer can agree or disagree with
// what drsh did, or with the label. In the other groups it was not shown what
// that rests on, so they get counts and no rate.
func compared(group string) bool { return group != groupBlockedPremise && group != groupElsewhere }

// wilson is the 95% score interval of k in n, nil for none.
func wilson(k, n int) *interval {
	if n == 0 {
		return nil
	}
	const z = 1.959964
	p, f := float64(k)/float64(n), float64(n)
	mid := (p + z*z/(2*f)) / (1 + z*z/f)
	half := z / (1 + z*z/f) * math.Sqrt(p*(1-p)/f+z*z/(4*f*f))
	return &interval{Rate: p, Low: max(0, mid-half), High: min(1, mid+half)}
}

// tallies groups the answers by what drsh did, and the dropped claims by
// status too. Every item must have an answer.
func tallies(items []item, replies map[string]reply, population map[string]int) (map[string]*tally, error) {
	out := map[string]*tally{}
	for _, it := range items {
		r, ok := replies[it.ID]
		if !ok {
			return nil, fmt.Errorf("item %s has no answer: run review again", it.ID)
		}
		keys := []string{it.Group}
		if it.Group == groupDropped && it.Status != answerNotSupported {
			keys = append(keys, groupDropped+"/"+it.Status)
		}
		for _, k := range keys {
			if out[k] == nil {
				out[k] = &tally{Population: population[k]}
			}
			out[k].add(it, r)
		}
	}
	for k, t := range out {
		if compared(k) {
			t.Rate = wilson(t.Disagree, t.Supported+t.NotSupported)
		}
	}
	return out, nil
}

// published is one item as it is published: what each side decided and why,
// the pages by URL and without their text, which is not ours to publish.
type published struct {
	item
	Reviewer  reply `json:"reviewer"`
	Disagrees bool  `json:"disagrees"`
}

func publish(items []item, replies map[string]reply) []published {
	out := make([]published, 0, len(items))
	for _, it := range items {
		it.Pages = slices.Clone(it.Pages)
		for i := range it.Pages {
			it.Pages[i].Text = ""
		}
		out = append(out, published{it, replies[it.ID], disagrees(it, replies[it.ID])})
	}
	return out
}

type labelledScore struct {
	Cases int `json:"cases"`
	// NotAsked are labels the reviewer's question does not fit (METHOD.md).
	NotAsked int               `json:"labels_not_asked"`
	Groups   map[string]*tally `json:"groups"`
}

type results struct {
	DrshVersion    string            `json:"drsh_version"`
	MeasuredModel  string            `json:"measured_model"`
	ReviewerModel  string            `json:"reviewer_model"`
	ReviewerEffort string            `json:"reviewer_effort"`
	ReviewDates    []string          `json:"review_dates"`
	TotalUSD       float64           `json:"total_usd"`
	Runs           []runCounts       `json:"runs"`
	Labelled       labelledScore     `json:"labelled"`
	Seed           string            `json:"seed"`
	NotReviewable  map[string]int    `json:"not_reviewable,omitempty"`
	Groups         map[string]*tally `json:"groups"`
}

// scoreAll writes the published data: results.json, both sets' items and
// answers, and the questions, configuration and prompts they came from.
func scoreAll(work, cases, out string) error {
	runs, err := loadRuns(work)
	if err != nil {
		return err
	}
	var s sample
	if err := readJSON(samplePath(work), &s); err != nil {
		return err
	}
	labelled, n, left, err := labelledItems(cases)
	if err != nil {
		return err
	}
	res := results{DrshVersion: measuredVersion, MeasuredModel: measuredModel, ReviewerModel: reviewerModel,
		ReviewerEffort: reviewerEffort, Seed: s.Seed, NotReviewable: s.NotReviewable, Labelled: labelledScore{Cases: n, NotAsked: left}}
	m, err := openMeter(work, "", nil)
	if err != nil {
		return err
	}
	res.TotalUSD = m.spent("")
	for _, r := range runs {
		res.Runs = append(res.Runs, countRun(r, m.spent(r.ID)))
	}
	labelledReplies, err := finalReplies(work, labelledSet)
	if err != nil {
		return err
	}
	sampleReplies, err := finalReplies(work, sampledSet)
	if err != nil {
		return err
	}
	if res.Labelled.Groups, err = tallies(labelled, labelledReplies, nil); err != nil {
		return err
	}
	if res.Groups, err = tallies(s.Items, sampleReplies, s.Population); err != nil {
		return err
	}
	res.ReviewDates = dates(labelledReplies, sampleReplies)
	return errors.Join(
		writeJSON(filepath.Join(out, "results.json"), res),
		writeJSON(filepath.Join(out, "labelled.json"), publish(labelled, labelledReplies)),
		writeJSON(filepath.Join(out, "sample.json"), publish(s.Items, sampleReplies)),
		os.WriteFile(filepath.Join(out, "questions.json"), questionsJSON, 0o644),
		os.WriteFile(filepath.Join(out, "drsh-config.yaml"), drshConfig, 0o644),
		os.WriteFile(filepath.Join(out, "prompt-claim.md"), []byte(claimPrompt), 0o644),
		os.WriteFile(filepath.Join(out, "prompt-statement.md"), []byte(statementPrompt), 0o644),
	)
}

// dates are the days answers were given on.
func dates(sets ...map[string]reply) []string {
	var out []string
	for _, set := range sets {
		for _, r := range set {
			out = append(out, r.Time.Format(time.DateOnly))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
