//go:build !windows

package common

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
)

type ProcessGroup struct {
	cmd *exec.Cmd
	pid int
}

func NewProcessGroup(cmd *exec.Cmd) (*ProcessGroup, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &ProcessGroup{cmd: cmd}, nil
}

func OpenProcessGroup(_ string, pid int) (*ProcessGroup, error) {
	return &ProcessGroup{pid: pid}, nil
}

func (g *ProcessGroup) Attach(int) error {
	return nil
}

func (g *ProcessGroup) Kill() error {
	pid := g.pid
	if g.cmd != nil && g.cmd.Process != nil {
		pid = g.cmd.Process.Pid
	}
	if pid <= 0 {
		return fmt.Errorf("process group not started")
	}

	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func (g *ProcessGroup) Close() error {
	return nil
}
