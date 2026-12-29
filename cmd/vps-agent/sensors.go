//go:build windows

package main

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"

	"vps-control/internal/host"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")

	pdh                       = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQuery          = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounter  = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData   = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedValues = pdh.NewProc("PdhGetFormattedCounterArrayW")
)

// sensors reads how busy the Windows machine is. It is used by one goroutine only.
type sensors struct {
	idle, total uint64 // CPU time at the last reading
	query       uintptr
	thermal     uintptr // 0 when the machine reports no temperature
}

func newSensors() *sensors {
	s := &sensors{}
	path, _ := windows.UTF16PtrFromString(`\Thermal Zone Information(*)\High Precision Temperature`)
	if code, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&s.query))); code == 0 {
		if code, _, _ := procPdhAddEnglishCounter.Call(s.query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&s.thermal))); code != 0 {
			s.thermal = 0
		}
	}
	return s
}

func (s *sensors) Read() (host.Machine, error) {
	m := host.Machine{Temperature: s.temperature(), Disks: disks()}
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

// temperature is the hottest sensor that the mainboard reports to Windows, or nil. Windows itself cannot read
// the sensors inside the CPU: that takes a driver in the kernel, which this program does not install.
func (s *sensors) temperature() *float64 {
	if s.thermal == 0 {
		return nil
	}
	if code, _, _ := procPdhCollectQueryData.Call(s.query); code != 0 {
		return nil
	}
	const formatDouble = 0x200
	type item struct { // PDH_FMT_COUNTERVALUE_ITEM_W
		name   *uint16
		status uint32
		value  float64
	}
	var size, count uint32
	get := func(into unsafe.Pointer) uintptr {
		code, _, _ := procPdhGetFormattedValues.Call(s.thermal, formatDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(into))
		return code
	}
	get(nil) // only tells the size, which includes the names behind the items
	if size == 0 {
		return nil
	}
	items := make([]item, size/uint32(unsafe.Sizeof(item{}))+1)
	if get(unsafe.Pointer(&items[0])) != 0 || int(count) > len(items) {
		return nil
	}
	tenthsOfKelvin := make([]float64, 0, count)
	for _, i := range items[:count] {
		if i.status <= 1 { // valid data, or new data
			tenthsOfKelvin = append(tenthsOfKelvin, i.value)
		}
	}
	return host.Hottest(tenthsOfKelvin)
}
