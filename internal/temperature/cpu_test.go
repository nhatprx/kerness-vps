package temperature

import (
	"errors"
	"testing"
)

func TestParseCPU(t *testing.T) {
	for _, tc := range []struct{ vendor, identifier, module string }{
		{"GenuineIntel", "Intel64 Family 6 Model 183 Stepping 1", "IntelMSR.bin"},
		{"AuthenticAMD", "AMD64 Family 23 Model 113 Stepping 0", "AMDFamily17.bin"},
		{"AuthenticAMD", "AMD64 Family 25 Model 33 Stepping 2", "AMDFamily17.bin"},
		{"AuthenticAMD", "AMD64 Family 26 Model 68 Stepping 0", "AMDFamily17.bin"},
		{"AuthenticAMD", "AMD64 Family 21 Model 2 Stepping 0", ""},
		{"GenuineIntel", "Intel64 Family 15 Model 6 Stepping 4", ""},
		{"HygonGenuine", "AMD64 Family 24 Model 0 Stepping 1", ""},
		{"Qualcomm Technologies Inc", "ARMv8 (64-bit) Family 8 Model D4B Revision 0", ""},
		{"", "", ""},
	} {
		if c := ParseCPU(tc.vendor, tc.identifier, " x "); c.Module() != tc.module || c.IsSupported() != (tc.module != "") || c.Name != "x" {
			t.Errorf("%s: %+v, %q", tc.identifier, c, c.Module())
		}
	}
}

func TestIntel(t *testing.T) {
	const valid = 1 << 31
	for name, tc := range map[string]struct {
		target, status uint64
		want           float64 // 0 means that there is none
	}{
		"i5-14600K":                    {100 << 16, valid | 53<<16, 47},
		"with other bits":              {100<<16 | 0xFF<<32, valid | 53<<16 | 0xFFFF | 0xF<<27, 47},
		"it slows down 10 before that": {10<<24 | 100<<16, valid | 53<<16, 47}, // the count begins at TjMax all the same
		"at the limit":                 {100 << 16, valid, 100},
		"more than 7 bits":             {105 << 16, valid | 105<<16, 0},
		"not valid":                    {100 << 16, 53 << 16, 0},
		"no TjMax":                     {0, valid | 53<<16, 0},
		"a strange TjMax":              {200 << 16, valid | 53<<16, 0},
		"below zero":                   {100 << 16, valid | 101<<16, 0},
	} {
		got, err := CPU{Vendor: "GenuineIntel", Family: 6}.read(func(function string, register uint64) (uint64, error) {
			return map[uint64]uint64{0x1A2: tc.target, 0x1B1: tc.status}[register], nil
		})
		if got != tc.want || (err != nil) != (tc.want == 0) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestZen(t *testing.T) {
	const ryzen, old = "AMD Ryzen 7 5800X 8-Core Processor", "AMD Ryzen 7 1800X Eight-Core Processor"
	for name, tc := range map[string]struct {
		value uint32
		cpu   string
		want  float64
	}{
		"plain":                 {500 << 21, ryzen, 62.5},
		"the other range":       {800<<21 | 1<<19, ryzen, 51},
		"the other mode":        {800<<21 | 3<<16, ryzen, 51},
		"half of the mode":      {500<<21 | 1<<16, ryzen, 62.5},
		"one that says 20 more": {500 << 21, old, 42.5},
		"nothing":               {0, ryzen, 0},
		"no answer":             {0xFFFFFFFF, ryzen, 0},
		"too hot":               {1100 << 21, ryzen, 0},
		"too cold":              {10<<21 | 1<<19, ryzen, 0},
	} {
		got, err := CPU{Vendor: "AuthenticAMD", Family: 0x19, Name: tc.cpu}.read(func(function string, register uint64) (uint64, error) {
			if function != "ioctl_read_smn" || register != 0x59800 {
				t.Errorf("asked %s %x", function, register)
			}
			return uint64(tc.value), nil
		})
		if got != tc.want || (err != nil) != (tc.want == 0) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestADriverThatFails(t *testing.T) {
	broken := errors.New("access denied")
	fails := func(string, uint64) (uint64, error) { return 1<<31 | 100<<16, broken }
	for _, cpu := range []CPU{{Vendor: "GenuineIntel", Family: 6}, {Vendor: "AuthenticAMD", Family: 0x17}} {
		if got, err := cpu.read(fails); got != 0 || !errors.Is(err, broken) {
			t.Errorf("%v, %v", got, err)
		}
	}
}
