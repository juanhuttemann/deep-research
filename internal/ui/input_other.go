//go:build !unix && !windows

package ui

import (
	"errors"
	"os"
)

// newTTYInput is unavailable on platforms that are neither Unix nor Windows.
func newTTYInput(f *os.File) (Input, error) {
	return nil, errors.New("raw terminal input is not supported on this platform")
}
