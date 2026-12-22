package tools

import (
	"strings"
	"testing"
)

// BlockPassage must count blocks as ExcerptNumbered tags them, or a ref names
// another passage.
func TestBlockPassageMatchesTheTags(t *testing.T) {
	lead := "The queue is durable. " + strings.Repeat("It keeps every message on disk until read. ", 12)
	content := "# Queue\n\n" + lead + "\n \nLast block."
	tagged := ExcerptNumbered(content, nil, nil, len(content), 3)
	for i, want := range []string{"# Queue", "The queue is durable.", "It keeps every message", "Last block."} {
		got := BlockPassage(content, i+1, "", len(content))
		if !strings.HasPrefix(got, want) || !strings.Contains(tagged, "[3."+string(rune('1'+i))+"] "+got) {
			t.Errorf("block %d = %q", i+1, got)
		}
	}
	if got := BlockPassage(content, 5, "", 100); got != "" {
		t.Errorf("block 5 = %q", got)
	}
}

func TestBlockPassageCutsAroundTheQuery(t *testing.T) {
	filler := strings.Repeat("The committee met again in spring. ", 40)
	content := filler + "It examined the ninety-day claim. The turbine estimates are overstated. " + filler
	got := BlockPassage(content, 1, "turbine estimates overstated", 200)
	if len(got) > 200 || !strings.Contains(got, "ninety-day claim. The turbine estimates are overstated.") || !strings.Contains(content, got) {
		t.Errorf("passage = %q", got)
	}
}
