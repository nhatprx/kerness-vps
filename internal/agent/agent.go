// Package agent runs on the computer that runs the VPS. It calls the VPS, and changes the VPS's share of the computer when asked.
// It opens no port, touches no other virtual machine, and never goes beyond the limits set at installation. It also carries
// orders of the administrator to the VPS, see orders.go.
package agent

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

// Settings are written by the installer. The VPS cannot change them.
type Settings struct {
	VMName        string `json:"vmName"`
	LimitCPU      int    `json:"limitCPU"`
	LimitMemoryGB int    `json:"limitMemoryGB"`
	// Port is the UDP port of this computer that leads to the VPS. It is 0 when the VPS is in the home network itself.
	Port uint16 `json:"port,omitempty"`
	// Whole says that this computer is the VPS itself, without a virtual machine. Then there is nothing to share out.
	Whole bool `json:"whole,omitempty"`
}

// VM is the one virtual machine that the agent looks after.
type VM interface {
	// Status fills in what belongs to the virtual machine. The agent adds the limits and what it knows of this computer.
	Status(ctx context.Context) (status host.Status, running bool, err error)
	// Configure applies c. With restart it shuts the machine down first and starts it afterwards, whatever happens:
	// with what it had before, if it cannot start with c.
	Configure(ctx context.Context, c host.Config, restart bool) error
}

// Sensors read how busy this computer is.
type Sensors interface {
	Read() (host.Machine, error)
}

// Updater is the part of this computer that may replace its programs. The agent has no rights to do that. It can only start
// it, and has nothing to tell it: the updater finds and checks new versions by itself.
type Updater interface {
	Start(ctx context.Context) error
	// Status is how the last update went, nil when there was none. isReady is false when there is nothing to start.
	// Several goroutines call it at once, and the agent keeps last to notice news. So each answer has to be a new one.
	Status() (last *host.UpdateStatus, isReady bool)
}

type Agent struct {
	Updater Updater     // set before Run, or nil
	Files   host.Folder // set before Run, or ""
	NowFile string      // set before Run, or "". See now.go

	settings Settings
	vm       VM
	sensors  Sensors

	busy    sync.Mutex // held during a change
	started time.Time  // when the updater was last started, or could not start. Only for who holds busy

	mu     sync.Mutex
	seen   seen
	hangUp func()      // ends the current connection
	unsent *host.Reply // the result of a restart, told on the next connection
	home   string      // the last known address of this computer

	send        func(host.Order) error // nil until the VPS has said its challenge on this connection
	challenge   string
	lastProblem string // with the files, is only worth one line in the log

	// Only for the goroutine that reads what the VPS says.

	letters      int
	lettersSince time.Time
}

func New(settings Settings, vm VM, sensors Sensors) *Agent {
	return &Agent{settings: settings, vm: vm, sensors: sensors, hangUp: func() {}}
}

// ConnectedLog starts the log line that says that both the VPS and Hyper-V answer. The installer waits for it.
const ConnectedLog = "Connected to the VPS"

// ConnectedTo is that line for the VPS whose machine has this name. The agent can look after several.
func ConnectedTo(name string) string {
	return ConnectedLog + ", and the virtual machine " + name + " answers"
}

// OthersFolder has a folder for each VPS next to the main one, with what the agent needs for it.
const OthersFolder = "others"

const (
	retryEvery    = 5 * time.Second
	connectWithin = 20 * time.Second
	writeWithin   = 10 * time.Second
	startWithin   = 30 * time.Second
	// Every request starts PowerShell, so a VPS that was taken over could overload the computer with them.
	maxRequests = 4
)

var readEvery = 4 * time.Second // a test can change it

// startEvery is the shortest time between two starts of the updater. Each one writes to the log and starts a program with all
// rights, so a VPS that was taken over could fill the disk of this computer by asking all the time. A test can change it.
var startEvery = time.Minute

// Run keeps the agent connected until ctx ends, then waits for a change in progress.
func (a *Agent) Run(ctx context.Context, key *tunnel.KeyFile) {
	var passing sync.WaitGroup
	defer passing.Wait()
	if a.Files != "" {
		passing.Go(func() { a.passOrders(ctx) })
	}
	if a.NowFile != "" {
		passing.Go(func() { a.showNow(ctx) })
	}
	lastError := ""
	for ctx.Err() == nil {
		err := a.session(ctx, key)
		// Only log what is new: the VPS may be off for days.
		if text := fmt.Sprint(err); ctx.Err() == nil && text != lastError {
			log.Printf("Could not connect to the VPS %s, and keeps trying: %s", a.settings.VMName, text)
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
	hello.WantsGuest = a.NowFile != ""
	if hello.Error != "" {
		log.Printf("Could not read the virtual machine: %s", hello.Error)
	} else {
		log.Print(ConnectedTo(a.settings.VMName))
	}
	if err := write(ctx, conn, hello); err != nil {
		return err
	}
	a.setAnswers(true)
	defer a.setAnswers(false)
	a.mu.Lock()
	a.hangUp = cancel
	result := a.unsent
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.send = nil
	}()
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
	go func() { defer close(reading); a.report(ctx, conn, newsIn(hello.Status)) }()
	defer func() { cancel(); <-reading }() // the sensors are for one goroutine at a time
	places := make(chan struct{}, maxRequests)
	for {
		var r host.Request
		if err := wsjson.Read(ctx, conn, &r); err != nil {
			return err
		}
		if r.Guest != nil {
			a.see(*r.Guest)
			continue
		}
		if r.Owner != nil || r.OrderDone != nil {
			a.receive(ctx, r, func(o host.Order) error { return write(ctx, conn, host.Reply{Order: &o}) })
			continue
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

// report sends readings of this computer until ctx ends, and the status when there is news. told is what the VPS knows.
func (a *Agent) report(ctx context.Context, conn *websocket.Conn, told news) {
	tick := time.NewTicker(readEvery)
	defer tick.Stop()
	hasSensors := true
	var pause time.Time
	for {
		if hasSensors {
			m, err := a.sensors.Read()
			if err != nil {
				log.Printf("Could not read the numbers of this PC: %v", err)
				hasSensors = false
			} else if write(ctx, conn, host.Reply{Machine: &m}) != nil {
				return
			}
		}
		if time.Now().After(pause) && !reflect.DeepEqual(a.news(), told) {
			if r := a.status(ctx); r.Status == nil { // while Hyper-V does not work, this must not start PowerShell all the time
				pause = time.Now().Add(statusWithin)
			} else if write(ctx, conn, r) != nil {
				return
			} else {
				told = newsIn(r.Status)
			}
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

// news are the parts of a status that change without the VPS. It is told at once: a new address goes into the next key
// file, and nobody has to ask how an update went. Looking for it is cheap, unlike asking Hyper-V for a status.
type news struct {
	addresses []string
	canUpdate bool
	update    *host.UpdateStatus
}

func newsIn(s *host.Status) news {
	if s == nil {
		return news{}
	}
	return news{s.Addresses, s.CanUpdate, s.Update}
}

func (a *Agent) news() news {
	n := news{addresses: a.addresses()}
	if a.Updater != nil {
		n.update, n.canUpdate = a.Updater.Status()
	}
	return n
}

var ownAddress = tunnel.OwnAddress // a test can change it

// addresses are where the VPS answers in the home network, when that is an address of this computer.
func (a *Agent) addresses() []string {
	if a.settings.Port == 0 {
		return nil
	}
	now := ownAddress(a.settings.Port)
	a.mu.Lock()
	defer a.mu.Unlock()
	// Without a network, the last one is still the best guess. Some systems give themselves an address then that nobody
	// can call.
	if len(tunnel.HomeAddresses([]string{now})) > 0 {
		a.home = now
	}
	return tunnel.HomeAddresses([]string{a.home})
}

func (a *Agent) status(ctx context.Context) host.Reply {
	s, _, err := a.vm.Status(ctx)
	if err != nil {
		return host.Reply{Error: err.Error()}
	}
	a.mu.Lock()
	a.seen.maxGB = s.MaxGB
	a.mu.Unlock()
	n := a.news()
	s.LimitCPU, s.LimitMemoryGB = a.settings.LimitCPU, a.settings.LimitMemoryGB
	s.OS, s.Version = strings.Replace(runtime.GOOS, "darwin", "macos", 1), release.Version
	s.Addresses, s.CanUpdate, s.Update = n.addresses, n.canUpdate, n.update
	return host.Reply{Status: &s}
}

// update starts the updater, and passes nothing of the request on. Without one it answers like an agent that does not know
// this request.
func (a *Agent) update(ctx context.Context) host.Reply {
	if a.Updater == nil {
		return a.status(ctx)
	}
	if _, isReady := a.Updater.Status(); !isReady {
		return a.status(ctx)
	}
	if !a.busy.TryLock() {
		return host.Reply{Error: errBusy}
	}
	defer a.busy.Unlock()
	if time.Since(a.started) < startEvery { // not even a line in the log
		return host.Reply{Error: errTooSoon}
	}
	a.started = time.Now()
	log.Print("The VPS asks for an update of the programs on this computer")
	ctx, cancel := context.WithTimeout(ctx, startWithin)
	defer cancel()
	if err := a.Updater.Start(ctx); err != nil {
		return host.Reply{Error: "Could not start the update of the programs on this computer: " + err.Error()}
	}
	return host.Reply{Updating: true}
}

const (
	errBusy    = "Another change is in progress. Wait until it is done, then try again"
	errTooSoon = "An update of the programs on this computer was already asked for less than a minute ago. Wait a minute, then try again"
)

func (a *Agent) answer(ctx context.Context, r host.Request) host.Reply {
	if r.Update {
		return a.update(ctx)
	}
	if r.Config == nil {
		return a.status(ctx)
	}
	if a.settings.Whole {
		return host.Reply{Error: "This computer is the VPS itself, so all of its CPU and memory belong to it"}
	}
	c := *r.Config
	if c.CPU < 1 || c.CPU > a.settings.LimitCPU {
		return host.Reply{Error: fmt.Sprintf("vCPU must be from 1 to %d", a.settings.LimitCPU)}
	}
	if c.MinGB < 1 || c.MaxGB < c.MinGB || c.MaxGB > a.settings.LimitMemoryGB {
		return host.Reply{Error: fmt.Sprintf("RAM must be from 1 to %d GB, and the minimum cannot be higher than the maximum", a.settings.LimitMemoryGB)}
	}
	if !a.busy.TryLock() {
		return host.Reply{Error: errBusy}
	}
	now, running, err := a.vm.Status(ctx)
	if err != nil {
		a.busy.Unlock()
		return host.Reply{Error: err.Error()}
	}
	if now.FixedMemory && c.MinGB != c.MaxGB {
		a.busy.Unlock()
		return host.Reply{Error: "On this computer the VPS always has all of its RAM, so the minimum and the maximum must be the same"}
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
	if running && now.FixedMemory { // it has all of this already, and these systems restart it for every change
		return a.status(ctx)
	}
	if err := a.vm.Configure(ctx, c, false); err != nil {
		return host.Reply{Error: err.Error()}
	}
	return a.status(ctx)
}

// needsRestart: Hyper-V lets a running machine's memory range grow but not shrink, and fixes everything else. Other systems
// can change nothing while the machine runs.
func needsRestart(now host.Status, c host.Config) bool {
	if now.FixedMemory {
		return c.CPU != now.CPU || float64(c.MaxGB) != now.MaxGB
	}
	return c.CPU != now.CPU || !now.DynamicMemory || float64(c.MinGB) > now.MinGB || float64(c.MaxGB) < now.MaxGB
}

func (a *Agent) restart(ctx context.Context, c host.Config) {
	defer a.busy.Unlock()
	share := fmt.Sprintf("%d vCPU and %d to %d GB RAM", c.CPU, c.MinGB, c.MaxGB)
	if c.MinGB == c.MaxGB {
		share = fmt.Sprintf("%d vCPU and %d GB RAM", c.CPU, c.MaxGB)
	}
	log.Print("Stopping the virtual machine to change it to " + share)
	result := host.Reply{Notice: "Changed the VPS to " + share}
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
