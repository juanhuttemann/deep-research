//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package live

import "os"

// canLock is whether this platform can tell a live run from an ended one.
// Without a lock it cannot, so no run is spooled: an ended one would look
// live for good. No release is built for these platforms anyway.
const canLock = false

func lockFile(*os.File) (unlock func(), ok bool) { return nil, false }
