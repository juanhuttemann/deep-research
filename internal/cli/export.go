package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// exportCmd is drsh export: a finished run's Markdown and PDF made again from
// what it saved. The configuration is read for pdf_font alone, without the
// stored keys, whose commands a locked vault would stop.
func exportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export <run.json | run-folder>",
		Short: "make a finished run's Markdown and PDF again from its saved files, offline",
		Long: "Makes a finished run's .md and .pdf again, over the ones it has, and those of its saved edit\n" +
			"when one is in effect: after changing pdf_font, or with a newer drsh. With --md or --pdf only\n" +
			"the files named are written, with the report in effect. The text is the saved report's, and the\n" +
			".json is not changed. Nothing is searched or asked of a model.",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			o := ui.ExportOptions{Warn: func(msg string) { fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", msg) }}
			for flag, file := range map[string]*string{"md": &o.MD, "pdf": &o.PDF} {
				*file, _ = cmd.Flags().GetString(flag)
				// An unset shell variable would otherwise write over the
				// run's own files.
				if *file == "" && cmd.Flags().Changed(flag) {
					return errors.New("--" + flag + " needs a file name")
				}
			}
			path, err := runFile(args[0])
			if err != nil {
				return err
			}
			cfg, err := config.LoadSettings()
			if err != nil {
				return err
			}
			ui.SetPDFFonts(cfg.PDFFonts)
			written, err := ui.ExportRun(path, o)
			for _, path := range written {
				fmt.Fprintln(cmd.OutOrStdout(), path)
			}
			return err
		},
	}
	cmd.Flags().String("md", "", "write the Markdown to this file, its charts and images beside it, instead of over the run's own files")
	cmd.Flags().String("pdf", "", "write the PDF to this file, instead of over the run's own files")
	return cmd
}
