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
	res, err := base.List(context.Background(), "", 20)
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
		res, err := base.List(context.Background(), tc.state, tc.limit)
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

func TestListOfNothingAndCancelled(t *testing.T) {
	empty := t.TempDir()
	for _, root := range []string{empty, filepath.Join(empty, "missing")} {
		res, err := Base{Root: root, Head: jsonHeadReader}.List(context.Background(), "", 20)
		if err != nil || res.Total != 0 || res.Runs == nil || res.Skipped == nil {
			t.Errorf("%s: %+v (%v), want no runs, as empty lists", root, res, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	if res, err := (Base{Root: listRoot(t), Head: jsonHeadReader}).List(ctx, "", 20); res != nil || err == nil {
		t.Errorf("cancelled: %+v (%v), want no answer", res, err)
	}
}
