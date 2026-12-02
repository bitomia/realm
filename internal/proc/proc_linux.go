//go:build linux

package proc

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bitomia/realm/internal/sysinfo"
)

// clockTicks is USER_HZ, which the kernel fixes at 100 for userspace
const clockTicks = 100

// stat returns the fields of /proc/<pid>/stat following the command name,
// so stat()[0] is the state (field 3 in proc(5))
func (p *Process) stat() ([]string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p.Pid))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotRunning
		}
		return nil, err
	}
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return nil, fmt.Errorf("malformed /proc/%d/stat", p.Pid)
	}
	fields := strings.Fields(string(data[i+1:]))
	if len(fields) < 20 {
		return nil, fmt.Errorf("malformed /proc/%d/stat", p.Pid)
	}
	return fields, nil
}

func (p *Process) Name() (string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", p.Pid))
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotRunning
		}
		return "", err
	}
	name := strings.TrimSuffix(string(data), "\n")

	// comm is truncated to 15 characters, use the command line to recover the full name
	if len(name) >= 15 {
		if cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p.Pid)); err == nil {
			arg0, _, _ := bytes.Cut(cmdline, []byte{0})
			if full := filepath.Base(string(arg0)); strings.HasPrefix(full, name) {
				name = full
			}
		}
	}
	return name, nil
}

func (p *Process) Status() (string, error) {
	fields, err := p.stat()
	if err != nil {
		return "", err
	}
	return fields[0], nil
}

func (p *Process) NumThreads() (int32, error) {
	fields, err := p.stat()
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(fields[17], 10, 32)
	return int32(n), err
}

// CreateTime returns the process start time in milliseconds since the epoch
func (p *Process) CreateTime() (int64, error) {
	fields, err := p.stat()
	if err != nil {
		return 0, err
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, err
	}
	bootTime, err := sysinfo.BootTime()
	if err != nil {
		return 0, err
	}
	return int64((float64(ticks)/clockTicks + float64(bootTime)) * 1000), nil
}

func list() ([]entry, error) {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var entries []entry
	for _, d := range dirs {
		pid, err := strconv.ParseInt(d.Name(), 10, 32)
		if err != nil {
			continue
		}
		fields, err := (&Process{Pid: int32(pid)}).stat()
		if err != nil {
			continue
		}
		ppid, _ := strconv.ParseInt(fields[1], 10, 32)
		entries = append(entries, entry{pid: int32(pid), ppid: int32(ppid)})
	}
	return entries, nil
}
