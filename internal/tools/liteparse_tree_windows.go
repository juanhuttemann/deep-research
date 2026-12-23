//go:build windows

package tools

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procTree is a job object lit runs in. npm installs lit on Windows as
// lit.cmd, which cmd.exe runs and which starts node as its child; Windows
// ends no process's children with it, so killing cmd.exe left node
// parsing. Every process lit starts joins the job, and ending the job ends
// them all, without a helper program that might be missing or refused.
// lit starts suspended and resumes only once it is in the job, so no child
// is started outside it. Closing the job (release) ends what is left, as
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE asks.
//
// A job that cannot be made, set up or joined (drsh itself running in a
// job that forbids nesting, say) is an error before lit ever runs: resumed
// outside the job, its parser would outlive the timeout. runTree then
// kills the suspended lit, which counts as one that did not start
// (litStartError).
type procTree struct {
	mu  sync.Mutex
	job windows.Handle
	err error
}

var ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// assignToJob is AssignProcessToJobObject; a test replaces it to make the
// assignment fail, which Windows does only under jobs it cannot set up.
var assignToJob = windows.AssignProcessToJobObject

func prepareTree(cmd *exec.Cmd) *procTree {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	t := &procTree{}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.err = fmt.Errorf("liteparse: create job: %w", err)
		return t
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		t.err = fmt.Errorf("liteparse: set up job: %w", err)
		return t
	}
	t.job = job
	return t
}

// started puts the suspended lit in the job and resumes it, or returns why
// it cannot, leaving lit suspended for runTree to kill.
func (t *procTree) started(p *os.Process) error {
	t.mu.Lock()
	job, err := t.job, t.err
	t.mu.Unlock()
	if err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(p.Pid))
	if err != nil {
		return fmt.Errorf("liteparse: open lit: %w", err)
	}
	defer windows.CloseHandle(h)
	if err := assignToJob(job, h); err != nil {
		return fmt.Errorf("liteparse: put lit in a job: %w", err)
	}
	if status, _, _ := ntResumeProcess.Call(uintptr(h)); status != 0 {
		return fmt.Errorf("liteparse: resume lit: status %#x", status)
	}
	return nil
}

func (t *procTree) kill(p *os.Process) error {
	t.mu.Lock()
	job := t.job
	t.mu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	}
	return killProcess(p)
}

func (t *procTree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}
