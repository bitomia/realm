//go:build !windows

package proc

import (
	"errors"
	"syscall"
)

func Exists(pid int32) (bool, error) {
	if pid <= 0 {
		return false, nil
	}
	err := syscall.Kill(int(pid), 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	return false, err
}

func (p *Process) SendSignal(sig syscall.Signal) error {
	return syscall.Kill(int(p.Pid), sig)
}
