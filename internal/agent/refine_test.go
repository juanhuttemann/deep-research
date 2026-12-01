package agent

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

var draft = []SubTopic{
	{ID: "1", Name: "Ferries", Notes: "n", Query: "ferry timetable", Terms: []string{"ferry"}},
	{ID: "2", Name: "iOS apps", Query: "typed by the reader"},
}

func refineWith(t *testing.T, answer string) (Outline, string, error) {
	t.Helper()
	var sent string
	a := &impl{plan: func(_ context.Context, p string) (string, error) {
		sent = p
		return answer, nil
	}}
	out, err := a.Plan(context.Background(), "q", Breadth{Max: 3, Draft: draft}, []Clarification{{Answer: "cover trains too"}})
	return out, sent, err
}

// A sub-topic a change leaves alone is the draft's own, terms and the
// reader's edits included: retyped by the model, they came back reworded.
func TestRefineKeepsUntouchedSubTopicsAsTheyWere(t *testing.T) {
	out, sent, err := refineWith(t, `{"title":"Getting there","subtopics":[{"id":"p2"},{"id":"P1"},{"name":"trains","query":"rail"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.SubTopics) != 3 || !reflect.DeepEqual(out.SubTopics[0], draft[1]) || !reflect.DeepEqual(out.SubTopics[1], draft[0]) ||
		out.SubTopics[2].Query != "rail" || out.Title != "Getting there" {
		t.Errorf("plan = %+v", out)
	}
	for _, want := range []string{`"id":"p1","name":"Ferries"`, "typed by the reader", "Question: q", "Asked at the plan's review: cover trains too"} {
		if !strings.Contains(sent, want) {
			t.Errorf("prompt lacks %q:\n%s", want, sent)
		}
	}
}

// An answer under a kept id that changes the topic is the changed topic, and
// one named twice is there once.
func TestRefineTakesAChangedSubTopic(t *testing.T) {
	out, _, err := refineWith(t, `{"subtopics":[{"id":"p1","name":"Night ferries","query":"night ferry"},{"id":"p2"},{"id":"p2"}]}`)
	if err != nil || len(out.SubTopics) != 2 || out.SubTopics[0].Name != "Night Ferries" && out.SubTopics[0].Name != "Night ferries" {
		t.Errorf("plan = %+v, err %v", out, err)
	}
}

// An id given bare and again with a change is the changed topic: the second
// row was dropped and the change reported as made.
func TestRefineMergesAnIDGivenTwice(t *testing.T) {
	for _, second := range []string{`{"id":"p1","query":"night ferries"}`, `{"id":"p1","name":"ferries","query":"night ferries","terms":["ferry"]}`} {
		out, _, err := refineWith(t, `{"subtopics":[{"id":"p1"},{"id":"p2"},`+second+`]}`)
		if err != nil || len(out.SubTopics) != 2 || out.SubTopics[0].Query != "night ferries" ||
			!reflect.DeepEqual(out.SubTopics[0].Terms, []string{"ferry"}) {
			t.Errorf("%s: plan = %+v, err %v", second, out, err)
		}
	}
}

// A change to a sub-topic's terms or notes alone is a change: taken for the
// draft's own, it was dropped and reported as made.
func TestRefineTakesChangedTermsAlone(t *testing.T) {
	out, sent, err := refineWith(t, `{"subtopics":[{"id":"p1","name":"Ferries","query":"ferry timetable","terms":["night"]}]}`)
	if err != nil || len(out.SubTopics) != 1 || !reflect.DeepEqual(out.SubTopics[0].Terms, []string{"night"}) {
		t.Errorf("plan = %+v, err %v", out, err)
	}
	out, _, err = refineWith(t, `{"subtopics":[{"id":"p1","terms":["night"]}]}`)
	if err != nil || len(out.SubTopics) != 1 || out.SubTopics[0].Query != "ferry timetable" || !reflect.DeepEqual(out.SubTopics[0].Terms, []string{"night"}) {
		t.Errorf("under its id alone: %+v, err %v", out, err)
	}
	if !strings.Contains(sent, `"terms":["ferry"]`) {
		t.Errorf("the draft was sent without its terms:\n%s", sent)
	}
}

// The reader has a plan: an answer that is no plan never replaces it with
// the topics a first plan falls back on, nor drops what it cannot name.
func TestRefineRefusesAnAnswerThatIsNoPlan(t *testing.T) {
	for _, bad := range []string{"", "I changed it.", `{"subtopics":[]}`, `{"subtopics":[{"id":"p9"}]}`,
		`{"subtopics":[{"id":"p1"},{"id":"p2"},{"name":"A"},{"name":"B"}]}`} {
		if out, _, err := refineWith(t, bad); err == nil {
			t.Errorf("%q made the plan %+v", bad, out.SubTopics)
		}
	}
}

// The change is searched with the question, since the question's own results
// seldom name what the reader asks to add; a first plan searches what it did.
func TestRefineSearchesTheChange(t *testing.T) {
	reading := []Clarification{{Question: "Which?", Answer: "EU"}, {Answer: "trains"}}
	if got := leadsFor("q\nr", Breadth{Draft: draft}, reading); got != "q r trains" {
		t.Errorf("searches %q", got)
	}
	if got := leadsFor("q\nr", Breadth{}, reading); got != "q\nr" {
		t.Errorf("a first plan searches %q", got)
	}
}
