//go:build !windows

package process

import (
	"os/exec"
	"syscall"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/internal"
	"github.com/bitomia/realm/internal/proc"
)

func stopProcess(target *proc.Process, stopSignal *int) error {
	signal := syscall.SIGTERM
	if stopSignal != nil {
		signal = internal.IntToSyscallSignal(*stopSignal)
	}
	return target.SendSignal(signal)
}

func newProcessGroup(cmd *exec.Cmd, _ string) (*common.ProcessGroup, error) {
	return common.NewProcessGroup(cmd)
}
