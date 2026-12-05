//go:build !unix && !windows

package tools

import (
	"os"
	"os/exec"
)

// procTree is lit alone where there is neither a process group nor a job
// to put it in: the kill ends lit and not a child it started.
type procTree struct{}

func prepareTree(*exec.Cmd) *procTree { return &procTree{} }

func (*procTree) started(*os.Process) error { return nil }

func (*procTree) kill(p *os.Process) error { return killProcess(p) }

func (*procTree) release() {}
