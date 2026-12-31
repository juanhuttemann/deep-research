package ui

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// Setting is one choice a run takes, described once for every surface that
// offers it: the CLI flag it becomes, the terminal's start screen (as a
// /command) and brief (as a key), and the serve page, which draws its
// controls from this list. Each surface used to carry its own copy of the
// tiers, their counts and the budget rules, and the copies drifted.
type Setting struct {
	// Key is the flag's name, the /command and the page's field.
	Key   string `json:"key"`
	Label string `json:"label"`
	Help  string `json:"help"`
	Value string `json:"value"`
	// Default is the value with nothing set, by which the start screen and
	// the page show only what was chosen.
	Default string   `json:"default"`
	Opts    []Option `json:"choices"`
	// Start settings are chosen before the plan is made; Review settings can
	// still change in the brief once it is on screen.
	Start  bool `json:"start"`
	Review bool `json:"review"`
	// BriefKey cycles the setting in the terminal brief; 0 for none.
	BriefKey Key `json:"-"`
	// Count settings take any whole number from 0 (auto) to Max (0 for no
	// bound), not only the choices offered: a config file's
	// sources_per_topic: 7 is a budget the CLI runs, and the page that
	// offered it as the value must be able to launch it.
	Count bool `json:"count,omitempty"`
	Max   int  `json:"max,omitempty"`
	// Min is the least a count takes: 0 (auto) for most, 1 for one that has
	// no auto, such as concurrency.
	Min int `json:"min,omitempty"`
	// Excludes names the setting a positive value of this one sets to 0
	// (auto): words and pages are two ways to ask for one length, and a run
	// refuses both. Each surface that offers both applies it when one is
	// chosen, so the reader is never left holding a pair the run refuses.
	Excludes string `json:"excludes,omitempty"`
	// CLIFlag is the command-line flag the setting becomes, filled in by
	// Settings: a caller outside Go (the Pi extension) builds a count's
	// --flag=N from it rather than from a copy of the key-to-flag mapping.
	CLIFlag string `json:"flag"`
}

// Option is one value a setting takes.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Note  string `json:"note,omitempty"`
	// Implies are the values choosing this option gives other settings, by
	// key: what each surface sets when it is chosen, so the serve page
	// carries no copy of instant's bundle.
	Implies map[string]string `json:"implies,omitempty"`
	// Arg is the command-line argument that chooses this option, filled in
	// by Settings through Setting.Flag: follow-ups off is
	// --no-follow-ups=true, and a caller outside Go passes it as it is
	// instead of keeping its own copy of that inversion.
	Arg string `json:"arg,omitempty"`
}

// RunSettings are a run's values for the settings, before its plan exists.
type RunSettings struct {
	Mode        string
	SubTopics   int
	Sources     int
	NoFollowUps bool
	// ResolveConflicts is the conflict round's setting, "" for auto.
	ResolveConflicts string
	// Academic is the paper search setting, "" for auto.
	Academic string
	Report   ReportSpec
	// NoClarify asks no clarifying questions before planning.
	NoClarify bool
	// Concurrency is how many searches run at once, 0 for MaxConcurrency;
	// MaxConcurrency is the configured concurrency, the ceiling a run may
	// only stay under, 0 for DefaultConcurrency.
	Concurrency    int
	MaxConcurrency int
	// Effort caps every pipeline phase's reasoning effort for this run; ""
	// (auto) keeps each phase's configured reasoning_effort.
	Effort string
}

// DefaultConcurrency is the concurrency with none configured.
const DefaultConcurrency = 3

// ceiling is the most a run of rs may run at once.
func (rs RunSettings) ceiling() int { return cmp.Or(max(rs.MaxConcurrency, 0), DefaultConcurrency) }

// ModelCeiling is the most model calls a run with concurrency p sends at
// once. At the default or above it is the fact-check's own fan-out, so a
// default run is not slowed: one shared ceiling of 3 cut the fact-check from
// 8 calls at once to 3, on every run, rate-limited or not. A concurrency
// below the default is read as a request for gentleness, and caps model
// calls too.
func ModelCeiling(p int) int {
	if p >= DefaultConcurrency {
		return MaxCheckCalls
	}
	return max(p, 1)
}

// Instant reports whether the run is at the instant tier: one answer call
// after the search, with no brief, analysis or fact-check.
func (rs RunSettings) Instant() bool { return depthMode(rs.Mode).IsInstant() }

// Setting keys, the flags they become.
const (
	SettingMode        = "mode"
	SettingTopics      = "topics"
	SettingSources     = "sources"
	SettingFollowUps   = "follow-ups"
	SettingConflicts   = "resolve-conflicts"
	SettingFormat      = "format"
	SettingWords       = "words"
	SettingTables      = "tables"
	SettingImages      = "images"
	SettingPages       = "pages"
	SettingClarify     = "clarify"
	SettingConcurrency = "concurrency"
	SettingEffort      = "effort"
	SettingAcademic    = "academic"
)

// instantImplies are the values the instant tier gives the other settings:
// each at its least, so the run is one search of two pages and one call.
var instantImplies = map[string]string{
	SettingClarify: "off", SettingTopics: "1", SettingSources: "2", SettingFollowUps: "off", SettingConflicts: "off",
	SettingFormat: "brief", SettingWords: "0", SettingPages: "0", SettingTables: "none", SettingImages: "off", SettingConcurrency: "1", SettingAcademic: "off",
}

// sourceChoices are the per-sub-agent budgets offered besides auto.
var sourceChoices = []int{2, 3, 4, 5, 6, 8, 10}

// wordChoices are the report lengths offered besides the format's own.
var wordChoices = []int{300, 600, 1000, 1500, 2500}

// pageChoices are the PDF lengths offered besides auto.
var pageChoices = []int{5, 10, 15, 20}

// Settings describes every setting at the values rs holds.
func Settings(rs RunSettings) []Setting {
	// The default concurrency is the configured one, the ceiling.
	out, defaults := settingsAt(rs), settingsAt(RunSettings{MaxConcurrency: rs.MaxConcurrency})
	for i := range out {
		out[i].Default = defaults[i].Value
	}
	return out
}

func settingsAt(rs RunSettings) []Setting {
	out := []Setting{
		{Key: SettingMode, Label: "depth", Help: modeHelp(),
			Value: cmp.Or(rs.Mode, "standard"), Opts: modeOptions(), Start: true, Review: true, BriefKey: KeyD},
		{Key: SettingTopics, Label: "sub-topics", Help: "How many sub-topics the plan has. Auto lets the planner choose, up to the depth's count.",
			Value: strconv.Itoa(rs.SubTopics), Opts: countOptions(MaxSubTopics, nil), Start: true, Count: true, Max: MaxSubTopics},
		{Key: SettingSources, Label: "pages per topic", Help: "How many pages each sub-topic reads. Auto lets the depth decide.",
			Value: strconv.Itoa(rs.Sources), Opts: countOptions(0, sourceChoices), Start: true, Count: true},
		{Key: SettingFollowUps, Label: "follow-ups", Help: "After the planned searches, up to three more for what the findings leave open.",
			Value: onOff(!rs.NoFollowUps), Opts: []Option{{Value: "on", Label: "on"}, {Value: "off", Label: "off"}},
			Start: true, Review: true, BriefKey: KeyF},
		{Key: SettingConflicts, Label: "resolve conflicts", Help: conflictsHelp(),
			Value: cmp.Or(rs.ResolveConflicts, "auto"), Opts: plainOptions(agent.ConflictChoices), Start: true},
		{Key: SettingFormat, Label: "format", Help: "The report's shape. The answer, the fact-check and the citations are in every format.",
			Value: cmp.Or(rs.Report.Format, agent.ReportFormats[0]), Opts: formatOptions(), Start: true, Review: true, BriefKey: KeyT},
		// Words and tables are chosen with the question: on review, the
		// format alone keeps the brief's row to what its keys change.
		{Key: SettingWords, Label: "words", Help: "How long the explanation is, in words. Auto lets the format or the pages decide. A length in words sets pages to auto.",
			Value: strconv.Itoa(rs.Report.Words), Opts: countOptions(0, wordChoices), Start: true, Count: true, Max: agent.MaxReportWords,
			Excludes: SettingPages},
		{Key: SettingPages, Label: "pages", Help: "How long the PDF is, in pages, its citations included: a target the report meets" +
			" where the checked evidence has that much to say, and falls short of rather than repeat itself. Auto lets the format" +
			" or the words decide. A length in pages sets words to auto.",
			Value: strconv.Itoa(rs.Report.Pages), Opts: countOptions(0, pageChoices), Start: true, Count: true, Max: agent.MaxReportPages,
			Excludes: SettingWords},
		{Key: SettingTables, Label: "tables", Help: "How much of the report is in tables. Auto lets the format decide.",
			Value: cmp.Or(rs.Report.Tables, agent.ReportTables[0]), Opts: plainOptions(agent.ReportTables), Start: true},
		{Key: SettingImages, Label: "images", Help: "Include licensed, visually checked images from Wikimedia Commons. Requires a vision-capable research model.", Value: onOff(rs.Report.Images), Opts: plainOptions([]string{"off", "on"}), Start: true, Review: true, BriefKey: KeyI},
		// Not a review setting: by the brief the questions were asked or not.
		{Key: SettingClarify, Label: "clarify", Help: "Before planning, ask up to three questions when the question leaves open what to research. Auto asks only when it does.",
			Value: clarifyValue(!rs.NoClarify), Opts: []Option{{Value: "auto", Label: "auto"}, {Value: "off", Label: "off"}}, Start: true},
		// Last, so the settings before it keep their places. Lower only: the
		// configured value is its ceiling, so an agent can throttle a run
		// but never raise it past what the user allows.
		{Key: SettingConcurrency, Label: "concurrency", Help: "How many searches run at once, at most; below 3 it also limits model calls." +
			" Lowered on its own when a service says too many requests (429).",
			Value: strconv.Itoa(cmp.Or(rs.Concurrency, rs.ceiling())), Opts: rangeOptions(1, min(rs.ceiling(), MaxSubTopics)),
			Start: true, Count: true, Min: 1, Max: rs.ceiling()},
		{Key: SettingEffort, Label: "effort", Help: "Cap how hard each pipeline phase reasons before answering. Auto keeps each phase's configured reasoning_effort.",
			Value: cmp.Or(rs.Effort, "auto"), Opts: plainOptions(agent.RunEffortChoices), Start: true},
		{Key: SettingAcademic, Label: "papers", Help: academicHelp,
			Value: cmp.Or(rs.Academic, "auto"), Opts: plainOptions(agent.AcademicChoices), Start: true},
	}
	for i := range out {
		out[i].Opts = withValue(out[i], out[i].Value)
		out[i].CLIFlag = out[i].FlagName()
		for j, o := range out[i].Opts {
			name, v, _ := out[i].Flag(o.Value)
			out[i].Opts[j].Arg = "--" + name + "=" + v
		}
	}
	return out
}

// withValue is s's choices with v among them, in order, when v is a count s
// accepts but does not offer: shown as the value, it has to be selectable,
// or the page's list showed its first choice and the terminal row nothing.
func withValue(s Setting, v string) []Option {
	if _, ok := s.Option(v); ok || !s.accepts(v) {
		return s.Opts
	}
	n, _ := strconv.Atoi(v)
	i := slices.IndexFunc(s.Opts, func(o Option) bool {
		m, err := strconv.Atoi(o.Value)
		return err == nil && m > n
	})
	if i < 0 {
		i = len(s.Opts)
	}
	return slices.Insert(slices.Clone(s.Opts), i, Option{Value: v, Label: v})
}

// accepts reports whether v is a value s takes: one of its choices, or for
// a count any whole number in its range.
func (s Setting) accepts(v string) bool {
	if _, ok := s.Option(v); ok {
		return true
	}
	n, err := strconv.Atoi(v)
	return s.Count && err == nil && n >= s.Min && (s.Max == 0 || n <= s.Max)
}

// modeHelp says what a run does at each depth, from the tiers' own counts:
// an agent choosing a depth had sub-topic counts alone to go by, and sent a
// one-fact lookup through a whole checked run. No times: they depend on the
// model and the provider.
func modeHelp() string {
	var names, topics, pages []string
	for _, m := range DepthModes {
		if m.IsInstant() {
			continue
		}
		names = append(names, m.Key)
		topics = append(topics, strconv.Itoa(m.SubTopics))
		pages = append(pages, strconv.Itoa(m.MaxSources))
	}
	return fmt.Sprintf("How wide and deep the research goes. At %s a run is fact-checked: a planning call, up to %s sub-topics"+
		" of up to %s pages each, searched as many at a time as concurrency allows, a follow-up call when follow-ups are on, an analysis call, up to %d fact-check calls"+
		" and a report call. At %s a run is one search of %s pages and one answer call, not fact-checked, with the other settings at their least.",
		JoinList(names, "and"), JoinList(topics, "or"), JoinList(pages, "or"), MaxCheckCalls, ModeInstant, instantImplies[SettingSources])
}

// academicHelp says what the paper search does and when auto runs it.
const academicHelp = "Search arXiv and PubMed for academic papers beside the web, and read their open full text." +
	" Auto does it for the sub-topics the planner marks as answered by papers, and never when the search engine is one you run yourself." +
	" On does it for every sub-topic, whatever the engine."

// conflictsHelp says what the conflict round does and when auto runs it.
func conflictsHelp() string {
	return fmt.Sprintf("When the fact-check finds claims contradicted or disputed, up to %d more searches for what would settle them,"+
		" and those claims judged again: %d more model calls. Auto does it in %s with follow-ups on.", MaxConflictSearches, conflictCalls, conflictMode)
}

// JoinList joins items as prose: "a, b or c", with conj the last joiner.
func JoinList(items []string, conj string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + conj + " " + items[len(items)-1]
}

func modeOptions() []Option {
	out := make([]Option, len(DepthModes))
	for i, m := range DepthModes {
		out[i] = Option{Value: m.Key, Label: m.Key, Note: fmt.Sprintf("≤%d", m.SubTopics)}
		// Said where it is chosen: the tier's one difference that matters is
		// not its size.
		if m.IsInstant() {
			out[i].Note, out[i].Implies = "not fact-checked", instantImplies
		}
	}
	return out
}

func formatOptions() []Option {
	out := plainOptions(agent.ReportFormats)
	for i := range out {
		out[i].Note = reportPresets[out[i].Value].note
	}
	return out
}

// plainOptions are values offered as they are named.
func plainOptions(values []string) []Option {
	out := make([]Option, len(values))
	for i, v := range values {
		out[i] = Option{Value: v, Label: v}
	}
	return out
}

// rangeOptions are from..to, with no auto.
func rangeOptions(from, to int) []Option {
	var out []Option
	for n := from; n <= to; n++ {
		out = append(out, Option{Value: strconv.Itoa(n), Label: strconv.Itoa(n)})
	}
	return out
}

// countOptions is auto (0) then 1..upTo, or the values given.
func countOptions(upTo int, values []int) []Option {
	out := []Option{{Value: "0", Label: "auto"}}
	for n := 1; n <= upTo; n++ {
		values = append(values, n)
	}
	for _, n := range values {
		out = append(out, Option{Value: strconv.Itoa(n), Label: strconv.Itoa(n)})
	}
	return out
}

// Option is the setting's option with value v, and whether it has one.
func (s Setting) Option(v string) (Option, bool) {
	i := slices.IndexFunc(s.Opts, func(o Option) bool { return o.Value == v })
	if i < 0 {
		return Option{}, false
	}
	return s.Opts[i], true
}

// Next is the value after v, wrapping: what the brief's key moves to.
func (s Setting) Next(v string) string {
	i := slices.IndexFunc(s.Opts, func(o Option) bool { return o.Value == v })
	return s.Opts[(i+1)%len(s.Opts)].Value
}

// Flag is the command-line flag and value that set the setting to v. Every
// value is passed, auto and on included, so a choice made on a screen wins
// over the config file's.
func (s Setting) Flag(v string) (name, value string, err error) {
	if err := s.validate(v); err != nil {
		return "", "", err
	}
	if s.Key == SettingFollowUps {
		return "no-follow-ups", strconv.FormatBool(v == "off"), nil
	}
	return s.Key, v, nil
}

// validate reports why s refuses v, distinguishing count bounds and the
// concurrency ceiling from non-count choice lists.
func (s Setting) validate(v string) error {
	if s.accepts(v) {
		return nil
	}
	if !s.Count {
		return fmt.Errorf("%s: %q is not one of its choices", s.Label, v)
	}
	return s.countError(v)
}

func (s Setting) countError(v string) error {
	n, err := strconv.Atoi(v)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return fmt.Errorf("%s: %q is not a whole number", s.Label, v)
	}
	overflow := err != nil
	if s.Key == SettingConcurrency && s.Max > 0 && (n > s.Max || overflow && n > 0) {
		val := v
		if !overflow {
			val = strconv.Itoa(n)
		}
		return fmt.Errorf("%s: %s exceeds the configured ceiling of %d (raise concurrency in config.yaml or DEEP_RESEARCH_CONCURRENCY to allow more)", s.Label, val, s.Max)
	}
	if overflow && s.Max == 0 && n > 0 {
		return fmt.Errorf("%s: %q is out of range", s.Label, v)
	}
	return s.boundsError()
}

func (s Setting) boundsError() error {
	switch {
	case s.Max == 0:
		return fmt.Errorf("%s: must be at least %d", s.Label, s.Min)
	case s.Min == s.Max:
		return fmt.Errorf("%s: must be %d", s.Label, s.Min)
	default:
		return fmt.Errorf("%s: must be between %d and %d", s.Label, s.Min, s.Max)
	}
}

// Implied is what the chosen options of settings imply for the others, by
// key: the settings instant holds at their least.
func Implied(settings []Setting) map[string]string {
	out := map[string]string{}
	for _, s := range settings {
		o, _ := s.Option(s.Value)
		maps.Copy(out, o.Implies)
	}
	return out
}

// FlagName is the command-line flag the setting becomes.
func (s Setting) FlagName() string {
	name, _, _ := s.Flag(s.Opts[0].Value)
	return name
}

// WithImplied is rs with what its chosen options imply (Option.Implies) set
// over every other value: instant is every option at its least, and a flag
// given beside --mode instant does not raise one (the CLI warns that it is
// ignored, see warnInstantIgnores).
func (rs RunSettings) WithImplied() (RunSettings, error) {
	// The tier as ParseDepthMode reads it: --mode INSTANT ran the instant
	// tier while its option, looked up by the exact value, implied nothing.
	if d, err := ParseDepthMode(rs.Mode); err == nil && rs.Mode != "" {
		rs.Mode = d.Key
	}
	for _, s := range Settings(rs) {
		o, _ := s.Option(s.Value)
		for k, v := range o.Implies {
			if err := rs.set(k, v); err != nil {
				return rs, err
			}
		}
	}
	var err error
	rs.Report, err = rs.Report.Normalized()
	return rs, err
}

// set gives the setting key the value v, as its flag would.
func (rs *RunSettings) set(key, v string) (err error) {
	n, _ := strconv.Atoi(v)
	switch key {
	case SettingMode:
		rs.Mode = v
	case SettingTopics:
		rs.SubTopics = n
	case SettingSources:
		rs.Sources = n
	case SettingFollowUps:
		rs.NoFollowUps = v == "off"
	case SettingConflicts:
		rs.ResolveConflicts, err = agent.ParseResolveConflicts(v)
	case SettingAcademic:
		rs.Academic, err = agent.ParseAcademic(v)
	case SettingFormat:
		rs.Report.Format = v
	case SettingWords:
		rs.Report.Words = n
	case SettingTables:
		rs.Report.Tables = v
	case SettingImages:
		rs.Report.Images = v == "on"
	case SettingPages:
		rs.Report.Pages = n
	case SettingClarify:
		rs.NoClarify = v == "off"
	case SettingConcurrency:
		rs.Concurrency = n
	case SettingEffort:
		rs.Effort, err = agent.ParseRunEffort(v)
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	return err
}

// SettingFor is the setting named key among settings.
func SettingFor(settings []Setting, key string) (Setting, bool) {
	i := slices.IndexFunc(settings, func(s Setting) bool { return s.Key == key })
	if i < 0 {
		return Setting{}, false
	}
	return settings[i], true
}

// ReviewSettings are the settings a plan on review can still change, at its
// values: the brief's row and the page review's controls.
func ReviewSettings(p *Plan) []Setting {
	var out []Setting
	for _, s := range Settings(RunSettings{}) {
		if s.Review {
			s.Value = PlanValue(p, s.Key)
			out = append(out, s)
		}
	}
	return out
}

// PlanValue is a review setting's value in plan.
func PlanValue(p *Plan, key string) string {
	switch key {
	case SettingMode:
		return p.Depth.Key
	case SettingFollowUps:
		return onOff(!p.NoFollowUps)
	case SettingImages:
		return onOff(p.Report.Images)
	case SettingFormat:
		return cmp.Or(p.Report.Format, agent.ReportFormats[0])
	}
	return ""
}

// ApplyToPlan sets a review setting on a plan the brief or the page's review
// is showing, and re-derives what depends on it: a depth chosen there
// replaces a pinned --sources budget.
func ApplyToPlan(p *Plan, key, value string) (*Plan, error) {
	s, ok := SettingFor(Settings(RunSettings{}), key)
	if !ok || !s.Review {
		return nil, fmt.Errorf("%q cannot be changed once the plan is made", key)
	}
	if p.Instant && key != SettingMode {
		return nil, fmt.Errorf("instant runs every option at its least: pick another depth to change %s", s.Label)
	}
	if _, ok := s.Option(value); !ok {
		return nil, fmt.Errorf("%s: %q is not one of its choices", s.Label, value)
	}
	switch key {
	case SettingMode:
		d, err := ParseDepthMode(value)
		if err != nil {
			return nil, err
		}
		// Refused where both reviews ask, so the plan keeps its pages and
		// says why: an instant answer is unchecked, and a revisited page is
		// evidence to check.
		if d.IsInstant() && len(p.Revisit) > 0 {
			return nil, errors.New("a plan that revisits pages cannot be instant: an instant answer is not fact-checked")
		}
		if d.IsInstant() {
			return p.toInstant(), nil
		}
		if p.Instant {
			return p.fromInstant(d), nil
		}
		return p.WithDepth(d), nil
	case SettingFormat:
		r := p.Report
		r.Format = value
		r, err := r.Normalized()
		if err != nil {
			return nil, err
		}
		np := *p
		np.Report = r
		return &np, nil
	case SettingImages:
		np := *p
		np.Report.Images = value == "on"
		return &np, nil
	default: // SettingFollowUps
		np := *p
		np.NoFollowUps = value == "off"
		return &np, nil
	}
}

// clarifyValue is the clarify setting's value: auto asks only when the
// question leaves something open.
func clarifyValue(on bool) string {
	if on {
		return "auto"
	}
	return "off"
}
