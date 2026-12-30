package main

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"

	"vps-control/internal/host"
	"vps-control/internal/temperature"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
)

// sensors reads how busy the Windows machine is. It is used by one goroutine only.
type sensors struct {
	idle, total uint64 // CPU time at the last reading
	board       temperature.Board
	cpuInfo     temperature.CPU
}

func newSensors() *sensors {
	return &sensors{board: temperature.Public, cpuInfo: temperature.ThisCPU()}
}

func (s *sensors) Read() (host.Machine, error) {
	m := host.Machine{Disks: disks()}
	s.setTemperature(&m)
	var err1, err2 error
	m.CPU, err1 = s.cpu()
	m.MemTotal, m.MemUsed, err2 = memory()
	return m, errors.Join(err1, err2)
}

// cpu is the percentage since the previous call.
func (s *sensors) cpu() (float64, error) {
	var idle, kernel, user windows.Filetime
	if ok, _, err := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok == 0 {
		return 0, fmt.Errorf("Could not read the CPU: %w", err)
	}
	ticks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	nowIdle, nowTotal := ticks(idle), ticks(kernel)+ticks(user) // kernel time includes idle time
	percent := host.CPUPercent(nowIdle-s.idle, nowTotal-s.total)
	s.idle, s.total = nowIdle, nowTotal
	return percent, nil
}

func memory() (total, used uint64, err error) {
	var m struct { // MEMORYSTATUSEX
		length, load               uint32
		totalPhys, availPhys       uint64
		totalPage, availPage       uint64
		totalVirtual, availVirtual uint64
		availExtended              uint64
	}
	m.length = uint32(unsafe.Sizeof(m))
	if ok, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); ok == 0 {
		return 0, 0, fmt.Errorf("Could not read the memory: %w", err)
	}
	return m.totalPhys, m.totalPhys - m.availPhys, nil
}

func disks() []host.Disk {
	list := []host.Disk{}
	present, _ := windows.GetLogicalDrives()
	for i := range 26 {
		if present&(1<<i) == 0 {
			continue
		}
		name := string(rune('A'+i)) + ":"
		root, _ := windows.UTF16PtrFromString(name + `\`)
		if windows.GetDriveType(root) != windows.DRIVE_FIXED {
			continue
		}
		var total, free uint64
		if windows.GetDiskFreeSpaceEx(root, nil, &total, &free) == nil { // fails for a locked BitLocker drive
			list = append(list, host.Disk{Name: name, Total: total, Used: total - free})
		}
	}
	return list
}

// setTemperature takes what the service vps-temperature has read, if somebody has turned that on. This program has few rights on
// purpose, and cannot ask the CPU itself. What Windows tells everybody is a sensor somewhere on the mainboard.
func (s *sensors) setTemperature(m *host.Machine) {
	r, isThere := s.board.Latest()
	switch {
	case isThere && r.Problem == "":
		m.SetTemperature(&r.Celsius, "")
	case isThere:
		m.SetTemperature(nil, host.NotRead)
	case !s.cpuInfo.IsSupported():
		m.SetTemperature(nil, host.NotSupported)
	default:
		m.SetTemperature(nil, host.NotOn)
	}
}
