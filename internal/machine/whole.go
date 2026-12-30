//go:build !windows

package machine

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"

	"vps-control/internal/host"
)

// Whole is for a computer that is the VPS itself, without a virtual machine: Linux only.
type Whole struct{ Name string }

// dashboardEvents says whether there is any program of the dashboard. systemd removes the folder with its last one.
var dashboardEvents = "/sys/fs/cgroup/system.slice/vps-control.service/cgroup.events"

func (w Whole) Status(context.Context) (host.Status, bool, error) {
	memory, err := memoryOfComputer()
	if err != nil {
		return host.Status{}, false, err
	}
	gb := float64(memory) / (1 << 30)
	raw, _ := os.ReadFile(dashboardEvents)
	return host.Status{
		VMName: w.Name, Whole: true, CPU: runtime.NumCPU(), HostCPU: runtime.NumCPU(),
		FixedMemory: true, MinGB: gb, MaxGB: gb, MemoryAssigned: memory, HostMemory: memory,
	}, strings.Contains(string(raw), "populated 1"), nil
}

func (Whole) Configure(context.Context, host.Config, bool) error {
	return errors.New("This computer is the VPS itself, so all of its CPU and memory belong to it")
}
