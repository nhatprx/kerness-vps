package tunnel

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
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
}

func newCard() (*card, error) {
	c := &card{link: channel.New(1024, mtu, ""), events: make(chan tun.Event, 1), ports: map[uint16]*listener{}, open: shares{most: mostConns, sure: surePlaces}, fast: shares{most: mostFast}}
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
	c.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(c.stack, 0, mostConns, c.tcp).HandlePacket)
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
	if l == nil || !c.open.take(device) {
		r.Complete(true)
		return
	}
	defer c.open.give(device)
	var queue waiter.Queue
	ep, err := r.CreateEndpoint(&queue)
	r.Complete(false)
	if err != nil {
		return
	}
	if c.fast.take(device) {
		defer c.fast.give(device)
	} else { // to set a size also keeps it from growing
		ep.SocketOptions().SetSendBufferSize(waiting, true)
		ep.SocketOptions().SetReceiveBufferSize(waiting, true)
	}
	// After Close, what the device has not taken yet stays in memory, for as long as it likes. The place gets free only
	// when that is gone too.
	defer ep.(*tcp.Endpoint).Wait()
	if packet, err := ep.GetSockOptInt(tcpip.MaxSegOption); err != nil || packet < smallestPacket {
		ep.Abort()
		return
	}
	ep.SocketOptions().SetKeepAlive(true) // a device can vanish without a word
	select {
	case l.conns <- gonet.NewTCPConn(&queue, ep):
	case <-l.closed:
		ep.Abort()
	}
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
