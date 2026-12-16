package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// isDomains reports whether line is /domains, bare or with what follows.
func isDomains(line string) bool {
	return line == "/domains" || strings.HasPrefix(line, "/domains ")
}

// domains is /domains: the sites every run the session starts after is
// confined to, as --domains confines one, and the serve page's "Only these
// sites" box its run. A list is checked as a run would check it, so a
// mistyped host is said now and not after the next question is typed; one
// that does not parse leaves the list as it was. "clear" or "off" goes back
// to the whole web, and the bare command says what is set.
func (s *session) domains(arg string) {
	f := s.cmd.Flags().Lookup("domains")
	list := f.Value.(sliceFlag)
	switch arg = strings.TrimSpace(arg); strings.ToLower(arg) {
	case "":
		s.showDomains()
		return
	case "clear", "off":
		_ = list.Replace(nil)
		f.Changed = false
		s.say("searching the whole web")
		return
	}
	hosts, err := agent.ParseDomains([]string{arg})
	if err != nil {
		s.say("error: " + err.Error())
		return
	}
	if len(hosts) == 0 {
		current, _ := s.sites()
		s.say(domainsNote(current))
		return
	}
	_ = list.Replace(hosts)
	f.Changed = true
	s.say("only these sites: " + strings.Join(hosts, ", "))
}

// sites are the hosts the next run is confined to, as it will read the
// domains flag: --domains is taken as typed, a URL or a host twice
// included, and the run reduces it to hosts. A list the run would refuse
// is returned as typed, with the reason it will be refused.
func (s *session) sites() ([]string, error) {
	given, _ := s.cmd.Flags().GetStringSlice("domains")
	hosts, err := agent.ParseDomains(given)
	if err != nil {
		return given, err
	}
	return hosts, nil
}

// showDomains is the bare /domains: what the next run searches and how to
// change it, as a note on the start screen. A list too tall for the note to
// fit under the screen (twenty long hosts on a small terminal) opens as a
// list that scrolls instead, as /resume's does: the frame drops the rows
// past its foot, and with them hosts and the line that says how to clear
// them. A plain prompt, on a dumb terminal, has no screen to fit and
// opens no list: it says the hosts as lines.
func (s *session) showDomains() {
	hosts, err := s.sites()
	if err != nil {
		s.say(s.sitesNote())
		return
	}
	note := domainsNote(hosts)
	if s.plain || len(hosts) == 0 || s.run != "" || !s.home || ui.StartNoteFits(s.cmd.OutOrStdout(), s.d.Config.Describe(),
		ui.Settings(runSettings(s.cmd, s.d)), hosts, s.startNote(joinNotes(s.note, note))) {
		s.say(note)
		return
	}
	rows := make([]ui.Choice, len(hosts))
	for i, h := range hosts {
		rows[i] = ui.Choice{Title: h}
	}
	_ = s.pick(ui.PickOptions{
		Title: "SITES",
		Right: fmt.Sprintf("%d sites", len(hosts)),
		Lead:  "Runs search only these sites. /domains clear searches the whole web; /domains a.com, b.org sets another list.",
		Label: "filter",
		Rows:  rows,
		Hints: "[↑↓] move   [esc] back",
	})
}

// startNote is the note under the start screen's box: note, then what the
// session says on every screen (staged revisits, a refused site list, an
// update).
func (s *session) startNote(note string) string {
	return joinNotes(s.revisitNote(), joinNotes(s.startNotes(note), s.update.note()))
}

// rowSites are the sites the start screen's settings row names: none while
// the list would be refused, as it confines no run then, and the note under
// the box (sitesNote) says why.
func (s *session) rowSites() []string {
	hosts, err := s.sites()
	if err != nil {
		return nil
	}
	return hosts
}

// startNotes adds sitesNote to note unless note says it already, as a bare
// /domains just did.
func (s *session) startNotes(note string) string {
	if sn := s.sitesNote(); sn != "" && !strings.Contains(note, sn) {
		return joinNotes(note, sn)
	}
	return note
}

// sitesNote is said on the start screen while the list --domains gave
// would be refused, so the reader changes it before typing a question and
// not after: every run is refused until then.
func (s *session) sitesNote() string {
	if _, err := s.sites(); err != nil {
		return "error: " + err.Error() + "; /domains sets another list, /domains clear the whole web"
	}
	return ""
}

// domainsNote says what the next run searches and how to change it.
func domainsNote(hosts []string) string {
	if len(hosts) == 0 {
		return "searching the whole web; /domains a.com, b.org limits research to those sites"
	}
	return "only these sites: " + strings.Join(hosts, ", ") + "; /domains clear searches the whole web"
}

// keepFlag puts the flag name back as it is now when the func returned is
// called. A list is copied whole (see sliceFlag).
func (s *session) keepFlag(name string) func() {
	f := s.cmd.Flags().Lookup(name)
	changed := f.Changed
	if list, ok := f.Value.(sliceFlag); ok {
		v := slices.Clone(list.GetSlice())
		return func() { _ = list.Replace(v); f.Changed = changed }
	}
	v := f.Value.String()
	return func() { _ = f.Value.Set(v); f.Changed = changed }
}
