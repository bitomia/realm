package common

import (
	"github.com/bitomia/realm/internal/proc"
)

func RetrieveProcess(pid int) (*proc.Process, error) {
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
