// Package usernet is the network card of a VPS on Linux and macOS. The other end of the cable is this program:
// connections that the VPS makes leave the computer as connections of this program, and one UDP port of the computer
// leads to the VPS. So it needs no rights, changes nothing in the network settings of the computer, and is gone when
// the program ends.
//
// The VPS has a fixed address, and is the only one that can be reached at it. It is IPv4 only.
package usernet

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/link/ethernet"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// Only the VPS and this program see these addresses, so every VPS has the same ones.
var (
	Subnet  = netip.MustParsePrefix("10.213.76.0/24")
	Gateway = netip.MustParseAddr("10.213.76.1") // also its name server
	VPS     = netip.MustParseAddr("10.213.76.2")
)

const (
	mtu      = 1500
	nic      = 1
	dialTime = 30 * time.Second
	waiting  = 128 << 10 // the most bytes of a connection over TCP that wait here, for each direction
	pieces   = 96        // and the most writes to the VPS that they may consist of, see pour
)

var gateway = tcpip.AddrFrom4(Gateway.As4())

// Config says what the VPS is connected to.
type Config struct {
	Outside  *net.UDPConn          // the UDP port of this computer
	Inside   uint16                // the port of the VPS that it leads to
	Resolver func() string         // host:port of a name server. nil: the one of this computer
	Allowed  func(netip.Addr) bool // where the VPS may go. nil: Allowed
}

// limits keep a VPS that was taken over, or strangers at the port, from using up the computer.
type limits struct {
	callers int // conversations from outside
	flows   int // conversations over UDP that the VPS began
	conns   int // connections over TCP that the VPS made. Each can hold some 500 KB at worst

	unanswered time.Duration // the end of a conversation without an answer
	idle       time.Duration // the end of one with an answer, when nothing more is said
}

var usual = limits{callers: 1024, flows: 4096, conns: 2048, unanswered: 10 * time.Second, idle: 3 * time.Minute}

type network struct {
	Config
	limits
	ctx     context.Context
	stack   *stack.Stack
	conns   chan struct{} // holds one entry for each connection over TCP
	callers table[netip.AddrPort]
	flows   table[stack.TransportEndpointID]

	mu     sync.Mutex
	silent time.Time
}

// Run passes traffic until ctx ends or the link breaks. It closes the link and c.Outside before it returns.
func Run(ctx context.Context, link Link, c Config) error { return run(ctx, link, c, usual) }

func run(ctx context.Context, link Link, c Config, l limits) error {
	defer link.Close()
	defer c.Outside.Close()
	if c.Resolver == nil {
		c.Resolver = Resolver
	}
	if c.Allowed == nil {
		c.Allowed = Allowed
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	n := &network{Config: c, limits: l, ctx: ctx, conns: make(chan struct{}, l.conns)}
	n.callers.most, n.flows.most = l.callers, l.flows

	card := channel.New(1024, mtu, "\x52\x54\x00\x4d\x00\x01")
	defer card.Close()
	// The frames come from the memory of this computer. Nothing damages them on the way, and a hypervisor may leave out the
	// checksums for that reason.
	card.LinkEPCapabilities = stack.CapabilityResolutionRequired | stack.CapabilityRXChecksumOffload
	if err := n.connect(card); err != nil {
		return fmt.Errorf("the network of the VPS: %s", err)
	}
	defer n.stack.Close()
	defer n.stack.RemoveNIC(nic)

	go func() {
		cancel(fmt.Errorf("the network card of the VPS: %w", send(ctx, link, card)))
	}()
	go func() {
		cancel(fmt.Errorf("the network card of the VPS: %w", receive(link, card)))
	}()
	go n.lead()
	<-ctx.Done()
	return context.Cause(ctx)
}

func (n *network) connect(card *channel.Endpoint) tcpip.Error {
	n.stack = stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
	})
	sack, moderate := tcpip.TCPSACKEnabled(true), tcpip.TCPModerateReceiveBufferOption(true)
	n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &moderate)
	// Not RACK, the usual way of gVisor to find out what was lost: with it, one in some thousand connections stopped for
	// ever when many of them were busy at once. SACK alone is faster here as well.
	noRACK := tcpip.TCPRecovery(0)
	n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &noRACK)
	// gVisor would keep up to 4 MB for each direction. That is for long ways, and this cable is short.
	n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPSendBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: waiting, Max: waiting})
	n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPReceiveBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: waiting, Max: waiting})
	// Nor can an old packet turn up after a minute. A connection that ended keeps its place for this time, see tcp.
	after := tcpip.TCPTimeWaitTimeoutOption(time.Second)
	n.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &after)
	if err := n.stack.CreateNIC(nic, ethernet.NewWithNetworkMTU(card)); err != nil {
		return err
	}
	own := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddressWithPrefix{Address: gateway, PrefixLen: Subnet.Bits()}}
	if err := n.stack.AddProtocolAddress(nic, own, stack.AddressProperties{}); err != nil {
		return err
	}
	n.stack.SetPromiscuousMode(nic, true) // so that packets to every address end up here
	n.stack.SetSpoofing(nic, true)        // and are answered in its name
	n.stack.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nic}})
	n.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(n.stack, waiting, 1024, n.tcp).HandlePacket)
	n.stack.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(n.stack, n.udp).HandlePacket)
	// Without this, a ping to any address in the world would be answered from here. Only the gateway answers.
	n.stack.SetTransportProtocolHandler(icmp.ProtocolNumber4, func(id stack.TransportEndpointID, _ *stack.PacketBuffer) bool {
		return id.LocalAddress != gateway
	})
	return nil
}

func send(ctx context.Context, link Link, card *channel.Endpoint) error {
	for {
		p := card.ReadContext(ctx)
		if p == nil {
			return ctx.Err()
		}
		v := p.ToView()
		err := link.Write(v.AsSlice())
		v.Release()
		p.DecRef()
		if err != nil {
			return err
		}
	}
}

func receive(link Link, card *channel.Endpoint) error {
	frame := make([]byte, longest)
	for {
		size, err := link.Read(frame)
		if err != nil {
			return err
		}
		good := sound(frame[:size])
		if good == nil {
			continue
		}
		p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(good)})
		card.InjectInbound(header.Ethernet(good).Type(), p)
		p.DecRef()
	}
}

// sound is the part of a frame that may go on, or nil. An honest VPS loses nothing by it, except pings in
// fragments. One that was taken over could otherwise use far more memory than gVisor counts, or crash this program.
func sound(frame []byte) []byte {
	if len(frame) < header.EthernetMinimumSize || len(frame) > header.EthernetMinimumSize+mtu {
		return nil
	}
	ip := header.IPv4(frame[header.EthernetMinimumSize:])
	if header.Ethernet(frame).Type() != header.IPv4ProtocolNumber || len(ip) < header.IPv4MinimumSize {
		return frame
	}
	// What comes after the packet would stay in memory with it.
	if size := int(ip.TotalLength()); size < len(ip) {
		ip = ip[:size]
	}
	// "Packets are too big for this cable" is never true here, and would make gVisor send single bytes. A message in
	// fragments could hide that.
	if len(ip) >= header.IPv4MinimumSize && ip.TransportProtocol() == header.ICMPv4ProtocolNumber {
		if ip.More() || ip.FragmentOffset() != 0 {
			return nil
		}
		icmp := header.ICMPv4(ip[min(int(ip.HeaderLength()), len(ip)):])
		if len(icmp) < header.ICMPv4MinimumSize || icmp.Type() == header.ICMPv4DstUnreachable && icmp.Code() == header.ICMPv4FragmentationNeeded {
			return nil
		}
	}
	// gVisor joins a header of TCP that comes in pieces, and then reads the memory of a piece that it has given back. When
	// another packet is there by then, this program can crash. With the MTU of this
	// cable nobody honest cuts a header. A far smaller one, such as 68, has no room for the longest.
	if len(ip) >= header.IPv4MinimumSize && ip.TransportProtocol() == header.TCPProtocolNumber && ip.More() && ip.FragmentOffset() == 0 {
		tcp := header.TCP(ip[min(int(ip.HeaderLength()), len(ip)):])
		if len(tcp) < header.TCPMinimumSize || len(tcp) < int(tcp.DataOffset()) {
			return nil
		}
	}
	return frame[:header.EthernetMinimumSize+len(ip)]
}

// target is where a packet of the VPS really goes, or "" when it may not go there.
func (n *network) target(id stack.TransportEndpointID) string {
	if id.LocalAddress == gateway && id.LocalPort == 53 {
		return n.Resolver()
	}
	to := netip.AddrPortFrom(netip.AddrFrom4(id.LocalAddress.As4()), id.LocalPort)
	// Our own addresses mean nothing outside: another network of the same name would answer.
	if Subnet.Contains(to.Addr()) || !n.Allowed(to.Addr()) {
		return ""
	}
	return to.String()
}

// say writes at most one line in a minute, because the VPS and strangers decide how often there is something to say.
func (n *network) say(format string, a ...any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if now := time.Now(); now.After(n.silent) {
		n.silent = now.Add(time.Minute)
		log.Printf(format, a...)
	}
}

// tcp has a goroutine of its own for each connection.
func (n *network) tcp(r *tcp.ForwarderRequest) {
	select {
	case n.conns <- struct{}{}:
		defer func() { <-n.conns }()
	default:
		n.say("The VPS has %d connections open. New ones are refused.", cap(n.conns))
		r.Complete(true)
		return
	}
	to := n.target(r.ID())
	if to == "" {
		r.Complete(true)
		return
	}
	// The VPS gets its answer after the other side has given one, so that "refused" is refused there too.
	dialer := net.Dialer{Timeout: dialTime}
	conn, err := dialer.DialContext(n.ctx, "tcp", to)
	if err != nil {
		r.Complete(true)
		return
	}
	out := conn.(*net.TCPConn)
	defer out.Close()
	var queue waiter.Queue
	ep, failed := r.CreateEndpoint(&queue)
	r.Complete(false)
	if failed != nil {
		return
	}
	ep.SocketOptions().SetKeepAlive(true)
	// A connection that broke has to look broken on the other side as well. A normal end would make half a file look whole.
	cut := func() {
		_ = out.SetLinger(0)
		out.Close()
		ep.Abort()
	}
	defer context.AfterFunc(n.ctx, cut)()

	in := gonet.NewTCPConn(&queue, ep)
	// What the VPS has not taken yet stays in memory after Close, for as long as it likes. The place gets free only when
	// that is gone too. Otherwise many short connections, one after the other, could fill the memory of this computer.
	defer ep.(*tcp.Endpoint).Wait()
	defer in.Close()
	var both sync.WaitGroup
	pass := func(to interface{ CloseWrite() error }, copied error) {
		if copied != nil {
			cut()
			return
		}
		_ = to.CloseWrite()
	}
	both.Go(func() {
		_, err := io.Copy(out, in)
		pass(out, err)
	})
	both.Go(func() { pass(in, pour(in, ep, out)) })
	both.Wait()
	out.Close() // only the VPS still has something to take
}

// pour is io.Copy to the VPS, with a limit that holds. gVisor counts only the bytes that wait for the VPS. But it keeps
// every write apart, and every packet that has no answer yet, and each of them costs some 700 bytes more. Somebody who
// sends single bytes to a VPS that takes none could fill 90 MB with one connection.
//
// So the room for bytes is never more than the last writes had together. Then what waits is at most those writes.
func pour(to *gonet.TCPConn, ep tcpip.Endpoint, from io.Reader) error {
	// The VPS chooses how much fits into a packet, down to a few bytes.
	packet, _ := ep.GetSockOptInt(tcpip.MaxSegOption)
	most := min(waiting, pieces*packet)
	var last [pieces]int
	room := 0
	b := make([]byte, 32<<10)
	for i := 0; ; i = (i + 1) % pieces {
		size, err := from.Read(b)
		if size > 0 {
			room += size - last[i]
			last[i] = size
			ep.SocketOptions().SetSendBufferSize(int64(min(most, room)), true)
			if _, err := to.Write(b[:size]); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}
