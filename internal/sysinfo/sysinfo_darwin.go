//go:build darwin

package sysinfo

import (
	"encoding/binary"
	"errors"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// Times is not implemented on darwin
func Times() (CPUTimes, error) {
	return CPUTimes{}, nil
}

func BootTime() (uint64, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return 0, err
	}
	return uint64(tv.Sec), nil
}

// VirtualMemory only reports the total memory on darwin
func VirtualMemory() (Memory, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return Memory{}, err
	}
	return Memory{Total: total}, nil
}

// SwapMemory is not implemented on darwin
func SwapMemory() (Swap, error) {
	return Swap{}, nil
}

// LoadAvg returns the 1-minute load average
func LoadAvg() (float64, error) {
	// struct loadavg { fixpt_t ldavg[3]; long fscale; }
	data, err := unix.SysctlRaw("vm.loadavg")
	if err != nil {
		return 0, err
	}
	if len(data) < 24 {
		return 0, errors.New("malformed vm.loadavg")
	}
	fscale := binary.LittleEndian.Uint64(data[16:24])
	if fscale == 0 {
		return 0, errors.New("malformed vm.loadavg")
	}
	return float64(binary.LittleEndian.Uint32(data[0:4])) / float64(fscale), nil
}

func CPU() (CPUInfo, error) {
	var info CPUInfo
	info.ModelName, _ = unix.Sysctl("machdep.cpu.brand_string")
	info.VendorID, _ = unix.Sysctl("machdep.cpu.vendor")
	if hz, err := unix.SysctlUint64("hw.cpufrequency"); err == nil {
		info.Mhz = float64(hz) / 1e6
	}
	return info, nil
}

func Host() (HostInfo, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return HostInfo{}, err
	}
	bootTime, err := BootTime()
	if err != nil {
		return HostInfo{}, err
	}
	version, _ := unix.Sysctl("kern.osproductversion")
	return HostInfo{Hostname: hostname, OS: runtime.GOOS, Platform: "darwin", PlatformVersion: version, BootTime: bootTime}, nil
}
