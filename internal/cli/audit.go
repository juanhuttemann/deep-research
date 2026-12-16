package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// auditCmd is drsh audit: a finished run's audit, read from its .json alone.
// It loads no configuration and calls no model, so it works offline and
// without a key.
func auditCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit <run.json>",
		Short: "show a finished run's fact-check: each claim's verdict and quotes, what was blocked and why",
		Long: "Prints the audit of a finished run from its saved .json, as the serve page's Audit shows it:\n" +
			"the statements that passed the fact-check and those blocked, with the reason; every claim with\n" +
			"its verdict, the checker's reason and each quote, marked found or not in the text the run saved;\n" +
			"where each source's text came from; and the searches the analysis would run next, which were\n" +
			"not run. Nothing is searched or asked of a model.",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := loadServed(web.ServedRoot(cmd.Context()), args[0])
			if err != nil {
				return err
			}
			noColor, _ := cmd.Flags().GetBool("no-color")
			printAudit(cmd.OutOrStdout(), m, edited(args[0], m), noColor)
			return nil
		},
	}
	cmd.Flags().Bool("no-color", false, "disable ANSI colour")
	return cmd
}

// printAudit writes m's audit to out: coloured and wrapped on a terminal,
// plain and a line per item through a pipe or with escapes turned off.
func printAudit(out io.Writer, m *ui.Meta, edited, noColor bool) {
	// termWidth is 0 off a terminal: a pipe gets unwrapped lines.
	fmt.Fprint(out, ui.AuditText(m, ui.AuditOptions{Width: termWidth(out), Color: ui.CanAnimate(out, noColor), Edited: edited}))
}

// edited reports whether the run at path has a saved edit in effect: its
// report is not the one the fact-check read.
func edited(path string, m *ui.Meta) bool {
	e, err := ui.LoadEdits(path, m)
	return err == nil && e.Active() != nil
}

// audit is /audit: the open report's audit.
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
	printAudit(out, m, edited(s.run, m), s.noColor())
}
