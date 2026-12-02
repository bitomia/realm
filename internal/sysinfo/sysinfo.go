// Package sysinfo provides the minimal host metrics needed by realm.
package sysinfo

// CPUTimes holds the aggregated time, in seconds, spent by all CPUs in each mode
type CPUTimes struct {
	User    float64
	Nice    float64
	System  float64
	Idle    float64
	Iowait  float64
	Irq     float64
	Softirq float64
	Steal   float64
}

// Memory holds physical memory sizes in bytes
type Memory struct {
	Total     uint64
	Available uint64
	Used      uint64
	Free      uint64
}

// Swap holds swap sizes in bytes
type Swap struct {
	Total uint64
	Used  uint64
	Free  uint64
}

type CPUInfo struct {
	ModelName string
	VendorID  string
	Mhz       float64
}

type HostInfo struct {
	Hostname        string
	OS              string
	Platform        string
	PlatformVersion string
	// BootTime in seconds since the epoch
	BootTime uint64
}
