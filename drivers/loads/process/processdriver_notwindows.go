//go:build !windows

package process

import (
	"os/exec"
	"syscall"

	process "github.com/shirou/gopsutil/v4/process"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/internal"
)

func stopProcess(proc *process.Process, stopSignal *int) error {
	signal := syscall.SIGTERM
	if stopSignal != nil {
		signal = internal.IntToSyscallSignal(*stopSignal)
	}
	return proc.SendSignal(signal)
}

func newProcessGroup(cmd *exec.Cmd, _ string) (*common.ProcessGroup, error) {
	return common.NewProcessGroup(cmd)
}
