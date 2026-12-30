package kb

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func listPaths(res *ListResult) []string {
	var out []string
	for _, r := range res.Runs {
		out = append(out, r.Path+" "+r.State)
	}
	return out
}

// listRoot holds runs in every state, at the root and in run folders, two
// reports reshaped from one failed run, and a file that is not readable JSON.
func listRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, h := range map[string]Head{
		"a.json":             {Question: "How do glaciers carve fjords?", RunDate: day(1), State: StateComplete},
		"pi-run/b.json":      {Question: "Why is the sea salty?", RunDate: day(5), State: StateComplete},
		"skill/run/run.json": {Question: "How do tides work?", RunDate: day(4), State: StateComplete},
		"c.json":             {Question: "What is basalt?", RunDate: day(3), State: StateFailed},
		"undated.json":       {Question: "What is granite?", State: StateComplete},
		"r1.json":            {Question: "What is basalt?", RunDate: day(6), State: StateComplete, Origin: "failed-1"},
		"r2.json":            {Question: "What is basalt?", RunDate: day(7), State: StateComplete, Origin: "failed-1"},
		"s.partial.json":     {Question: "What is slate?"},
	} {
		writeHeadFile(t, filepath.Join(root, name), h)
	}
	stopped := filepath.Join(root, "s.partial.json")
	if err := os.Chtimes(stopped, day(2), day(2)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "torn.json"), []byte(`{"q`), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestListIsEveryRunNewestFirst(t *testing.T) {
	base := Base{Root: listRoot(t), Head: jsonHeadReader}
	res, err := base.List(context.Background(), ListFilter{}, 20)
	if err != nil {
		t.Fatal(err)
	}
	// Of the two reshaped from one failed run, the first by name.
	want := []string{"r1.json complete", "pi-run/b.json complete", "skill/run/run.json complete",
		"c.json failed", "s.partial.json stopped", "a.json complete", "undated.json complete"}
	if got := listPaths(res); !slices.Equal(got, want) || res.Total != len(want) || res.Saved != len(want) {
		t.Errorf("runs %q, total %d, saved %d; want %q", got, res.Total, res.Saved, want)
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != (Skip{Path: "torn.json", Reason: SkipInvalidJSON}) || res.Unread != 1 {
		t.Errorf("skipped %v, unread %d", res.Skipped, res.Unread)
	}
}

// A state narrows runs and total, never what the folder's unread files are;
// the limit narrows runs alone.
func TestListStateAndLimit(t *testing.T) {
	base := Base{Root: listRoot(t), Head: jsonHeadReader}
	for _, tc := range []struct {
		state string
		limit int
		want  []string
		total int
	}{
		{StateFailed, 20, []string{"c.json failed"}, 1},
		{StateStopped, 20, []string{"s.partial.json stopped"}, 1},
		{StateComplete, 2, []string{"r1.json complete", "pi-run/b.json complete"}, 5},
		{"", 1, []string{"r1.json complete"}, 7},
	} {
		res, err := base.List(context.Background(), ListFilter{State: tc.state}, tc.limit)
		if err != nil {
			t.Fatal(err)
		}
		if got := listPaths(res); !slices.Equal(got, tc.want) || res.Total != tc.total {
			t.Errorf("state %q limit %d: %q of %d, want %q of %d", tc.state, tc.limit, got, res.Total, tc.want, tc.total)
		}
		if res.Saved != 7 || res.Unread != 1 || len(res.Skipped) != 1 {
			t.Errorf("state %q: saved %d, unread %d, skipped %v; want the whole folder's", tc.state, res.Saved, res.Unread, res.Skipped)
		}
	}
}

// The bounds are included, an undated run is in no period, and a stopped run
// is dated by its checkpoint's last write, as the list shows it. The folder's
// unread files are counted whatever the period.
func TestListPeriod(t *testing.T) {
	base := Base{Root: listRoot(t), Head: jsonHeadReader}
	for _, tc := range []struct {
		name   string
		filter ListFilter
		limit  int
		want   []string
		total  int
	}{
		{"since", ListFilter{Since: day(5)}, 20, []string{"r1.json complete", "pi-run/b.json complete"}, 2},
		{"until", ListFilter{Until: day(2)}, 20, []string{"s.partial.json stopped", "a.json complete"}, 2},
		{"both", ListFilter{Since: day(2), Until: day(3)}, 20, []string{"c.json failed", "s.partial.json stopped"}, 2},
		{"one instant", ListFilter{Since: day(3), Until: day(3)}, 20, []string{"c.json failed"}, 1},
		{"just outside", ListFilter{Since: day(3).Add(1), Until: day(4).Add(-1)}, 20, nil, 0},
		{"total before the limit", ListFilter{Since: day(2)}, 1, []string{"r1.json complete"}, 5},
		{"with a state", ListFilter{State: StateStopped, Since: day(2)}, 20, []string{"s.partial.json stopped"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := base.List(context.Background(), tc.filter, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			if got := listPaths(res); !slices.Equal(got, tc.want) || res.Total != tc.total {
				t.Errorf("%q of %d, want %q of %d", got, res.Total, tc.want, tc.total)
			}
			if res.Saved != 7 || res.Unread != 1 || len(res.Skipped) != 1 {
				t.Errorf("saved %d, unread %d, skipped %v; want the whole folder's", res.Saved, res.Unread, res.Skipped)
			}
		})
	}
}

func TestListOfNothingAndCancelled(t *testing.T) {
	empty := t.TempDir()
	for _, root := range []string{empty, filepath.Join(empty, "missing")} {
		res, err := Base{Root: root, Head: jsonHeadReader}.List(context.Background(), ListFilter{}, 20)
		if err != nil || res.Total != 0 || res.Runs == nil || res.Skipped == nil {
			t.Errorf("%s: %+v (%v), want no runs, as empty lists", root, res, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	if res, err := (Base{Root: listRoot(t), Head: jsonHeadReader}).List(ctx, ListFilter{}, 20); res != nil || err == nil {
		t.Errorf("cancelled: %+v (%v), want no answer", res, err)
	}
}

// The filters narrow runs and total before the limit, alone and together. A
// run that did not record a value matches no filter on it but the unknown
// confidence.
func TestListFilters(t *testing.T) {
	root := t.TempDir()
	blocked := func(n int) *int { return &n }
	for name, h := range map[string]Head{
		"old.json": {Question: "How do glaciers carve fjords?", Title: "Ice as a chisel", RunDate: day(1), State: StateComplete,
			Depth: "deep", Confidence: "low", Blocked: blocked(2)},
		"mid.json": {Question: "How fast do GLACIERS melt?", RunDate: day(2), State: StateComplete,
			Depth: "standard", Confidence: "High", Blocked: blocked(0)},
		"failed.json": {Question: "Why are glaciers blue?", RunDate: day(3), State: StateFailed,
			Depth: "deep", Blocked: blocked(1)},
		"instant.json": {Question: "What is basalt?", RunDate: day(4), State: StateComplete,
			Depth: "instant", Confidence: "unchecked"},
		"legacy.json": {Question: "What is slate?", RunDate: day(5), State: StateComplete},
	} {
		writeHeadFile(t, filepath.Join(root, name), h)
	}
	if err := os.WriteFile(filepath.Join(root, "torn.json"), []byte(`{"q`), 0o644); err != nil {
		t.Fatal(err)
	}
	base := Base{Root: root, Head: jsonHeadReader}
	for _, tc := range []struct {
		name   string
		filter ListFilter
		limit  int
		want   []string
		total  int
	}{
		{"query, any case", ListFilter{Query: "Glaciers"}, 20, []string{"failed.json", "mid.json", "old.json"}, 3},
		{"query across title and question", ListFilter{Query: "fjords  CHISEL"}, 20, []string{"old.json"}, 1},
		{"query needs every word", ListFilter{Query: "glaciers basalt"}, 20, nil, 0},
		{"blank query", ListFilter{Query: "  "}, 20, []string{"legacy.json", "instant.json", "failed.json", "mid.json", "old.json"}, 5},
		{"total before the limit", ListFilter{Query: "glaciers"}, 1, []string{"failed.json"}, 3},
		{"depth", ListFilter{Depth: "deep"}, 20, []string{"failed.json", "old.json"}, 2},
		{"standard leaves out no tier", ListFilter{Depth: "standard"}, 20, []string{"mid.json"}, 1},
		{"confidence, any case", ListFilter{Confidence: "high"}, 20, []string{"mid.json"}, 1},
		{"unknown confidence", ListFilter{Confidence: UnknownConfidence}, 20, []string{"legacy.json", "failed.json"}, 2},
		{"blocked", ListFilter{Blocked: true}, 20, []string{"failed.json", "old.json"}, 2},
		{"all together", ListFilter{State: StateComplete, Query: "ice", Depth: "deep", Confidence: "low", Blocked: true}, 20, []string{"old.json"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := base.List(context.Background(), tc.filter, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range res.Runs {
				got = append(got, r.Path)
			}
			if !slices.Equal(got, tc.want) || res.Total != tc.total {
				t.Errorf("%q of %d, want %q of %d", got, res.Total, tc.want, tc.total)
			}
			if res.Saved != 5 || res.Unread != 1 || len(res.Skipped) != 1 {
				t.Errorf("saved %d, unread %d, skipped %v; want the whole folder's", res.Saved, res.Unread, res.Skipped)
			}
		})
	}
}
