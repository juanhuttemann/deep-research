package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// auditCmd is drsh audit: a finished run's audit, read from its .json alone.
// It loads no configuration and calls no model, so it works offline and
// without a key.
func auditCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit <run.json | run-folder | --latest>",
		Short: "show a finished run's fact-check: each claim's verdict and quotes, what was blocked and why",
		Long: "Prints the audit of a finished run from its saved .json, as the serve page's Audit shows it:\n" +
			"the statements that passed the fact-check and those blocked, with the reason; every claim with\n" +
			"its verdict, the checker's reason and each quote, marked found or not in the text the run saved;\n" +
			"where each source's text came from; and the searches the analysis would run next, which were\n" +
			"not run. Nothing is searched or asked of a model.\n\n" +
			"--claims and --sources list only some of the claims or sources; the other sections and the\n" +
			"counts at the top stay those of the whole run.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			claims, err := choiceFlag(cmd, "claims", ui.AuditClaims)
			if err != nil {
				return err
			}
			sources, err := choiceFlag(cmd, "sources", ui.AuditSources)
			if err != nil {
				return err
			}
			path, err := runArgument(cmd, args)
			if err != nil {
				return err
			}
			m, err := loadServed(web.ServedRoot(cmd.Context()), path)
			if err != nil {
				return err
			}
			noColor, _ := cmd.Flags().GetBool("no-color")
			printAudit(cmd.OutOrStdout(), m, ui.AuditOptions{Edited: edited(path, m, cmd.ErrOrStderr()), Claims: claims, Sources: sources}, noColor)
			return nil
		},
	}
	addRunFlags(cmd)
	cmd.Flags().String("claims", ui.AuditClaims[0], "claims to list: "+strings.Join(ui.AuditClaims, " | "))
	cmd.Flags().String("sources", ui.AuditSources[0], "sources to list: "+strings.Join(ui.AuditSources, " | ")+" (not read in full)")
	cmd.Flags().Bool("no-color", false, "disable ANSI colour")
	return cmd
}

// printAudit writes m's audit to out: coloured and wrapped on a terminal,
// plain and a line per item through a pipe or with escapes turned off.
func printAudit(out io.Writer, m *ui.Meta, o ui.AuditOptions, noColor bool) {
	// termWidth is 0 off a terminal: a pipe gets unwrapped lines.
	o.Width, o.Color = termWidth(out), ui.CanAnimate(out, noColor)
	fmt.Fprint(out, ui.AuditText(m, o))
}

// edited reports whether the run at path has a saved edit in effect: its
// report is not the one the fact-check read. Edits that cannot be read are
// said to errOut, as whether there is one is then not known.
func edited(path string, m *ui.Meta, errOut io.Writer) bool {
	rev, err := activeRevision(path, m)
	if err != nil {
		fmt.Fprintf(errOut, "warning: the saved edits could not be read; this audit covers the original report: %v\n", err)
	}
	return rev != nil
}

// audit is /audit: the open report's audit, always whole.
func (s *session) audit() {
	if s.run == "" {
		s.say("/audit shows an open report's fact-check: open one with /resume first")
		return
	}
	m, err := ui.LoadMeta(s.run)
	if err != nil {
		s.say("error: " + err.Error())
		return
	}
	out := s.cmd.OutOrStdout()
	fmt.Fprintln(out)
	printAudit(out, m, ui.AuditOptions{Edited: edited(s.run, m, s.cmd.ErrOrStderr())}, s.noColor())
}
