//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package update

import "os"

// lockFile never locks: with no lock to keep launches from checking at
// once, these platforms do not check. No release is built for them anyway.
func lockFile(*os.File) (unlock func(), ok bool) { return nil, false }
