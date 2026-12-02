//go:build darwin

package proc

import (
	"errors"

	"golang.org/x/sys/unix"
)

func (p *Process) kinfo() (*unix.KinfoProc, error) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", int(p.Pid))
	if err != nil {
		return nil, err
	}
	if k.Proc.P_pid != p.Pid {
		return nil, ErrNotRunning
	}
	return k, nil
}

func (p *Process) Name() (string, error) {
	k, err := p.kinfo()
	if err != nil {
		return "", err
	}
	return unix.ByteSliceToString(k.Proc.P_comm[:]), nil
}

func (p *Process) Status() (string, error) {
	k, err := p.kinfo()
	if err != nil {
		return "", err
	}
	switch k.Proc.P_stat {
	case 2:
		return Running, nil
	case 3:
		return Sleeping, nil
	case 4:
		return Stopped, nil
	case 5:
		return Zombie, nil
	}
	return "", nil
}

func (p *Process) NumThreads() (int32, error) {
	return 0, errors.ErrUnsupported
}

// CreateTime returns the process start time in milliseconds since the epoch
func (p *Process) CreateTime() (int64, error) {
	k, err := p.kinfo()
	if err != nil {
		return 0, err
	}
	return k.Proc.P_starttime.Sec*1000 + int64(k.Proc.P_starttime.Usec)/1000, nil
}

func list() ([]entry, error) {
	kprocs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	entries := make([]entry, 0, len(kprocs))
	for _, k := range kprocs {
		entries = append(entries, entry{pid: k.Proc.P_pid, ppid: k.Eproc.Ppid})
	}
	return entries, nil
}
