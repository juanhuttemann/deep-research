// Package period reads the times runs are bounded by: a date, an RFC 3339 time
// or an age. `drsh list`, `drsh kb list`, `drsh kb search` and the serve page's
// Recent runs and Knowledge Base share it, so one bound means the same in each. It imports only the
// standard library.
package period

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Forms are the forms Parse takes, for an error about one it does not.
const Forms = "YYYY-MM-DD, an RFC 3339 time such as 2026-01-31T15:04:05Z, or an age such as 24h or 7d"

// rfc3339Time is the form of an RFC 3339 time. time.Parse also takes some that
// are not one: an offset of +05:60 or +24:00, a one-digit hour, a comma before
// the fraction (https://go.dev/issue/54580).
var rfc3339Time = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

// Parse is the time s names, trimmed of spaces. An age counts back from now,
// and a date is a day in now's time zone: its first instant, or its last with
// endOfDay. The error does not say which forms are taken; Forms does.
func Parse(s string, now time.Time, endOfDay bool) (time.Time, error) {
	s = strings.TrimSpace(s)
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
