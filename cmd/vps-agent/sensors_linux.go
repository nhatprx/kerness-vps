package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"vps-control/internal/host"
)

// sensors reads how busy the computer is. It is used by one goroutine only.
type sensors struct {
	root        string // "/", except in tests
	statfs      func(string, *unix.Statfs_t) error
	idle, total uint64 // CPU time at the last reading
}

func newSensors() *sensors { return &sensors{root: "/", statfs: unix.Statfs} }

func (s *sensors) Read() (host.Machine, error) {
	m := host.Machine{Disks: s.disks()}
	m.SetTemperature(s.temperature(), host.NotReported)
	var err1, err2 error
	m.CPU, err1 = s.cpu()
	m.MemTotal, m.MemUsed, err2 = s.memory()
	return m, errors.Join(err1, err2)
}

func (s *sensors) read(path string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(s.root, path))
	return string(raw), err
}

// cpu is the percentage since the previous call.
func (s *sensors) cpu() (float64, error) {
	text, err := s.read("proc/stat")
	if err != nil {
		return 0, fmt.Errorf("Could not read the CPU: %w", err)
	}
	line, _, _ := strings.Cut(text, "\n") // all of them together
	fields := strings.Fields(line)
	if len(fields) < 6 || fields[0] != "cpu" {
		return 0, errors.New("Could not read the CPU: /proc/stat has another form")
	}
	var idle, total uint64
	for i, field := range fields[1:min(len(fields), 9)] { // what comes after is time of virtual machines, which is in the first ones too
		n, _ := strconv.ParseUint(field, 10, 64)
		total += n
		if i == 3 || i == 4 { // also while it waits for a disk
			idle += n
		}
	}
	percent := host.CPUPercent(idle-s.idle, total-s.total)
	s.idle, s.total = idle, total
	return percent, nil
}

func (s *sensors) memory() (total, used uint64, err error) {
	text, err := s.read("proc/meminfo")
	values := map[string]uint64{}
	for line := range strings.Lines(text) {
		if name, value, ok := strings.Cut(line, ":"); ok {
			n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), " kB"), 10, 64)
			values[name] = n << 10
		}
	}
	total, free := values["MemTotal"], values["MemAvailable"]
	if err != nil || total == 0 || free > total {
		return 0, 0, errors.Join(errors.New("Could not read the memory"), err)
	}
	return total, total - free, nil
}

// onCPUs are the drivers of Linux for sensors in a CPU: Intel, two for AMD, and boards with an ARM processor.
var onCPUs = []string{"coretemp", "k10temp", "zenpower", "cpu_thermal"}

// temperature is the one of the CPU, or nil. With several CPUs it is the hottest.
func (s *sensors) temperature() *float64 {
	var celsius []float64
	chips, _ := filepath.Glob(filepath.Join(s.root, "sys/class/hwmon/hwmon*"))
	for _, chip := range chips {
		if slices.Contains(onCPUs, word(filepath.Join(chip, "name"))) {
			celsius = append(celsius, wholeCPU(chip)...)
		}
	}
	if warmest := host.Hottest(celsius); warmest != nil {
		return warmest
	}
	zones, _ := filepath.Glob(filepath.Join(s.root, "sys/class/thermal/thermal_zone*"))
	for _, zone := range zones {
		if kind := word(filepath.Join(zone, "type")); kind == "x86_pkg_temp" || strings.ReplaceAll(kind, "-", "_") == "cpu_thermal" {
			celsius = append(celsius, degrees(filepath.Join(zone, "temp"))...)
		}
	}
	return host.Hottest(celsius)
}

// wholeCPU prefers the sensor for the whole CPU to those of its cores. Tctl can be a number that only the fan is for, and then
// there is also Tdie, which is the real one.
func wholeCPU(chip string) []float64 {
	inputs, _ := filepath.Glob(filepath.Join(chip, "temp*_input"))
	for _, best := range []string{"Package id", "Tdie", "Tctl", ""} {
		var celsius []float64
		for _, input := range inputs {
			if strings.HasPrefix(word(strings.TrimSuffix(input, "_input")+"_label"), best) {
				celsius = append(celsius, degrees(input)...)
			}
		}
		if host.Hottest(celsius) != nil {
			return celsius
		}
	}
	return nil
}

// word is the text in a small file, or "".
func word(path string) string {
	raw, _ := os.ReadFile(path)
	return strings.TrimSpace(string(raw))
}

// degrees is empty for a sensor that does not answer. Some only do while their device is awake.
func degrees(path string) []float64 {
	n, err := strconv.ParseFloat(word(path), 64) // thousandths of a degree Celsius
	if err != nil {
		return nil
	}
	return []float64{n / 1000}
}

// onDisks are the file systems of Linux that keep files on a disk. All others are in memory, or only a view of something.
var onDisks = []string{"ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "jfs", "bcachefs", "ntfs3", "fuseblk", "exfat"}

const mostDisks = 16 // a computer with many ZFS pools or USB disks shall not fill the page

// disks has each one once, at the shortest place where it is.
func (s *sensors) disks() []host.Disk {
	list := []host.Disk{}
	text, _ := s.read("proc/self/mountinfo")
	places := map[string]string{} // by device
	for line := range strings.Lines(text) {
		before, after, _ := strings.Cut(line, " - ")
		fields, kind := strings.Fields(before), strings.Fields(after)
		if len(fields) < 5 || len(kind) < 2 || !slices.Contains(onDisks, kind[0]) {
			continue
		}
		place, device := unescape(fields[4]), kind[1]
		if kind[0] == "zfs" {
			device, _, _ = strings.Cut(device, "/") // all file systems of a pool share its space
		}
		if place == "/boot" || strings.HasPrefix(place, "/boot/") {
			continue
		}
		if now, isKnown := places[device]; !isKnown || len(place) < len(now) {
			places[device] = place
		}
	}
	for _, place := range places {
		var disk unix.Statfs_t
		if s.statfs(filepath.Join(s.root, place), &disk) != nil || disk.Blocks == 0 || disk.Type == unix.TMPFS_MAGIC {
			continue // the last one is what systemd shows this service in the place of /home
		}
		size := uint64(disk.Bsize)
		list = append(list, host.Disk{Name: place, Total: disk.Blocks * size, Used: (disk.Blocks - disk.Bfree) * size})
	}
	slices.SortFunc(list, func(a, b host.Disk) int { return strings.Compare(a.Name, b.Name) })
	return list[:min(len(list), mostDisks)]
}

// unescape is for the names in mountinfo, where a space is \040.
func unescape(name string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(name)
}
