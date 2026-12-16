package cli

import (
	"fmt"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// plainHint is said once above the first plain research prompt: with no
// start screen around it, nothing else says how to leave.
const plainHint = "type a question; an empty line quits"

// readPlain is read on a dumb terminal: a plain research ▸ or ask ▸
// prompt and the line typed after it, which the terminal echoes and edits
// itself. What the start screen would show beside its box, the notes, is
// printed above the research prompt as plain lines.
func (s *session) readPlain() (string, bool) {
	errOut := s.cmd.ErrOrStderr()
	prompt := ui.AskPrompt(true)
	if s.run == "" {
		if !s.home {
			return "", false
		}
		if note := s.startNote(s.note); note != "" {
			fmt.Fprintln(errOut, note)
		}
		s.note = ""
		if !s.hinted {
			fmt.Fprintln(errOut, plainHint)
			s.hinted = true
		}
		prompt = ui.ResearchPrompt()
	}
	fmt.Fprint(errOut, prompt)
	if !s.in.Scan() {
		// Input ended on the prompt's line: what follows starts below it.
		fmt.Fprintln(errOut)
		return "", false
	}
	line := strings.TrimSpace(s.in.Text())
	// At the research prompt an empty line quits, as Esc leaves the start
	// screen; at the ask prompt it goes back, which the loop handles.
	return line, line != "" || s.run != ""
}

// refusePicker says, for a command that opens a picker, that a dumb
// terminal has none and what does the same from the command line; it
// reports whether line was one. The forms that take what they need typed
// after the name (/mode deep, /reshape brief) are not refused.
func (s *session) refusePicker(line string) bool {
	msg, ok := pickerEquivalent(line)
	if !ok && s.isSetting(line) {
		msg, ok = s.bareSetting(line)
	}
	if ok {
		s.say(msg)
	}
	return ok
}

// pickerEquivalent is the note for the session's commands that always
// open a picker, or a bare /reshape.
func pickerEquivalent(line string) (string, bool) {
	const off = " is not available on a dumb terminal: "
	name, _, _ := strings.Cut(line, " ")
	switch {
	case line == "/resume":
		return "/resume" + off + "drsh --resume <checkpoint> continues an interrupted run, drsh ask <run.json> takes questions about a finished one", true
	case line == "/model":
		return "/model" + off + "drsh model picks the model", true
	case name == "/kb":
		return "/kb" + off + "drsh kb search finds a saved page, and drsh -p <question> --revisit <id> reads it again", true
	case line == "/reshape":
		return "the /reshape picker" + off + reshapeUsage, true
	}
	return "", false
}

// bareSetting is the note for a setting's /command typed with no value,
// which opens its picker; ok is false when a value was typed.
func (s *session) bareSetting(line string) (string, bool) {
	name, value, _ := strings.Cut(strings.TrimPrefix(line, "/"), " ")
	if strings.TrimSpace(value) != "" {
		return "", false
	}
	set, _ := ui.SettingFor(ui.Settings(runSettings(s.cmd, s.d)), name)
	values := "a value"
	if len(set.Opts) > 0 {
		labels := make([]string, len(set.Opts))
		for i, o := range set.Opts {
			labels[i] = o.Label
		}
		values = strings.Join(labels, " | ")
	}
	return fmt.Sprintf("the /%s picker is not available on a dumb terminal: type /%s %s, or start drsh with --%s",
		name, name, values, set.FlagName()), true
}
