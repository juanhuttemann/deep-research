package period

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cairo, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		t.Skipf("no time zone data: %v", err)
	}
	// Cairo's clocks went from 00:00 to 01:00 on 26 April 2024, so that day has
	// 23 hours and no midnight.
	now := time.Date(2024, 4, 27, 15, 0, 0, 0, cairo)
	cases := []struct {
		in       string
		endOfDay bool
		want     string // UTC
	}{
		{"2024-04-25", false, "2024-04-24T22:00:00Z"},
		{"2024-04-25", true, "2024-04-25T21:59:59.999999999Z"},
		{"2024-04-26", false, "2024-04-25T22:00:00Z"},
		{"2024-04-26", true, "2024-04-26T20:59:59.999999999Z"},
		{"2024-04-26T10:00:00+05:00", true, "2024-04-26T05:00:00Z"},
		{"2024-04-26T10:00:00.25-23:59", false, "2024-04-27T09:59:00.25Z"},
		{" 90m ", false, "2024-04-27T10:30:00Z"},
		// Days keep the clock time; hours are elapsed time.
		{"2d", false, "2024-04-25T13:00:00Z"},
		{"48h", false, "2024-04-25T12:00:00Z"},
	}
	for _, c := range cases {
		got, err := Parse(c.in, now, c.endOfDay)
		if err != nil || got.UTC().Format(time.RFC3339Nano) != c.want {
			t.Errorf("Parse(%q, end %v) = %v, %v, want %s", c.in, c.endOfDay, got.UTC(), err, c.want)
		}
	}
}

func TestParseRefusesOtherForms(t *testing.T) {
	for _, bad := range []string{"", "yesterday", "2026-02-30", "2026-03-10T12:00:00", "2026-03-10T12:00:00+24:00", "7", "-7d", "-24h", "1.5d"} {
		if got, err := Parse(bad, time.Now(), false); err == nil {
			t.Errorf("Parse(%q) = %v, want an error", bad, got)
		}
	}
}
