package usernet

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// A flow is one conversation over UDP. UDP knows no end, so silence has to tell.
type flow struct {
	limits
	close    func()
	last     atomic.Int64 // when something was said, counted from start
	answered atomic.Bool

	// Only for callers from outside:
	ep   tcpip.Endpoint
	same atomic.Pointer[[]byte] // see sameAddress
}

func (l limits) flow(close func()) *flow {
	f := &flow{limits: l, close: close}
	f.touch()
	return f
}

var start = time.Now() // not the time of day, which can jump

func (f *flow) touch() { f.last.Store(int64(time.Since(start))) }

func (f *flow) end() time.Time {
	wait := f.unanswered
	if f.answered.Load() {
		wait = f.idle
	}
	return start.Add(time.Duration(f.last.Load()) + wait)
}

// Pooled, because strangers can start thousands of flows in a second.
var buffers = sync.Pool{New: func() any { return new([65536]byte) }}

// answers passes on what comes back, until the flow is over.
func (f *flow) answers(from net.Conn, to func([]byte)) {
	b := buffers.Get().(*[65536]byte)
	defer buffers.Put(b)
	for {
		_ = from.SetReadDeadline(f.end())
		size, err := from.Read(b[:])
		if err != nil {
			var late net.Error
			if errors.As(err, &late) && late.Timeout() && time.Now().Before(f.end()) {
				continue // the other direction is still in use
			}
			return
		}
		f.answered.Store(true)
		f.touch()
		to(b[:size])
	}
}

// table holds the flows of one direction. When it is full, a new one takes the place of another.
type table[K comparable] struct {
	most  int
	mu    sync.Mutex
	flows map[K]*flow
}

func (t *table[K]) get(k K) *flow {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.flows[k]
}

// add tells whether another flow had to go.
func (t *table[K]) add(k K, f *flow) (full bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.flows == nil {
		t.flows = map[K]*flow{}
	}
	if len(t.flows) >= t.most {
		full = true
		t.evict()
	}
	t.flows[k] = f
	return full
}

// evict ends the oldest flow without an answer. Anybody can start one of those, without a key of WireGuard, so they have
// no claim to a place. When all have an answer, the one goes that has been silent for longest.
func (t *table[K]) evict() {
	var worst *flow
	var at K
	for k, f := range t.flows {
		if worst == nil || (f.answered.Load() == worst.answered.Load() && f.last.Load() < worst.last.Load()) ||
			(!f.answered.Load() && worst.answered.Load()) {
			worst, at = f, k
		}
	}
	delete(t.flows, at)
	worst.close()
}

func (t *table[K]) remove(k K, f *flow) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.flows[k] == f { // and not already a later one of the same name
		delete(t.flows, k)
	}
}

// udp begins a flow of the VPS. false tells the VPS that nobody is there.
func (n *network) udp(r *udp.ForwarderRequest) bool {
	to := n.target(r.ID())
	if to == "" {
		return false
	}
	dialer := net.Dialer{Control: noBroadcast}
	out, err := dialer.Dial("udp", to)
	if err != nil {
		return false
	}
	var queue waiter.Queue
	ep, failed := r.CreateEndpoint(&queue)
	if failed != nil {
		out.Close()
		return true
	}
	in := gonet.NewUDPConn(&queue, ep)
	f := n.limits.flow(func() { in.Close(); out.Close() })
	if n.flows.add(r.ID(), f) {
		n.say("The VPS talks to %d others over UDP at the same time. The oldest conversations end.", n.flows.most)
	}
	go func() {
		defer n.flows.remove(r.ID(), f)
		defer f.close()
		f.answers(out, func(b []byte) { _, _ = in.Write(b) })
	}()
	go func() {
		defer f.close()
		b := buffers.Get().(*[65536]byte)
		defer buffers.Put(b)
		for {
			size, err := in.Read(b[:])
			if err != nil {
				return
			}
			f.touch()
			_, _ = out.Write(b[:size]) // a packet can get lost
		}
	}()
	return true
}

// lead brings packets from outside to one port of the VPS, which sees each caller as a port of the gateway.
func (n *network) lead() {
	// A computer with several addresses, such as cable and Wi-Fi, has to answer from the one that was asked: a router
	// throws away the others. Where that cannot be found out, the system chooses.
	_ = ipv4.NewPacketConn(n.Outside).SetControlMessage(ipv4.FlagDst, true)
	_ = ipv6.NewPacketConn(n.Outside).SetControlMessage(ipv6.FlagDst, true)
	// Room for a burst. The system may give less.
	_ = n.Outside.SetReadBuffer(4 << 20)
	b, extra := make([]byte, 65536), make([]byte, 256)
	for {
		size, more, _, from, err := n.Outside.ReadMsgUDPAddrPort(b, extra)
		if err != nil {
			if n.ctx.Err() != nil {
				return
			}
			n.say("The port for the VPS: %s", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		same := sameAddress(extra[:more])
		f := n.callers.get(from)
		if f == nil {
			if f, err = n.caller(from, same); err != nil {
				if n.ctx.Err() != nil {
					return
				}
				n.say("A device could not be led to the VPS: %s", err)
				continue
			}
		}
		f.same.Store(&same)
		var r bytes.Reader
		r.Reset(b[:size])
		// This never waits, so a VPS that is stuck or still starting holds up nobody here.
		_, _ = f.ep.Write(&r, tcpip.WriteOptions{})
	}
}

func (n *network) caller(from netip.AddrPort, same []byte) (*flow, error) {
	var queue waiter.Queue
	ep, failed := n.stack.NewEndpoint(udp.ProtocolNumber, header.IPv4ProtocolNumber, &queue)
	if failed != nil {
		return nil, errors.New(failed.String())
	}
	failed = ep.Bind(tcpip.FullAddress{NIC: nic, Addr: gateway})
	if failed == nil {
		failed = ep.Connect(tcpip.FullAddress{NIC: nic, Addr: tcpip.AddrFrom4(VPS.As4()), Port: n.Inside})
	}
	if failed != nil {
		ep.Close()
		return nil, errors.New(failed.String())
	}
	f := n.limits.flow(ep.Close)
	f.ep = ep
	f.same.Store(&same)
	if n.callers.add(from, f) {
		n.say("%d callers at the port for the VPS. The ones without an answer have to go.", n.callers.most)
	}
	go func() {
		defer n.callers.remove(from, f)
		defer f.close()
		f.answers(gonet.NewUDPConn(&queue, ep), func(b []byte) {
			if same := *f.same.Load(); len(same) > 0 {
				if _, _, err := n.Outside.WriteMsgUDPAddrPort(b, same, from); err == nil {
					return
				} // this computer may have lost that address since
			}
			_, _, _ = n.Outside.WriteMsgUDPAddrPort(b, nil, from)
		})
	}()
	return f, nil
}

// sameAddress makes, from what came with a packet, what has to go with the answer: the address that it was sent to.
func sameAddress(extra []byte) []byte {
	var v4 ipv4.ControlMessage
	var v6 ipv6.ControlMessage
	if v4.Parse(extra) == nil && v4.Dst != nil {
		return (&ipv4.ControlMessage{Src: v4.Dst}).Marshal()
	}
	if v6.Parse(extra) == nil && v6.Dst.To4() != nil { // IPv4 at a port for both
		return (&ipv4.ControlMessage{Src: v6.Dst}).Marshal()
	}
	return (&ipv6.ControlMessage{Src: v6.Dst}).Marshal()
}
