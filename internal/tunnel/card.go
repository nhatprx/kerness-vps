package tunnel

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	nic = 1
	// These are for all devices together, at all ports. See shares for what one device gets of them.
	mostConns = 512
	mostFast  = 32
	// surePlaces are for each device, also when the others have taken all.
	surePlaces = 8
	// The most bytes of a connection that wait here, for each direction. They take about twice as much memory. A fast
	// connection begins with the same, and gets more when the way is long and it moves much.
	waiting     = 128 << 10
	fastWaiting = 2 << 20
	// A connection asks for a fast place each time it has moved this much. Until the first time it cannot grow by much.
	moving = 32 << 10
	// A connection that was idle for this long lends its fast place to another one.
	idle = time.Second
	// stuck is how long nothing moves before what the device has not acknowledged looks lost.
	stuck = 3 * time.Second
	// quiet is longer than the pause between two questions of vps-connect, which starts over when their connection ends.
	quiet = 20 * time.Second
	// A connection this young does not make room, so that a device cannot begin thousands in a second. http.Server needs
	// half a second for each one that ended, and its memory for as long.
	young = time.Second
	// Each packet costs some 700 bytes besides what is in it, so a device must not ask for tiny ones.
	smallestPacket = 500
)

// card is the network card of the VPS inside the tunnel, with a network of its own behind it. Whoever has the key of a
// device gets here, also without a password. So a device cannot use up the memory, nor the places of the others.
type card struct {
	link   *channel.Endpoint
	stack  *stack.Stack
	events chan tun.Event
	ctx    context.Context
	end    context.CancelFunc

	open shares // the connections
	fast shares // those that may have more bytes waiting

	mu    sync.Mutex
	ports map[uint16]*listener
	conns map[*call]bool // each has a place in open
}

func newCard() (*card, error) {
	c := &card{link: channel.New(1024, mtu, ""), events: make(chan tun.Event, 1), ports: map[uint16]*listener{}, conns: map[*call]bool{}, open: shares{most: mostConns, sure: surePlaces}, fast: shares{most: mostFast}}
	c.ctx, c.end = context.WithCancel(context.Background())
	c.stack = stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, icmp.NewProtocol4},
		HandleLocal:        true, // for Answers
	})
	if err := c.connect(); err != nil {
		return nil, errors.Join(errors.New("The network of the tunnel: "+err.String()), c.Close())
	}
	c.events <- tun.EventUp
	return c, nil
}

func (c *card) connect() tcpip.Error {
	sack, moderate := tcpip.TCPSACKEnabled(true), tcpip.TCPModerateReceiveBufferOption(true)
	// A connection that ended keeps its place for this time. The usual minute is for packets that lose their way in the
	// internet, and WireGuard throws those away.
	after := tcpip.TCPTimeWaitTimeoutOption(time.Second)
	for _, option := range []tcpip.SettableTransportProtocolOption{
		&sack, &moderate, &after,
		&tcpip.TCPSendBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: waiting, Max: fastWaiting},
		&tcpip.TCPReceiveBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: waiting, Max: fastWaiting},
	} {
		if err := c.stack.SetTransportProtocolOption(tcp.ProtocolNumber, option); err != nil {
			return err
		}
	}
	if err := c.stack.CreateNIC(nic, c.link); err != nil {
		return err
	}
	own := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4(ServerIP.As4()).WithPrefix()}
	if err := c.stack.AddProtocolAddress(nic, own, stack.AddressProperties{}); err != nil {
		return err
	}
	c.stack.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nic}})
	c.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(c.stack, waiting, mostConns, c.tcp).HandlePacket)
	return nil
}

// shares are places that all devices have together.
type shares struct {
	most  int
	sure  int // for each device, also beyond most
	mu    sync.Mutex
	taken int
	of    map[tcpip.Address]int
}

// take gives a device one more place, unless it has as many as half of those that are free. So one device alone gets 171
// of 512, which is far more than a browser with many pages needs, and leaves the most for the others.
func (s *shares) take(device tcpip.Address) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.of[device] >= max(s.sure, (s.most-s.taken)/2) {
		return false
	}
	if s.of == nil {
		s.of = map[tcpip.Address]int{}
	}
	s.of[device]++
	s.taken++
	return true
}

func (s *shares) give(device tcpip.Address) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken--
	if s.of[device]--; s.of[device] == 0 {
		delete(s.of, device)
	}
}

// tcp has a goroutine of its own for each connection. It begins before the first answer to the device.
func (c *card) tcp(r *tcp.ForwarderRequest) {
	id, device := r.ID(), r.ID().RemoteAddress
	c.mu.Lock()
	l := c.ports[id.LocalPort]
	c.mu.Unlock()
	if l == nil || !c.open.take(device) && !c.makeRoom(device) {
		r.Complete(true)
		return
	}
	var queue waiter.Queue
	ep, err := r.CreateEndpoint(&queue)
	r.Complete(false)
	if err != nil {
		c.open.give(device)
		return
	}
	k := &call{TCPConn: gonet.NewTCPConn(&queue, ep), card: c, ep: ep.(*tcp.Endpoint), device: device, opened: time.Since(began)}
	k.used.Store(int64(k.opened))
	c.mu.Lock()
	c.conns[k] = true
	c.mu.Unlock()
	// After Close, what the device has not taken yet stays in memory, for as long as it likes. The place gets free only
	// when that is gone too.
	defer k.leave()
	if packet, err := ep.GetSockOptInt(tcpip.MaxSegOption); err != nil || packet < smallestPacket {
		ep.Abort()
		return
	}
	ep.SocketOptions().SetKeepAlive(true) // a device can vanish without a word
	select {
	case l.conns <- k:
	case <-l.closed:
		ep.Abort()
	}
}

// makeRoom gives the place of one connection of a device to a new one. A device that has lost its network or started again
// leaves many behind that nobody ends. The first to go is one that waits in vain for the device, or is over already, then
// the one that was silent for the longest. When all are in use, it is the newest, so that the others can go on.
func (c *card) makeRoom(device tcpip.Address) bool {
	c.mu.Lock()
	var last *call
	var most int
	for k := range c.conns {
		if k.device != device || time.Since(began)-k.opened < young {
			continue
		}
		rank := k.rank()
		isBefore := last != nil && k.used.Load() < last.used.Load()
		if rank == 0 {
			isBefore = last != nil && k.opened > last.opened
		}
		if last == nil || rank > most || rank == most && isBefore {
			last, most = k, rank
		}
	}
	delete(c.conns, last) // so the place is not given back
	c.mu.Unlock()
	if last != nil {
		last.ep.Abort() // its memory is free when this returns
	}
	return last != nil
}

// forget ends all connections of a device that was removed, also the half-open ones: the next device gets its address.
func (c *card) forget(device tcpip.Address) {
	for _, e := range append(c.stack.RegisteredEndpoints(), c.stack.CleanupEndpoints()...) {
		if e, ok := e.(*tcp.Endpoint); ok && e.Info().(*stack.TransportEndpointInfo).ID.RemoteAddress == device {
			e.Abort()
		}
	}
}

var began = time.Now() // not the time of day, which can jump

// call is a connection that a device began.
type call struct {
	*gonet.TCPConn
	card   *card
	ep     *tcp.Endpoint
	device tcpip.Address
	opened time.Duration // counted from began
	used   atomic.Int64  // when something moved, the same way
	moved  atomic.Int64

	// With the lock of the card:
	isFast   bool // it has a place in card.fast
	isCapped bool // it does not grow by itself any more
}

func (k *call) silent() time.Duration { return time.Since(began) - time.Duration(k.used.Load()) }

// rank is higher for one that is missed less.
func (k *call) rank() int {
	var info tcpip.TCPInfoOption
	_ = k.ep.GetSockOpt(&info)
	switch silent := k.silent(); {
	case tcp.EndpointState(info.State) == tcp.StateTimeWait || info.CcState == tcpip.RTORecovery && silent > stuck:
		return 2
	case silent > quiet:
		return 1
	}
	return 0
}

// leave waits for the end of a connection. The first event can be the begin of TIME-WAIT.
func (k *call) leave() {
	for k.ep.EndpointState() != tcp.StateClose && k.ep.EndpointState() != tcp.StateError {
		k.ep.Wait()
	}
	k.card.mu.Lock()
	defer k.card.mu.Unlock()
	if k.card.conns[k] {
		delete(k.card.conns, k)
		k.card.open.give(k.device)
	}
	if k.isFast {
		k.isFast = false
		k.card.fast.give(k.device)
	}
}

func (k *call) Read(b []byte) (int, error) {
	size, err := k.TCPConn.Read(b)
	k.count(size)
	return size, err
}

// Write takes small parts, so that count comes before much waits.
func (k *call) Write(b []byte) (total int, err error) {
	for {
		size, err := k.TCPConn.Write(b[:min(len(b), moving)])
		k.count(size)
		total += size
		if b = b[size:]; err != nil || len(b) == 0 {
			return total, err
		}
	}
}

func (k *call) count(size int) {
	if size <= 0 {
		return
	}
	k.used.Store(int64(time.Since(began)))
	if now := k.moved.Add(int64(size)); now/moving != (now-int64(size))/moving {
		k.card.hurry(k)
	}
}

// hurry makes a connection that moves much a fast one, or keeps it from growing.
func (c *card) hurry(k *call) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.conns[k] || k.isFast:
	case c.fast.take(k.device) || c.borrow(k.device):
		if k.isFast = true; k.isCapped {
			k.ep.SocketOptions().SetSendBufferSize(fastWaiting, true)
		}
	case !k.isCapped:
		k.cap()
	}
}

// borrow frees the fast place of a connection that is idle and holds little memory.
func (c *card) borrow(device tcpip.Address) bool {
	for k := range c.conns {
		if k.device != device || !k.isFast || k.silent() < idle {
			continue
		}
		// What came in the wrong order stays, and cannot be seen from here.
		if k.ep.SocketOptions().GetReceiveBufferSize() > waiting {
			continue
		}
		k.cap()
		if k.ep.Readiness(waiter.WritableEvents) == 0 { // more than that waits for the device
			k.ep.SocketOptions().SetSendBufferSize(fastWaiting, true)
			continue
		}
		k.isFast = false
		return true
	}
	return false
}

// cap sets the sizes, which also keeps them from growing.
func (k *call) cap() {
	k.isCapped = true
	k.ep.SocketOptions().SetSendBufferSize(waiting, true)
	k.ep.SocketOptions().SetReceiveBufferSize(waiting, true)
}

// passes tells whether a packet may go on. An honest device loses nothing by it, except pings in fragments. gVisor is not
// safe with fragments from others, see sound in package usernet, and it holds them in memory while they are not complete.
func passes(packet []byte) bool {
	if len(packet) < header.IPv4MinimumSize || packet[0]>>4 != header.IPv4Version {
		return false
	}
	ip := header.IPv4(packet)
	if ip.More() || ip.FragmentOffset() != 0 {
		return false
	}
	if ip.TransportProtocol() == header.ICMPv4ProtocolNumber {
		// The others are about connections. "Packets are too big for this way" would make them tiny.
		icmp := header.ICMPv4(packet[min(int(ip.HeaderLength()), len(packet)):])
		return len(icmp) >= header.ICMPv4MinimumSize && icmp.Type() == header.ICMPv4Echo
	}
	return true
}

func (c *card) Write(packets [][]byte, offset int) (int, error) {
	for _, p := range packets {
		if p = p[offset:]; passes(p) {
			packet := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(p)})
			c.link.InjectInbound(header.IPv4ProtocolNumber, packet)
			packet.DecRef()
		}
	}
	return len(packets), nil
}

func (c *card) Read(packets [][]byte, sizes []int, offset int) (int, error) {
	p := c.link.ReadContext(c.ctx)
	if p == nil {
		return 0, os.ErrClosed
	}
	defer p.DecRef()
	v := p.ToView()
	defer v.Release()
	sizes[0] = copy(packets[0][offset:], v.AsSlice())
	return 1, nil
}

func (c *card) Close() error {
	c.end()
	c.mu.Lock()
	for _, l := range c.ports {
		l.close()
	}
	c.mu.Unlock()
	c.stack.RemoveNIC(nic)
	c.stack.Close()
	c.link.Close()
	close(c.events)
	return nil
}

func (c *card) File() *os.File           { return nil }
func (c *card) MTU() (int, error)        { return mtu, nil }
func (c *card) Name() (string, error)    { return "tunnel", nil }
func (c *card) Events() <-chan tun.Event { return c.events }
func (c *card) BatchSize() int           { return 1 }

// listener has the connections to one port. No socket is opened on the VPS itself.
type listener struct {
	card   *card
	port   uint16
	conns  chan net.Conn
	closed chan struct{}
	close  func()
}

func (c *card) listen(port uint16) (net.Listener, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ports[port] != nil || c.ctx.Err() != nil {
		return nil, &net.OpError{Op: "listen", Net: "tcp", Addr: addressOf(port), Err: net.ErrClosed}
	}
	l := &listener{card: c, port: port, conns: make(chan net.Conn), closed: make(chan struct{})}
	l.close = sync.OnceFunc(func() { close(l.closed) })
	c.ports[port] = l
	return l, nil
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: l.Addr(), Err: net.ErrClosed}
	}
}

func (l *listener) Close() error {
	l.close()
	l.card.mu.Lock()
	defer l.card.mu.Unlock()
	if l.card.ports[l.port] == l {
		delete(l.card.ports, l.port)
	}
	return nil
}

func (l *listener) Addr() net.Addr { return addressOf(l.port) }

func addressOf(port uint16) *net.TCPAddr {
	return &net.TCPAddr{IP: ServerIP.AsSlice(), Port: int(port)}
}

// dial is for the dashboard itself, to ask whether it answers.
func (c *card) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return gonet.DialContextTCP(ctx, c.stack, tcpip.FullAddress{NIC: nic, Addr: tcpip.AddrFrom4(ServerIP.As4()), Port: httpPort}, ipv4.ProtocolNumber)
}
