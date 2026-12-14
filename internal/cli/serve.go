package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// wantsColor is whether output to w may use colour: on a terminal, unless
// --no-color (noColor), NO_COLOR or a dumb terminal says not to. The output
// of serve, update and ask is often redirected to a file or a script, where
// escapes are noise.
func wantsColor(w io.Writer, noColor bool) bool {
	return isTerminal(w) && !ui.EscapesOff(noColor)
}

// serveBanner says where the page is and what its runs will use. It was
// one bare "serving on" line, which said nothing of which model or search
// a launch from the page would get, or how to stop the server.
func serveBanner(w io.Writer, url, reports string, s agent.Setup, notice string, color bool) {
	paint := func(code, text string) string {
		if !color {
			return text
		}
		return code + text + "\x1b[0m"
	}
	link := url
	if color {
		// OSC 8: a terminal that knows it opens the page on click.
		link = "\x1b]8;;" + url + "\x1b\\" + url + "\x1b]8;;\x1b\\"
	}
	if abs, err := filepath.Abs(reports); err == nil {
		reports = abs
	}
	model := s.Model
	switch {
	case s.Harness != "":
		model = s.Line
	case s.Provider != "":
		model += paint("\x1b[2m", " · "+s.Provider)
	}
	search := s.Search
	if s.Pages != "" {
		search += paint("\x1b[2m", " · pages: "+s.Pages)
	}
	row := func(label, value string) {
		_, _ = fmt.Fprintf(w, "    %s %s\n", paint("\x1b[2m", fmt.Sprintf("%-8s", label)), value)
	}
	_, _ = fmt.Fprintf(w, "\n  %s\n\n", paint("\x1b[1;36m", "deep-research")+paint("\x1b[2m", " · serve"))
	_, _ = fmt.Fprintf(w, "  %s %s\n\n", paint("\x1b[32m", "➜"), paint("\x1b[1m", link))
	row("model", model)
	row("search", search)
	row("reports", reports)
	if notice != "" {
		// A row like the others, not a question: serve starts all the same.
		row("update", paint("\x1b[33m", notice))
	}
	_, _ = fmt.Fprintf(w, "\n  %s\n\n", paint("\x1b[2m", "ctrl+c to stop"))
}
