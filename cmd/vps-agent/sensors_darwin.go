package main

import (
	"context"
	"os/exec"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"vps-control/internal/host"
)

type sensors struct {
	mu        sync.Mutex
	isLooking bool
	cpu       float64
	err       error // of the CPU
}

func newSensors() *sensors { return &sensors{} }

// Read has no temperature: macOS shows it to nobody. The VPS is always on the disk of the system.
func (s *sensors) Read() (host.Machine, error) {
	m := host.Machine{Disks: []host.Disk{}}
	var err error
	if m.CPU, err = s.lastCPU(); err != nil {
		return m, err
	}
	if m.MemTotal, err = unix.SysctlUint64("hw.memsize"); err != nil {
		return m, err
	}
	said, err := ask("/usr/bin/vm_stat")
	if err != nil {
		return m, err
	}
	if m.MemUsed, err = macMemory(said); err != nil {
		return m, err
	}
	m.MemUsed = min(m.MemUsed, m.MemTotal)
	var disk unix.Statfs_t
	if unix.Statfs("/", &disk) == nil && disk.Blocks > 0 { // all volumes of the disk share its space
		size := uint64(disk.Bsize)
		m.Disks = append(m.Disks, host.Disk{Name: "/", Total: disk.Blocks * size, Used: (disk.Blocks - disk.Bfree) * size})
	}
	return m, nil
}

// lastCPU is what the last look has shown. A look takes a second, and the agent has other things to do in that time.
func (s *sensors) lastCPU() (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isLooking {
		s.isLooking = true
		go func() {
			said, err := ask("/usr/sbin/iostat", "-n", "0", "-c", "2", "-w", "1")
			var percent float64
			if err == nil {
				percent, err = macCPU(said)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.cpu, s.err, s.isLooking = percent, err, false
		}()
	}
	return s.cpu, s.err
}

func ask(program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	said, err := exec.CommandContext(ctx, program, args...).Output()
	return string(said), err
}
