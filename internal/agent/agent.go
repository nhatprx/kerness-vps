// Package agent runs on the Windows machine. It calls the VPS, and changes the VPS's share of the machine when asked.
// It opens no port, touches no other virtual machine, and never goes beyond the limits set at installation.
package agent

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"vps-control/internal/host"
	"vps-control/internal/tunnel"
)

// Settings are written by the installer. The VPS cannot change them.
type Settings struct {
	VMName        string `json:"vmName"`
	LimitCPU      int    `json:"limitCPU"`
	LimitMemoryGB int    `json:"limitMemoryGB"`
}

// VM is the one virtual machine that the agent looks after.
type VM interface {
	// Status leaves the limits empty.
	Status(ctx context.Context) (status host.Status, running bool, err error)
	// Configure applies c. With restart it shuts the machine down first and starts it afterwards, whatever happens:
	// with what it had before, if it cannot start with c.
	Configure(ctx context.Context, c host.Config, restart bool) error
}

// Sensors read how busy the Windows machine is.
type Sensors interface {
	Read() (host.Machine, error)
}

type Agent struct {
	settings Settings
	vm       VM
	sensors  Sensors

	busy sync.Mutex // held during a change

	mu     sync.Mutex
	hangUp func()      // ends the current connection
	unsent *host.Reply // the result of a restart, told on the next connection
}

func New(settings Settings, vm VM, sensors Sensors) *Agent {
	return &Agent{settings: settings, vm: vm, sensors: sensors, hangUp: func() {}}
}

// ConnectedLog starts the log line that says that both the VPS and Hyper-V answer. The installer waits for it.
const ConnectedLog = "Connected to the VPS"

const (
	retryEvery    = 5 * time.Second
	connectWithin = 20 * time.Second
	writeWithin   = 10 * time.Second
	readEvery     = 4 * time.Second
	// Every request starts PowerShell, so a VPS that was taken over could overload Windows with them.
	maxRequests = 4
)

// Run keeps the agent connected until ctx ends, then waits for a change in progress.
func (a *Agent) Run(ctx context.Context, key *tunnel.KeyFile) {
	lastError := ""
	for ctx.Err() == nil {
		err := a.session(ctx, key)
		// Only log what is new: the VPS may be off for days.
		if text := fmt.Sprint(err); ctx.Err() == nil && text != lastError {
			log.Printf("Could not connect to the VPS, and keeps trying: %s", text)
			lastError = text
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryEvery):
		}
	}
	a.busy.Lock()
	defer a.busy.Unlock()
}

func (a *Agent) session(ctx context.Context, key *tunnel.KeyFile) error {
	link, err := key.Connect(ctx)
	if err != nil {
		return err
	}
	defer link.Close()
	dialing, cancel := context.WithTimeout(ctx, connectWithin)
	defer cancel()
	conn, _, err := websocket.Dial(dialing, "http://"+tunnel.ServerIP.String()+host.Path, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &http.Transport{DialContext: link.Dial}},
	})
	if err != nil {
		return err
	}
	return a.Serve(ctx, conn)
}

// Serve answers the VPS until the connection ends.
func (a *Agent) Serve(ctx context.Context, conn *websocket.Conn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.CloseNow()
	hello := a.status(ctx)
	if hello.Error != "" {
		log.Printf("Could not read the virtual machine: %s", hello.Error)
	} else {
		log.Printf("%s, and the virtual machine %s answers", ConnectedLog, a.settings.VMName)
	}
	if err := write(ctx, conn, hello); err != nil {
		return err
	}
	a.mu.Lock()
	a.hangUp = cancel
	result := a.unsent
	a.mu.Unlock()
	if result != nil {
		if err := write(ctx, conn, *result); err != nil {
			return err
		}
		a.mu.Lock()
		if a.unsent == result {
			a.unsent = nil
		}
		a.mu.Unlock()
	}
	go host.KeepAlive(ctx, conn)
	reading := make(chan struct{})
	go func() { defer close(reading); a.report(ctx, conn) }()
	defer func() { cancel(); <-reading }() // the sensors are for one goroutine at a time
	places := make(chan struct{}, maxRequests)
	for {
		var r host.Request
		if err := wsjson.Read(ctx, conn, &r); err != nil {
			return err
		}
		select {
		case places <- struct{}{}:
		default:
			if err := write(ctx, conn, host.Reply{ID: r.ID, Error: "Too many requests at the same time. Try again in a moment"}); err != nil {
				return err
			}
			continue
		}
		go func() {
			defer func() { <-places }()
			answer := a.answer(ctx, r)
			answer.ID = r.ID
			_ = write(ctx, conn, answer) // a dead connection also ends the loop above
		}()
	}
}

// report sends readings of the machine until ctx ends.
func (a *Agent) report(ctx context.Context, conn *websocket.Conn) {
	tick := time.NewTicker(readEvery)
	defer tick.Stop()
	for {
		m, err := a.sensors.Read()
		if err != nil {
			log.Printf("Could not read the numbers of this PC: %v", err)
			return
		}
		if write(ctx, conn, host.Reply{Machine: &m}) != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func write(ctx context.Context, conn *websocket.Conn, r host.Reply) error {
	ctx, cancel := context.WithTimeout(ctx, writeWithin)
	defer cancel()
	return wsjson.Write(ctx, conn, r)
}

func (a *Agent) status(ctx context.Context) host.Reply {
	s, _, err := a.vm.Status(ctx)
	if err != nil {
		return host.Reply{Error: err.Error()}
	}
	s.LimitCPU, s.LimitMemoryGB = a.settings.LimitCPU, a.settings.LimitMemoryGB
	return host.Reply{Status: &s}
}

func (a *Agent) answer(ctx context.Context, r host.Request) host.Reply {
	if r.Config == nil {
		return a.status(ctx)
	}
	c := *r.Config
	if c.CPU < 1 || c.CPU > a.settings.LimitCPU {
		return host.Reply{Error: fmt.Sprintf("vCPU must be from 1 to %d", a.settings.LimitCPU)}
	}
	if c.MinGB < 1 || c.MaxGB < c.MinGB || c.MaxGB > a.settings.LimitMemoryGB {
		return host.Reply{Error: fmt.Sprintf("RAM must be from 1 to %d GB, and the minimum cannot be higher than the maximum", a.settings.LimitMemoryGB)}
	}
	if !a.busy.TryLock() {
		return host.Reply{Error: "Another change is in progress. Wait until it is done, then try again"}
	}
	now, running, err := a.vm.Status(ctx)
	if err != nil {
		a.busy.Unlock()
		return host.Reply{Error: err.Error()}
	}
	if running && needsRestart(now, c) {
		if !r.Restart {
			a.busy.Unlock()
			return host.Reply{NeedsRestart: true}
		}
		// The connection goes down with the VPS, so the change must not depend on it.
		go a.restart(context.WithoutCancel(ctx), c)
		return host.Reply{Restarting: true}
	}
	defer a.busy.Unlock()
	if err := a.vm.Configure(ctx, c, false); err != nil {
		return host.Reply{Error: err.Error()}
	}
	return a.status(ctx)
}

// needsRestart: Hyper-V lets a running machine's memory range grow but not shrink, and fixes everything else.
func needsRestart(now host.Status, c host.Config) bool {
	return c.CPU != now.CPU || !now.DynamicMemory || float64(c.MinGB) > now.MinGB || float64(c.MaxGB) < now.MaxGB
}

func (a *Agent) restart(ctx context.Context, c host.Config) {
	defer a.busy.Unlock()
	log.Printf("Stopping the virtual machine to change it to %d vCPU and %d to %d GB of memory", c.CPU, c.MinGB, c.MaxGB)
	result := host.Reply{Notice: fmt.Sprintf("Changed the VPS to %d vCPU and %d to %d GB RAM", c.CPU, c.MinGB, c.MaxGB)}
	if err := a.vm.Configure(ctx, c, true); err != nil {
		result = host.Reply{Notice: "Could not change the resources of the VPS: " + err.Error(), Error: err.Error()}
	}
	log.Print(result.Notice)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.unsent = &result
	// The VPS restarted, so this connection is dead, even if it does not look like it yet.
	a.hangUp()
}
