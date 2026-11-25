package common

import (
	"os"
	"runtime"
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

func RetrieveProcess(pid int) (*process.Process, error) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil, err
	}

	if runtime.GOOS != "windows" {
		// Test if process exists because FindProcess always succeeds on linux
		if err := p.Signal(syscall.Signal(0)); err != nil {
			return nil, err
		}
	}

	return process.NewProcess(int32(pid))
}

// ProcessTree returns proc and all its descendants
func ProcessTree(proc *process.Process) []*process.Process {
	tree := []*process.Process{proc}
	children, _ := proc.Children()
	for _, child := range children {
		tree = append(tree, ProcessTree(child)...)
	}
	return tree
}
