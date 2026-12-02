//go:build windows

package proc

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

const stillActive = 259

func Exists(pid int32) (bool, error) {
	if pid <= 0 {
		return false, nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)

	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false, err
	}
	return code == stillActive, nil
}

func snapshot(fn func(e *windows.ProcessEntry32) bool) error {
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(h, &e); err == nil; err = windows.Process32Next(h, &e) {
		if !fn(&e) {
			return nil
		}
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil
	}
	return err
}

func (p *Process) entry() (*windows.ProcessEntry32, error) {
	var found *windows.ProcessEntry32
	err := snapshot(func(e *windows.ProcessEntry32) bool {
		if e.ProcessID == uint32(p.Pid) {
			c := *e
			found = &c
			return false
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, ErrNotRunning
	}
	return found, nil
}

func (p *Process) Name() (string, error) {
	e, err := p.entry()
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(e.ExeFile[:]), nil
}

func (p *Process) Status() (string, error) {
	return "", errors.ErrUnsupported
}

func (p *Process) NumThreads() (int32, error) {
	e, err := p.entry()
	if err != nil {
		return 0, err
	}
	return int32(e.Threads), nil
}

// CreateTime returns the process start time in milliseconds since the epoch
func (p *Process) CreateTime() (int64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(p.Pid))
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)

	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	return creation.Nanoseconds() / 1000000, nil
}

func list() ([]entry, error) {
	var entries []entry
	err := snapshot(func(e *windows.ProcessEntry32) bool {
		entries = append(entries, entry{pid: int32(e.ProcessID), ppid: int32(e.ParentProcessID)})
		return true
	})
	return entries, err
}
