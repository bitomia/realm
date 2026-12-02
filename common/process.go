package common

import (
	"os"
	"runtime"
	"syscall"

	"github.com/bitomia/realm/internal/proc"
)

func RetrieveProcess(pid int) (*proc.Process, error) {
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

	return proc.New(int32(pid))
}

// ProcessTree returns proc and all its descendants
func ProcessTree(p *proc.Process) []*proc.Process {
	tree := []*proc.Process{p}
	children, _ := p.Children()
	for _, child := range children {
		tree = append(tree, ProcessTree(child)...)
	}
	return tree
}
