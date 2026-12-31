package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// readingAsk is what the planner is told of the reading, after it and last.
// Given before the search results, whose closing instruction plans from what
// they name, the reader's answer was followed in name only: told to include
// another kind of thing, the planner titled a sub-topic for it and filled it
// with what the results listed. An answer typed in the reader's own words
// often says what to cover rather than answering the question put to it.
const readingAsk = "\n\nThe reader's words above decide what the plan covers: an answer that does not answer its " +
	"question is an instruction on what to cover or leave out, and where two disagree the later one holds. Plan " +
	"sub-topics that research what they ask for, naming the actual instances of it, from the search results " +
	"where they name some and from what you know where they do not. Never put under its name things of another " +
	"kind because the results list them."

// draftPrompt is the planner's user message when the reader asks for a change
// to a plan under review (Breadth.Draft). A sub-topic the change leaves
// alone is named by its id and copied here: retyped by the model, its query
// and terms came back reworded, edits the reader had made included. The plan
// is fenced, having been written from search results.
func draftPrompt(question string, b Breadth) string {
	type row struct {
		ID    string   `json:"id"`
		Name  string   `json:"name"`
		Notes string   `json:"notes,omitempty"`
		Query string   `json:"query,omitempty"`
		Terms []string `json:"terms,omitempty"`
	}
	rows := make([]row, len(b.Draft))
	for i, t := range b.Draft {
		rows[i] = row{draftID(i), t.Name, t.Notes, t.Query, t.Terms}
	}
	plan, _ := json.Marshal(rows) // strings only: it cannot fail
	return fmt.Sprintf("The reader is reviewing this plan for the question and asked for a change to it:\n%s\n\n"+
		"Answer with the whole plan as changed, at most %d sub-topics, most essential first. A sub-topic the "+
		"change does not touch is only its id, {\"id\":\"p1\"}; one the reader asked to drop is left out, and no other is; one it changes or adds "+
		"is given in full (name, notes, query, terms) with no id. Change nothing the reader did not ask to "+
		"change, and make the change they asked for even when the plan would be smaller or larger for it. %s\n\nQuestion: %s",
		Untrusted(string(plan)), b.Max, titleAsk, question)
}

// draftID is the id a sub-topic of a draft goes by in draftPrompt. Not a
// bare number, which is the place models give the sub-topics they write.
func draftID(i int) string { return fmt.Sprintf("p%d", i+1) }

// refined are the sub-topics of a changed plan: those of the draft the answer
// names by id, as they were, and those it wrote. An answer that is no plan is
// an error, never the stand-in topics a first plan falls back on: the reader
// has a plan, which the caller keeps.
func refined(out string, b Breadth) ([]SubTopic, error) {
	byID := map[string]int{}
	for i := range b.Draft {
		byID[draftID(i)] = i
	}
	at := map[int]int{} // a draft topic's place in kept
	var kept []SubTopic
	for _, t := range planItems(out) {
		i, ok := byID[strings.ToLower(strings.TrimSpace(t.ID))]
		place, seen := at[i]
		name := flat(t.Name)
		// An id given again under its own name is that topic; under another
		// it may be a new one the model numbered, and neither is lost.
		own := ok && (name == "" || strings.EqualFold(name, flat(b.Draft[i].Name)))
		switch {
		case !ok && name == "":
			return nil, fmt.Errorf("the planner named a sub-topic the plan does not have (%q)", cmp.Or(t.ID, "no id"))
		case own && seen:
			kept = slices.Replace(kept, place, place+1, written(t, kept[place])...)
			continue
		case own:
			at[i] = len(kept)
		}
		kept = append(kept, written(t, b.Draft[i])...) // a row under no id has a name
	}
	switch {
	case len(kept) == 0:
		return nil, errors.New("the planner gave no changed plan")
	case b.Max > 0 && len(kept) > b.Max:
		return nil, fmt.Errorf("the planner gave %d sub-topics: at most %d", len(kept), b.Max)
	}
	return kept, nil
}

// written is what the answer's t gives: the sub-topic d its id names with what
// t changes when t has no name, and otherwise t itself, given in full.
func written(t, d SubTopic) []SubTopic {
	if flat(t.Name) == "" {
		return []SubTopic{over(d, t)}
	}
	t.ID = ""
	return finalizeSubTopics([]SubTopic{t})
}

// over is the draft's sub-topic d with what t, given under its id, changes:
// nothing when it is the id alone.
func over(d, t SubTopic) SubTopic {
	d.Papers = d.Papers || t.Papers
	d.Query, d.Notes = cmp.Or(strings.TrimSpace(t.Query), d.Query), cmp.Or(strings.TrimSpace(t.Notes), d.Notes)
	if terms := cleanTerms(t.Terms); len(terms) > 0 {
		d.Terms = terms
	}
	return d
}

// leadsFor is what a plan's searches ask: the question, and with a draft the
// change the reader asked for, which is often a subject the question's own
// results do not name.
func leadsFor(question string, b Breadth, reading []Clarification) string {
	if len(b.Draft) == 0 || len(reading) == 0 {
		return question
	}
	return flat(question) + " " + reading[len(reading)-1].Answer
}
