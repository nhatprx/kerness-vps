package main

import (
	"testing"
	"time"
)

// This Mac itself, because only a real one shows whether its programs still say the same.
func TestThisMac(t *testing.T) {
	s := newSensors()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		m, err := s.Read()
		if err != nil {
			t.Fatal(err)
		}
		if m.MemTotal == 0 || m.MemUsed == 0 || m.MemUsed > m.MemTotal || len(m.Disks) != 1 || m.Disks[0].Total == 0 || m.Disks[0].Used > m.Disks[0].Total {
			t.Fatalf("%+v", m)
		}
		if m.CPU > 0 {
			t.Logf("%+v", m)
			return
		}
		if time.Now().After(end) {
			t.Fatal("the CPU is never busy, and this test is")
		}
	}
}
