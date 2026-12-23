//go:build linux || windows

package ui

import (
	"bytes"
	"os"
	"sync"
)

// screenOf collects what a pseudo-terminal's or pseudo-console's program draws.
type screenOf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func readScreen(master *os.File) *screenOf {
	s := &screenOf{}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			s.mu.Lock()
			s.buf.Write(buf[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *screenOf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
