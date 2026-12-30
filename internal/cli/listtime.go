package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/period"
)

// timeRangeFlags reads --since and --until, zero for one not given. Ages count
// back from now, and dates are days in now's time zone.
func timeRangeFlags(cmd *cobra.Command, now time.Time) (since, until time.Time, err error) {
	if since, err = timeFlag(cmd, "since", now, false); err != nil {
		return time.Time{}, time.Time{}, err
	}
	if until, err = timeFlag(cmd, "until", now, true); err != nil {
		return time.Time{}, time.Time{}, err
	}
	if cmd.Flags().Changed("since") && cmd.Flags().Changed("until") && since.After(until) {
		from, _ := cmd.Flags().GetString("since")
		to, _ := cmd.Flags().GetString("until")
		return time.Time{}, time.Time{}, fmt.Errorf("--since %s is after --until %s", from, to)
	}
	return since, until, nil
}

// timeFlag is the time a flag names. An empty value given is an error, as in
// choiceFlag: a script's unset variable would list every run.
func timeFlag(cmd *cobra.Command, name string, now time.Time, endOfDay bool) (time.Time, error) {
	if !cmd.Flags().Changed(name) {
		return time.Time{}, nil
	}
	given, _ := cmd.Flags().GetString(name)
	at, err := period.Parse(given, now, endOfDay)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --%s %q (want %s)", name, given, period.Forms)
	}
	return at, nil
}
