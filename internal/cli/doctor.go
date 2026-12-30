package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
)

// doctorReport is the document `drsh doctor --json` prints. Config belongs to
// the full doctor, Budget to it and to --only model when the settings change
// it, Preview to --pdf.
type doctorReport struct {
	Config *doctorConfig `json:"config,omitempty"`
	Checks []doctorCheck `json:"checks"`
	// Preview is the start of the text --pdf read.
	Preview  []string `json:"preview,omitempty"`
	Problems int      `json:"problems"`
	Warnings int      `json:"warnings"`
	// Ready is no problem among the checks made, which with --only or --pdf
	// says nothing of the others.
	Ready  bool   `json:"ready"`
	Budget string `json:"budget,omitempty"`
	// Error is why the configuration did not load, which leaves the checks
	// unmade.
	Error string `json:"error,omitempty"`
}

type doctorConfig struct {
	Source   string          `json:"source"`
	Warnings []configWarning `json:"warnings"`
}

type configWarning struct {
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

type doctorCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Warn   bool   `json:"warn"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

// newDoctorReport counts the checks' failures and warnings. A failed check is
// not a warning too, and a fix is only for one that failed or warned, as in
// the lines printChecks prints.
func newDoctorReport(checks []agent.Check) doctorReport {
	r := doctorReport{Checks: make([]doctorCheck, 0, len(checks))}
	for _, c := range checks {
		dc := doctorCheck{Name: c.Name, OK: c.OK, Warn: c.OK && c.Warn, Detail: c.Detail}
		if !dc.OK || dc.Warn {
			dc.Fix = c.Fix
		}
		if !dc.OK {
			r.Problems++
		}
		if dc.Warn {
			r.Warnings++
		}
		r.Checks = append(r.Checks, dc)
	}
	r.Ready = r.Problems == 0
	return r
}

// unloadedReport is the document for a configuration that does not load:
// that is its one problem, with or without a check that says so.
func unloadedReport(err error, checks ...agent.Check) doctorReport {
	r := newDoctorReport(checks)
	r.Problems, r.Ready, r.Error = 1, false, err.Error()
	return r
}

func printDoctorJSON(w io.Writer, r doctorReport) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// doctorJSON reports whether doctor was asked for its JSON document.
func doctorJSON(cmd *cobra.Command) bool {
	asJSON, _ := cmd.Flags().GetBool("json")
	return asJSON
}

// doctorProgress is doctor's spinner, or nothing with --json.
func doctorProgress(cmd *cobra.Command) (progress func(string), stop func()) {
	if doctorJSON(cmd) {
		return func(string) {}, func() {}
	}
	return doctorSpinner(cmd.ErrOrStderr())
}

// finishChecks prints the checks of a doctor that runs one alone, as lines or
// as the document, with budget when it is not empty, and fails when any is
// broken.
func finishChecks(cmd *cobra.Command, checks []agent.Check, budget string) error {
	r := newDoctorReport(checks)
	r.Budget = budget
	if doctorJSON(cmd) {
		if err := printDoctorJSON(cmd.OutOrStdout(), r); err != nil {
			return err
		}
	} else {
		printChecks(cmd.OutOrStdout(), checks)
		if budget != "" {
			printBudget(cmd.OutOrStdout(), budget)
		}
	}
	return problemsError(r.Problems)
}

func problemsError(problems int) error {
	if problems > 0 {
		return fmt.Errorf("doctor found %d problem(s)", problems)
	}
	return nil
}

// strayWarnings names the settings files no run reads, each with where its
// settings go.
func strayWarnings() []configWarning {
	warnings := []configWarning{}
	dirs := config.Dirs()
	if len(dirs) == 0 {
		return warnings
	}
	for _, f := range config.StrayFiles() {
		warnings = append(warnings, configWarning{
			Detail: fmt.Sprintf("%s is not read: settings come only from %s", f, dirs[0]),
			Fix:    "move its deep-research settings to " + filepath.Join(dirs[0], filepath.Base(f)),
		})
	}
	return warnings
}
