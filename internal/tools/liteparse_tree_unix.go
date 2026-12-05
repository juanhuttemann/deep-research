//go:build unix

package tools

import (
	"os"
	"os/exec"
	"syscall"
)

// procTree is lit's process group: lit starts as the leader of a group of
// its own, and a kill goes to the whole group, so a wrapper's parser child
// ends with it.
type procTree struct{}

func prepareTree(cmd *exec.Cmd) *procTree {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &procTree{}
}

func (*procTree) started(*os.Process) error { return nil }

func (*procTree) kill(p *os.Process) error {
	// A negative pid is the group the leader p made.
	_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	return killProcess(p)
}

func (*procTree) release() {}
