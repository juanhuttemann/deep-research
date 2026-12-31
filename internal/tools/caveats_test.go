package tools

import (
	"fmt"
	"strings"
	"testing"
)

// caveatPage is a long page about tides whose only passages on the query are
// near its top, with extra after the filler.
func caveatPage(extra string) string {
	var b strings.Builder
	b.WriteString("# Harbour tides\n\nThe harbour gauge recorded a barnacle density of 41 per tile in spring.\n\n")
	for i := range 60 {
		fmt.Fprintf(&b, "Barnacle density on tile %d was sampled by the harbour gauge team during the spring survey of the shore.\n\n", i)
	}
	return b.String() + extra + "\n\n" + strings.Repeat("Unrelated closing notes on the pier's opening hours.\n\n", 10)
}

const caveatQuery = "barnacle density harbour gauge spring"

// A page's corrections, limitations and methods share no words with the query,
// and were cut from its excerpt by the passages that do.
func TestExcerptKeepsCaveats(t *testing.T) {
	for name, extra := range map[string]string{
		"limitations":   "## 5.2 Strengths and limitations\n\nOnly one shore was sampled, so nothing here holds for exposed coasts.",
		"correction":    "**Correction:** Only one shore was sampled, not the four first stated.",
		"methodology":   "## Methodology\n\nOnly one shore was sampled, by hand, at low water.",
		"spanish":       "## Limitaciones del estudio\n\nOnly one shore was sampled (una sola costa).",
		"french":        "## Méthodologie\n\nOnly one shore was sampled (une seule côte).",
		"german":        "Korrektur: Only one shore was sampled (nur eine Küste).",
		"italian":       "## Limiti dello studio\n\nOnly one shore was sampled (una sola costa).",
		"portuguese":    "## Limitações\n\nOnly one shore was sampled (uma só costa).",
		"earlier text":  "An earlier version of this article said four. Only one shore was sampled.",
		"update, dated": "Update (May 3): Only one shore was sampled.",
	} {
		page := caveatPage(extra)
		for fn, got := range map[string]string{
			"ExcerptFor":      ExcerptFor(page, []string{caveatQuery}, nil, 1500),
			"ExcerptNumbered": ExcerptNumbered(page, []string{caveatQuery}, nil, 1500, 1),
			"ExcerptWithRefs": ExcerptWithRefs(page, caveatQuery, 1500, []string{caveatQuery}, []int{2}, 1500),
		} {
			if !strings.Contains(got, "Only one shore was sampled") {
				t.Errorf("%s, %s: the caveat was dropped:\n%s", name, fn, got)
			}
			if !strings.Contains(got, "41 per tile") {
				t.Errorf("%s, %s: the best match was dropped", name, fn)
			}
			if fn != "ExcerptNumbered" && len(got) > 1500 {
				t.Errorf("%s, %s: %d bytes, over the budget", name, fn, len(got))
			}
		}
	}
}

// A long opening paragraph is split after its first sentence, which often only
// announces the limitations: the sentences that state them were left out.
func TestExcerptKeepsWhatFollowsACaveatsOpening(t *testing.T) {
	const opening = "This work has limitations that readers should weigh."
	const stated = "Without a comparison site, the changes cannot be put down to the new sluice."
	page := caveatPage("## Limitations\n\n" + opening + " " + stated + strings.Repeat(" Later visits were shorter than the first.", 12))
	for fn, got := range map[string]string{
		"ExcerptFor":      ExcerptFor(page, []string{caveatQuery}, nil, 2400),
		"ExcerptNumbered": ExcerptNumbered(page, []string{caveatQuery}, nil, 2400, 1),
		"ExcerptWithRefs": ExcerptWithRefs(page, caveatQuery, 2400, []string{caveatQuery}, nil, 2400),
	} {
		if !strings.Contains(got, opening) || !strings.Contains(got, stated) {
			t.Errorf("%s: the limitation was dropped:\n%s", fn, got)
		}
		i := strings.Index(got, "Limitations")
		if end := strings.Index(got[max(i, 0):], caveatCut); i < 0 || end < 0 || end > 2400*caveatShare/100 {
			t.Errorf("%s: the caveat is not cut within its share (%d)", fn, end)
		}
	}
}

func TestCaveatsTakeAtMostTheirShare(t *testing.T) {
	const limit = 2000
	var extra []string
	for i := range 12 {
		extra = append(extra, fmt.Sprintf("Correction: figure %d was wrong. %s", i, strings.Repeat("The corrected value follows from the log. ", 12)))
	}
	page := caveatPage(strings.Join(extra, "\n\n"))
	got := ExcerptFor(page, []string{caveatQuery}, nil, limit)
	n := 0
	for _, b := range strings.Split(got, "\n") {
		if strings.HasPrefix(b, "Correction:") {
			n += len(b)
		}
	}
	if n == 0 || n > limit*caveatShare/100 {
		t.Errorf("caveats take %d of %d bytes", n, limit)
	}
	if !strings.Contains(got, caveatCut) {
		t.Errorf("a caveat cut short is not marked:\n%s", got)
	}
}

// A page with no caveat is excerpted as before, and so is one whose best match
// needs the whole budget.
func TestCaveatShareIsOnlyForCaveats(t *testing.T) {
	blocks := strings.Split(caveatPage("## How to update the pier\n\nThis study has found barnacles."), "\n\n")
	kinds := blockKinds(blocks)
	if got := caveatsOf(blocks, kinds); len(got) != 0 {
		t.Errorf("caveats found on a page with none: %v", got)
	}
	big := "Barnacle density by the harbour gauge in spring " + strings.Repeat("rose again ", 130)
	page := "Opening hours.\n\n" + big + "\n\n## Limitations\n\nOnly one shore was sampled.\n\n" + strings.Repeat("Pier notes.\n\n", 20)
	if got := ExcerptFor(page, []string{caveatQuery}, nil, 1500); !strings.Contains(got, strings.TrimSpace(big)) {
		t.Errorf("the best match lost text to a caveat:\n%s", got)
	}
}
