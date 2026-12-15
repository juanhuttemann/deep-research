package ui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func clusteredResult() *agent.ResearchResult {
	res := testResult()
	res.Analysis = &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c1", Text: "a", Status: statusSupported, Sources: []string{"https://github.com/ana/one", "https://ana.github.io/post"}},
			{ID: "c2", Text: "b", Status: statusSupported, Sources: []string{"https://docs.example.com/x", "https://github.com/ana/two"}},
			{ID: "c3", Text: "c", Status: statusUnsourced},
		},
		Recommendations: []agent.Recommendation{
			{Choose: "x", When: "y", Claims: []string{"c3"}, Blocked: "c3 is unsourced", Failed: []string{"c3"}},
			{Choose: "x", When: "z", Claims: []string{"c1"}},
		},
		Conclusions: []agent.Recommendation{{Statement: "s", Claims: []string{"c1", "c2"}}},
	}
	return res
}

func TestBuildMetaCountsSourceClusters(t *testing.T) {
	res := clusteredResult()
	before, _ := json.Marshal(res.Analysis)
	got := BuildMeta(res, nil, "quick", 0, 0).SourceClusters
	want := &SourceClusters{
		Claims: []ClusterCount{
			{"c1", 1, []string{"github.com/ana"}},
			{"c2", 2, []string{"example.com", "github.com/ana"}},
			{"c3", 0, []string{}},
		},
		// The blocked r1 is left out, and r2 keeps its own number.
		Units: []ClusterCount{
			{"r2", 1, []string{"github.com/ana"}},
			{"k1", 2, []string{"github.com/ana", "example.com"}},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SourceClusters = %+v, want %+v", got, want)
	}
	// Information only: the statuses and approvals are as they were.
	if after, _ := json.Marshal(res.Analysis); string(after) != string(before) {
		t.Errorf("the analysis changed: %s, was %s", after, before)
	}
}

// A computed claim cites no page itself: it rests on its inputs' sources.
func TestSourceClustersOfAComputedClaim(t *testing.T) {
	findings := []agent.Finding{
		{URL: "https://a.example.com/1", Content: "10 km", Status: "ok"},
		{URL: "https://b.example.org/2", Content: "20 km", Status: "ok"},
	}
	a := &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c1", Text: "One is 10 km.", Value: "10", Unit: "km", Sources: []string{findings[0].URL}},
			{ID: "c2", Text: "Two is 20 km.", Value: "20", Unit: "km", Sources: []string{findings[1].URL}},
			{ID: "c3", Text: "Together 30 km.", Value: "30", Unit: "km", Computed: "m1"},
		},
		Computations: []agent.Computation{{ID: "m1", Op: "sum", Inputs: []string{"c1", "c2"}}},
	}
	checkAnalysis(a, findings)
	got := sourceClusters(a).Claims[2]
	if want := (ClusterCount{"c3", 2, []string{"example.com", "example.org"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("computed claim = %+v, want %+v", got, want)
	}

	// A statement may name the computation itself, or one over another: it
	// rests on their inputs' pages, and was counted as resting on none.
	a.Computations = append(a.Computations, agent.Computation{ID: "m2", Op: "sum", Inputs: []string{"m1", "c1"}})
	a.Conclusions = []agent.Recommendation{{Statement: "x", Claims: []string{"m1"}}, {Statement: "y", Claims: []string{"m2"}}, {Statement: "z", Claims: []string{"c3"}}}
	meta := BuildMeta(&agent.ResearchResult{Question: "q", Findings: findings, Analysis: a}, nil, "quick", 0, 0)
	for i, got := range meta.SourceClusters.Units {
		want := ClusterCount{[]string{"k1", "k2", "k3"}[i], 2, []string{"example.com", "example.org"}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("unit = %+v, want %+v", got, want)
		}
	}
	if n := len(meta.SourceClusters.Units); n != 3 {
		t.Errorf("%d units counted, want 3", n)
	}
}

// A run saved before the counts has none, and still loads; so does a run
// with no claims, whose .json leaves the field out.
func TestSourceClustersAbsent(t *testing.T) {
	data, err := json.Marshal(BuildMeta(testResult(), nil, "instant", 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "source_clusters") {
		t.Errorf("a run with no claims has source_clusters: %s", data)
	}
	m, err := DecodeMeta(data, "run.json")
	if err != nil || m.SourceClusters != nil {
		t.Errorf("DecodeMeta = %+v, %v; want no clusters", m, err)
	}
	data, _ = json.Marshal(BuildMeta(clusteredResult(), nil, "quick", 0, 0))
	if m, err = DecodeMeta(data, "run.json"); err != nil || len(m.SourceClusters.Units) != 2 {
		t.Errorf("DecodeMeta = %+v, %v; want the saved clusters", m, err)
	}
}
