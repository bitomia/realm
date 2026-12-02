// Package proc provides the minimal process inspection needed by realm.
package proc

import (
	"errors"
	"os"
)

var ErrNotRunning = errors.New("process does not exist")

// Process states as reported by Status
const (
	Running  = "R"
	Sleeping = "S"
	Stopped  = "T"
	Zombie   = "Z"
	Idle     = "I"
)

type Process struct {
	Pid int32
}

// New returns the process with the given pid, or ErrNotRunning if it doesn't exist
func New(pid int32) (*Process, error) {
	exists, err := Exists(pid)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotRunning
	}
	return &Process{Pid: pid}, nil
}

func Processes() ([]*Process, error) {
	entries, err := list()
	if err != nil {
		return nil, err
	}
	procs := make([]*Process, 0, len(entries))
	for _, e := range entries {
		procs = append(procs, &Process{Pid: e.pid})
	}
	return procs, nil
}

func (p *Process) Children() ([]*Process, error) {
	entries, err := list()
	if err != nil {
		return nil, err
	}
	var children []*Process
	for _, e := range entries {
		if e.ppid == p.Pid && e.pid != p.Pid {
			children = append(children, &Process{Pid: e.pid})
		}
	}
	return children, nil
}

func (p *Process) Kill() error {
	osProc, err := os.FindProcess(int(p.Pid))
	if err != nil {
		return err
	}
	return osProc.Kill()
}

type entry struct {
	pid  int32
	ppid int32
}
