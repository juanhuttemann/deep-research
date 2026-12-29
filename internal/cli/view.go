package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// viewCmd is drsh view: a finished run's report, read from its saved files
// alone. Like audit it loads no configuration, so it works offline and
// without a key.
func viewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "view <run.json | run-folder | --latest>",
		Short: "print a finished run's report, with its saved edit when one is in effect",
		Long: "Prints a finished run's report from its saved files, as /resume shows it: the saved edit when\n" +
			"one is in effect, with the run's confidence, what its fact-check found and notes on its PDF and\n" +
			"images. It is formatted on a terminal and plain Markdown through a pipe. Nothing is searched or\n" +
			"asked of a model. The questions asked about the run are printed by drsh ask --history.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := runArgument(cmd, args)
			if err != nil {
				return err
			}
			noColor, _ := cmd.Flags().GetBool("no-color")
			return viewRun(cmd, path, noColor)
		},
	}
	addRunFlags(cmd)
	cmd.Flags().Bool("no-color", false, "print plain Markdown, without colour or formatting")
	return cmd
}

// viewRun prints the report of the run at path.
func viewRun(cmd *cobra.Command, path string, noColor bool) error {
	m, err := ui.LoadMeta(path)
	if err != nil {
		return err
	}
	rev, _ := revisionToPrint(path, m, cmd.ErrOrStderr())
	if rev == nil && strings.TrimSpace(m.Report) == "" {
		if ui.CanReshape(m) == nil {
			return fmt.Errorf("this run has no report; drsh reshape %s writes one from its saved findings", path)
		}
		return errors.New("this run has no report")
	}
	out := cmd.OutOrStdout()
	// Returned, as a report cut short by a full disk is not one printed.
	if _, err := fmt.Fprintln(out, ui.FormatMarkdown(out, strings.TrimSpace(savedReport(path, m, rev)), noColor)); err != nil {
		return fmt.Errorf("the report could not be written: %w", err)
	}
	return nil
}

// revisionToPrint is activeRevision for a report about to be printed. Edits
// that cannot be read are said to errOut, as the original printed in their
// place may not be the report the reader last saved.
func revisionToPrint(path string, m *ui.Meta, errOut io.Writer) (*ui.Revision, error) {
	rev, err := activeRevision(path, m)
	if err != nil {
		fmt.Fprintf(errOut, "warning: the saved edits could not be read, so this is the original report: %v\n", err)
	}
	return rev, err
}

// activeRevision is the saved edit in effect of the run m, at path, nil when
// its report is the original.
func activeRevision(path string, m *ui.Meta) (*ui.Revision, error) {
	e, err := ui.LoadEdits(path, m)
	if err != nil {
		return nil, err
	}
	return e.Active(), nil
}

// savedReport is the Markdown a terminal shows for the run m, at path: the
// report in effect, rev's or with none the run's own, under its title and
// confidence and over what the fact-check, the PDF and the images came to.
// /resume and drsh view both print it.
func savedReport(path string, m *ui.Meta, rev *ui.Revision) string {
	body, edited := m.Report, rev != nil
	if edited {
		body = rev.Report
	}
	shownImages := ui.ActiveReportImages(body, ui.LoadReportImages(nil, path, m.Images))
	report := ui.WithReportImages(body, shownImages)
	if edited {
		covers := "; the fact-check covers the original"
		if ui.FactCheckCounts(m.Analysis) == "" {
			covers = "" // an instant run had none
		}
		report = fmt.Sprintf("_Revision %d, edited in conversation on %s%s._\n\n%s",
			rev.N, rev.Time.Format("2006-01-02"), covers, report)
	}
	if line := ui.FactCheckLine(m.Analysis, edited); line != "" {
		report = strings.TrimSpace(report) + "\n\n" + line
	}
	// The run's own PDF: a revision's is laid out again, and counted by no one.
	if note := ui.MetaPagesNote(m); note != "" && !edited {
		report = strings.TrimSpace(report) + "\n\n**PDF:** " + note + "\n\n"
	}
	if note := ui.ImageStatusNote(shownImages); note != "" {
		report = strings.TrimSpace(report) + "\n\n**Images:** " + note + "\n\n"
	}
	return ui.WithReading(ui.TitleMarkdown(m.Title, m.Question)+ui.ConfidenceMarkdown(m.Confidence, edited)+report, m.Clarifications)
}
