// Package host is the VPS's side of its talk with the agent on the computer that runs the VPS. Both ends can be of different
// versions, so fields of messages may be added, but not changed.
package host

import (
	"context"
	"errors"
	"log"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"vps-control/internal/tunnel"
)

// Path is where the agent connects.
const Path = "/agent"

// Config is the share of the computer that the VPS may use.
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

	// An agent from before version 1.0.0 leaves out all of these.

	OS          string `json:"os,omitempty"`          // of the computer: "windows", "linux" or "macos"
	FixedMemory bool   `json:"fixedMemory,omitempty"` // the VPS always has all of its memory, so MinGB is MaxGB
	// Addresses are where the VPS answers in the home network, as IP:PORT. Without any, it has an address of its own there.
	Addresses []string      `json:"addresses,omitempty"`
	Version   string        `json:"version"`          // of the agent; "" when it was built for development
	CanUpdate bool          `json:"canUpdate"`        // the computer can update its programs when it is asked to
	Update    *UpdateStatus `json:"update,omitempty"` // the last time that it did
	// Whole says that this computer is the VPS itself, so nobody can give it another share. Since version 1.2.0.
	Whole bool `json:"whole,omitempty"`
}

// UpdateStatus is how far the last update of the programs on the computer came. The stages are those of update.Status.
type UpdateStatus struct {
	Stage   string `json:"stage"`
	Version string `json:"version"`
	From    string `json:"from"`
	Error   string `json:"error,omitempty"`
	At      int64  `json:"at"` // in milliseconds
}

// Request goes from the VPS to the agent. Without a Config or Update it only asks for the status, and that is also what an
// agent answers that does not know a field.
type Request struct {
	ID      int64   `json:"id"`
	Config  *Config `json:"config,omitempty"`
	Restart bool    `json:"restart,omitempty"` // the VPS may be shut down and started for this change
	// Update asks the computer to look for a new version of its programs. The VPS cannot say which one, or from where:
	// it must not be able to choose what runs there.
	Update bool `json:"update,omitempty"`

	// These two want no answer, and have the ID 0. An agent from before version 1.0.1 answers them with its status.

	Owner     *Owner     `json:"owner,omitempty"` // when the agent connects, and whenever it changes
	OrderDone *OrderDone `json:"orderDone,omitempty"`

	Guest *Guest `json:"guest,omitempty"` // only for an agent that wants it. It wants no answer either
}

// Reply answers a Request. The agent also sends replies with ID 0 on its own: a status when it connects, readings of the machine,
// and the result of a change that restarted the VPS, and with it this dashboard.
type Reply struct {
	ID           int64    `json:"id"`
	Status       *Status  `json:"status,omitempty"`
	NeedsRestart bool     `json:"needsRestart,omitempty"`
	Restarting   bool     `json:"restarting,omitempty"`
	Updating     bool     `json:"updating,omitempty"` // the update has started. Its result comes with a later Status
	Error        string   `json:"error,omitempty"`
	Notice       string   `json:"notice,omitempty"`
	Machine      *Machine `json:"machine,omitempty"`
	Order        *Order   `json:"order,omitempty"`      // the VPS answers it with an OrderDone
	WantsGuest   bool     `json:"wantsGuest,omitempty"` // the VPS may send how busy it is, every few seconds
}

var (
	ErrNeedsRestart = errors.New("For this change, the VPS must shut down and start again")
	ErrOffline      = errors.New("The computer that runs the VPS is not connected")
	ErrNoUpdater    = errors.New("Open the newest installer once on the computer that runs the VPS. After that, updates work from here")
)

const (
	fresh         = 5 * time.Second
	answerWithin  = 90 * time.Second // PowerShell can be slow on a busy computer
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

	owner *Owner // what the agent should know. nil until SetOwner
	obey  func(ctx context.Context, o Order) error

	// home has no part in mu, which is held while a status is saved. The tunnel asks for it while no device can come in.
	home atomic.Pointer[[]string]
}

type link struct {
	conn    *websocket.Conn
	nextID  int64
	waiting map[int64]chan Reply
	closed  chan struct{}

	wantsGuest bool        // guarded by mu of the hub
	isSending  atomic.Bool // of a Guest

	telling sync.Mutex // held while the owner is sent, so that the newest one is the last
	told    *Owner
	obeying sync.Mutex // one order at a time
}

// Memory keeps the last status across restarts of the dashboard, which happen whenever the VPS restarts.
type Memory interface {
	Host(status any) error
	SetHost(status any) error
}

// NewHub reports the results of past changes to notice.
func NewHub(memory Memory, notice func(message string, ok bool)) (*Hub, error) {
	h := &Hub{notice: notice, memory: memory}
	err := memory.Host(&h.status)
	if h.status != nil {
		h.home.Store(&h.status.Addresses)
	}
	return h, err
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
	go h.tell(ctx, l)
	for {
		var r Reply
		if err := wsjson.Read(ctx, conn, &r); err != nil {
			return
		}
		h.receive(l, r)
		if r.Order != nil {
			go h.carryOut(ctx, l, *r.Order)
		}
	}
}

// Obey has to come before the first Serve. do decides whether an order counts: the agent that brings it is not trusted.
func (h *Hub) Obey(do func(ctx context.Context, o Order) error) { h.obey = do }

// SetOwner tells the agent about the owner, now when it is connected, and whenever it connects.
func (h *Hub) SetOwner(o Owner) {
	h.mu.Lock()
	isNews := h.owner == nil || !reflect.DeepEqual(*h.owner, o)
	if isNews {
		h.owner = &o
	}
	l := h.link
	h.mu.Unlock()
	if isNews && l != nil {
		go h.tell(context.Background(), l)
	}
}

// tell sends the owner of now, unless the agent knows it.
func (h *Hub) tell(ctx context.Context, l *link) {
	l.telling.Lock()
	defer l.telling.Unlock()
	h.mu.Lock()
	now := h.owner
	h.mu.Unlock()
	if now == nil || now == l.told {
		return
	}
	if send(ctx, l, Request{Owner: now}) == nil {
		l.told = now
	}
}

// SetGuest passes on how busy the VPS is, to an agent that knows what that is: an older one would ask Hyper-V each time. It does
// not wait, and leaves one out when the one before is still on its way.
func (h *Hub) SetGuest(g Guest) {
	h.mu.Lock()
	l := h.link
	wants := l != nil && l.wantsGuest
	h.mu.Unlock()
	if !wants || !l.isSending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer l.isSending.Store(false)
		_ = send(context.Background(), l, Request{Guest: &g})
	}()
}

func send(ctx context.Context, l *link, r Request) error {
	ctx, cancel := context.WithTimeout(ctx, pongWithin)
	defer cancel()
	return wsjson.Write(ctx, l.conn, r)
}

// carryOut goes on when the connection ends: nobody should have to guess whether half of an order was done.
func (h *Hub) carryOut(ctx context.Context, l *link, o Order) {
	done := OrderDone{ID: o.ID}
	switch {
	case h.obey == nil:
		done.Error = "This VPS takes no orders"
	case !l.obeying.TryLock():
		done.Error = "The VPS is still busy with another order. Try again in a moment"
	default:
		if err := h.obey(context.WithoutCancel(ctx), o); err != nil {
			done.Error = err.Error()
		}
		l.obeying.Unlock()
	}
	h.tell(ctx, l) // first: whoever sees the answer may need the next challenge
	_ = send(ctx, l, Request{OrderDone: &done})
}

func (h *Hub) receive(l *link, r Reply) {
	h.mu.Lock()
	l.wantsGuest = l.wantsGuest || r.WantsGuest
	if r.Status != nil {
		r.Status.Addresses = tunnel.HomeAddresses(r.Status.Addresses)
		h.status, h.seen = r.Status, time.Now()
		h.home.Store(&r.Status.Addresses)
		if err := h.memory.SetHost(r.Status); err != nil {
			log.Printf("Could not save the status of the computer that runs the VPS: %v", err)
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
		return Reply{}, errors.New("The computer that runs the VPS did not answer in time")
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

// UpdatePrograms makes the computer look for a new version of its programs, and does not wait for the end.
func (h *Hub) UpdatePrograms(ctx context.Context) error {
	got, err := h.ask(ctx, Request{Update: true})
	if err == nil && !got.Updating {
		err = ErrNoUpdater
	}
	return err
}

// Programs are those on the computer that runs the VPS.
type Programs struct {
	IsConnected bool          `json:"isConnected"`
	Version     string        `json:"version"` // "" when it is not known
	CanUpdate   bool          `json:"canUpdate"`
	Run         *UpdateStatus `json:"run"`
}

// Programs returns what the agent told last, without asking it: it tells by itself when something changes. It is nil when
// there never was an agent.
func (h *Hub) Programs() *Programs {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.status == nil {
		return nil
	}
	return &Programs{IsConnected: h.link != nil, Version: h.status.Version, CanUpdate: h.status.CanUpdate, Run: h.status.Update}
}

// Addresses are where devices at home reach the VPS, when it has no address of its own there. They are also known while the
// agent is not connected.
func (h *Hub) Addresses() []string {
	if home := h.home.Load(); home != nil {
		return *home
	}
	return nil
}

// Machine returns the latest reading of the computer, or nil when there is none.
func (h *Hub) Machine() *Machine {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.machine
}

// MemoryCeiling is the most memory, in bytes, that the VPS can grow to. It is 0 when that is not known.
func (h *Hub) MemoryCeiling() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.status == nil {
		return 0
	}
	return uint64(h.status.MaxGB * (1 << 30))
}
