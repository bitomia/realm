//go:build windows

package common

import (
	"fmt"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procOpenJobObjectW = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenJobObjectW")

const jobObjectTerminate = 0x0008

type ProcessGroup struct {
	job windows.Handle
}

type ProcessGroupOptions struct {
	Name        string
	KillOnClose bool
}

func NewProcessGroup(_ *exec.Cmd, opts ProcessGroupOptions) (*ProcessGroup, error) {
	var name *uint16
	if opts.Name != "" {
		var err error
		if name, err = windows.UTF16PtrFromString(opts.Name); err != nil {
			return nil, err
		}
	}

	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		return nil, err
	}

	if opts.KillOnClose {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
			BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
				LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
			},
		}
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			_ = windows.CloseHandle(job)
			return nil, err
		}
	}

	return &ProcessGroup{job: job}, nil
}

func OpenProcessGroup(name string, _ int) (*ProcessGroup, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}

	r, _, callErr := procOpenJobObjectW.Call(jobObjectTerminate, 0, uintptr(unsafe.Pointer(n)))
	if r == 0 {
		return nil, fmt.Errorf("open job object %s: %w", name, callErr)
	}
	return &ProcessGroup{job: windows.Handle(r)}, nil
}

func (g *ProcessGroup) Attach(pid int) error {
	handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)

	return windows.AssignProcessToJobObject(g.job, handle)
}

func (g *ProcessGroup) Kill() error {
	return windows.TerminateJobObject(g.job, 1)
}

func (g *ProcessGroup) Close() error {
	return windows.CloseHandle(g.job)
}

func (g *ProcessGroup) AssignHandle(handle windows.Handle) error {
	return windows.AssignProcessToJobObject(g.job, handle)
}
