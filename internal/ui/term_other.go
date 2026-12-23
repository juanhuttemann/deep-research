//go:build !unix && !windows

package ui

import "os"

// rawTermSize is unavailable on platforms that are neither Unix nor Windows.
//
// Reporting (0, 0) means IsTTYFile is false everywhere here, so a terminal is
// treated as a pipe: the renderer runs in log mode (one line per event, no
// live frame) and the interactive keys are inert. That is a genuine
// downgrade, not a fallback to an 80x24 frame.
func rawTermSize(f *os.File) (rows, cols int) { return 0, 0 }

// RestoreConsole does nothing here: no console mode was changed.
func RestoreConsole() {}
