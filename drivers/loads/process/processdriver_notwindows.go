//go:build !windows

package process

import (
	"errors"
	"os/exec"
	"syscall"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/internal"
	"github.com/bitomia/realm/internal/proc"
)

// Interactive mode is only supported on Windows
const interactiveSupported = false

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

func startInteractive(*exec.Cmd, *common.ProcessGroup) (*startedProcess, error) {
	return nil, errors.New("interactive is only supported on windows")
}
