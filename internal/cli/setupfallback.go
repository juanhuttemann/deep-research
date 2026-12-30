package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/config"
)

// scriptedModelFallback is `setup model --fallback`: it saves the backups of
// the model runs use, and leaves that model and the stored keys as they are. A
// failed check saves nothing unless --no-check.
func scriptedModelFallback(cmd *cobra.Command) error {
	list, _ := cmd.Flags().GetString("fallback")
	d, err := config.DraftModelFallback(list)
	if err != nil {
		return fmt.Errorf("nothing saved: %w", err)
	}
	out := cmd.OutOrStdout()
	if len(d.Overrides) > 0 {
		writeOverrides(out, "", d.Overrides, 0)
		fmt.Fprintln(out)
	}
	noCheck, _ := cmd.Flags().GetBool("no-check")
	if !noCheck && len(d.Names) > 0 {
		if err := checkScriptedBackups(cmd, list); err != nil {
			return err
		}
	}
	if err := d.File.Write(); err != nil {
		return fmt.Errorf("nothing saved: %w", err)
	}
	fmt.Fprintf(out, "saved %s\n", d.File.Path)
	// Under an override a run, and doctor, use the variable's list instead:
	// only what was saved can be said then.
	inUse := len(d.Overrides) == 0
	switch {
	case len(d.Names) == 0 && inUse:
		fmt.Fprintln(out, "model_fallback is off in config.yaml: no backup provider is called")
	case len(d.Names) == 0:
		fmt.Fprintln(out, "model_fallback is off in config.yaml")
	default:
		fmt.Fprintf(out, "model_fallback in config.yaml: %s, then %s\n", d.Primary, strings.Join(d.Names, ", then "))
		if inUse && noCheck {
			fmt.Fprintln(out, "Check that each one answers: drsh doctor --only model")
		}
	}
	return nil
}

// checkScriptedBackups checks the backups list names. Under an override too it
// is this list, not the variable's: this is the one about to be saved.
func checkScriptedBackups(cmd *cobra.Command, list string) error {
	from, err := config.LoadBackups(config.NewPrimary{})
	if err != nil {
		return fmt.Errorf("nothing saved: %w", err)
	}
	if !checkBackups(cmdContext(cmd), cmd.OutOrStdout(), backupsDraft{entries: []string{list}, from: from}) {
		return errors.New("check failed, nothing saved (--no-check saves without it)")
	}
	return nil
}
