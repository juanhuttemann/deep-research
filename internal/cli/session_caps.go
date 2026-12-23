package cli

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// capCommand is a spending cap's /command: the flag it sets for every run
// the session starts after, resumed ones included.
type capCommand struct {
	flag, label, example string
	// parse reads a typed amount as the flag takes it.
	parse func(string) (string, error)
	// show is the cap in b, "" for none.
	show func(b agent.Budget) string
}

var capCommands = map[string]capCommand{
	"/max-tokens": {flag: "max-tokens", label: "max tokens", example: "40000", parse: parseTokenCap,
		show: func(b agent.Budget) string {
			if b.MaxTokens <= 0 {
				return ""
			}
			return strconv.FormatInt(b.MaxTokens, 10)
		}},
	"/max-cost-usd": {flag: "max-cost-usd", label: "max cost", example: "0.50", parse: parseCostCap,
		show: func(b agent.Budget) string {
			if b.MaxCostUSD <= 0 {
				return ""
			}
			return ui.FormatCap(b.MaxCostUSD)
		}},
}

func parseTokenCap(v string) (string, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return "", fmt.Errorf("%q: want a whole number of tokens", v)
	}
	return strconv.FormatInt(n, 10), nil
}

func parseCostCap(v string) (string, error) {
	c, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(v, "$")), 64)
	if err != nil || c < 0 || math.IsNaN(c) || math.IsInf(c, 0) {
		return "", fmt.Errorf("%q: want an amount in US dollars, such as 0.50", v)
	}
	return strconv.FormatFloat(c, 'f', -1, 64), nil
}

// spendingCap is /max-tokens and /max-cost-usd: arg caps the session's later
// runs as the flag does, "clear", "off" or 0 goes back to the configured cap,
// dropping the flag drsh was started with too, and alone it says the cap.
func (s *session) spendingCap(c capCommand, arg string) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		s.say(s.capNote(c))
		return
	}
	value := "0"
	if l := strings.ToLower(arg); l != "clear" && l != "off" {
		v, err := c.parse(arg)
		if err != nil {
			s.say("error: /" + c.flag + " " + err.Error())
			return
		}
		value = v
	}
	f := s.cmd.Flags().Lookup(c.flag)
	if err := f.Value.Set(value); err != nil {
		s.say("error: " + err.Error())
		return
	}
	f.Changed = value != "0"
	s.d.Config.Budget = s.configured
	s.d = withRunBudget(s.cmd, s.d)
	s.say(s.capNote(c))
}

// capNote says the cap the next run takes and how to change it.
func (s *session) capNote(c capCommand) string {
	set := fmt.Sprintf("/%s %s sets one", c.flag, c.example)
	now := c.show(s.d.Config.Budget)
	switch {
	case now == "":
		return c.label + ": no cap; " + set
	case s.cmd.Flags().Changed(c.flag):
		back := "removes it"
		if was := c.show(s.configured); was != "" {
			back = "goes back to the configured " + was
		}
		return fmt.Sprintf("%s: %s a run; /%s clear %s", c.label, now, c.flag, back)
	}
	return fmt.Sprintf("%s: %s a run, as configured; /%s %s sets another", c.label, now, c.flag, c.example)
}
