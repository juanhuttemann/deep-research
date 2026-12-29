package cli

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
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
	at, err := parseTimeBound(strings.TrimSpace(given), now, endOfDay)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --%s %q (want YYYY-MM-DD, an RFC 3339 time such as 2026-01-31T15:04:05Z, or an age such as 24h or 7d)", name, given)
	}
	return at, nil
}

// rfc3339Time is the form of an RFC 3339 time. time.Parse also takes some that
// are not one: an offset of +05:60 or +24:00, a one-digit hour, a comma before
// the fraction (https://go.dev/issue/54580).
var rfc3339Time = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

func parseTimeBound(s string, now time.Time, endOfDay bool) (time.Time, error) {
	if day, err := time.Parse(time.DateOnly, s); err == nil {
		if endOfDay {
			return startOfDay(day.AddDate(0, 0, 1), now.Location()).Add(-time.Nanosecond), nil
		}
		return startOfDay(day, now.Location()), nil
	}
	if at, err := time.Parse(time.RFC3339, s); err == nil && rfc3339Time.MatchString(s) {
		return at, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		// 16 bits is over a century of days, and keeps the date in range.
		n, err := strconv.ParseUint(days, 10, 16)
		if err != nil {
			return time.Time{}, err
		}
		return now.AddDate(0, 0, -int(n)), nil
	}
	age, err := time.ParseDuration(s)
	if err != nil {
		return time.Time{}, err
	}
	if age < 0 {
		return time.Time{}, errors.New("negative age")
	}
	return now.Add(-age), nil
}

// startOfDay is the first instant of day's date in loc. Where the clocks go
// forward at midnight there is no 00:00, and time.Date answers with 23:00 of
// the day before; the day then starts when the zone changes.
func startOfDay(day time.Time, loc *time.Location) time.Time {
	at := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	if at.Day() != day.Day() {
		_, at = at.ZoneBounds()
	}
	return at
}
