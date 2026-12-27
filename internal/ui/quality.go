package ui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// Quality is what a finished run's .json says of how far its answer can be
// trusted, as the past runs and the prior-run hint show it: the run's
// confidence and how many of its conclusions and recommendations the
// fact-check blocked. Confidence is "" and Blocked nil for what the file does
// not say: a checkpoint, an instant run (no analysis), a run cut off before
// its analysis was read.
type Quality struct {
	Confidence string
	Blocked    *int
}

// BlockedCount is how many of a's recommendations and conclusions the
// fact-check did not approve, revisions included: the run page's "Not
// established" count.
func BlockedCount(a *agent.Analysis) int {
	if a == nil {
		return 0
	}
	n := 0
	for _, list := range [][]agent.Recommendation{a.Recommendations, a.Conclusions} {
		for _, r := range list {
			if r.Blocked != "" {
				n++
			}
		}
	}
	return n
}

// BlockedIn is BlockedCount of a saved analysis, nil for one that is not an
// object of the analysis's shape (null, a legacy answer string, mistyped).
func BlockedIn(raw json.RawMessage) *int {
	var a *agent.Analysis
	if json.Unmarshal(raw, &a) != nil || a == nil {
		return nil
	}
	n := BlockedCount(a)
	return &n
}

// QualityIn reads the Quality of the run whose .json r reads. Both keys come
// ahead of the fact-check, the sources and the pages, which are not read. A
// value it cannot read is left out: the quality is advice, never a reason to
// drop a run another reader accepted.
func QualityIn(r io.Reader) Quality {
	var q Quality
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return q
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return q
		}
		key, _ := tok.(string)
		if key == "fact_check" || key == "citations" || isTrailingRunKey(key) {
			return q
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return q
		}
		switch key {
		case "confidence":
			q.Confidence = ConfidenceIn(raw)
		case "analysis":
			q.Blocked = BlockedIn(raw)
		}
	}
	return q
}

// ConfidenceIn is a saved "confidence" value as a list shows it, "" for
// one that is not a short string: it is the model's own word.
func ConfidenceIn(raw json.RawMessage) string {
	c, _ := decodeJSONString(raw)
	return confidenceWord(c)
}

// confidenceWord is a saved confidence as a list shows it: one line, and
// short, as it is the model's own word.
func confidenceWord(c string) string {
	c = strings.Join(strings.Fields(c), " ")
	if len([]rune(c)) > 20 {
		return ""
	}
	return c
}

// qualityOf is QualityIn of the file at path, read no further than a head.
func qualityOf(path string) Quality {
	f, err := os.Open(path)
	if err != nil {
		return Quality{}
	}
	defer func() { _ = f.Close() }()
	return QualityIn(bufio.NewReader(io.LimitReader(f, maxHeadBytes)))
}

// QualityNote is q as the past runs list it after a run's time: "high
// confidence · 2 blocked", the count only when the fact-check blocked any.
func QualityNote(q Quality) string {
	var parts []string
	if q.Confidence != "" {
		parts = append(parts, q.Confidence+" confidence")
	}
	if q.Blocked != nil && *q.Blocked > 0 {
		parts = append(parts, fmt.Sprintf("%d blocked", *q.Blocked))
	}
	return strings.Join(parts, " · ")
}

// SessionNote is a past run's row note in /resume: when it was last run or
// asked about, its number among its question's runs, its quality, and
// "stopped" for a checkpoint.
func SessionNote(s Session) string {
	parts := []string{s.Modified.Format("Jan 2 15:04")}
	if s.Number > 0 {
		parts = append(parts, fmt.Sprintf("run %d", s.Number))
	}
	if n := QualityNote(s.Quality); n != "" {
		parts = append(parts, n)
	}
	if s.Interrupted {
		parts = append(parts, "stopped")
	}
	return strings.Join(parts, " · ")
}

// PriorRun is an earlier run the plan's review names: of the same question,
// or, when there is none, the closest related one.
type PriorRun struct {
	// Related is set for a run of another question.
	Related bool
	Title   string
	At      time.Time
	// Stopped is a run interrupted before its report.
	Stopped bool
	Model   string
	Quality Quality
	// Runs is how many runs of the question there are, for an exact one.
	Runs int
	// Open says how to open it, "" when it cannot be opened from here.
	Open string
}

// PriorRunNote is the plan's review hint for p: "Researched before, yesterday ·
// medium confidence · 2 blocked — Esc, then /resume to open it". It does
// not stop the run: the plan is reviewed as before.
func PriorRunNote(p PriorRun, now time.Time) string {
	head := "Researched before, " + Ago(p.At, now)
	if p.Runs > 1 {
		head = fmt.Sprintf("Researched %d times before, last %s", p.Runs, Ago(p.At, now))
	}
	if p.Related {
		head = fmt.Sprintf("A related question was researched %s: %s", Ago(p.At, now), OneLine(p.Title))
	}
	parts := []string{head}
	if p.Stopped {
		parts = append(parts, "stopped")
	} else {
		if model := OneLine(p.Model); model != "" {
			parts = append(parts, model)
		}
		if n := QualityNote(p.Quality); n != "" {
			parts = append(parts, n)
		}
	}
	note := strings.Join(parts, " · ")
	if p.Open != "" {
		note += " — " + p.Open
	}
	return note
}

// Ago is how long before now t was, in the page's past-runs words (ago in
// web/static/js/history.js): "just now", "5m ago", "3h ago", "yesterday", then the date.
// A run with no time is "earlier".
func Ago(t, now time.Time) string {
	if t.IsZero() {
		return "earlier"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d < 48*time.Hour:
		return "yesterday"
	}
	if t.Year() != now.Year() {
		return t.Format("Jan 2 2006")
	}
	return t.Format("Jan 2")
}
