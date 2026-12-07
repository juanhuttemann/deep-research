// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
//
// Forked and hardened from github.com/dslipak/pdf (derived from rsc.io/pdf).

package pdf

import "io"

// alphaReader strips whitespace and stops at the ASCII85 "~>" EOD marker
// before handing bytes to encoding/ascii85.NewDecoder.
type alphaReader struct {
	reader io.Reader
	tilde  bool
	done   bool
}

func newAlphaReader(reader io.Reader) *alphaReader {
	return &alphaReader{reader: reader}
}

func (a *alphaReader) Read(p []byte) (int, error) {
	if a.done {
		return 0, io.EOF
	}
	n, err := a.reader.Read(p)
	out := 0
	for i := 0; i < n; i++ {
		c := p[i]
		if a.tilde {
			if c == '>' {
				a.done = true
				return out, io.EOF
			}
			a.tilde = false
		}
		if c == '~' {
			a.tilde = true
			continue
		}
		if (c >= '!' && c <= 'u') || c == 'z' {
			p[out] = c
			out++
		}
	}
	return out, err
}
