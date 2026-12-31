package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The tiers' sub-topic counts were copied by hand into the serve page and
// drifted from DepthModes; the list every surface draws is built from them.
func TestModeChoicesComeFromTheTiers(t *testing.T) {
	s, _ := SettingFor(Settings(RunSettings{}), SettingMode)
	if len(s.Opts) != len(DepthModes) {
		t.Fatalf("mode offers %d choices, want the %d tiers", len(s.Opts), len(DepthModes))
	}
	for i, m := range DepthModes {
		note := "≤" + strconv.Itoa(m.SubTopics)
		if m.IsInstant() {
			note = "not fact-checked"
		}
		if o := s.Opts[i]; o.Value != m.Key || o.Note != note {
			t.Errorf("choice %d = %+v, want tier %s with %q", i, o, m.Key, note)
		}
	}
	topics, _ := SettingFor(Settings(RunSettings{}), SettingTopics)
	if last := topics.Opts[len(topics.Opts)-1].Value; last != strconv.Itoa(MaxSubTopics) {
		t.Errorf("sub-topics go up to %s, want MaxSubTopics %d", last, MaxSubTopics)
	}
}

// An agent sizing a run had sub-topic counts alone to go by, and sent a
// one-fact lookup through a whole checked run: the depth's help says what a
// run does at each tier, with the counts the tiers really have, and no time.
func TestModeHelpSaysWhatEachDepthDoes(t *testing.T) {
	s, _ := SettingFor(Settings(RunSettings{}), SettingMode)
	for _, m := range DepthModes {
		if !strings.Contains(s.Help, m.Key) {
			t.Errorf("mode help does not name %s: %q", m.Key, s.Help)
		}
		if m.IsInstant() {
			continue
		}
		for _, n := range []int{m.SubTopics, m.MaxSources} {
			if !strings.Contains(s.Help, strconv.Itoa(n)) {
				t.Errorf("mode help lacks %s's count %d: %q", m.Key, n, s.Help)
			}
		}
	}
	for _, want := range []string{"one search of " + instantImplies[SettingSources] + " pages and one answer call, not fact-checked",
		"up to " + strconv.Itoa(MaxCheckCalls) + " fact-check calls"} {
		if !strings.Contains(s.Help, want) {
			t.Errorf("mode help lacks %q: %q", want, s.Help)
		}
	}
	for _, unit := range []string{"second", "minute"} {
		if strings.Contains(s.Help, unit) {
			t.Errorf("mode help gives a time (%s), which depends on the model: %q", unit, s.Help)
		}
	}
}

// A review edit, from the brief's key or the page's control, goes through
// ApplyToPlan: a depth chosen there re-budgets and drops a pinned --sources,
// follow-ups flips the plan's round, and a start-only setting is refused.
func TestApplyToPlan(t *testing.T) {
	p := PlanFor("q", depthMode("quick"), []SubTopic{{Name: "a"}, {Name: "b"}}, 9)
	deep, err := ApplyToPlan(p, SettingMode, "deep")
	if err != nil {
		t.Fatal(err)
	}
	if deep.Depth.Key != "deep" || deep.PinnedPerTopic != 0 || deep.PerTopic() != depthMode("deep").MaxSources {
		t.Errorf("deep plan %+v (%d per sub-agent)", deep, deep.PerTopic())
	}
	off, err := ApplyToPlan(p, SettingFollowUps, "off")
	if err != nil || !off.NoFollowUps || p.NoFollowUps {
		t.Errorf("follow-ups off: %+v, %v (and the original changed: %v)", off, err, p.NoFollowUps)
	}
	if PlanValue(off, SettingFollowUps) != "off" || PlanValue(deep, SettingMode) != "deep" {
		t.Error("PlanValue does not read back what ApplyToPlan set")
	}
	// The format is stored normalized, "standard" as the zero spec, and the
	// words chosen with the question stay.
	p.Report = ReportSpec{Format: "brief", Words: 400}
	std, err := ApplyToPlan(p, SettingFormat, "standard")
	if err != nil || std.Report != (ReportSpec{Words: 400}) || PlanValue(std, SettingFormat) != "standard" {
		t.Errorf("format standard: %+v, %v", std, err)
	}
	for _, bad := range [][2]string{{SettingTopics, "2"}, {SettingMode, "huge"}, {"colour", "red"},
		{SettingWords, "300"}, {SettingPages, "10"}, {SettingFormat, "essay"}} {
		if _, err := ApplyToPlan(p, bad[0], bad[1]); err == nil {
			t.Errorf("ApplyToPlan(%s, %s) was accepted", bad[0], bad[1])
		}
	}
}

// The brief's keys, hints and settings row come from the list: every review
// setting with a key is offered, at the plan's value.
func TestBriefOffersEveryReviewSetting(t *testing.T) {
	r := &Renderer{T: Theme{}, width: 200}
	r.plan = PlanFor("q", depthMode("deep"), []SubTopic{{Name: "a"}}, 0)
	r.plan.NoFollowUps = true
	row, foot := strings.Join(r.briefSettingsRows(), "\n"), strings.Join(r.briefFoot(), "\n")
	for _, s := range ReviewSettings(r.plan) {
		o, _ := s.Option(s.Value)
		if !strings.Contains(row, s.Label+"  "+o.Label) {
			t.Errorf("brief row %q lacks %s %s", row, s.Label, o.Label)
		}
		if s.BriefKey != 0 && !strings.Contains(foot, "["+string(rune(s.BriefKey))+"] "+s.Label) {
			t.Errorf("brief hints %q lack %s's key", foot, s.Label)
		}
	}
}

// A config's sources_per_topic: 7 is a budget the CLI runs, but the page
// offered "7" as the value and then refused it as "not one of its choices",
// so every launch from the page failed, and the terminal row showed nothing.
// A count setting takes any whole number in its range and lists the one it
// holds.
func TestCountSettingsTakeTheirConfiguredValue(t *testing.T) {
	sources, _ := SettingFor(Settings(RunSettings{Sources: 7}), SettingSources)
	if o, ok := sources.Option("7"); !ok || o.Label != "7" {
		t.Fatalf("sources at 7 does not offer 7: %+v", sources.Opts)
	}
	var order []string
	for _, o := range sources.Opts {
		order = append(order, o.Value)
	}
	if got := strings.Join(order, " "); got != "0 2 3 4 5 6 7 8 10" {
		t.Errorf("choices out of order: %s", got)
	}
	if name, val, err := sources.Flag("7"); err != nil || name != "sources" || val != "7" {
		t.Errorf("Flag(7) = %s %s %v", name, val, err)
	}
	topics, _ := SettingFor(Settings(RunSettings{}), SettingTopics)
	mode, _ := SettingFor(Settings(RunSettings{}), SettingMode)
	for _, bad := range []struct {
		s Setting
		v string
	}{{topics, "9"}, {topics, "-1"}, {sources, "x"}, {mode, "7"}} {
		if _, _, err := bad.s.Flag(bad.v); err == nil {
			t.Errorf("%s took %q", bad.s.Key, bad.v)
		}
	}
}

// Count settings explain their numeric bounds and, for concurrency, the
// configured ceiling instead of falling back to "not one of its choices".
func TestSettingFlagErrors(t *testing.T) {
	all := Settings(RunSettings{})
	get := func(rs RunSettings, key string) Setting {
		t.Helper()
		s, ok := SettingFor(Settings(rs), key)
		if !ok {
			t.Fatalf("missing setting %q", key)
		}
		return s
	}
	concurrency := get(RunSettings{}, SettingConcurrency)
	concurrencyOne := get(RunSettings{MaxConcurrency: 1}, SettingConcurrency)
	topics := get(RunSettings{}, SettingTopics)
	sources := get(RunSettings{}, SettingSources)
	words := get(RunSettings{}, SettingWords)
	mode := get(RunSettings{}, SettingMode)

	const ceiling3 = "concurrency: 5 exceeds the configured ceiling of 3 (raise concurrency in config.yaml or DEEP_RESEARCH_CONCURRENCY to allow more)"
	const ceilingOverflow = "concurrency: 99999999999999999999999 exceeds the configured ceiling of 3 (raise concurrency in config.yaml or DEEP_RESEARCH_CONCURRENCY to allow more)"
	const ceiling1 = "concurrency: 2 exceeds the configured ceiling of 1 (raise concurrency in config.yaml or DEEP_RESEARCH_CONCURRENCY to allow more)"

	for _, tc := range []struct {
		s    Setting
		v    string
		want string
	}{
		{concurrency, "5", ceiling3},
		{concurrency, "99999999999999999999999", ceilingOverflow},
		{concurrency, "0", "concurrency: must be between 1 and 3"},
		{concurrency, "-1", "concurrency: must be between 1 and 3"},
		{concurrency, "auto", `concurrency: "auto" is not a whole number`},
		{concurrency, "1.5", `concurrency: "1.5" is not a whole number`},
		{concurrencyOne, "2", ceiling1},
		{concurrencyOne, "0", "concurrency: must be 1"},
		{topics, "9", fmt.Sprintf("sub-topics: must be between 0 and %d", MaxSubTopics)},
		{topics, "-1", fmt.Sprintf("sub-topics: must be between 0 and %d", MaxSubTopics)},
		{topics, "abc", `sub-topics: "abc" is not a whole number`},
		{sources, "-1", "pages per topic: must be at least 0"},
		{sources, "-99999999999999999999999", "pages per topic: must be at least 0"},
		{sources, "99999999999999999999999", `pages per topic: "99999999999999999999999" is out of range`},
		{sources, "x", `pages per topic: "x" is not a whole number`},
		{words, "6001", "words: must be between 0 and 6000"},
		{words, "-5", "words: must be between 0 and 6000"},
		{words, "long", `words: "long" is not a whole number`},
		{mode, "huge", `depth: "huge" is not one of its choices`},
	} {
		_, _, err := tc.s.Flag(tc.v)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s.Flag(%q) = %v, want %q", tc.s.Key, tc.v, err, tc.want)
		}
	}

	// Every Count setting must emit a numeric error rather than the choices fallback.
	for _, s := range all {
		if !s.Count {
			continue
		}
		for _, bad := range []string{"-1", "notanumber"} {
			_, _, err := s.Flag(bad)
			if err == nil || strings.Contains(err.Error(), "not one of its choices") {
				t.Errorf("%s.Flag(%q) = %v, want a numeric error", s.Key, bad, err)
			}
		}
	}
}

// Each setting says its default, the value with nothing set, which the
// start screen and the page compare against to show only what was chosen.
func TestSettingsCarryTheirDefaults(t *testing.T) {
	for _, s := range Settings(RunSettings{Mode: "deep", Report: ReportSpec{Words: 1000}}) {
		want := map[string]string{SettingMode: "standard", SettingWords: "0", SettingFollowUps: "on"}[s.Key]
		if want != "" && s.Default != want {
			t.Errorf("%s default = %q, want %q", s.Key, s.Default, want)
		}
		if changed := s.Value != s.Default; changed != (s.Key == SettingMode || s.Key == SettingWords) {
			t.Errorf("%s: value %q, default %q", s.Key, s.Value, s.Default)
		}
	}
}

// The instant depth stands for every other setting at its least, as a
// value each one takes: an implied value a setting refused would launch a
// run its own flag rejects. It is the only choice that implies others.
func TestInstantImpliesAValueEachSettingTakes(t *testing.T) {
	all := Settings(RunSettings{})
	mode, _ := SettingFor(all, SettingMode)
	instant, ok := mode.Option(ModeInstant)
	if !ok || len(instant.Implies) == 0 {
		t.Fatalf("the instant depth implies nothing: %+v", mode.Opts)
	}
	for k, v := range instant.Implies {
		other, ok := SettingFor(all, k)
		if !ok || !other.accepts(v) {
			t.Errorf("instant implies %s=%q, which it does not take", k, v)
		}
	}
	for _, s := range all {
		for _, o := range s.Opts {
			if len(o.Implies) > 0 && (s.Key != SettingMode || o.Value != ModeInstant) {
				t.Errorf("%s %s implies other settings; only the instant depth does", s.Key, o.Value)
			}
		}
	}
	if name, val, err := mode.Flag(ModeInstant); err != nil || name != "mode" || val != ModeInstant {
		t.Errorf("instant is --%s=%s, %v; want --mode=instant", name, val, err)
	}
}

// The brief's d key and the page's review cycle into instant like any
// depth, and choosing it puts every option at its least: the question as
// the one sub-topic, two pages, no follow-ups, a brief report without
// tables. Another depth then applies that depth to the plan, checked.
func TestBriefCyclesIntoInstantAtItsLeast(t *testing.T) {
	p := newTestPlan("deep", []SubTopic{{ID: "1", Name: "a"}, {ID: "2", Name: "b"}})
	p.Report = ReportSpec{Format: "detailed", Words: 900, Tables: "many"}
	brief, _ := briefSetting(KeyD)
	if next := brief.Next("deep"); next != ModeInstant {
		t.Fatalf("d after deep is %q, want instant", next)
	}
	if mode, _ := SettingFor(ReviewSettings(p), SettingMode); !slices.ContainsFunc(mode.Opts, func(o Option) bool { return o.Value == ModeInstant }) {
		t.Errorf("review does not offer instant: %+v", mode.Opts)
	}
	ip, err := ApplyToPlan(p, SettingMode, ModeInstant)
	if err != nil {
		t.Fatal(err)
	}
	want := ReportSpec{Format: "brief", Tables: "none"}
	if !ip.Instant || !ip.Depth.IsInstant() || len(ip.SubTopics) != 1 || ip.SubTopics[0].Query != p.Question ||
		ip.PerTopic() != 2 || !ip.NoFollowUps || ip.Report != want {
		t.Errorf("instant plan = %+v", ip)
	}
	checkLeavingInstant(t, ip)
}

// checkLeavingInstant checks that on the instant plan ip only the depth
// changes, and that another depth gives a checked plan at it.
func checkLeavingInstant(t *testing.T, ip *Plan) {
	t.Helper()
	for _, key := range []string{SettingFollowUps, SettingFormat} {
		if _, err := ApplyToPlan(ip, key, "on"); err == nil {
			t.Errorf("%s changed on an instant plan; only the depth does", key)
		}
	}
	back, err := ApplyToPlan(ip, SettingMode, "quick")
	if err != nil || back.Instant || back.Depth.Key != "quick" {
		t.Errorf("leaving instant = %+v, %v; want a checked quick plan", back, err)
	}
}

// Instant is every option at its least: over the config's values and over
// a setting given beside it alike.
func TestInstantHoldsEveryOptionAtItsLeast(t *testing.T) {
	rs := RunSettings{Mode: ModeInstant, Sources: 6, SubTopics: 4, Report: ReportSpec{Format: "detailed", Words: 900, Tables: "many"}}
	got, err := rs.WithImplied()
	if err != nil {
		t.Fatal(err)
	}
	want := RunSettings{Mode: ModeInstant, Sources: 2, SubTopics: 1, NoFollowUps: true, ResolveConflicts: "off", Academic: "off", NoClarify: true, Concurrency: 1,
		Report: ReportSpec{Format: "brief", Tables: "none"}}
	if got != want {
		t.Errorf("implied settings = %+v, want %+v", got, want)
	}
	for _, spelled := range []string{"INSTANT", " instant "} {
		if got, _ := (RunSettings{Mode: spelled}).WithImplied(); got.Mode != ModeInstant || got.SubTopics != 1 {
			t.Errorf("--mode %q: %+v, want the instant tier with its settings", spelled, got)
		}
	}
	for _, m := range []string{"", "quick", "standard", "deep"} {
		plain := RunSettings{Mode: m, Sources: 6}
		if got, _ := plain.WithImplied(); got != plain || got.Instant() {
			t.Errorf("at %q the settings changed: %+v", m, got)
		}
	}
}

// d cycles through instant, and leaving it puts back the plan it replaced:
// its sub-topics, follow-ups and report, as they were, at their own depth
// with the budget too, and at another depth re-budgeted as a depth choice
// always is. The page's review round-trips the plan as JSON, so the plan
// put back has to survive ReadPlan.
func TestLeavingInstantPutsThePlanBack(t *testing.T) {
	p := newTestPlan("deep", []SubTopic{{ID: "1", Name: "a", Query: "qa", Terms: []string{"x", "y"}}, {ID: "2", Name: "b"}})
	p.Report = ReportSpec{Format: "detailed", Tables: "many"}
	p, _ = p.WithSourcesPerTopic(6)
	ip, _ := ApplyToPlan(p, SettingMode, ModeInstant)
	back, _ := ApplyToPlan(ip, SettingMode, "deep")
	if !reflect.DeepEqual(back, p) {
		t.Errorf("deep → instant → deep = %+v, want the plan as it was %+v", back, p)
	}
	raw, _ := json.Marshal(ip)
	read, err := ReadPlan(bytes.NewReader(raw))
	if err != nil || read.Before == nil {
		t.Fatalf("the page's round trip lost the plan instant replaced: %+v, %v", read, err)
	}
	quick, _ := ApplyToPlan(read, SettingMode, "quick")
	if quick.Instant || quick.Depth.Key != "quick" || len(quick.SubTopics) != 2 || quick.NoFollowUps || quick.Report != p.Report ||
		quick.SubTopics[0].Query != "qa" || quick.Before != nil {
		t.Errorf("instant → quick after the round trip = %+v, want the plan back at quick", quick)
	}
}

// concurrency is a lower-only run setting: its configured value is the
// default, the ceiling and the most a run is offered, whatever it is; 0 is
// no choice, since a run always has one; and at the configured value it is
// not shown as changed.
func TestConcurrencyIsOfferedUpToItsConfiguredCeiling(t *testing.T) {
	for _, c := range []struct {
		ceiling int
		choices string
	}{{0, "1 2 3"}, {2, "1 2"}, {6, "1 2 3 4 5 6"}, {12, "1 2 3 4 5 6 7 8 12"}} {
		rs := RunSettings{MaxConcurrency: c.ceiling}
		p, ok := SettingFor(Settings(rs), SettingConcurrency)
		if !ok {
			t.Fatal("no concurrency setting")
		}
		top := max(c.ceiling, DefaultConcurrency)
		if c.ceiling > 0 {
			top = c.ceiling
		}
		var order []string
		for _, o := range p.Opts {
			order = append(order, o.Value)
		}
		if got := strings.Join(order, " "); got != c.choices {
			t.Errorf("ceiling %d: choices %s, want %s", c.ceiling, got, c.choices)
		}
		if p.Value != p.Default || p.Default != fmt.Sprint(top) || p.Min != 1 || p.Max != top {
			t.Errorf("ceiling %d: value %q default %q min %d max %d", c.ceiling, p.Value, p.Default, p.Min, p.Max)
		}
		for _, bad := range []string{"0", "-1", fmt.Sprint(top + 1)} {
			if _, _, err := p.Flag(bad); err == nil {
				t.Errorf("ceiling %d took %s", c.ceiling, bad)
			}
		}
		if _, v, err := p.Flag("1"); err != nil || v != "1" {
			t.Errorf("ceiling %d refused 1: %v", c.ceiling, err)
		}
	}
}

// Model calls keep the fact-check's 8 at once unless a run asks for gentler
// than the default: below it, the concurrency is the model limit too.
func TestModelCeilingFollowsAGentleConcurrencyOnly(t *testing.T) {
	for p, want := range map[int]int{0: 1, 1: 1, 2: 2, 3: MaxCheckCalls, 6: MaxCheckCalls, 12: MaxCheckCalls} {
		if got := ModelCeiling(p); got != want {
			t.Errorf("ModelCeiling(%d) = %d, want %d", p, got, want)
		}
	}
}

// A plan carries the run's concurrency through --plan-only and back, and
// through a refine (clone); a negative one is refused like any bad input.
func TestPlanKeepsItsConcurrency(t *testing.T) {
	p := PlanFor("q", DepthModes[1], []SubTopic{{Name: "a"}}, 0)
	p.Concurrency = 2
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ReadPlan(bytes.NewReader(raw))
	if err != nil || back.Concurrency != 2 {
		t.Fatalf("read back: %v, concurrency %d", err, back.Concurrency)
	}
	if c := back.clone(); c.Concurrency != 2 {
		t.Errorf("clone dropped it: %d", c.Concurrency)
	}
	bad := strings.Replace(string(raw), `"concurrency":2`, `"concurrency":-1`, 1)
	if _, err := ReadPlan(strings.NewReader(bad)); err == nil {
		t.Errorf("a negative concurrency was read")
	}
}

// A plan switched to instant in the review comes back at concurrency 1,
// and leaving instant puts its own back: the serve page takes the
// concurrency from that answer, and kept its 3 into an instant run.
func TestInstantSwitchCarriesItsConcurrency(t *testing.T) {
	p := newTestPlan("standard", []SubTopic{{ID: "1", Name: "a", Query: "a"}, {ID: "2", Name: "b", Query: "b"}})
	p.Concurrency = 3
	p.Effort = "low"
	ip, err := ApplyToPlan(p, SettingMode, ModeInstant)
	if err != nil || !ip.Instant || ip.Concurrency != 1 || ip.Effort != "low" {
		t.Fatalf("to instant: %+v, %v; want instant at concurrency 1 and effort low", ip, err)
	}
	back, err := ApplyToPlan(ip, SettingMode, "standard")
	if err != nil || back.Instant || back.Concurrency != 3 || back.Effort != "low" {
		t.Errorf("back from instant: concurrency %d, effort %q, %v; want its 3 and low", back.Concurrency, back.Effort, err)
	}
}

// effort is a start-only setting defaulting to auto, offering the exact
// provider levels and untouched by instant mode.
func TestEffortSetting(t *testing.T) {
	s, ok := SettingFor(Settings(RunSettings{}), SettingEffort)
	if !ok {
		t.Fatal("no effort setting")
	}
	wantMeta := Setting{Key: SettingEffort, Label: "effort", Default: "auto", Value: "auto", Start: true, CLIFlag: "effort"}
	gotMeta := Setting{Key: s.Key, Label: s.Label, Default: s.Default, Value: s.Value, Start: s.Start, Review: s.Review, CLIFlag: s.CLIFlag}
	if !reflect.DeepEqual(gotMeta, wantMeta) {
		t.Errorf("effort meta = %+v, want %+v", gotMeta, wantMeta)
	}
	var choices []string
	for _, o := range s.Opts {
		choices = append(choices, o.Value)
	}
	if got := strings.Join(choices, " "); got != "auto none minimal low medium high xhigh max" {
		t.Errorf("effort choices = %q", got)
	}
	if name, val, err := s.Flag("low"); err != nil || name != "effort" || val != "low" {
		t.Errorf("Flag(low) = %s %s %v", name, val, err)
	}
	for _, bad := range []string{"default", "fast"} {
		if _, _, err := s.Flag(bad); err == nil {
			t.Errorf("effort accepted %q", bad)
		}
	}
	if got, err := (RunSettings{Mode: ModeInstant, Effort: "low"}).WithImplied(); err != nil || got.Effort != "low" {
		t.Errorf("instant altered effort: %+v, %v", got, err)
	}
}

// A plan carries the run's effort cap through JSON and clone, and rejects
// invalid effort values.
func TestPlanKeepsItsEffort(t *testing.T) {
	p := PlanFor("q", DepthModes[1], []SubTopic{{Name: "a"}}, 0)
	p.Effort = "medium"
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ReadPlan(bytes.NewReader(raw))
	if err != nil || back.Effort != "medium" {
		t.Fatalf("read back: %v, effort %q", err, back.Effort)
	}
	if c := back.clone(); c.Effort != "medium" {
		t.Errorf("clone dropped effort: %q", c.Effort)
	}
	bad := strings.Replace(string(raw), `"effort":"medium"`, `"effort":"turbo"`, 1)
	if _, err := ReadPlan(strings.NewReader(bad)); err == nil {
		t.Errorf("an invalid effort on a plan was read")
	}
}

// Pages is a start setting every surface draws: a count up to the most a
// target may be, which instant holds at auto, and which names words as the
// setting it puts at auto, as words names it.
func TestPagesSetting(t *testing.T) {
	all := Settings(RunSettings{Report: ReportSpec{Pages: 12}})
	pages, ok := SettingFor(all, SettingPages)
	if !ok || !pages.Start || pages.Review || !pages.Count || pages.Max != 20 || pages.Value != "12" ||
		pages.Excludes != SettingWords || pages.CLIFlag != "pages" {
		t.Fatalf("pages setting: %+v", pages)
	}
	if _, offered := pages.Option("12"); !offered {
		t.Error("a target the presets lack is not selectable as the value")
	}
	if words, _ := SettingFor(all, SettingWords); words.Excludes != SettingPages {
		t.Errorf("words excludes %q", words.Excludes)
	}
	rs, err := RunSettings{Mode: ModeInstant, Report: ReportSpec{Pages: 10}}.WithImplied()
	if err != nil || rs.Report.Pages != 0 {
		t.Errorf("instant kept %d pages, %v", rs.Report.Pages, err)
	}
}

// A page target is one of the shape's parts: it stays through a format
// changed on review, and a positive length of one kind puts the other at
// auto.
func TestPagesInTheShape(t *testing.T) {
	p := PlanFor("q", depthMode("quick"), []SubTopic{{Name: "a"}}, 0)
	p.Report = ReportSpec{Format: "brief", Pages: 10}
	if det, err := ApplyToPlan(p, SettingFormat, "detailed"); err != nil || det.Report != (ReportSpec{Format: "detailed", Pages: 10}) {
		t.Errorf("format detailed with pages: %+v, %v", det, err)
	}
	for v, want := range map[string]ReportSpec{"10": {Pages: 10}, "0": {Words: 500}} {
		if got := WithShape(ReportSpec{Words: 500}, SettingPages, v); got != want {
			t.Errorf("pages %s over 500 words: %+v, want %+v", v, got, want)
		}
	}
	if got := WithShape(ReportSpec{Pages: 10}, SettingWords, "800"); got != (ReportSpec{Words: 800}) {
		t.Errorf("800 words over 10 pages: %+v", got)
	}
}
