//go:build !unix

package archive

import "os"

// openFlags is a plain read: without unix FIFOs there is nothing for the
// open to block on, and the regular-file check does the rest.
const openFlags = os.O_RDONLY
