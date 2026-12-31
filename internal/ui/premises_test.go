package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// checkerCaseNamed is a frozen checker case as a run would hold it.
func checkerCaseNamed(t *testing.T, name string) (*agent.Analysis, []agent.Finding) {
	t.Helper()
	a, findings, _ := checkerCaseIn(t, name)
	return a, findings
}

func checkerCaseIn(t *testing.T, name string) (*agent.Analysis, []agent.Finding, checkerCase) {
	t.Helper()
	for _, c := range loadCheckerCases(t) {
		if c.Name == name {
			a := &agent.Analysis{Question: c.Question, Claims: c.Claims, Conclusions: c.Conclusions}
			checkAnalysis(a, c.Findings)
			return a, c.Findings, c
		}
	}
	t.Fatalf("no checker case %s", name)
	return nil, nil, checkerCase{}
}

// packet is unit id's part of an inference prompt.
func packet(t *testing.T, prompt, id string) string {
	t.Helper()
	_, rest, ok := strings.Cut(prompt, "  - "+id+": ")
	if !ok {
		t.Fatalf("no packet for %s in:\n%s", id, prompt)
	}
	p, _, _ := strings.Cut(rest, "\n  - ")
	return p
}

func inferencePrompts(a *agent.Analysis, findings []agent.Finding, retrieved bool) string {
	var sb strings.Builder
	for _, p := range inferenceCheckParts(a, findings, retrieved, maxInferenceChecks) {
		sb.WriteString(unmarked.Replace(p.prompt))
	}
	return sb.String()
}

// A conclusion was blocked for naming the estimate its premise calls "the
// estimates" and the author's first name: the page says both, and the check
// was shown neither.
func TestInferenceCheckSeesWhatAPremiseRefersTo(t *testing.T) {
	a, findings := checkerCaseNamed(t, "passage-identifies-premise")
	p := packet(t, inferencePrompts(a, findings, true), "k1")
	for _, want := range []string{
		"source passage of c1, c2 (clarifies what the premise refers to, adds no finding): \"This paper investigates the 85-percent accuracy claim",
		"[name note: the name Maja Lindqvist is stated in the run, by a source passage of c3: \"Maja K. Lindqvist,",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the packet lacks %q:\n%s", want, p)
		}
	}
	if n := strings.Count(p, "This paper investigates"); n != 1 {
		t.Errorf("a passage two premises share is given %d times", n)
	}
	if p := inferencePrompts(a, findings, false); strings.Contains(p, "source passage") || strings.Contains(p, "name note") {
		t.Errorf("a run that retrieved nothing gives passages:\n%s", p)
	}
}

// The passages must not lend a wrong detail support: no note vouches for a
// name the run does not state, and the program still blocks a number no
// claim states whatever the check answers.
func TestPassagesDoNotExcuseAWrongDetail(t *testing.T) {
	a, findings := checkerCaseNamed(t, "passage-wrong-detail")
	prompt := inferencePrompts(a, findings, true)
	if p := packet(t, prompt, "k2"); strings.Contains(p, "name note") {
		t.Errorf("a wrong first name is vouched for:\n%s", p)
	}
	for i := range a.Claims {
		a.Claims[i].Status = statusSupported
	}
	by := map[string][]agent.Inference{}
	for _, inf := range follows("k1", "k2", "k3", "k4", "k5") {
		by[inf.ID] = append(by[inf.ID], inf)
	}
	blockUnits(a, by)
	for i, figure := range map[int]string{2: "71", 3: "2023"} {
		if !strings.Contains(a.Conclusions[i].Blocked, figure) {
			t.Errorf("k%d states %s and stands: %q", i+1, figure, a.Conclusions[i].Blocked)
		}
	}
	if a.Conclusions[0].Blocked != "" {
		t.Errorf("k1 blocked: %s", a.Conclusions[0].Blocked)
	}
}

// The note on a figure taken from the question told the check to refuse it
// even where the passage shows the premise is about that figure.
func TestQuestionFigureNoteAllowsForPassages(t *testing.T) {
	a, findings := checkerCaseNamed(t, "passage-identifies-premise")
	a.Claims[0].Criterion, a.Question = "", "Is Tern 85 percent accurate?"
	p := packet(t, inferencePrompts(a, findings, true), "k1")
	if !strings.Contains(p, "figure(s) 85 from the question") || !strings.Contains(p, "read as their source passages identify them") {
		t.Errorf("packet:\n%s", p)
	}
}

// A figure only the passage states is no premise: it identifies what a claim
// is about, and a conclusion that states it is still blocked by the program
// unless a claim or the question gives it.
func TestAPassageFigureIsNotAPremise(t *testing.T) {
	a, _ := checkerCaseNamed(t, "passage-identifies-premise")
	a.Claims[0].Criterion = ""
	for i := range a.Claims {
		a.Claims[i].Status = statusSupported
	}
	blockUnits(a, map[string][]agent.Inference{"k1": follows("k1")})
	if !strings.Contains(a.Conclusions[0].Blocked, "85") {
		t.Errorf("k1 = %q, want it blocked for 85", a.Conclusions[0].Blocked)
	}
}

func TestCitedPassagesSkipWhatTheClaimDoesNotRestOn(t *testing.T) {
	findings := []agent.Finding{
		{URL: "https://a.example", Status: "ok", Content: "First block.\n\nSecond block."},
		{URL: "https://b.example", Status: "ok", Content: "Other page."},
		{URL: "https://c.example", Status: "unfetched", Content: "Recalled."},
	}
	for ref, want := range map[string]string{
		"1.2": "Second block.", "[1.1]": "First block.", // as the analyzer may write one
		"1.9": "", "1.0": "", "1": "", "x.y": "", "9.1": "",
		"2.1": "", // a page the claim does not cite
		"3.1": "", // a page nothing fetched
	} {
		c := agent.Claim{ID: "c1", Text: "x", Refs: []string{ref}, Sources: []string{"https://a.example", "https://c.example"}}
		got := strings.Join(citedPassages([]agent.Claim{c}, findings).passages["c1"], "|")
		if got != want {
			t.Errorf("ref %q gives %q, want %q", ref, got, want)
		}
	}
}

// One premise with many passages must not take the whole share of a unit.
func TestPassagesShareAUnitsBudget(t *testing.T) {
	big := func(c string) string { return strings.Repeat(c, 1400) }
	src := premiseSources{passages: map[string][]string{
		"c1": {big("a"), big("b"), big("c"), big("d")}, "c2": {big("e")}}}
	got := src.of([]string{"c1", "c2"})
	size, second := 0, false
	for _, p := range got {
		size += len(p.text)
		second = second || p.claims[0] == "c2"
	}
	if size > maxUnitPassageBytes || !second {
		t.Errorf("%d passages of %d bytes, c2 among them %v", len(got), size, second)
	}
}

func TestNameNotes(t *testing.T) {
	src := premiseSources{passages: map[string][]string{"c9": {
		"Written by Zoë Q. Marchetti, professor of law.", "The Alpha Pro ships in May.", "Thanks to Ana. Ruiz left."}}}
	stated := []string{"Marchetti argues the rule is void.", "Alpha is fast.", "Ruiz agrees."}
	for text, want := range map[string]bool{
		"Zoe Marchetti argues the rule is void.":    true, // with or without the accent
		"Zoë Marchetti’s paper calls it void.":      true,
		"Marchetti argues the rule is void.":        false,
		"Paul Marchetti argues the rule is void.":   false,
		"Alpha Pro is fast.":                        false, // another product
		"Ana Ruiz agrees.":                          false, // two sentences, not a name
		"Z. Marchetti argues that the rule is void": false,
	} {
		if got := src.nameNotes(text, stated); (len(got) > 0) != want {
			t.Errorf("%q: notes %q, want any: %v", text, got, want)
		}
	}
}

// The month in "published in May" counted as the first name of May Smith, so
// the check was not told that another source gives the author's full name.
func TestNameNoteIsNotSuppressedByTheWordAlone(t *testing.T) {
	const author = "May Smith, author of the review."
	for _, tc := range []struct {
		name, claim, page, statement string
		want                         bool
	}{
		{"a month", "Smith's review was published in May.", "Smith published the review in May.", "May Smith's review was published in May.", true},
		{"another person", "Smith's review answers May Okafor.", "Smith answers Okafor.", "May Smith's review answers Okafor.", true},
		{"an ordinary word", "Smith's review may be revised.", "Smith may revise it.", "May Smith's review may be revised.", true},
		{"only in the passage", "Smith's review is out.", "Smith thanks May Okafor.", "May Smith's review is out.", true},
		{"full name in the premise", "May Smith's review is out.", "Smith's review is out.", "May Smith's review is out.", false},
		{"full name in its passage", "Smith's review is out.", "The review by May K. Smith is out.", "May Smith's review is out.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings := []agent.Finding{
				{URL: "https://a.example", Status: "ok", Content: tc.page},
				{URL: "https://b.example", Status: "ok", Content: author}}
			a := &agent.Analysis{
				Claims: []agent.Claim{
					{ID: "c1", Text: tc.claim, Refs: []string{"1.1"}, Sources: []string{"https://a.example"}},
					{ID: "c2", Text: "The review names its author.", Refs: []string{"2.1"}, Sources: []string{"https://b.example"}}},
				Conclusions: []agent.Recommendation{{Statement: tc.statement, Claims: []string{"c1"}}}}
			p := packet(t, inferencePrompts(a, findings, true), "k1")
			note := "[name note: the name May Smith is stated in the run, by a source passage of c2: \"" + author + "\"]"
			if got := strings.Contains(p, note); got != tc.want {
				t.Errorf("name note given: %v, want %v\n%s", got, tc.want, p)
			}
			if !tc.want && strings.Contains(p, "name note") {
				t.Errorf("a redundant note:\n%s", p)
			}
		})
	}
}

// The re-check of a revision reads the same names from the located quotes.
func TestRevisionNameNoteIsNotSuppressedByTheWordAlone(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{
		{ID: "c1", Text: "Smith's review was published in May.", Status: statusSupported},
		{ID: "c2", Text: "May Smith wrote the review.", Status: statusSupported}},
		Conclusions: []agent.Recommendation{{Statement: "May Smith's review was published in May.", Claims: []string{"c1"}}}}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{verdict("c1", "supported", "1", "Smith published it in May")}}
	if p := inferencePrompt(a, []string{"k1"}, locatedQuotes(a, fc)); !strings.Contains(unmarked.Replace(p), "the name May Smith is stated in the run, by supported claim c2") {
		t.Errorf("the re-check has no name note:\n%s", p)
	}
}

// A first name can be spelled like a preposition or a conjunction, such as On
// or Or: that word in the cited claim hid the note on who the person is.
func TestAFunctionWordCanBeAFirstName(t *testing.T) {
	for _, first := range []string{"On", "Or", "In", "An", "Will", "Thế"} {
		author := first + " Okafor, author of the review."
		findings := []agent.Finding{
			{URL: "https://a.example", Status: "ok", Content: "Okafor wrote the review."},
			{URL: "https://b.example", Status: "ok", Content: author}}
		a := &agent.Analysis{
			Claims: []agent.Claim{
				{ID: "c1", Text: "Okafor wrote " + strings.ToLower(first) + " the review.", Refs: []string{"1.1"}, Sources: []string{"https://a.example"}},
				{ID: "c2", Text: "The review names its author.", Refs: []string{"2.1"}, Sources: []string{"https://b.example"}}},
			Conclusions: []agent.Recommendation{{Statement: first + " Okafor wrote the review.", Claims: []string{"c1"}}}}
		p := packet(t, inferencePrompts(a, findings, true), "k1")
		if note := "[name note: the name " + first + " Okafor is stated in the run, by a source passage of c2: \"" + author + "\"]"; !strings.Contains(p, note) {
			t.Errorf("%s: no name note:\n%s", first, p)
		}
	}
}

// recheckAssistant answers the repair pass with revision and its check with
// follows, keeping the prompt the revision was checked with.
type recheckAssistant struct {
	*fakeAssistant
	prompt   *string
	revision agent.Recommendation
	follows  []agent.Inference
	// reviseErr and checkErr fail the repair pass's calls.
	reviseErr, checkErr error
}

func (r *recheckAssistant) Analyze(context.Context, string) (*agent.Analysis, error) {
	if r.reviseErr != nil {
		return nil, r.reviseErr
	}
	return &agent.Analysis{Conclusions: []agent.Recommendation{r.revision}}, nil
}

func (r *recheckAssistant) FactCheck(_ context.Context, p string) (*agent.FactCheckResult, error) {
	*r.prompt = p
	if r.checkErr != nil {
		return nil, r.checkErr
	}
	return &agent.FactCheckResult{Inferences: r.follows}, nil
}

// The revisions are checked with the quotes the claims passed on, and only
// those: a quote given for a claim that failed was not all found.
func TestRevisionsAreCheckedWithLocatedQuotes(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c1", Text: "Okafor's estimate is overstated.", Status: statusSupported},
			{ID: "c2", Text: "Chidi Okafor wrote the review.", Status: statusSupported},
			{ID: "c3", Text: "The review was retracted.", Status: statusInsufficient}},
		Conclusions: []agent.Recommendation{{Statement: "The estimate is wrong.", Claims: []string{"c1", "c3"}, Blocked: "c3 insufficient"}},
	}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "the 40-minute estimate is overstated"),
		verdict("c3", "supported", "1", "an invented passage")}}
	var prompt string
	d := NewDriver(&recheckAssistant{fakeAssistant: &fakeAssistant{}, prompt: &prompt, follows: follows("k2"),
		revision: agent.Recommendation{Statement: "Chidi Okafor's estimate is overstated.", Claims: []string{"c1"}, Revises: "k1"}}, &MultiSink{}, nil, 1)
	if !d.repair(context.Background(), "Is the 40-minute estimate right?", a, fc) {
		t.Fatal("the revision was not approved")
	}
	for _, want := range []string{"source passage of c1", "the 40-minute estimate is overstated",
		"name Chidi Okafor is stated in the run, by supported claim c2"} {
		if !strings.Contains(unmarked.Replace(prompt), want) {
			t.Errorf("the re-check lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "an invented passage") {
		t.Errorf("the re-check is given a quote that was not located:\n%s", prompt)
	}
}

// A revision dropped the very figure the question asked about.
func TestRepairPromptKeepsTheFigureAskedAbout(t *testing.T) {
	p := repairPrompt("Is 40 minutes right?", repeatedConclusion())
	for _, want := range []string{"When the question asks about a figure and a claim above states it",
		"cites the claim that states it", "cites the claims for both sides"} {
		if !strings.Contains(p, want) {
			t.Errorf("the repair prompt lacks %q:\n%s", want, p)
		}
	}
}

// The second conclusion a run lost: its comparison cited no baseline, and the
// rewrite dropped the figure the question asked about. What counts as a
// revision of it is held here, on scripted answers; whether a model writes
// one is for make eval-replay, which judges by the same outcome.
func TestRevisionKeepsTheFigureAndTheDecline(t *testing.T) {
	good := "Tern's accuracy fell from 61 percent overall to 52 percent on handwritten pages, so its 85 percent claim is not established."
	for _, tc := range []struct {
		name, statement string
		claims          []string
		judged          []agent.Inference
		want            string
	}{
		{"keeps both", good, []string{"c2", "c3", "c6"}, follows("k3"), revisedAsAsked},
		{"drops the figure", "Tern's accuracy fell from 61 percent overall to 52 percent on handwritten pages.", []string{"c2", "c3", "c6"}, follows("k3"), "drops 85"},
		{"no baseline", "Tern reached 52 percent on handwritten pages, against a claim of 85 percent.", []string{"c3", "c6"}, follows("k3"), "cites none of c2"},
		{"no decline", "Tern reached 61 percent overall, against a claim of 85 percent.", []string{"c2", "c6"}, follows("k3"), "cites none of c3, c4"},
		{"cites the decline without saying it", "Tern's 85 percent claim is overstated.", []string{"c2", "c3", "c6"}, follows("k3"), "says none of handwrit"},
		{"names the pages without the decline", "Tern's 85 percent claim is overstated, and it was tested on handwritten pages.", []string{"c2", "c3", "c6"}, follows("k3"), "says none of 52"},
		{"in words, not figures", "Tern's accuracy fell further on scanned forms, so its 85 percent claim is not established.", []string{"c2", "c4", "c6"}, follows("k3"), revisedAsAsked},
		{"does not follow", good, []string{"c2", "c3", "c6"}, []agent.Inference{{ID: "k3", Reason: "too strong"}}, "blocked"},
		{"a rounded figure", "Tern fell from about 60 percent overall to 52 percent on handwritten pages, against a claim of 85 percent.", []string{"c2", "c3", "c6"}, follows("k3"), "blocked: it states 60"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, c := checkerCaseIn(t, "repair-keeps-figure")
			for i := range a.Claims {
				a.Claims[i].Status = statusSupported
			}
			a.Conclusions[1].Blocked = "it does not follow from its claims: no premise gives the baseline"
			var prompt string
			d := NewDriver(&recheckAssistant{fakeAssistant: &fakeAssistant{}, prompt: &prompt, follows: tc.judged,
				revision: agent.Recommendation{Statement: tc.statement, Claims: tc.claims, Revises: "k2"}}, &MultiSink{}, nil, 1)
			d.repair(context.Background(), c.Question, a, &agent.FactCheckResult{})
			got := c.Expect.Revised[0].outcome(a)
			if !strings.HasPrefix(got, tc.want) {
				t.Errorf("outcome = %q, want %q", got, tc.want)
			}
			if answer := renderAnswer(a); tc.want == revisedAsAsked && !strings.Contains(answer, tc.statement) {
				t.Errorf("the report's answer lacks the revision:\n%s", answer)
			}
		})
	}
}

// The analyzer often gives a claim no refs, and the claim that states the name
// was then no help although its page does. The page decides, not the claim.
func TestNameIsFoundOnThePageOfAClaimWithoutRefs(t *testing.T) {
	const k1, k2 = "k1", "k2"
	for _, tc := range []struct {
		name, claim string
		refs        []string
		status      string
		want        map[string]bool
	}{
		{"no refs", "", nil, "ok", map[string]bool{k1: true, k2: false}},
		{"a ref to no block", "", []string{"1.99"}, "ok", map[string]bool{k1: true, k2: false}},
		{"a page not fetched", "", nil, "unfetched", map[string]bool{k1: false, k2: false}},
		{"a name the analyzer made up", "Jonas Lindqvist wrote the article.", nil, "ok", map[string]bool{k1: false, k2: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, findings := checkerCaseNamed(t, "passage-identifies-premise")
			a.Conclusions = []agent.Recommendation{
				{Statement: "Maja Lindqvist found the estimates overstated.", Claims: []string{"c1"}},
				{Statement: "Jonas Lindqvist found the estimates overstated.", Claims: []string{"c1"}}}
			a.Claims[2].Refs = tc.refs
			if tc.claim != "" {
				a.Claims[2].Text = tc.claim
			}
			findings[0].Status = tc.status
			prompt := inferencePrompts(a, findings, true)
			for id, want := range tc.want {
				p := packet(t, prompt, id)
				if got := strings.Contains(p, "by the page claim c3 cites: \"") && strings.Contains(p, "Maja K. Lindqvist, *Re-measuring"); got != want {
					t.Errorf("%s has the page's note: %v, want %v\n%s", id, got, want, p)
				}
				if !want && strings.Contains(p, "name note") {
					t.Errorf("%s has a note:\n%s", id, p)
				}
			}
		})
	}
}

// A computed claim is supported by its arithmetic, whatever name it gives:
// it vouched for a wrong first name at the re-check.
func TestComputedClaimsDoNotVouchForNames(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{
		{ID: "c1", Text: "Okafor's two surveys reached 300 farms.", Status: statusSupported},
		{ID: "c2", Text: "Bayo Okafor's surveys reached 300 farms in all.", Status: statusSupported, Computed: "m1"}},
		Conclusions: []agent.Recommendation{{Statement: "Bayo Okafor surveyed 300 farms.", Claims: []string{"c1"}}}}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{verdict("c2", "supported", "1", "Bayo Okafor surveyed 300 farms")}}
	if p := inferencePrompt(a, []string{"k1"}, locatedQuotes(a, fc)); strings.Contains(p, "name note") {
		t.Errorf("a computed claim vouches for a name:\n%s", p)
	}
	a.Claims[1].Computed = ""
	if p := inferencePrompt(a, []string{"k1"}, locatedQuotes(a, nil)); !strings.Contains(p, "by supported claim c2") {
		t.Errorf("a checked claim no longer does:\n%s", p)
	}
}
