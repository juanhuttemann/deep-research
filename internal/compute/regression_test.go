package compute

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestLongChartTitleWrapsAbovePlot(t *testing.T) {
	title := "Share of all 2024 Stack Overflow survey respondents who used the language in the past year (confirmed for two of the eight languages asked about)"
	shapes := Layout(Chart{Title: title, Unit: "% of respondents", Kind: KindBar, Points: []Point{{Label: "JavaScript", Value: 62.3, Text: "62.3"}, {Label: "Python", Value: 51, Text: "51"}}}, 504, 252)
	var lines []string
	lastTitleY, unitY, firstGridY := 0.0, 0.0, 1000.0
	for _, s := range shapes {
		switch s.Role {
		case RoleTitle:
			lines = append(lines, s.Text)
			lastTitleY = s.Y
		case RoleUnit:
			unitY = s.Y
		case RoleGrid, RoleAxis:
			if s.Y < firstGridY {
				firstGridY = s.Y
			}
		}
	}
	if len(lines) < 2 || strings.Join(lines, " ") != title {
		t.Fatalf("long title not wrapped intact: %q", lines)
	}
	if unitY <= lastTitleY || firstGridY <= unitY {
		t.Fatalf("header overlaps plot: title=%v unit=%v grid=%v", lastTitleY, unitY, firstGridY)
	}
}

// barsAndLabels are a layout's bars and category labels.
func barsAndLabels(shapes []Shape) (bars []Shape, labels string) {
	for _, s := range shapes {
		switch {
		case s.Kind == ShapeRect:
			bars = append(bars, s)
		case s.Role == RoleLabel:
			labels += s.Text + " "
		}
	}
	return bars, labels
}

// The axis labelled every n-th bar when the labels were wide, and cut the
// ones it drew: most bars had no name.
func TestEveryBarIsLabelledHoweverWideTheLabels(t *testing.T) {
	for name, tc := range map[string]struct {
		labels []string
		across bool
	}{
		"short labels":          {[]string{"Q1", "Q2", "Q3"}, false},
		"two lines fit":         {[]string{"Northern Harbour", "Southern Harbour", "Eastern Harbour", "Western Harbour"}, false},
		"a site too wide":       {[]string{"Acme 2023, statistics.example.org", "Acme 2024, statistics.example.org", "Beta 2023", "Beta 2024", "Gamma 2023", "Gamma 2024"}, true},
		"many bars, wide names": {strings.Split(strings.TrimSpace(strings.Repeat("Harbourtown ", 20)), " "), true},
	} {
		t.Run(name, func(t *testing.T) {
			c := Chart{Title: "Cargo", Kind: KindBar}
			for i, l := range tc.labels {
				c.Points = append(c.Points, Point{Label: l, Value: float64(i + 1), Text: "v"})
			}
			for _, w := range []float64{616, 504} {
				h := Height(c, w, w/2)
				bars, labels := barsAndLabels(Layout(c, w, h))
				if len(bars) != len(tc.labels) || bars[0].Across != tc.across {
					t.Fatalf("%d bars at width %v, across %v; want %d, %v", len(bars), w, bars[0].Across, len(tc.labels), tc.across)
				}
				for _, word := range strings.Fields(strings.Join(tc.labels, " ")) {
					if strings.Count(labels, word) < strings.Count(strings.Join(tc.labels, " "), word) {
						t.Errorf("width %v: %q is missing from a bar's label:\n%s", w, word, labels)
					}
				}
				for _, b := range bars {
					if b.X < 0 || b.X+b.W > w || b.Y < 0 || b.Y+b.H > h {
						t.Errorf("width %v: bar outside its frame: %+v", w, b)
					}
				}
			}
		})
	}
}

// Cut in the middle to fit a page, the labels of two providers of one figure
// read the same. Rows take the height their labels need, and a chart higher
// than its page is split, on one scale.
func TestSplitRowsKeepTheirWholeLabels(t *testing.T) {
	c := Chart{Title: "Cargo", Kind: KindBar}
	for i := range MaxPoints {
		c.Points = append(c.Points, Point{Label: "Annual passengers, provider-" + strconv.Itoa(i) + ".regionalstatistics.example.org",
			Value: float64(i - 5), Text: "1"})
	}
	const w, limit = 504.0, 400.0
	parts := Split(c, w, limit)
	if len(parts) < 2 {
		t.Fatalf("%d parts, want several", len(parts))
	}
	drawn := ""
	for _, part := range parts {
		h := Height(part, w, 252)
		if h > limit {
			t.Errorf("a part is %v high, over %v", h, limit)
		}
		_, labels := barsAndLabels(Layout(part, w, h))
		drawn += strings.ReplaceAll(labels, " ", "")
	}
	for i := range c.Points {
		if want := "Annualpassengers,provider-" + strconv.Itoa(i) + ".regionalstatistics.example.org"; !strings.Contains(drawn, want) {
			t.Errorf("no row reads %s", want)
		}
	}
	if up := Split(Chart{Kind: KindBar, Points: []Point{{Label: "a"}, {Label: "b"}}}, w, 10); len(up) != 1 {
		t.Errorf("an upright chart was split in %d", len(up))
	}
}

func TestSplitRowsShareOneScale(t *testing.T) {
	c := Chart{Title: "Cargo", Kind: KindBar}
	for i := 1; i <= MaxPoints; i++ {
		c.Points = append(c.Points, Point{Label: "A harbour with a long name", Value: float64(i), Text: "1"})
	}
	unit, n := 0.0, 0
	for _, part := range Split(c, 504, 300) {
		h := Height(part, 504, 252)
		bars, _ := barsAndLabels(Layout(part, 504, h))
		for _, b := range bars {
			n++
			if b.Y < 0 || b.Y+b.H > h || b.X+b.W > 504 {
				t.Errorf("bar outside its part: %+v", b)
			}
			if unit == 0 {
				unit = b.W
			}
			if math.Abs(b.W/float64(n)-unit) > 1e-6 {
				t.Errorf("bar %d is %v wide, want %v", n, b.W, unit*float64(n))
			}
		}
	}
	if n != MaxPoints {
		t.Errorf("%d bars drawn of %d", n, MaxPoints)
	}
}

// A line's dense axis leaves labels out, but never a disputed figure's
// source.
func TestALineAlwaysShowsTheLabelsToKeep(t *testing.T) {
	c := Chart{Title: "Cargo", Kind: KindLine}
	for y := 2000; y < 2030; y++ {
		c.Points = append(c.Points, Point{Label: strconv.Itoa(y), Value: float64(y), Text: "v"})
	}
	_, labels := barsAndLabels(Layout(c, 504, 252))
	if strings.Contains(labels, "2011") {
		t.Fatalf("a dense axis was not thinned: %s", labels)
	}
	c.Points[11].Label, c.Points[11].Keep = "2011, harbour.example", true
	bars, labels := barsAndLabels(Layout(c, 504, 252))
	if len(bars) > 0 || !strings.Contains(labels, "2011, harbour.example") {
		t.Errorf("the kept label is gone, or the line is: %d bars, %s", len(bars), labels)
	}
	// Two that would run into each other need a row each.
	c.Points[12].Label, c.Points[12].Keep = "2012, harbour.example", true
	bars, labels = barsAndLabels(Layout(c, 504, Height(c, 504, 252)))
	if len(bars) != len(c.Points) || strings.Count(labels, "harbour.example") != 2 {
		t.Errorf("%d bars, labels %s; want a row for each year", len(bars), labels)
	}
}

// "Runs 24/7" was blocked for stating 24 and 7, which no claim stated: the
// idiom says always and is no figure. A slashed number that is not the idiom
// is still read.
func TestTheIdiom247NeedsNoClaim(t *testing.T) {
	for _, text := range []string{"The kiln can fire 24/7.", "It is staffed 24/7/365, unlike the old one", "(24/7) support"} {
		if got := Unstated(text, "The kiln fires loads all day."); len(got) != 0 {
			t.Errorf("Unstated(%q) = %v, want the idiom accepted", text, got)
		}
	}
	for _, tc := range []struct{ text, want string }{
		{"Fill it 3/4 full.", "3 4"},
		{"It fires 124/7 loads.", "124 7"},
		{"Ratio 24/75 wins.", "24 75"},
		{"Ratio 24/7.5 wins.", "24 7.5"},
		{"Ratio 1.24/7 wins.", "1.24 7"},
	} {
		if got := strings.Join(Unstated(tc.text, "The kiln fires loads all day."), " "); got != tc.want {
			t.Errorf("Unstated(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

// "The press has 9 settings" was blocked against a claim saying "nine
// settings": a claim that writes a number as an English word states it.
func TestANumberWordStatesItsDigit(t *testing.T) {
	for _, tc := range []struct{ text, source string }{
		{"The press has 9 settings.", "The press has nine settings."},
		{"It offers 12 presets and 40 modes", "Twelve presets; forty modes."},
		{"A 9-level dial", "a nine-level dial"},
	} {
		if got := Unstated(tc.text, tc.source); len(got) != 0 {
			t.Errorf("Unstated(%q, %q) = %v, want the number word to state it", tc.text, tc.source, got)
		}
	}
	// "one" is mostly a pronoun, "zero" is left out with it, a compound
	// ("twenty-five") states its total (25) rather than either part (20 or 5),
	// and a word in another language states nothing.
	for _, tc := range []struct{ text, source, want string }{
		{"It is 1 of the fastest.", "It is one of the fastest.", "1"},
		{"It has 0 faults.", "It has zero faults.", "0"},
		{"It has 5 slots.", "It has twenty-five slots.", "5"},
		{"It has 20 options.", "It has twenty-one options.", "20"},
		{"It lasts 30 days.", "It lasts thirty-one days.", "30"},
		{"It has 1 option.", "It has twenty-one options.", "1"},
		{"It has 26 slots.", "It has twenty-five slots.", "26"},
		{"Tiene 9 niveles.", "Tiene nueve niveles.", "9"},
		{"It has 10 slots.", "It has nine slots.", "10"},
	} {
		if got := strings.Join(Unstated(tc.text, tc.source), " "); got != tc.want {
			t.Errorf("Unstated(%q, %q) = %q, want %q", tc.text, tc.source, got, tc.want)
		}
	}
}

// DRS-394: spelled-out compound English numbers ("Twenty-four") failed both
// InText (blocking computed claims that used the claim as an input) and
// Unstated (blocking conclusions that wrote "24").
func TestCompoundNumberWordsStateTheirDigit(t *testing.T) {
	for _, tc := range []struct {
		text, source string
		n            string
	}{
		{"The 24 volunteers were split equally.", "Twenty-four volunteers were selected.", "24"},
		{"It has 25 slots.", "It has twenty-five slots.", "25"},
		{"It has 21 options.", "It has twenty-one options.", "21"},
		{"Up to 99 retries in a 24-hour window.", "Ninety-nine retries in a twenty-four-hour window.", "99"},
	} {
		if got := Unstated(tc.text, tc.source); len(got) != 0 {
			t.Errorf("Unstated(%q, %q) = %v, want compound number word accepted", tc.text, tc.source, got)
		}
		if !InText(tc.source, mustValue(t, tc.n)) {
			t.Errorf("InText(%q, %s) = false, want true", tc.source, tc.n)
		}
	}
	if !InText("The role split used two groups.", mustValue(t, "2")) {
		t.Error("InText(two groups, 2) = false, want true")
	}
	// Controls: wrong number, parts of a compound, standalone "one", and scaled words stay rejected.
	for _, tc := range []struct {
		source string
		n      string
	}{
		{"Twenty-four volunteers were selected.", "25"},
		{"Twenty-four volunteers were selected.", "20"},
		{"Twenty-four volunteers were selected.", "4"},
		{"It is one of the fastest.", "1"},
		{"Two hundred slots are open.", "2"},
		{"Two-thirds of the slots are open.", "2"},
	} {
		if InText(tc.source, mustValue(t, tc.n)) {
			t.Errorf("control: InText(%q, %s) = true, want false", tc.source, tc.n)
		}
	}
}

// DRS-397: version wildcards like "2.x" were tokenized as bare integer "2"
// and blocked when cited claims stated a full version like "2.98.0".
func TestVersionWildcardMatchesFullVersionInUnstated(t *testing.T) {
	for _, tc := range []struct{ text, source string }{
		{"In stock Foo 2.x releases, the default is main.", "The Foo 2.98.0 manual states the default is main."},
		{"Foo 2.28.x keeps the legacy setting.", "Foo 2.28.1 keeps the legacy setting."},
		{"Series 2.X remains supported.", "Release v2.14.0 remains supported."},
	} {
		if got := Unstated(tc.text, tc.source); len(got) != 0 {
			t.Errorf("Unstated(%q, %q) = %v, want version wildcard accepted", tc.text, tc.source, got)
		}
	}
	// Controls: mismatched major/minor wildcard, boundary collision (12.98.0 vs 2.x),
	// and non-version bare integer ("2 releases") must still be rejected.
	for _, tc := range []struct{ text, source, want string }{
		{"In stock Foo 3.x releases, the default changed.", "The Foo 2.98.0 manual states the default.", "3.x"},
		{"Foo 2.29.x fixed the parser.", "Foo 2.28.1 fixed the parser.", "2.29.x"},
		{"Foo 2.x supports the flag.", "Foo 12.98.0 supports the flag.", "2.x"},
		{"Foo 2.x supports the flag.", "There were 2 releases this year.", "2.x"},
	} {
		if got := strings.Join(Unstated(tc.text, tc.source), " "); got != tc.want {
			t.Errorf("control: Unstated(%q, %q) = %q, want %q", tc.text, tc.source, got, tc.want)
		}
	}
}

// "It has 2 slots" passed against a claim saying "two hundred slots", and
// against "two-thirds of the slots": a number word with a scale word beside
// it, or a fraction word hyphenated to it, is part of another number.
func TestANumberWordInALargerNumberStatesNoDigit(t *testing.T) {
	for _, tc := range []struct{ text, source, want string }{
		{"It has 2 slots.", "It has two hundred slots.", "2"},
		{"It has 2 slots.", "Two-thirds of the slots are free.", "2"},
		{"It has 2 slots.", "It has two-hundred slots.", "2"},
		{"It has 3 slots.", "Three-quarters of the slots.", "3"},
		{"It has 20 slots.", "Twenty thousand slots.", "20"},
		{"It has 2 slots.", "Two dozen slots.", "2"},
		{"It has 9 slots.", "Two hundred and nine slots.", "9"},
		{"It has 9 slots.", "Two hundred nine slots.", "9"},
		{"It has 5 slots.", "Five-hundredths of the slots.", "5"},
	} {
		if got := strings.Join(Unstated(tc.text, tc.source), " "); got != tc.want {
			t.Errorf("Unstated(%q, %q) = %q, want %q", tc.text, tc.source, got, tc.want)
		}
	}
	// The number word alone, or beside an ordinary word, still states its
	// digit, and a space-separated fraction word counts periods or parts.
	for _, tc := range []struct{ text, source string }{
		{"The press has 9 settings.", "The press has nine settings."},
		{"A 9-level dial", "a nine-level dial"},
		{"Growth for 2 quarters.", "Growth for two quarters."},
		{"It has 2 bays.", "Two hundred slots; two bays."},
	} {
		if got := Unstated(tc.text, tc.source); len(got) != 0 {
			t.Errorf("Unstated(%q, %q) = %v, want the number word to state it", tc.text, tc.source, got)
		}
	}
}

// A level flag ("-1") against a claim saying "level 1" stays blocked: the
// sign is data, and -1 is not 1.
func TestASignedFigureIsNotStatedByItsUnsignedValue(t *testing.T) {
	if got := strings.Join(Unstated("Use press 2.3.4 -1 for speed", "Press 2.3.4 at level 1 is fastest"), " "); got != "-1" {
		t.Errorf("Unstated = %q, want -1 blocked", got)
	}
}
