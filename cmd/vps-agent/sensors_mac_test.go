//go:build !windows

package main

import "testing"

func TestCPUOfAMac(t *testing.T) {
	const head = "      cpu    load average\n us sy id   1m   5m   15m\n"
	for said, want := range map[string]float64{
		head + "  3  2 95  1.50 1.60 1.70\n 12  8 80  1.50 1.60 1.70\n": 20,
		head + "  3  2 95  1.50 1.60 1.70\n  0  0100  1.50 1.60 1.70\n": 0,
		head + "  3  2 95  1.50 1.60 1.70\n 99  1  0 11.50 9.60 1.70\n": 100,
		"              disk0       cpu    load average\n    KB/t  tps  MB/s  us sy id   1m   5m   15m\n   22.72   53  1.17   3  2 95  1.50 1.60 1.70\n    4.00    1  0.00  25  5 70  1.5 1.6 1.7\n": 30,
	} {
		if got, err := macCPU(said); err != nil || got != want {
			t.Errorf("%s%v, %v; want %v", said, got, err, want)
		}
	}
	for _, said := range []string{"", "iostat: no\n", head, head + "x\n", head + " 12  8 xx  1.50 1.60 1.70\n", "3 2 95\n"} {
		if got, err := macCPU(said); err == nil {
			t.Errorf("%q: %v", said, got)
		}
	}
}

func TestMemoryOfAMac(t *testing.T) {
	const said = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               10000.
Pages active:                            300000.
Pages inactive:                          290000.
Pages speculative:                         1000.
Pages throttled:                              0.
Pages wired down:                        100000.
Pages purgeable:                          20000.
"Translation faults":                1234567890.
File-backed pages:                       200000.
Anonymous pages:                         400000.
Pages stored in compressor:              500000.
Pages occupied by compressor:             50000.
`
	if got, err := macMemory(said); err != nil || got != (400000-20000+100000+50000)*16384 {
		t.Error(got, err)
	}
	for _, said := range []string{"", "vm_stat: no", "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 1.\n", "Anonymous pages: 1.\nPages wired down: 1.\n"} {
		if got, err := macMemory(said); err == nil {
			t.Errorf("%q: %d", said, got)
		}
	}
}
