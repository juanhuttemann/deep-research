//go:build windows

package web

import (
	"errors"

	"golang.org/x/sys/windows"
)

// addrInUse checks WSAEADDRINUSE directly because Go's syscall.EADDRINUSE on
// Windows does not match the Winsock error code returned by net.Listen.
func addrInUse(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE)
}
