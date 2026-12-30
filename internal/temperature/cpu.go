// Package temperature reads how warm the CPU of a Windows computer is. Windows itself does not tell that to programs: the
// sensor is in registers that only a driver in the kernel can read. So a small service with the rights for the driver PawnIO
// reads them, see Watch, and leaves the number on a Board, where VPS Agent finds it.
package temperature

import (
	"errors"
	"fmt"
	"strings"
)

// CPU is what Windows says about the processor.
type CPU struct {
	Vendor string // such as GenuineIntel
	Family int
	Name   string
}

// ParseCPU takes the texts that Windows has in its registry. identifier is like "Intel64 Family 6 Model 183 Stepping 1".
func ParseCPU(vendor, identifier, name string) CPU {
	c := CPU{Vendor: strings.TrimSpace(vendor), Name: strings.TrimSpace(name)}
	if _, rest, ok := strings.Cut(identifier, " Family "); ok {
		_, _ = fmt.Sscanf(rest, "%d", &c.Family) // 0 is not supported
	}
	return c
}

func (c CPU) isIntel() bool { return c.Vendor == "GenuineIntel" && c.Family == 6 }

// isZen is about the families for which Linux knows one and the same register, see drivers/hwmon/k10temp.c there.
func (c CPU) isZen() bool {
	return c.Vendor == "AuthenticAMD" && (c.Family == 0x17 || c.Family == 0x19 || c.Family == 0x1A)
}

func (c CPU) IsSupported() bool { return c.Module() != "" }

// Module is the file of PawnIO.Modules with the commands for this CPU, or "".
func (c CPU) Module() string {
	switch {
	case c.isIntel():
		return "IntelMSR.bin"
	case c.isZen():
		return "AMDFamily17.bin"
	}
	return ""
}

// ask calls a function of the module, which gives back one register.
type ask func(function string, register uint64) (uint64, error)

const (
	intelTarget  = 0x1A2 // MSR_TEMPERATURE_TARGET
	intelPackage = 0x1B1 // IA32_PACKAGE_THERM_STATUS
	zenReported  = 0x59800
)

var errNoReading = errors.New("The CPU gives no temperature right now")

// read asks the CPU. It is always the sensor of the whole CPU, so it does not matter which core answers. That also holds for
// CPUs with two kinds of cores, and under Hyper-V, where Windows runs on processors that Hyper-V hands out.
func (c CPU) read(ask ask) (float64, error) {
	switch {
	case c.isIntel():
		target, err1 := ask("ioctl_read_msr", intelTarget)
		status, err2 := ask("ioctl_read_msr", intelPackage)
		if err := errors.Join(err1, err2); err != nil {
			return 0, err
		}
		return intel(target, status)
	case c.isZen():
		value, err := ask("ioctl_read_smn", zenReported)
		if err != nil {
			return 0, err
		}
		return zen(uint32(value), c.Name)
	}
	return 0, errors.New("This kind of CPU is not supported")
}

// intel is how Intel does it in Linux, see drivers/thermal/intel/intel_tcc.c. The CPU counts down from TjMax. Bits 24 and up of
// target are left out on purpose: with them, the maker of a PC lets the CPU slow down earlier, but the count still begins at TjMax.
func intel(target, status uint64) (float64, error) {
	const isValid = 1 << 31
	most, below := target>>16&0xFF, status>>16&0xFF
	if status&isValid == 0 || most < 50 || most > 125 || below > most { // no CPU has another TjMax
		return 0, errNoReading
	}
	return believable(float64(most) - float64(below))
}

// zenOffsets are from the same list in Linux. These CPUs report more than they have, so that their fans turn faster.
var zenOffsets = []struct {
	name    string
	degrees float64
}{
	{"AMD Ryzen 5 1600X", 20}, {"AMD Ryzen 7 1700X", 20}, {"AMD Ryzen 7 1800X", 20}, {"AMD Ryzen 7 2700X", 10},
	{"AMD Ryzen Threadripper 19", 27}, {"AMD Ryzen Threadripper 29", 27},
}

func zen(value uint32, name string) (float64, error) {
	if value == 0 || value == 0xFFFFFFFF { // nobody has answered
		return 0, errNoReading
	}
	celsius := float64(value>>21) / 8
	const otherRange, otherMode = 1 << 19, 3 << 16
	if value&otherRange != 0 || value&otherMode == otherMode {
		celsius -= 49
	}
	for _, offset := range zenOffsets {
		if strings.Contains(name, offset.name) {
			celsius -= offset.degrees
		}
	}
	return believable(celsius)
}

func believable(celsius float64) (float64, error) {
	if celsius <= 0 || celsius >= 125 {
		return 0, errNoReading
	}
	return celsius, nil
}
