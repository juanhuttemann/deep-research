package ui

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/compute"
)

// drawCharts draws the analyzer's charts and the program's own from what
// stands once the units are approved or blocked: which side of a
// disagreement lost is read from what the approved ones rest on (overruled).
// It may run again after a repair, which can approve another unit.
func drawCharts(a *agent.Analysis, verdicts map[string][]agent.Verdict, findings []agent.Finding,
	pages map[string]*pageText) {
	a.Charts = slices.DeleteFunc(a.Charts, func(ch agent.Chart) bool { return ch.Auto })
	b := figuresSourced(a, func(c *agent.Claim) string { return figureSource(c, verdicts[c.ID], findings, pages) })
	e, lost := checkedEvaluator(b, verdicts, findings, pages), overruled(b)
	e.stating, e.deciding = statedResults(b)
	leaveOutOverruled(a.Computations, e, lost)
	a.Charts = append(a.Charts, autoCharts(b, e)...)
	if len(a.Charts) == 0 {
		return
	}
	l := newChartLabels(b, e)
	for i := range a.Charts {
		drawChart(&a.Charts[i], e, lost, l)
	}
}

// figuresSourced is a with each claim's sources led by the page its figure was
// confirmed on, the one a label credits it to. The analyzer may cite a summary
// page first, and the figure be another site's. A computed claim's are those of
// the claims it rests on, led the same way.
func figuresSourced(a *agent.Analysis, source func(*agent.Claim) string) *agent.Analysis {
	b := *a
	b.Claims = slices.Clone(a.Claims)
	for i := range b.Claims {
		if c := &b.Claims[i]; c.Computed == "" {
			if url := source(c); url != "" {
				c.Sources = append([]string{url}, c.Sources...)
			}
		}
	}
	sourceComputed(&b)
	return &b
}

// sourceComputed gives a's computed claims the sources of the claims they rest
// on.
func sourceComputed(a *agent.Analysis) {
	e := newEvaluator(a, func(*agent.Claim) string { return "" })
	for i := range a.Claims {
		if c := &a.Claims[i]; c.Computed != "" {
			c.Sources = e.leafSources(c.Computed, map[string]bool{})
		}
	}
}

// overruledReason ends the reason of a point the approved answer was decided
// against.
const overruledReason = " is on the side of a disagreement the approved answer was decided against"

// overruledPoint is why ref cannot be drawn when it rests on a claim in lost.
func overruledPoint(ref string, e *evaluator, lost map[string]bool) string {
	for _, id := range e.restsOn(ref, e.deciding) {
		if lost[id] {
			return id + overruledReason
		}
	}
	return ""
}

// leaveOutOverruled marks each valid computation that rests on a claim in
// lost, by the walk the charts use, so the two never disagree: the report
// answered with a published total and listed the computed one it was decided
// against as a key figure, with nothing to say it lost.
func leaveOutOverruled(cs []agent.Computation, e *evaluator, lost map[string]bool) {
	for i := range cs {
		cs[i].Omitted = ""
		if cs[i].Valid {
			cs[i].Omitted = overruledPoint(cs[i].ID, e, lost)
		}
	}
}

// drawChart resolves a chart's points and names the file it is drawn in,
// or says why it is not drawn. A point that is not a supported figure is left
// out, with why, and the rest are drawn when at least two stand: one year a
// source does not state made a run's whole series disappear. Points in
// another unit than the first that stands are left out too, since one axis
// cannot show both.
func drawChart(ch *agent.Chart, e *evaluator, lost map[string]bool, l *chartLabels) {
	ch.Unit, ch.File, ch.Reason = "", "", ""
	if ch.Kind != compute.KindLine {
		ch.Kind = compute.KindBar
	}
	if len(ch.Points) > compute.MaxPoints {
		ch.Reason = fmt.Sprintf("it has %d points, more than %d", len(ch.Points), compute.MaxPoints)
		return
	}
	for j := range ch.Points {
		p := &ch.Points[j]
		p.Reason = pointReason(p, e, ch, lost)
	}
	settleChart(ch, e, l)
}

// settleChart names a chart's points and its file, or says why those that
// stand make no chart.
func settleChart(ch *agent.Chart, e *evaluator, l *chartLabels) {
	ch.File = ""
	var standing []string
	first := ""
	for _, p := range ch.Points {
		if p.Value == "" {
			first = cmp.Or(first, p.Reason)
			continue
		}
		standing = append(standing, p.Ref)
	}
	l.name(ch)
	if len(standing) < 2 || ch.Auto && !autoStands(ch.Kind, standing, e) {
		ch.Unit, ch.Reason = "", fmt.Sprintf("%d of its %d points stand", len(standing), len(ch.Points))
		if first != "" {
			ch.Reason += "; " + first
		}
		return
	}
	ch.File = chartFileName(compute.SVG(chartOf(*ch)))
}

// autoStands reports whether the points left of an automatic chart still make
// one: three years of a line; bars with a year that two subjects have a figure
// for. Counting the bars took two sites' figures for one port in 2023 and
// another port's for 2024 for a comparison.
func autoStands(kind string, refs []string, e *evaluator) bool {
	if kind == compute.KindLine {
		return len(refs) >= minSeries
	}
	var cs []agent.Claim
	for _, ref := range refs {
		cs = append(cs, *e.claims[ref])
	}
	return slices.ContainsFunc(groupBy(cs, claimYear), func(year []agent.Claim) bool {
		return distinctCount(year, subjectOf) >= 2
	})
}

// pointReason resolves one point, setting its value and the chart's unit,
// and says why it is left out, "" when it is drawn.
func pointReason(p *agent.ChartPoint, e *evaluator, ch *agent.Chart, lost map[string]bool) string {
	p.Value = ""
	in, why := e.input(p.Ref)
	if why != "" {
		return why
	}
	if why := cmp.Or(overruledPoint(p.Ref, e, lost), datePoint(p.Ref, e, in.Unit)); why != "" {
		return why
	}
	switch {
	case !compute.Drawable(in.Value.Float()):
		return p.Ref + " is too large to draw"
	case ch.Unit == "" && in.Unit != "":
		ch.Unit = in.Unit
	case compute.UnitKey(in.Unit) != compute.UnitKey(ch.Unit):
		return p.Ref + " is in " + cmp.Or(in.Unit, "no unit") + ", the chart in " + ch.Unit
	}
	p.Value = in.Value.Plain()
	return ""
}

// restsOn is ref and every claim it rests on, the computed ones between it and
// the stated ones included: any of them can be the one that was overruled. A
// computation brings the claims stating its result: a chart may name either,
// and one that named the computation drew the total its claim had lost with.
func (e *evaluator) restsOn(ref string, stating map[string][]string) []string {
	out, seen := []string{ref}, map[string]bool{}
	var walk func(string)
	walk = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		if c := e.claims[id]; c != nil {
			if id != ref {
				out = append(out, id)
			}
			if c.Computed != "" {
				walk(c.Computed)
			}
		} else if c := e.comps[id]; c != nil {
			for _, in := range slices.Concat(stating[id], c.Inputs) {
				walk(in)
			}
		}
	}
	walk(ref)
	return out
}

// statedResults are the claims that state each computation's result right, and
// those of them that decide whether it was overruled: the ones the approved
// answer rests on when there are any, since the figure then stands whatever
// another claim stating it lost. That other claim still makes it disputed.
func statedResults(a *agent.Analysis) (stating, deciding map[string][]string) {
	used := approvedClaims(a)
	stating, approved := map[string][]string{}, map[string][]string{}
	for _, c := range a.Claims {
		if c.Computed == "" || c.Status != statusSupported {
			continue
		}
		stating[c.Computed] = append(stating[c.Computed], c.ID)
		if used[c.ID] {
			approved[c.Computed] = append(approved[c.Computed], c.ID)
		}
	}
	deciding = maps.Clone(stating)
	maps.Copy(deciding, approved)
	return stating, deciding
}

// chartLabels names charts' points. A model left labels out, and gave two
// providers' figures for one subject the same one: the chart drew bars
// nobody could tell apart.
type chartLabels struct {
	e        *evaluator
	names    *namer
	disputed map[string]bool
}

func newChartLabels(a *agent.Analysis, e *evaluator) *chartLabels {
	return &chartLabels{e: e, names: newNamer(a), disputed: disputedClaims(a)}
}

// name gives every point of ch a label, with the site of a disputed figure in
// it, and the drawn ones a label each of their own. The labels are kept on
// the chart, so the drawing, the report's table and the audit agree. Each is
// made from the label the point came with, not the last one made: a quote
// rescue can confirm a figure on another site than the one first credited, and
// the bar then named both.
func (l *chartLabels) name(ch *agent.Chart) {
	var drawn []*agent.ChartPoint
	for i := range ch.Points {
		p := &ch.Points[i]
		if p.Given == nil {
			given := p.Label
			p.Given = &given
		}
		p.Disputed = len(l.sites(p.Ref)) > 0
		p.Label = l.attributed(p.Ref, firstNonEmpty(*p.Given, l.names.short[p.Ref], p.Ref))
		if p.Value != "" {
			drawn = append(drawn, p)
		}
	}
	for _, same := range groupBy(drawn, func(p *agent.ChartPoint) string { return labelKey(p.Label) }) {
		if len(same) > 1 {
			l.tellApart(same, drawn)
		}
	}
}

func labelKey(s string) string { return strings.ToLower(oneLine(s)) }

// sites are where the disputed figures ref rests on were read.
func (l *chartLabels) sites(ref string) []string {
	var out []string
	for _, id := range l.e.restsOn(ref, l.e.stating) {
		if c := l.e.claims[id]; c != nil && l.disputed[id] {
			if site := claimSite(*c); site != "" && !slices.Contains(out, site) {
				out = append(out, site)
			}
		}
	}
	return out
}

func (l *chartLabels) attributed(ref, label string) string { return withSites(label, l.sites(ref)...) }

// withSites is label with each site it does not already name.
func withSites(label string, sites ...string) string {
	for _, site := range sites {
		if !strings.Contains(strings.ToLower(label), strings.ToLower(site)) {
			label += ", " + site
		}
	}
	return label
}

// tellApart renames points that share a label by the first of these that
// gives each its own: the label with the site, the claim's short name, that
// with the site, the claim's words; else they are numbered.
func (l *chartLabels) tellApart(same, drawn []*agent.ChartPoint) {
	taken := map[string]bool{}
	for _, p := range drawn {
		if !slices.Contains(same, p) {
			taken[labelKey(p.Label)] = true
		}
	}
	site := func(p *agent.ChartPoint, label string) string {
		for _, s := range l.e.leafSources(p.Ref, map[string]bool{}) {
			return withSites(label, siteOf(s))
		}
		return label
	}
	for _, name := range []func(*agent.ChartPoint) string{
		func(p *agent.ChartPoint) string { return site(p, p.Label) },
		func(p *agent.ChartPoint) string { return l.names.short[p.Ref] },
		func(p *agent.ChartPoint) string { return site(p, l.names.short[p.Ref]) },
		func(p *agent.ChartPoint) string { return l.names.full[p.Ref] },
	} {
		if l.rename(same, taken, name) {
			return
		}
	}
	n := 0
	for _, p := range same {
		label := p.Label
		for n++; taken[labelKey(label+" ("+strconv.Itoa(n)+")")]; n++ {
		}
		p.Label = label + " (" + strconv.Itoa(n) + ")"
	}
}

// rename gives the points the labels name makes, when each is its own.
func (l *chartLabels) rename(same []*agent.ChartPoint, taken map[string]bool, name func(*agent.ChartPoint) string) bool {
	labels, seen := make([]string, len(same)), map[string]bool{}
	for i, p := range same {
		labels[i] = l.attributed(p.Ref, name(p))
		key := labelKey(labels[i])
		if strings.TrimSpace(name(p)) == "" || seen[key] || taken[key] {
			return false
		}
		seen[key] = true
	}
	for i, p := range same {
		p.Label = labels[i]
	}
	return true
}

// chartOf is a drawn chart in the compute package's terms.
func chartOf(ch agent.Chart) compute.Chart {
	c := compute.Chart{Title: ch.Title, Kind: ch.Kind, Unit: ch.Unit}
	for _, p := range ch.Points {
		if p.Value == "" {
			continue // left out (see drawChart)
		}
		n, _ := compute.ParseValue(p.Value)
		c.Points = append(c.Points, compute.Point{Label: p.Label, Value: n.Float(), Text: n.String(), Keep: p.Disputed})
	}
	return c
}

// redrawnCharts are a saved run's charts as this version draws them, for a
// report written again from it. A chart's file is named by its drawing: one
// saved by a version that drew it another way did not match its name, and the
// new report had no chart. A figure the saved answer was decided against, or a
// part of a date, which an older version drew, is left out. The saved run keeps
// its own.
func redrawnCharts(m *Meta) []agent.Chart {
	a := figuresSourced(m.Analysis, m.figureSource)
	e, lost := newEvaluator(a, func(*agent.Claim) string { return "" }), overruled(a)
	e.stating, e.deciding = statedResults(a)
	l := newChartLabels(a, e)
	out := slices.Clone(a.Charts)
	for i := range out {
		ch := &out[i]
		if ch.File == "" {
			continue
		}
		ch.Points = slices.Clone(ch.Points)
		dropped := false
		for j := range ch.Points {
			p := &ch.Points[j]
			p.Given = nil // the saved label is the one to name it from
			why := cmp.Or(overruledPoint(p.Ref, e, lost), datePoint(p.Ref, e, ch.Unit))
			if p.Value != "" && why != "" {
				p.Value, p.Reason, dropped = "", why, true
			}
		}
		if dropped {
			settleChart(ch, e, l)
			continue
		}
		l.name(ch)
		ch.File = chartFileName(compute.SVG(chartOf(*ch)))
	}
	return out
}

// leftOutFigures are a saved run's computations as this version marks them,
// for a report written again from it: one the saved answer was decided
// against, which an older version listed, is left out. The saved run keeps
// its own.
func leftOutFigures(m *Meta) []agent.Computation {
	b := *m.Analysis
	b.Computations = slices.Clone(m.Analysis.Computations)
	e := newEvaluator(&b, func(*agent.Claim) string { return "" })
	e.stating, e.deciding = statedResults(&b)
	leaveOutOverruled(b.Computations, e, overruled(&b))
	return b.Computations
}

// figureSource is figureSource for a saved run, from the passages its quotes
// were found in: a verdict may name its page by a number the .json does not
// keep the order for.
func (m *Meta) figureSource(c *agent.Claim) string {
	n, ok := compute.ParseValue(c.Value)
	if !ok || m.FactCheck == nil {
		return ""
	}
	for _, p := range m.Passages {
		if p.Located && p.Verdict >= 0 && p.Verdict < len(m.FactCheck.Verdicts) &&
			m.FactCheck.Verdicts[p.Verdict].ID == c.ID && compute.InText(p.Quote, n) {
			return p.Page
		}
	}
	return ""
}

// maxAutoCharts bounds the charts drawn unasked.
const maxAutoCharts = 3

// autoCharts are the charts the program draws of the analysis's figures
// when they make a series the analyzer did not chart: claims with a value
// measuring the same thing (the same criterion and unit), labelled by what
// each is about (see figureGroups). Charts are the program's to draw when
// the numbers are there, not only when a model remembers to ask; the claims
// that do not pass the check are left out of them with why (drawChart).
func autoCharts(a *agent.Analysis, e *evaluator) []agent.Chart {
	charted, quantities := chartedAlready(a)
	lost, disputed := overruled(a), disputedClaims(a)
	groups, order := map[string][]agent.Claim{}, []string{}
	for _, c := range a.Claims {
		if lost[c.ID] || charted[c.ID] || quantities[quantityKey(c.Criterion)] || !chartable(c) {
			continue
		}
		key := quantityKey(c.Criterion) + "|" + compute.UnitKey(c.Unit)
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], c)
	}
	var out []agent.Chart
	for _, key := range order {
		for _, g := range figureGroups(groups[key], e.drawable) {
			if ch, ok := autoChart(g, len(out)+1, disputed, e); ok && len(out) < maxAutoCharts {
				out = append(out, ch)
			}
		}
	}
	return out
}

// claimYear is the year a claim's figure is for: its subject's when the
// subject is a year (a model filed the 2012 minimum under "2012"), else its
// scope's, else its text's; "" when none names exactly one. A scope may also
// name the year a report was published, which is not the figure's.
func claimYear(c agent.Claim) string {
	return cmp.Or(compute.SoleYear(c.Option), compute.SoleYear(c.Scope), compute.SoleYear(c.Text))
}

// chartable reports whether a claim gives an exact figure of a named quantity.
func chartable(c agent.Claim) bool {
	if c.Qualifier != "" || c.Computed != "" || strings.TrimSpace(c.Criterion) == "" && strings.TrimSpace(c.Unit) == "" {
		return false
	}
	_, ok := compute.ParseValue(c.Value)
	return ok && !isRank(c) && !isDatePart(c)
}

// What an automatic chart's points are labelled by.
const (
	bySubject     = iota // subjects compared in one year
	byYear               // one subject over the years: a line
	bySubjectYear        // subjects over the same two years, a bar for each year of each
)

// figureGroup is the claims of one automatic chart.
type figureGroup struct {
	by     int
	claims []agent.Claim
}

// minSeries is the fewest years an automatic line runs over. Two figures of
// one subject are clear in a sentence: a comparison of three subjects in two
// years came out as three lines of two points each.
const minSeries = 3

// figureGroups splits the claims of one quantity into charts.
//
// A subject with three or more years is a line of its own. Subjects with the
// same two years are compared in one chart. When a subject has two years that
// no other shares, nothing is charted: its figures for one year are not put
// beside other subjects', which had charted an airport beside the group total
// that includes it.
//
// Otherwise one chart compares subjects in one year. A run's chart of GDP put
// Mexico's 2025 figure beside Brazil's 2023 one, which its own analysis said
// did not answer for 2023. A figure with no year is compared only with others
// with none.
//
// The years counted are those whose figures can be drawn: an unconfirmed third
// year made a line of one of two subjects, which then had too few points, and
// left the other with none to be compared with.
func figureGroups(cs []agent.Claim, drawable func(agent.Claim) bool) []figureGroup {
	if series := seriesOf(cs); len(series) > 0 {
		return seriesGroups(series, drawable)
	}
	var out []figureGroup
	for _, g := range groupBy(cs, claimYear) {
		out = append(out, figureGroup{bySubject, g})
	}
	return out
}

// seriesGroups are the charts of subjects with two or more years each. One
// left with no chart that states three is still given its line: that is not
// drawn, and the Audit says which years were not confirmed. Figures that name no
// subject are never compared: regional totals came out as bars labelled only
// by year, beside a port they include.
func seriesGroups(series [][]agent.Claim, drawable func(agent.Claim) bool) []figureGroup {
	var out []figureGroup
	line := func(s []agent.Claim) {
		if len(claimYears(s)) >= minSeries {
			out = append(out, figureGroup{byYear, s})
		}
	}
	var short []yearSeries
	for i, s := range series {
		drawn := claimYears(slices.DeleteFunc(slices.Clone(s), func(c agent.Claim) bool { return !drawable(c) }))
		if len(drawn) >= minSeries || subjectOf(s[0]) == "" {
			line(s)
			continue
		}
		short = append(short, yearSeries{i, s, claimYears(s), drawn})
	}
	for _, subjects := range sameTwoYears(short) {
		if len(subjects) >= 2 {
			out = append(out, figureGroup{bySubjectYear, nil})
			for _, s := range subjects {
				out[len(out)-1].claims = append(out[len(out)-1].claims, s.claims...)
			}
			continue
		}
		line(subjects[0].claims)
	}
	return out
}

// yearSeries is a subject's claims with the years they state and those of them
// that can be drawn, two at most. at is its place in the analysis.
type yearSeries struct {
	at            int
	claims        []agent.Claim
	stated, drawn []string
}

// sameTwoYears groups subjects by the two years they are compared over: the two
// they have figures for, else, with a figure missing, those of a group they
// state, else the two they state. One with neither is on its own.
func sameTwoYears(series []yearSeries) [][]yearSeries {
	// The surest first: the years of one with both figures, then of one that
	// states no others.
	slices.SortStableFunc(series, func(a, b yearSeries) int {
		return cmp.Or(len(b.drawn)-len(a.drawn), len(a.stated)-len(b.stated))
	})
	var years [][]string
	var groups [][]yearSeries
	for _, s := range series {
		i := slices.IndexFunc(years, func(two []string) bool { return len(two) == 2 && within(two, s.stated) && within(s.drawn, two) })
		if i < 0 {
			i = len(groups)
			years, groups = append(years, s.stated), append(groups, nil)
			if len(s.drawn) == 2 {
				years[i] = s.drawn
			}
		}
		groups[i] = append(groups[i], s)
	}
	for _, g := range groups {
		slices.SortFunc(g, func(a, b yearSeries) int { return a.at - b.at })
	}
	return groups
}

// groupBy splits items by key, the groups and their items in order.
func groupBy[T any](items []T, key func(T) string) [][]T {
	at := map[string]int{}
	var out [][]T
	for _, x := range items {
		k := key(x)
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], x)
	}
	return out
}

// claimYears are the years the claims' figures are for, in order.
func claimYears(cs []agent.Claim) []string {
	var out []string
	for _, c := range cs {
		if y := claimYear(c); y != "" && !slices.Contains(out, y) {
			out = append(out, y)
		}
	}
	slices.Sort(out)
	return out
}

// autoChart is one group's chart, when its points make one: a line of three
// years, or bars of two subjects (and see autoStands).
func autoChart(g figureGroup, n int, disputed map[string]bool, e *evaluator) (agent.Chart, bool) {
	if g.by == bySubject && !distinct(g.claims, func(c agent.Claim) string { return barLabel(c, disputed) }) {
		return agent.Chart{}, false // two figures for a subject, and nothing to tell them apart
	}
	points := autoPoints(g, disputed, e)
	ch := agent.Chart{ID: "auto" + strconv.Itoa(n), Auto: true, Title: autoTitle(g.claims, g.by != bySubject), Points: points,
		Kind: compute.KindBar}
	least := 2
	if g.by == byYear {
		ch.Kind, least = compute.KindLine, minSeries
	}
	return ch, len(points) >= least && (g.by == byYear || distinctCount(g.claims, subjectOf) >= 2)
}

func subjectOf(c agent.Claim) string { return oneLine(c.Option) }

// barLabel is a claim's subject, with the site a disputed figure was read on:
// the two sides of a disagreement are two bars.
func barLabel(c agent.Claim, disputed map[string]bool) string {
	label := subjectOf(c)
	if site := claimSite(c); label != "" && site != "" && disputed[c.ID] {
		return label + ", " + site
	}
	return label
}

// autoPoints are a group's points, each label once, and in time order within
// a subject whatever order the claims came in (a run gave 2024, 2023, then
// 2019). Two figures a subject has for one year are alternatives, and the first
// that can be drawn is taken: an unconfirmed one ahead of it cost a line its
// year, and with three years the line.
func autoPoints(g figureGroup, disputed map[string]bool, e *evaluator) []agent.ChartPoint {
	seen := map[string]bool{}
	var points []agent.ChartPoint
	add := func(label string, c agent.Claim) {
		if label != "" && !seen[label] {
			seen[label] = true
			points = append(points, agent.ChartPoint{Label: label, Ref: c.ID})
		}
	}
	if g.by == bySubject {
		for _, c := range g.claims {
			add(barLabel(c, disputed), c)
		}
		return points
	}
	for _, subject := range groupBy(g.claims, subjectOf) {
		slices.SortStableFunc(subject, func(a, b agent.Claim) int {
			return cmp.Or(strings.Compare(claimYear(a), claimYear(b)), e.drawOrder(a)-e.drawOrder(b))
		})
		for _, c := range subject {
			// Labelled by year, or not at all: a scope sentence is no label.
			year := claimYear(c)
			if g.by == bySubjectYear && year != "" {
				label := strings.TrimSpace(subjectOf(c) + " " + year)
				if site := claimSite(c); site != "" && disputed[c.ID] {
					label += ", " + site
				}
				add(label, c)
				continue
			}
			add(year, c)
		}
	}
	return points
}

// drawable reports whether a claim's figure stands and can be drawn.
func (e *evaluator) drawable(c agent.Claim) bool {
	in, why := e.input(c.ID)
	return why == "" && compute.Drawable(in.Value.Float())
}

// drawOrder sorts the claims whose figures can be drawn before the others.
func (e *evaluator) drawOrder(c agent.Claim) int {
	if e.drawable(c) {
		return 0
	}
	return 1
}

// autoTitle names what a group's chart shows: its criterion (else unit),
// the subject when one subject runs over years, and the scope or year its
// subjects share.
func autoTitle(cs []agent.Claim, byScope bool) string {
	title := capitalized(firstNonEmpty(cs[0].Criterion, cs[0].Unit))
	if byScope {
		// A series spans years: a year its first claim's criterion carries
		// ("battery-electric share, 2023") is no title of all of them.
		title = capitalized(strings.Trim(oneLine(yearWords.ReplaceAllString(title, "")), " ,;:-"))
	}
	if subject := oneLine(cs[0].Option); byScope && subject != "" && distinctCount(cs, func(c agent.Claim) string { return c.Option }) == 1 {
		title = subject + ": " + title
	}
	// Only a scope short enough to read as part of a title: a model's scope
	// is often a sentence ("U.S. Census Bureau Vintage 2024 estimates;
	// resident population of an incorporated place; July 1, 2024; …").
	if scope := shortScope(sharedScope(cs)); scope != "" && !strings.Contains(title, scope) {
		return title + ", " + scope
	}
	if year := claimYear(cs[0]); !byScope && year != "" && !strings.Contains(title, year) {
		return title + ", " + year // the year every subject's figure is for (byYear)
	}
	return title
}

// sharedScope is the scope every claim gives, "" when they differ.
func sharedScope(cs []agent.Claim) string {
	s := oneLine(cs[0].Scope)
	for _, c := range cs[1:] {
		if oneLine(c.Scope) != s {
			return ""
		}
	}
	return s
}

// distinct reports whether field gives every claim its own non-empty value.
func distinct(cs []agent.Claim, field func(agent.Claim) string) bool {
	seen := map[string]bool{}
	for _, c := range cs {
		v := oneLine(field(c))
		if v == "" || seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}

// distinctCount is how many different values field gives the claims.
func distinctCount(cs []agent.Claim, field func(agent.Claim) string) int {
	seen := map[string]bool{}
	for _, c := range cs {
		seen[oneLine(field(c))] = true
	}
	return len(seen)
}

// chartedAlready are the claims the analyzer's charts draw and the
// quantities (criteria) they draw. Neither is charted again: a run's own
// chart of revenue in USD billion was followed by a second of the same
// revenue from another site in USD million.
func chartedAlready(a *agent.Analysis) (claims, quantities map[string]bool) {
	claims, quantities = map[string]bool{}, map[string]bool{}
	for _, ch := range a.Charts {
		for _, p := range ch.Points {
			claims[p.Ref] = true
		}
	}
	for _, c := range a.Claims {
		if claims[c.ID] && strings.TrimSpace(c.Criterion) != "" {
			quantities[quantityKey(c.Criterion)] = true
		}
	}
	return claims, quantities
}

// yearWords are years in a criterion ("battery-electric share, 2023").
var yearWords = regexp.MustCompile(`\b(?:18|19|20)\d\d\b`)

// quantityKey is a criterion as quantities are groupBy: lower case, with
// any year taken out. A model wrote "battery-electric share, 2023" and
// "battery-electric share, 2024", one quantity in two years, and the two
// were never charted together.
func quantityKey(criterion string) string {
	k := yearWords.ReplaceAllString(strings.ToLower(criterion), "")
	return strings.Trim(oneLine(strings.NewReplacer(" ,", ",", ",,", ",").Replace(k)), " ,;:-")
}

// isRank reports whether a claim's figure is a rank or position, an order
// rather than a quantity: a run's chart of "2024 population rank" drew New
// York's 1 beside Los Angeles's 2.
func isRank(c agent.Claim) bool {
	for _, w := range strings.Fields(strings.ToLower(c.Criterion + " " + c.Unit)) {
		switch strings.Trim(w, ",;:()") {
		case "rank", "ranking", "ranked", "position", "place":
			return true
		}
	}
	return false
}

// datePartUnit is a unit that names a place in the calendar. The singular is
// what tells it from a count ("days of the month with rain").
var datePartUnit = regexp.MustCompile(`^(?:(?:day|week|month)(?: number)? of (?:the |a )?(?:week|month|year)|month number)\b`)

func namesDatePart(s string) bool {
	return datePartUnit.MatchString(oneLine(strings.NewReplacer("-", " ", "(", " ", ")", " ").Replace(strings.ToLower(s))))
}

// isDatePart reports whether a claim's figure is a piece of a calendar date,
// not a quantity: a run's chart of release dates drew the 12 of June 12 as a
// bar three times the 4 of October 4. The unit may say so, or there is none
// and the value was read from the date in the claim's own words.
func isDatePart(c agent.Claim) bool {
	if namesDatePart(c.Unit) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(c.Unit)) {
	case "", "day", "month", "date":
	default:
		return false
	}
	n, ok := compute.ParseValue(c.Value)
	return ok && compute.CouldBeDay(n) && (namesDatePart(c.Criterion) || isDateCriterion(c.Criterion) || compute.DayInDate(c.Text, n))
}

// isDateCriterion reports whether a criterion is itself a date ("Release
// date, 2023", "Date of birth"), not a quantity up to or by one ("Sales to
// date", "Days until the release date").
func isDateCriterion(criterion string) bool {
	words := strings.Fields(quantityKey(criterion))
	if len(words) == 0 {
		return false
	}
	if words[0] == "date" {
		return true
	}
	return words[len(words)-1] == "date" && !slices.ContainsFunc(words, func(w string) bool {
		return slices.Contains([]string{"to", "by", "per", "until", "till", "at", "since", "before", "after", "from", "on", "of"}, w)
	})
}

// datePoint is why ref, in unit, cannot be drawn when it is a part of a date
// or worked out from one.
func datePoint(ref string, e *evaluator, unit string) string {
	const reason = " is part of a calendar date, not a quantity"
	if namesDatePart(unit) {
		return ref + reason
	}
	for _, id := range e.leafClaims(ref, map[string]bool{}) {
		if isDatePart(*e.claims[id]) {
			return id + reason
		}
	}
	return ""
}

// seriesOf are the subjects of a group with figures for two or more years,
// each its own series. When a subject has one, it is never charted beside other subjects in one year: a Schiphol run charted the
// airport's 2024 passengers beside the group total that includes them, and
// not the group's own 2019, 2023 and 2024 figures.
func seriesOf(cs []agent.Claim) [][]agent.Claim {
	return slices.DeleteFunc(groupBy(cs, subjectOf), func(s []agent.Claim) bool { return len(claimYears(s)) < 2 })
}
