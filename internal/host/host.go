// Package host is the VPS's side of its talk with the agent on the Windows machine that runs the VPS.
package host

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Path is where the agent connects.
const Path = "/agent"

// Config is the share of the Windows machine that the VPS may use.
type Config struct {
	CPU   int `json:"cpu"`
	MinGB int `json:"minGB"` // always held by the VPS
	MaxGB int `json:"maxGB"` // reached only when the VPS needs it
}

type Status struct {
	VMName         string  `json:"vmName"`
	CPU            int     `json:"cpu"`
	DynamicMemory  bool    `json:"dynamicMemory"`
	MinGB          float64 `json:"minGB"`
	MaxGB          float64 `json:"maxGB"`
	MemoryAssigned uint64  `json:"memoryAssigned"`
	HostCPU        int     `json:"hostCPU"`
	HostMemory     uint64  `json:"hostMemory"`
	LimitCPU       int     `json:"limitCPU"`
	LimitMemoryGB  int     `json:"limitMemoryGB"`
}

// Request goes from the VPS to the agent. Without a Config it only asks for the status.
type Request struct {
	ID      int64   `json:"id"`
	Config  *Config `json:"config,omitempty"`
	Restart bool    `json:"restart,omitempty"` // the VPS may be shut down and started for this change
}

// Reply answers a Request. The agent also sends replies with ID 0 on its own: a status when it connects, readings of the machine,
// and the result of a change that restarted the VPS, and with it this dashboard.
type Reply struct {
	ID           int64    `json:"id"`
	Status       *Status  `json:"status,omitempty"`
	NeedsRestart bool     `json:"needsRestart,omitempty"`
	Restarting   bool     `json:"restarting,omitempty"`
	Error        string   `json:"error,omitempty"`
	Notice       string   `json:"notice,omitempty"`
	Machine      *Machine `json:"machine,omitempty"`
}

var (
	ErrNeedsRestart = errors.New("For this change, the VPS must shut down and start again")
	ErrOffline      = errors.New("The Windows computer is not connected")
)

const (
	fresh         = 5 * time.Second
	answerWithin  = 90 * time.Second // PowerShell can be slow on a busy machine
	pingEvery     = 20 * time.Second
	pongWithin    = 10 * time.Second
	maxReplyBytes = 64 << 10
)

type State struct {
	Connected bool    `json:"connected"`
	Status    *Status `json:"status"`
}

// Hub holds the connection of the agent. There is at most one: a new connection replaces the old one.
type Hub struct {
	notice func(message string, ok bool)
	memory Memory

	refresh sync.Mutex // one status question at a time

	mu     sync.Mutex
	link   *link
	status *Status
	seen   time.Time
	// machine is nil while the agent is not connected: old readings would mislead.
	machine *Machine
}

type link struct {
	conn    *websocket.Conn
	nextID  int64
	waiting map[int64]chan Reply
	closed  chan struct{}
}

// Memory keeps the last status across restarts of the dashboard, which happen whenever the VPS restarts.
type Memory interface {
	Host(status any) error
	SetHost(status any) error
}

// NewHub reports the results of past changes to notice.
func NewHub(memory Memory, notice func(message string, ok bool)) (*Hub, error) {
	h := &Hub{notice: notice, memory: memory}
	return h, memory.Host(&h.status)
}

// Serve talks to the agent until the connection ends.
func (h *Hub) Serve(ctx context.Context, conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn.SetReadLimit(maxReplyBytes)
	l := &link{conn: conn, waiting: map[int64]chan Reply{}, closed: make(chan struct{})}
	h.mu.Lock()
	if h.link != nil {
		h.link.conn.CloseNow()
	}
	h.link = l
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.link == l {
			h.link, h.machine = nil, nil
		}
		close(l.closed)
	}()
	go KeepAlive(ctx, conn)
	for {
		var r Reply
		if err := wsjson.Read(ctx, conn, &r); err != nil {
			return
		}
		h.receive(l, r)
	}
}

func (h *Hub) receive(l *link, r Reply) {
	h.mu.Lock()
	if r.Status != nil {
		h.status, h.seen = r.Status, time.Now()
		if err := h.memory.SetHost(r.Status); err != nil {
			log.Printf("Could not save the status of the Windows computer: %v", err)
		}
	}
	if r.Machine != nil && h.link == l {
		h.machine = r.Machine
	}
	if answer, ok := l.waiting[r.ID]; ok {
		delete(l.waiting, r.ID)
		answer <- r // buffered
	}
	h.mu.Unlock()
	if r.Notice != "" {
		h.notice(r.Notice, r.Error == "")
	}
}

// KeepAlive closes a connection whose other end is gone without saying so. Both ends run it.
func KeepAlive(ctx context.Context, conn *websocket.Conn) {
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		pong, cancel := context.WithTimeout(ctx, pongWithin)
		err := conn.Ping(pong)
		cancel()
		if err != nil {
			conn.CloseNow()
			return
		}
	}
}

func (h *Hub) ask(ctx context.Context, r Request) (Reply, error) {
	if err := ctx.Err(); err != nil { // the visitor left while waiting for an earlier question
		return Reply{}, err
	}
	h.mu.Lock()
	l := h.link
	if l == nil {
		h.mu.Unlock()
		return Reply{}, ErrOffline
	}
	l.nextID++
	r.ID = l.nextID
	answer := make(chan Reply, 1)
	l.waiting[r.ID] = answer
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(l.waiting, r.ID)
	}()

	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	// The websocket closes when the context of a write ends. It belongs to everybody, so a visitor who leaves must not do that.
	writing, done := context.WithTimeout(context.WithoutCancel(ctx), pongWithin)
	defer done()
	if err := wsjson.Write(writing, l.conn, r); err != nil {
		return Reply{}, ErrOffline
	}
	select {
	case got := <-answer:
		if got.Error != "" {
			return got, errors.New(got.Error)
		}
		return got, nil
	case <-l.closed:
		return Reply{}, ErrOffline
	case <-ctx.Done():
		return Reply{}, errors.New("The Windows computer did not answer in time")
	}
}

// State asks the agent, unless the last answer is recent enough.
func (h *Hub) State(ctx context.Context) (State, error) {
	h.refresh.Lock()
	defer h.refresh.Unlock()
	h.mu.Lock()
	stale := h.link != nil && time.Since(h.seen) > fresh
	h.mu.Unlock()
	if stale {
		if _, err := h.ask(ctx, Request{}); err != nil && !errors.Is(err, ErrOffline) {
			return State{}, err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return State{Connected: h.link != nil, Status: h.status}, nil
}

// Configure reports whether the VPS is about to restart. Without leave to restart it may return ErrNeedsRestart.
func (h *Hub) Configure(ctx context.Context, c Config, restart bool) (restarting bool, err error) {
	got, err := h.ask(ctx, Request{Config: &c, Restart: restart})
	if err == nil && got.NeedsRestart {
		err = ErrNeedsRestart
	}
	return got.Restarting, err
}

// Machine returns the latest reading of the Windows machine, or nil when there is none.
func (h *Hub) Machine() *Machine {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.machine
}

// MemoryCeiling is the most memory, in bytes, that Windows lets the VPS grow to. It is 0 when that is not known.
func (h *Hub) MemoryCeiling() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.status == nil {
		return 0
	}
	return uint64(h.status.MaxGB * (1 << 30))
}
