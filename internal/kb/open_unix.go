//go:build unix

package kb

import (
	"os"
	"syscall"
)

// openFlags opens a sidecar without blocking: a FIFO put where a file was
// checked would otherwise hold the open until a writer came.
const openFlags = os.O_RDONLY | syscall.O_NONBLOCK
