package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// verifyCmd is drsh verify: a finished run's quotes and cited sources checked
// again. Like audit it calls no model, and only --live reaches the network.
// That is also the only time a setting is read, respect_robots: a run kept
// anywhere can be checked without a working configuration.
func verifyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify <run.json | run-folder | --latest>",
		Short: "check a finished run's quotes and cited sources again, offline or against the live pages",
		Long: "Looks for each quote of a finished run's fact-check in the page text the run saved, and checks\n" +
			"that the run holds the text of each source its report cites. --live then reads those pages\n" +
			"again with the built-in reader and says which quotes still stand, moved, are gone, or could not\n" +
			"be checked. No model is asked, and the run's .json is never changed.\n\n" +
			"Quotations in the report's own prose are not checked.",
		SilenceUsage: true,
		RunE:         runVerify,
	}
	addRunFlags(cmd)
	cmd.Flags().Bool("live", false, "read the quoted and cited pages again, from the web")
	cmd.Flags().Bool("strict", false, "exit non-zero on a mismatch or an unreachable page, or when nothing could be verified")
	cmd.Flags().Bool("json", false, "print the receipt as JSON")
	cmd.Flags().Bool("save", false, "save the receipt beside the run as <run>"+ui.ReceiptSuffix+", over an earlier one")
	cmd.Flags().Bool("no-color", false, "disable ANSI colour")
	return cmd
}

func runVerify(cmd *cobra.Command, args []string) error {
	path, err := runArgument(cmd, args)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	m, err := ui.DecodeMeta(data, path)
	if err != nil {
		return err
	}
	live, _ := cmd.Flags().GetBool("live")
	respect := false
	if live {
		cfg, err := config.LoadSettings()
		if err != nil {
			return fmt.Errorf("--live reads respect_robots from the configuration: %w", err)
		}
		respect = cfg.RespectRobots
	}
	r, err := ui.VerifyRun(cmd.Context(), path, data, m, ui.VerifyOptions{
		Live: live, RespectRobots: respect, Version: cmp.Or(cmd.Root().Version, "dev"), Now: time.Now(),
		Reading: func(pages int) { fmt.Fprintf(cmd.ErrOrStderr(), "pages to read: %d\n", pages) },
	})
	if err != nil {
		return err
	}
	if err := printReceipt(cmd, path, m, r); err != nil {
		return err
	}
	var failed error
	if strict, _ := cmd.Flags().GetBool("strict"); strict {
		failed = r.Failed()
	}
	return errors.Join(saveReceipt(cmd, path, r), failed)
}

// printReceipt writes r to stdout, as JSON or for a reader.
func printReceipt(cmd *cobra.Command, path string, m *ui.Meta, r *ui.Receipt) error {
	out := cmd.OutOrStdout()
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		data, err := r.JSON()
		if err == nil {
			_, err = out.Write(data)
		}
		return err
	}
	noColor, _ := cmd.Flags().GetBool("no-color")
	_, err := fmt.Fprint(out, ui.VerifyText(m, r, ui.AuditOptions{
		Width: termWidth(out), Color: ui.CanAnimate(out, noColor), Edited: edited(path, m, cmd.ErrOrStderr())}))
	return err
}

// saveReceipt saves r with --save, its path said on stderr: stdout may be
// the receipt itself.
func saveReceipt(cmd *cobra.Command, path string, r *ui.Receipt) error {
	if save, _ := cmd.Flags().GetBool("save"); !save {
		return nil
	}
	file, err := ui.SaveReceipt(path, r)
	if err != nil {
		return fmt.Errorf("saving the receipt: %w", err)
	}
	fmt.Fprintln(cmd.ErrOrStderr(), "receipt saved to "+file)
	return nil
}
