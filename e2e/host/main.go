// Command host is a computer that runs the VPS, for the tests with a browser: the real agent, with a virtual machine and an
// updater that are only made up. Usage: host KEY_FILE VERSION_AFTER_AN_UPDATE
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

const gb = 1 << 30

// machine has what QEMU on Linux and vfkit on macOS have in common: all of its memory, all the time.
type machine struct {
	mu    sync.Mutex
	share host.Config
}

func (m *machine) Status(context.Context) (host.Status, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return host.Status{
		VMName: "vps", CPU: m.share.CPU, FixedMemory: true, MinGB: float64(m.share.MinGB), MaxGB: float64(m.share.MaxGB),
		MemoryAssigned: uint64(m.share.MaxGB) * gb, HostCPU: 8, HostMemory: 16 * gb,
	}, true, nil
}

func (m *machine) Configure(_ context.Context, c host.Config, _ bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.share = c
	return nil
}

func (m *machine) Read() (host.Machine, error) {
	temperature := 47.0
	return host.Machine{CPU: 12, MemTotal: 16 * gb, MemUsed: 9 * gb, Temperature: &temperature, TemperatureOf: host.OfCPU, Disks: []host.Disk{{Name: "/", Total: 500 * gb, Used: 120 * gb}}}, nil
}

// updater takes a few seconds for an update.
type updater struct {
	newest string

	mu   sync.Mutex
	last *host.UpdateStatus
}

func (u *updater) Start(context.Context) error {
	from := release.Version
	u.say(host.UpdateStatus{Stage: "installing", Version: u.newest, From: from})
	time.AfterFunc(4*time.Second, func() {
		release.Version = u.newest
		u.say(host.UpdateStatus{Stage: "done", Version: u.newest, From: from})
	})
	return nil
}

func (u *updater) say(s host.UpdateStatus) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s.At = time.Now().UnixMilli()
	u.last = &s
}

func (u *updater) Status() (*host.UpdateStatus, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last == nil {
		return nil, true
	}
	last := *u.last
	return &last, true
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("Usage: host KEY_FILE VERSION_AFTER_AN_UPDATE")
	}
	key, err := tunnel.OpenKeyFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	vm := &machine{share: host.Config{CPU: 2, MinGB: 4, MaxGB: 4}}
	a := agent.New(agent.Settings{VMName: "vps", LimitCPU: 6, LimitMemoryGB: 12}, vm, vm)
	a.Updater = &updater{newest: os.Args[2]}
	a.Run(ctx, key)
}
