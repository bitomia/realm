//go:build windows

package sysinfo

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetTickCount64       = kernel32.NewProc("GetTickCount64")
)

type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

func filetimeSeconds(ft windows.Filetime) float64 {
	return float64(uint64(ft.HighDateTime)<<32|uint64(ft.LowDateTime)) / 1e7
}

func Times() (CPUTimes, error) {
	var idle, kernel, user windows.Filetime
	ret, _, err := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if ret == 0 {
		return CPUTimes{}, err
	}
	// Kernel time includes idle time
	return CPUTimes{
		User:   filetimeSeconds(user),
		System: filetimeSeconds(kernel) - filetimeSeconds(idle),
		Idle:   filetimeSeconds(idle),
	}, nil
}

func BootTime() (uint64, error) {
	ms, _, _ := procGetTickCount64.Call()
	return uint64(time.Now().Add(-time.Duration(ms) * time.Millisecond).Unix()), nil
}

func memoryStatus() (memoryStatusEx, error) {
	var status memoryStatusEx
	status.length = uint32(unsafe.Sizeof(status))
	ret, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status)))
	if ret == 0 {
		return memoryStatusEx{}, err
	}
	return status, nil
}

func VirtualMemory() (Memory, error) {
	status, err := memoryStatus()
	if err != nil {
		return Memory{}, err
	}
	return Memory{
		Total:     status.totalPhys,
		Available: status.availPhys,
		Free:      status.availPhys,
		Used:      status.totalPhys - status.availPhys,
	}, nil
}

// SwapMemory derives the page file size from the commit limit, which includes physical memory
func SwapMemory() (Swap, error) {
	status, err := memoryStatus()
	if err != nil {
		return Swap{}, err
	}
	var swap Swap
	if status.totalPageFile > status.totalPhys {
		swap.Total = status.totalPageFile - status.totalPhys
	}
	usedCommit := status.totalPageFile - status.availPageFile
	usedPhys := status.totalPhys - status.availPhys
	if usedCommit > usedPhys {
		swap.Used = min(usedCommit-usedPhys, swap.Total)
	}
	swap.Free = swap.Total - swap.Used
	return swap, nil
}

// LoadAvg is not available on windows
func LoadAvg() (float64, error) {
	return 0, errors.ErrUnsupported
}

func CPU() (CPUInfo, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return CPUInfo{}, err
	}
	defer key.Close()

	var info CPUInfo
	info.ModelName, _, _ = key.GetStringValue("ProcessorNameString")
	info.VendorID, _, _ = key.GetStringValue("VendorIdentifier")
	if mhz, _, err := key.GetIntegerValue("~MHz"); err == nil {
		info.Mhz = float64(mhz)
	}
	return info, nil
}

func Host() (HostInfo, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return HostInfo{}, err
	}
	bootTime, _ := BootTime()
	info := HostInfo{Hostname: hostname, OS: runtime.GOOS, BootTime: bootTime}

	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE); err == nil {
		if name, _, err := key.GetStringValue("ProductName"); err == nil {
			info.Platform = "Microsoft " + name
		}
		key.Close()
	}
	v := windows.RtlGetVersion()
	info.PlatformVersion = fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
	return info, nil
}
