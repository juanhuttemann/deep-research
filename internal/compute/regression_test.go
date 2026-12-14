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
