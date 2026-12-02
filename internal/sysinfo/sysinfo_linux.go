//go:build linux

package sysinfo

import (
	"bufio"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// clockTicks is USER_HZ, which the kernel fixes at 100 for userspace
const clockTicks = 100

func Times() (CPUTimes, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return CPUTimes{}, err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return CPUTimes{}, errors.New("malformed /proc/stat")
	}

	var v [8]float64
	for i := range v {
		n, err := strconv.ParseFloat(fields[i+1], 64)
		if err != nil {
			return CPUTimes{}, err
		}
		v[i] = n / clockTicks
	}
	return CPUTimes{User: v[0], Nice: v[1], System: v[2], Idle: v[3], Iowait: v[4], Irq: v[5], Softirq: v[6], Steal: v[7]}, nil
}

var BootTime = sync.OnceValues(func() (uint64, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			return strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		}
	}
	return 0, errors.New("btime not found in /proc/stat")
})

func meminfo() (map[string]uint64, error) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return nil, err
	}
	defer file.Close()

	values := make(map[string]uint64)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		if len(fields) > 1 && fields[1] == "kB" {
			n *= 1024
		}
		values[key] = n
	}
	return values, scanner.Err()
}

func VirtualMemory() (Memory, error) {
	m, err := meminfo()
	if err != nil {
		return Memory{}, err
	}
	cached := m["Cached"] + m["SReclaimable"]
	mem := Memory{Total: m["MemTotal"], Free: m["MemFree"]}
	if available, ok := m["MemAvailable"]; ok {
		mem.Available = available
	} else {
		mem.Available = mem.Free + m["Buffers"] + cached
	}
	if used := m["MemFree"] + m["Buffers"] + cached; used < mem.Total {
		mem.Used = mem.Total - used
	}
	return mem, nil
}

func SwapMemory() (Swap, error) {
	m, err := meminfo()
	if err != nil {
		return Swap{}, err
	}
	swap := Swap{Total: m["SwapTotal"], Free: m["SwapFree"]}
	if swap.Free < swap.Total {
		swap.Used = swap.Total - swap.Free
	}
	return swap, nil
}

// LoadAvg returns the 1-minute load average
func LoadAvg() (float64, error) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("malformed /proc/loadavg")
	}
	return strconv.ParseFloat(fields[0], 64)
}

// CPU returns information about the first CPU
func CPU() (CPUInfo, error) {
	file, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return CPUInfo{}, err
	}
	defer file.Close()

	var info CPUInfo
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "model name", "Model Name", "cpu", "uarch":
			info.ModelName = value
		case "vendor_id", "vendorId":
			info.VendorID = value
		case "cpu MHz", "clock":
			if mhz, err := strconv.ParseFloat(strings.TrimSuffix(value, "MHz"), 64); err == nil {
				info.Mhz = mhz
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return CPUInfo{}, err
	}

	if data, err := os.ReadFile("/sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq"); err == nil {
		if khz, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64); err == nil {
			info.Mhz = khz / 1000
		}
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
	info := HostInfo{Hostname: hostname, OS: runtime.GOOS, BootTime: bootTime}

	if data, err := os.ReadFile("/etc/os-release"); err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			value = strings.Trim(value, `"'`)
			switch key {
			case "ID":
				info.Platform = value
			case "VERSION_ID":
				info.PlatformVersion = value
			}
		}
	}
	return info, nil
}
