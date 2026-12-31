package compute

import "testing"

func TestCompatible(t *testing.T) {
	for _, c := range []struct {
		name, a, b string
		want       bool
	}{
		{"point in a range", "Sales fell 25% in Spain.", "Sales fell 20–30% in Spain", true},
		{"range in either order", "Sales fell between 20 and 30 percent", "sales fell by some 25%", false}, // "by" is not filler
		{"between", "Sales fell between 20 and 30 percent", "Sales fell about 25%", true},
		{"between with currency", "It costs between $20 and $30 a month", "It costs $25 a month", true},
		{"dash with both units", "It costs $20-$30", "It costs $25", true},
		{"percent on both ends", "Sales fell 20%-30%", "Sales fell 25 per cent", true},
		{"to", "The trip takes 20 to 30 minutes", "The trip takes 25 minutes", true},
		{"overlapping ranges", "The trip takes 20-30 minutes", "The trip takes 25-40 minutes", true},
		{"touching ranges", "The trip takes 20-30 minutes", "The trip takes 30-40 minutes", true},
		{"grouped thousands", "It holds 1,000-2,000 litres", "It holds 1,500 litres", true},
		{"apart", "Sales fell 20–30%", "Sales fell 45%", false},
		{"ranges apart", "Sales fell 20–30%", "Sales fell 35–40%", false},
		{"two figures", "Sales fell 24%", "Sales fell 25%", false},
		{"unit", "It weighs 20-30 kg", "It weighs 25 lb", false},
		{"percent and points", "Sales fell 20-30%", "Sales fell 25 percentage points", false},
		{"one unit missing", "Sales fell 20-30%", "Sales fell 25", false},
		{"currency", "It costs $20-$30", "It costs €25", false},
		{"units within a range", "It takes 20 minutes-30 hours", "It takes 25 hours", false},
		{"bytes and bits", "It downloads at 25 MB/s", "It downloads at 20–30 Mb/s", false},
		{"bytes and bits, joined", "It downloads at 25 MBps", "It downloads at 20–30 Mbps", false},
		{"mega and milli", "It draws 25 MW", "It draws 20-30 mW", false},
		{"mega and milli, one capital", "It draws 25 Pa", "It draws 20-30 pa", false},
		{"mega and milli, a longer unit", "It holds 25 Mbar", "It holds 20-30 mbar", false},
		{"a decimal without its zero", "Rates rose .5%", "Rates rose 4-6%", false},
		{"a range from one", "Rates rose .25%", "Rates rose .3-30%", false},
		{"a range to one", "Rates rose 5%", "Rates rose 0.1-.9%", false},
		{"a decimal comma without its zero", "Rates rose ,5%", "Rates rose 4-6%", false},
		{"feet and inches", "It is 15–20' long", "It is 18\" long", false},
		{"feet and inches, curly", "It is 15–20’ long", "It is 18” long", false},
		{"feet and doubled inches", "It is 15–20' long", "It is 18'' long", false},
		{"feet and no unit", "It is 15–20' long", "It is 18 long", false},
		{"feet", "It is 15–20' long", "It is 18' long", true},
		{"feet on both ends", "It is 15'–20' long", "It is 18' long", true},
		{"feet with inches", "It is 5'10\" long", "It is 5-10\" long", false},
		{"a loss in brackets", "The margin was (25)%", "The margin was 20-30%", false},
		{"a loss in brackets, with currency", "It made ($25) a share", "It made $20-$30 a share", false},
		{"a number in a name", "It treats covid19", "It treats covid 10-20", false},
		{"Markdown around it", "Sales fell **25%** in Spain", "Sales fell 20–30% in Spain", true},
		{"a quoted word before it", "The \"core\" rate rose 25%", "The core rate rose 20–30%", true},
		{"the same case-marked unit", "It downloads at 25 MB/s", "it downloads at 20–30 MB/s", true},
		{"a sentence's capital", "Between 20 and 30 boats sank", "About 25 boats sank", true},
		{"direction", "Sales rose 25%", "Sales fell 20–30%", false},
		{"negation", "Sales did not fall 25%", "Sales did fall 20-30%", false},
		{"bound", "Sales fell over 25%", "Sales fell 20-30%", false},
		{"by and to", "Sales fell to 25%", "Sales fell by 20-30%", false},
		{"scope", "Sales fell 25% in Spain", "Sales fell 20-30% in Italy", false},
		{"a change is no range", "The rate rose from 20% to 30%", "The rate rose 25%", false},
		{"nor without from", "The rate rose 5% to 30%", "The rate rose 25%", false},
		{"a year beside it", "In 2023 sales fell 25%", "In 2024 sales fell 20-30%", false},
		{"years", "It ran 2019-2024", "It ran 2021", false},
		{"descending", "It takes 30-20 minutes", "It takes 25 minutes", false},
		{"sign", "The change was -25%", "The change was 20-30%", false},
		{"name", "It treats covid-19", "It treats covid 10-20", false},
		{"decimal comma", "It takes 1,5 hours", "It takes 1-2 hours", false},
		{"ambiguous grouping", "It holds 1.500 litres", "It holds 1-2 litres", false},
		{"no figure", "Sales fell", "Sales fell", false},
		{"empty", "", "", false},
	} {
		if got := Compatible(c.a, c.b); got != c.want {
			t.Errorf("%s: Compatible(%q, %q) = %v", c.name, c.a, c.b, got)
		}
		if got := Compatible(c.b, c.a); got != c.want {
			t.Errorf("%s, reversed: %v", c.name, got)
		}
	}
}
