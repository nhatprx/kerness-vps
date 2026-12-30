package usernet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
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

// Nothing here listens on another address than 127.0.0.1, because Windows would ask its owner about that. Programs of the
// VPS reach it as the name server of the gateway, which is the only way there.

const wait = 10 * time.Second

// guest is a small VPS without a machine: its side of the network card.
func guest(t testing.TB, link Link) *stack.Stack {
	card := channel.New(1024, mtu, "\x52\x54\x00\x4d\x01\x01")
	card.LinkEPCapabilities = stack.CapabilityResolutionRequired
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
	})
	sack := tcpip.TCPSACKEnabled(true)
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	noRACK := tcpip.TCPRecovery(0) // as in connect
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &noRACK)
	s.CreateNIC(nic, ethernet.NewWithNetworkMTU(card))
	s.AddProtocolAddress(nic, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: tcpip.AddrFrom4(VPS.As4()), PrefixLen: Subnet.Bits()}}, stack.AddressProperties{})
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, Gateway: gateway, NIC: nic}})
	go send(t.Context(), link, card)
	go receive(link, card)
	t.Cleanup(func() { link.Close(); s.RemoveNIC(nic); s.Close() })
	return s
}

func at(address string) *tcpip.FullAddress {
	a := netip.MustParseAddrPort(address)
	return &tcpip.FullAddress{NIC: nic, Addr: tcpip.AddrFrom4(a.Addr().As4()), Port: a.Port()}
}

func nowhere(netip.Addr) bool { return false }

type running struct {
	*stack.Stack
	at   string // the port for the VPS
	stop func() // waits for the end
	end  chan error
}

func begin(t testing.TB, c Config, l limits) *running {
	ours, theirs := net.Pipe()
	return startOn(t, Stream(ours), Stream(theirs), c, l)
}

func startOn(t testing.TB, ours, theirs Link, c Config, l limits) *running {
	if c.Outside == nil {
		c.Outside = listenUDP(t)
	}
	c.Inside = 51820
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{at: c.Outside.LocalAddr().String(), end: make(chan error, 1)}
	go func() { r.end <- run(ctx, ours, c, l) }()
	r.stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-r.end:
			r.end <- err
		case <-time.After(wait):
			t.Error("Run did not end")
		}
	})
	t.Cleanup(r.stop)
	r.Stack = guest(t, theirs)
	return r
}

func listenUDP(t testing.TB) *net.UDPConn {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// listenTCP serves each connection, and is the name server that it returns.
func listenTCP(t testing.TB, serve func(*net.TCPConn)) func() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c.(*net.TCPConn))
		}
	}()
	return l.Addr().String
}

func (r *running) dial(t testing.TB, to string) (*gonet.TCPConn, error) {
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	c, err := gonet.DialContextTCP(ctx, r.Stack, *at(to), ipv4.ProtocolNumber)
	if err == nil {
		_ = c.SetDeadline(time.Now().Add(wait))
	}
	return c, err
}

func (r *running) mustDial(t testing.TB) *gonet.TCPConn {
	t.Helper()
	c, err := r.dial(t, "10.213.76.1:53")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// wireGuard stands for WireGuard in the VPS: it answers in capitals, and is silent to those without a key. seen gets the
// port of the gateway of everybody who said something.
func (r *running) wireGuard(t testing.TB) (seen func() map[int]int) {
	c, err := gonet.DialUDP(r.Stack, at("10.213.76.2:51820"), nil, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	ports := map[int]int{}
	go func() {
		b := make([]byte, 65536)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			mu.Lock()
			ports[from.(*net.UDPAddr).Port]++
			mu.Unlock()
			if string(b[:n]) != "junk" {
				c.WriteTo(bytes.ToUpper(b[:n]), from)
			}
		}
	}()
	return func() map[int]int {
		mu.Lock()
		defer mu.Unlock()
		copy := map[int]int{}
		for k, v := range ports {
			copy[k] = v
		}
		return copy
	}
}

func call(t testing.TB, to string) net.Conn {
	c, err := net.Dial("udp", to)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// ask says something, once, and returns the answer.
func ask(c net.Conn, text string) string {
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte(text)); err != nil {
		return err.Error()
	}
	b := make([]byte, 65536)
	n, err := c.Read(b)
	if err != nil {
		return err.Error()
	}
	return string(b[:n])
}

// askAgain is for a busy network. That loses packets, and WireGuard tries again too.
func askAgain(c net.Conn, text string) (got string) {
	for range 4 {
		if got = ask(c, text); !strings.HasSuffix(got, "timeout") {
			break
		}
	}
	return got
}

func TestDevicesReachTheVPS(t *testing.T) {
	r := begin(t, Config{Allowed: nowhere}, usual)
	seen := r.wireGuard(t)
	one, two := call(t, r.at), call(t, r.at)
	big := strings.Repeat("x", 5000) // in pieces, inside
	for _, c := range []net.Conn{one, two, one} {
		for _, text := range []string{"hello", big, "again"} {
			if got := ask(c, text); got != strings.ToUpper(text) {
				t.Errorf("%.20q", got)
			}
		}
	}
	if ports := seen(); len(ports) != 2 {
		t.Error("the VPS cannot tell the callers apart:", ports)
	}
}

// Strangers send one packet each, and WireGuard is silent to them. There are more of them than places.
func TestStrangersDoNotLockOutDevices(t *testing.T) {
	r := begin(t, Config{Allowed: nowhere}, usual)
	seen := r.wireGuard(t)
	before := call(t, r.at)
	if got := ask(before, "device"); got != "DEVICE" {
		t.Fatal(got)
	}
	deadline := time.Now().Add(wait)
	for len(seen()) < 1100 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d callers came through", len(seen()))
		}
		for range 20 {
			c, err := net.Dial("udp", r.at)
			if err != nil {
				t.Fatal(err)
			}
			c.Write([]byte("junk"))
			c.Close()
		}
		time.Sleep(time.Millisecond)
	}
	for range 3 { // each time from another port, as vps-connect does
		if got := askAgain(call(t, r.at), "device"); got != "DEVICE" {
			t.Error("a new device:", got)
		}
	}
	// It kept its place: for WireGuard in the VPS it is still at the same port.
	ports := len(seen())
	if got := ask(before, "device"); got != "DEVICE" {
		t.Error("the device from before:", got)
	}
	if len(seen()) != ports {
		t.Error("the device from before had lost its place")
	}
}

func TestCallersEnd(t *testing.T) {
	short := usual
	short.unanswered, short.idle = 200*time.Millisecond, 1200*time.Millisecond
	r := begin(t, Config{Allowed: nowhere}, short)
	seen := r.wireGuard(t)
	stranger, device := call(t, r.at), call(t, r.at)
	ask(device, "device")
	for range 5 { // said again and again, that is still no answer
		stranger.Write([]byte("junk"))
		time.Sleep(100 * time.Millisecond)
	}
	if n := len(seen()); n < 3 {
		t.Error("a stranger can keep a place by talking:", n)
	}
	ports := len(seen())
	ask(device, "device")
	if len(seen()) != ports {
		t.Error("the device lost its place too early")
	}
	time.Sleep(1500 * time.Millisecond)
	ask(device, "device")
	if len(seen()) != ports+1 {
		t.Error("a silent device keeps its place for ever")
	}
}

func TestEvict(t *testing.T) {
	var gone []int
	flows := table[int]{most: 3}
	add := func(k int, answered bool, last time.Duration) {
		f := usual.flow(func() { gone = append(gone, k) })
		f.answered.Store(answered)
		f.last.Store(int64(last))
		flows.add(k, f)
	}
	add(1, true, 1)
	add(2, false, 3)
	add(3, false, 2)
	add(4, true, 9)
	add(5, true, 8)
	add(6, true, 7)
	add(7, false, 0)
	add(8, true, 20)
	want := []int{3, 2, 1, 6, 7}
	if len(gone) != len(want) {
		t.Fatal(gone)
	}
	for i := range want {
		if gone[i] != want[i] {
			t.Fatal(gone, "want", want)
		}
	}
	if len(flows.flows) != 3 {
		t.Error(len(flows.flows))
	}
	flows.remove(8, usual.flow(nil)) // another one with this name
	if flows.get(8) == nil {
		t.Error("removed the wrong one")
	}
}

func TestNames(t *testing.T) {
	names := listenUDP(t)
	var asked atomic.Int32
	go func() {
		b := make([]byte, 65536)
		for {
			n, from, err := names.ReadFrom(b)
			if err != nil {
				return
			}
			asked.Add(1)
			names.WriteTo(append([]byte("name "), b[:n]...), from)
		}
	}()
	few := usual
	few.flows = 5
	r := begin(t, Config{Allowed: nowhere, Resolver: names.LocalAddr().String}, few)
	big := strings.Repeat("y", 4000)
	for i := range 20 { // more than there are places
		c, err := gonet.DialUDP(r.Stack, nil, at("10.213.76.1:53"), ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for _, text := range []string{"x", big} {
			if got := ask(c, text); got != "name "+text {
				t.Fatalf("%d: %.20q", i, got)
			}
		}
	}
	if asked.Load() != 40 {
		t.Error(asked.Load())
	}
}

func TestRefusedAddresses(t *testing.T) {
	r := begin(t, Config{Allowed: func(to netip.Addr) bool { return to == Gateway || to == VPS.Next() || to.IsLoopback() }}, usual)
	for _, to := range []string{"192.168.1.1:80", "10.213.76.1:80", "10.213.76.3:80"} {
		began := time.Now()
		if c, err := r.dial(t, to); err == nil {
			c.Close()
			t.Error("reached", to)
		} else if time.Since(began) > 2*time.Second {
			t.Error(to, "was not refused at once:", err)
		}
		var queue waiter.Queue
		ep, _ := r.NewEndpoint(udp.ProtocolNumber, ipv4.ProtocolNumber, &queue)
		ep.Connect(*at(to))
		ep.Write(strings.NewReader("x"), tcpip.WriteOptions{})
		var got tcpip.Error
		for began := time.Now(); got == nil && time.Since(began) < 2*time.Second; time.Sleep(time.Millisecond) {
			got = ep.LastError()
		}
		if _, ok := got.(*tcpip.ErrConnectionRefused); !ok {
			t.Error(to, "over UDP:", got)
		}
		ep.Close()
	}
}

// Even when a mistake in Allowed let it through, a packet to 127.0.0.1 would end at the network card.
func TestLoopbackIsNoAddressOnACable(t *testing.T) {
	var reached atomic.Bool
	address := listenTCP(t, func(c *net.TCPConn) { reached.Store(true); c.Close() })
	r := begin(t, Config{Allowed: func(netip.Addr) bool { return true }}, usual)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := gonet.DialContextTCP(ctx, r.Stack, *at(address()), ipv4.ProtocolNumber); err == nil || reached.Load() {
		t.Error("the VPS reached a program of this computer")
	}
}

func TestPing(t *testing.T) {
	r := begin(t, Config{Allowed: func(netip.Addr) bool { return true }}, usual)
	ping := func(to string) bool {
		var queue waiter.Queue
		ep, err := r.NewEndpoint(icmp.ProtocolNumber4, ipv4.ProtocolNumber, &queue)
		if err != nil {
			t.Fatal(err)
		}
		defer ep.Close()
		entry, ready := waiter.NewChannelEntry(waiter.ReadableEvents)
		queue.EventRegister(&entry)
		var request bytes.Reader
		request.Reset([]byte{8, 0, 0, 0, 0, 0, 0, 1, 'h', 'i'})
		if _, err := ep.Write(&request, tcpip.WriteOptions{To: at(to + ":0")}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ready:
			return true
		case <-time.After(500 * time.Millisecond):
			return false
		}
	}
	if !ping("10.213.76.1") {
		t.Error("the gateway does not answer")
	}
	if ping("198.51.100.7") {
		t.Error("an address that nobody asked answers")
	}
}

func TestConnections(t *testing.T) {
	r := begin(t, Config{Allowed: nowhere, Resolver: listenTCP(t, func(c *net.TCPConn) {
		defer c.Close()
		_, _ = io.Copy(c, c)
	})}, usual)
	seen := r.wireGuard(t)
	var all sync.WaitGroup
	for i := range 100 {
		all.Go(func() {
			c, err := r.dial(t, "10.213.76.1:53")
			if err != nil {
				t.Error(i, err)
				return
			}
			defer c.Close()
			data := bytes.Repeat([]byte{byte(i), 1, 2, 3, 4}, 20000)
			go func() { c.Write(data); c.CloseWrite() }() // the end of one direction must not end the other
			back, err := io.ReadAll(c)
			if err != nil || !bytes.Equal(back, data) {
				t.Error(i, len(back), err)
			}
		})
		all.Go(func() {
			if got := askAgain(call(t, r.at), "device"); got != "DEVICE" {
				t.Error(i, got)
			}
		})
	}
	all.Wait()
	if len(seen()) != 100 {
		t.Error(len(seen()))
	}
}

// Half a file must not look like a whole one.
func TestBrokenConnectionsLookBroken(t *testing.T) {
	broke := make(chan error, 1)
	r := begin(t, Config{Allowed: nowhere, Resolver: listenTCP(t, func(c *net.TCPConn) {
		defer c.Close()
		b := make([]byte, 5)
		io.ReadFull(c, b)
		if string(b) == "reset" {
			c.Write([]byte("half"))
			time.Sleep(100 * time.Millisecond)
			c.SetLinger(0)
			return
		}
		_, err := c.Read(b)
		broke <- err
	})}, usual)
	c := r.mustDial(t)
	c.Write([]byte("reset"))
	if b, err := io.ReadAll(c); err == nil {
		t.Errorf("%q, and no error", b)
	}
	c.Close()

	var queue waiter.Queue
	ep, _ := r.NewEndpoint(tcp.ProtocolNumber, ipv4.ProtocolNumber, &queue)
	entry, ready := waiter.NewChannelEntry(waiter.WritableEvents)
	queue.EventRegister(&entry)
	ep.Connect(*at("10.213.76.1:53"))
	select {
	case <-ready:
	case <-time.After(wait):
		t.Fatal("no connection")
	}
	gonet.NewTCPConn(&queue, ep).Write([]byte("other"))
	time.Sleep(100 * time.Millisecond)
	ep.Abort()
	select {
	case err := <-broke:
		if err == nil || err == io.EOF {
			t.Error("the other side saw a normal end:", err)
		}
	case <-time.After(wait):
		t.Error("the other side saw nothing")
	}
}

func TestClosedPortIsRefused(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	r := begin(t, Config{Allowed: nowhere, Resolver: l.Addr().String}, usual)
	if _, err := r.dial(t, "10.213.76.1:53"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Error(err)
	}
}

func TestTooManyConnections(t *testing.T) {
	few := usual
	few.conns = 2
	r := begin(t, Config{Allowed: nowhere, Resolver: listenTCP(t, func(c *net.TCPConn) { io.Copy(io.Discard, c); c.Close() })}, few)
	one := r.mustDial(t)
	defer r.mustDial(t).Close()
	if c, err := r.dial(t, "10.213.76.1:53"); err == nil {
		c.Close()
		t.Error("no limit")
	}
	one.Close()
	for deadline := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
		if c, err := r.dial(t, "10.213.76.1:53"); err == nil {
			c.Close()
			return
		} else if time.Now().After(deadline) {
			t.Fatal("the place never got free:", err)
		}
	}
}

// stingy makes the VPS take next to nothing, so that what waits for it has to wait in this program.
func (r *running) stingy() {
	r.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPReceiveBufferSizeRangeOption{Min: 4096, Default: 4096, Max: 4096})
	r.SetTransportProtocolOption(tcp.ProtocolNumber, &tcpip.TCPSendBufferSizeRangeOption{Min: 4096, Default: 4096, Max: 4096})
}

func heap() int {
	runtime.GC()
	runtime.GC() // the pools give up what they hold only at the second time
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int(m.HeapAlloc)
}

// The other side sends a file and closes. The VPS closes as well and never reads, which must not get it another place.
func TestPlaceStaysTakenUntilTheDataIsGone(t *testing.T) {
	file := make([]byte, waiting/2)
	few := usual
	few.conns = 4
	r := begin(t, Config{Allowed: nowhere, Resolver: listenTCP(t, func(c *net.TCPConn) { c.Write(file); c.Close() })}, few)
	r.stingy()
	var made []*gonet.TCPConn
	for began := time.Now(); time.Since(began) < 2*time.Second; time.Sleep(5 * time.Millisecond) {
		if c, err := r.dial(t, "10.213.76.1:53"); err == nil {
			c.CloseWrite()
			made = append(made, c)
		}
	}
	if len(made) != few.conns {
		t.Fatalf("%d connections, and the limit is %d", len(made), few.conns)
	}
	// Late is not lost, and then the place is free again.
	for _, c := range made {
		_ = c.SetDeadline(time.Now().Add(wait))
		if got, err := io.ReadAll(c); err != nil || len(got) != len(file) {
			t.Error(len(got), err)
		}
		c.Close()
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
		if c, err := r.dial(t, "10.213.76.1:53"); err == nil {
			c.Close()
			return
		} else if time.Now().After(deadline) {
			t.Fatal("the place never got free:", err)
		}
	}
}

// bent is the cable of a VPS that does not play by the rules.
type bent struct {
	Link
	deaf   atomic.Bool // nothing is answered any more
	padded bool        // every frame is as long as possible, whatever is in it
}

func (b *bent) Write(frame []byte) error {
	if b.deaf.Load() {
		return nil
	}
	if b.padded {
		frame = append(frame, make([]byte, header.EthernetMinimumSize+mtu-len(frame))...)
	}
	return b.Link.Write(frame)
}

// tooBig claims, for a connection of the VPS to port 53 of the gateway, that the cable takes packets of 1 byte only.
func (r *running) tooBig(t testing.TB, c net.Conn) {
	vps := tcpip.AddrFrom4(VPS.As4())
	b := make([]byte, 2*header.IPv4MinimumSize+header.ICMPv4MinimumSize+8)
	ip := header.IPv4(b)
	ip.Encode(&header.IPv4Fields{TotalLength: uint16(len(b)), TTL: 64, Protocol: uint8(header.ICMPv4ProtocolNumber), SrcAddr: vps, DstAddr: gateway})
	ip.SetChecksum(^ip.CalculateChecksum())
	icmp := header.ICMPv4(ip.Payload())
	icmp.SetType(header.ICMPv4DstUnreachable)
	icmp.SetCode(header.ICMPv4FragmentationNeeded)
	icmp.SetMTU(1)
	theirs := header.IPv4(icmp.Payload())
	theirs.Encode(&header.IPv4Fields{TotalLength: 1000, TTL: 64, Protocol: uint8(header.TCPProtocolNumber), SrcAddr: gateway, DstAddr: vps})
	theirs.SetChecksum(^theirs.CalculateChecksum())
	ports := header.TCP(theirs[header.IPv4MinimumSize:])
	ports.SetSourcePort(53)
	ports.SetDestinationPort(uint16(c.LocalAddr().(*net.TCPAddr).Port))
	icmp.SetChecksum(header.ICMPv4Checksum(icmp, 0))
	if err := r.WritePacketToRemote(nic, "\x52\x54\x00\x4d\x00\x01", ipv4.ProtocolNumber, buffer.MakeWithData(b)); err != nil {
		t.Error(err)
	}
}

// A VPS that was taken over can have a server of its own outside, so both ends of a connection may do their worst.
func TestMemoryOfConnections(t *testing.T) {
	const limit = 700 << 10 // see the comment at limits. The side of the VPS is measured here as well
	// flood sends pieces of this size for as long as it can. Small ones need a pause, or the system joins them.
	flood := func(size int) func(net.Conn) {
		return func(c net.Conn) {
			b := make([]byte, size)
			for {
				if _, err := c.Write(b); err != nil {
					return
				}
				if size < mtu {
					time.Sleep(20 * time.Microsecond)
				}
			}
		}
	}
	for _, test := range []struct {
		name         string
		outside, vps func(net.Conn) // nobody reads, only the ones below do at first
		mtu          uint32
		padded       bool
		tooBig       bool
	}{
		{name: "much in both directions", outside: flood(4096), vps: flood(4096)},
		{name: "single bytes from outside", outside: flood(1), vps: func(net.Conn) {}},
		{name: "sizes that waste the most", outside: flood(1025), vps: flood(1100), padded: true},
		{name: "small packets that are never answered", outside: flood(4096), mtu: 68},
		{name: "packets of one byte that are never answered", outside: flood(4096), tooBig: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ours, theirs := net.Pipe()
			cable := &bent{Link: Stream(theirs), padded: test.padded}
			r := startOn(t, Stream(ours), cable, Config{Allowed: nowhere, Resolver: listenTCP(t, func(c *net.TCPConn) { test.outside(c) })}, usual)
			if test.vps != nil {
				r.stingy()
			}
			if test.mtu != 0 {
				r.SetNICMTU(nic, test.mtu)
			}
			const many = 20
			before := heap()
			for range many {
				c := r.mustDial(t)
				_ = c.SetDeadline(time.Time{})
				if test.tooBig {
					time.AfterFunc(time.Second, func() { r.tooBig(t, c) })
				}
				if test.vps == nil {
					go io.Copy(io.Discard, c) // the more is taken, the more gets sent without an answer
				} else {
					go test.vps(c)
				}
			}
			if test.vps == nil {
				time.Sleep(2 * time.Second)
				cable.deaf.Store(true)
			}
			most := 0
			for began := time.Now(); time.Since(began) < 4*time.Second && most <= limit; time.Sleep(200 * time.Millisecond) {
				most = max(most, (heap()-before)/many)
			}
			t.Logf("%d KB for a connection", most>>10)
			if most > limit {
				t.Error("a VPS can use up the memory of a small computer")
			}
		})
	}
}

// Pieces of all sizes, for a VPS that is sometimes slower and sometimes faster, arrive whole and without long pauses.
func TestPieces(t *testing.T) {
	data := make([]byte, 8<<20)
	random := rand.New(rand.NewPCG(1, 2))
	for i := range data {
		data[i] = byte(random.Uint32())
	}
	r := begin(t, Config{Allowed: nowhere, Resolver: listenTCP(t, func(c *net.TCPConn) {
		for i, rest := 0, data; len(rest) > 0; i++ {
			size := min(len(rest), 1+i%40)
			if i%1000 > 900 {
				size = min(len(rest), 40000)
			}
			if _, err := c.Write(rest[:size]); err != nil {
				return
			}
			rest = rest[size:]
		}
		c.Close()
	})}, usual)
	c := r.mustDial(t)
	var got []byte
	b := make([]byte, 100000)
	for i := 0; ; i++ {
		n, err := c.Read(b)
		got = append(got, b[:n]...)
		if err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(len(got), err)
		}
		if i%500 == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !bytes.Equal(got, data) {
		t.Errorf("%d bytes arrived, and not the right ones", len(got))
	}
}

func TestSound(t *testing.T) {
	const macs = "\x52\x54\x00\x4d\x00\x01\x52\x54\x00\x4d\x01\x01"
	packet := func(protocol, fragment, rest string) string {
		return macs + "\x08\x00E\x00\x00" + string(rune(20+len(rest))) + "\x00\x00" + fragment + "\x40" + protocol + "\x00\x00\x0a\xd5\x4c\x02\x0a\xd5\x4c\x01" + rest
	}
	ping, tooBig, noPort := "\x08\x00\x00\x00\x00\x00\x00\x00", "\x03\x04\x00\x00\x00\x00\x00\x01", "\x03\x03\x00\x00\x00\x00\x00\x00"
	arp := macs + "\x08\x06" + strings.Repeat("a", 46)
	full := macs + "\x08\x00E\x00\x05\xdc" + strings.Repeat("a", mtu-4)
	// The header of TCP says how long it is: 5 times 4 bytes, or more with options.
	tcp := func(words string) string { return strings.Repeat("\x00", 12) + words + strings.Repeat("\x00", 11) }
	options := strings.Replace(packet("\x01", "\x00\x00", "\x00\x00\x00\x00"+tooBig), "\x08\x00E", "\x08\x00F", 1)
	for _, test := range []struct{ name, frame, want string }{
		{"nothing", "", ""},
		{"no whole header", macs, ""},
		{"not IPv4", arp, arp},
		{"the longest", full, full},
		{"too long", full + "a", ""},
		{"with something after the packet", packet("\x06", "\x00\x00", "data") + "rest", packet("\x06", "\x00\x00", "data")},
		{"a ping", packet("\x01", "\x00\x00", ping), packet("\x01", "\x00\x00", ping)},
		{"nobody at this port", packet("\x01", "\x00\x00", noPort), packet("\x01", "\x00\x00", noPort)},
		{"too big for the cable", packet("\x01", "\x00\x00", tooBig), ""},
		{"the same behind options", options, ""},
		{"the same in a first fragment", packet("\x01", "\x20\x00", tooBig), ""},
		{"the same in a later fragment", packet("\x01", "\x00\x01", tooBig), ""},
		{"a fragment of UDP", packet("\x11", "\x20\x00", tooBig), packet("\x11", "\x20\x00", tooBig)},
		{"a first fragment of TCP", packet("\x06", "\x20\x00", tcp("\x50")), packet("\x06", "\x20\x00", tcp("\x50"))},
		{"a header of TCP in pieces", packet("\x06", "\x20\x00", tcp("\x50")[:16]), ""},
		{"options of TCP in pieces", packet("\x06", "\x20\x00", tcp("\x70")), ""},
		{"a later fragment of TCP", packet("\x06", "\x20\x02", tcp("\x70")), packet("\x06", "\x20\x02", tcp("\x70"))},
		{"TCP that is too short, and whole", packet("\x06", "\x00\x00", "data"), packet("\x06", "\x00\x00", "data")},
	} {
		if got := string(sound([]byte(test.frame))); got != test.want {
			t.Errorf("%s: %q", test.name, got)
		}
	}
}

// The supervisor starts the VPS again after a crash, so nothing may stay behind.
func TestNothingStaysBehind(t *testing.T) {
	names := listenUDP(t)
	address := listenTCP(t, func(c *net.TCPConn) {
		io.Copy(io.Discard, c) // the VPS says that it is done, and this side says nothing any more
		<-t.Context().Done()
		c.Close()
	})
	var overUDP atomic.Bool
	r := begin(t, Config{Allowed: nowhere, Resolver: func() string {
		if overUDP.Load() {
			return names.LocalAddr().String()
		}
		return address()
	}}, usual)
	r.wireGuard(t)
	ask(call(t, r.at), "device")
	call(t, r.at).Write([]byte("junk"))
	r.mustDial(t).CloseWrite()
	r.mustDial(t)
	overUDP.Store(true)
	c, _ := gonet.DialUDP(r.Stack, nil, at("10.213.76.1:53"), ipv4.ProtocolNumber)
	c.Write([]byte("x"))
	time.Sleep(100 * time.Millisecond)
	r.stop()
	if err := <-r.end; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	// What is left are the things of this test: the pair for connections, and the VPS.
	stacks := func() string {
		b := make([]byte, 1<<20)
		return string(b[:runtime.Stack(b, true)])
	}
	left := func() (n int) {
		for g := range strings.SplitSeq(stacks(), "\n\n") {
			if strings.Contains(g, "usernet.(*network)") || strings.Contains(g, "usernet.(*flow)") {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(wait / 2); left() > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d are left:\n%s", left(), stacks())
		}
	}
	if c, err := net.ListenPacket("udp", r.at); err != nil {
		t.Error("the port is still taken:", err)
	} else {
		c.Close()
	}
}

func TestBrokenLink(t *testing.T) {
	ours, theirs := net.Pipe()
	r := startOn(t, Stream(ours), Stream(theirs), Config{Allowed: nowhere}, usual)
	theirs.Close()
	select {
	case err := <-r.end:
		r.end <- err
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
			t.Error(err)
		}
	case <-time.After(wait):
		t.Error("nobody noticed")
	}
}

// datagramPair is the cable of vfkit. Windows has none.
var datagramPair func(testing.TB) (ours, theirs Link)

// FuzzVPS sends whatever a VPS that was taken over could send, over both kinds of cable. The network has to go on.
func FuzzVPS(f *testing.F) {
	macs := "\x52\x54\x00\x4d\x00\x01\x52\x54\x00\x4d\x01\x01"
	f.Add([]byte(macs+"\x08\x00E\x00\x00\x1c\x00\x00\x00\x00\x40\x11\x00\x00\x0a\xd5\x4c\x02\x0a\xd5\x4c\x01\x00\x35\x00\x35\x00\x08\x00\x00"),
		[]byte(macs+"\x08\x06\x00\x01\x08\x00\x06\x04\x00\x01"), false)
	f.Add([]byte(macs+"\x08\x00E\x00\x00\x28\x00\x00\x20\x00\x40\x06\x00\x00\x0a\xd5\x4c\x02\x01\x01\x01\x01\x00\x35\x00\x35\x00\x00\x00\x00\x00\x00\x00\x00\x50\x02\xff\xff\x00\x00\x00\x00"),
		[]byte{}, true)
	f.Add([]byte(macs+"\x08\x00F\x00\x00\x24\x00\x00\x00\x00\x40\x01\x00\x00\x0a\xd5\x4c\x02\x0a\xd5\x4c\x01\x07\x04\x04\x00\x08\x00\x00\x00\x00\x00\x00\x00"),
		[]byte(macs+"\x86\xdd\x60"), false)
	who := []byte("\xff\xff\xff\xff\xff\xff\x52\x54\x00\x4d\x01\x01\x08\x06\x00\x01\x08\x00\x06\x04\x00\x01" +
		"\x52\x54\x00\x4d\x01\x01\x0a\xd5\x4c\x02\x00\x00\x00\x00\x00\x00\x0a\xd5\x4c\x01")
	me := []byte("\x08\x06\x00\x01\x08\x00\x06\x04\x00\x02\x52\x54\x00\x4d\x00\x01\x0a\xd5\x4c\x01")
	f.Fuzz(func(t *testing.T, one, two []byte, datagrams bool) {
		if max(len(one), len(two)) > longest {
			return
		}
		a, b := net.Pipe()
		ours, theirs := Stream(a), Stream(b)
		if datagrams && datagramPair != nil {
			ours, theirs = datagramPair(t)
		}
		outside := listenUDP(t)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = run(ctx, ours, Config{Outside: outside, Inside: 51820, Allowed: nowhere, Resolver: outside.LocalAddr().String}, usual)
		}()
		answered := make(chan struct{})
		go func() {
			frame := make([]byte, longest)
			for {
				n, err := theirs.Read(frame)
				if err != nil {
					return
				}
				if bytes.HasPrefix(frame[min(n, 12):n], me) {
					close(answered)
					return
				}
			}
		}()
		for _, frame := range [][]byte{one, two, one, who} {
			if err := theirs.Write(frame); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case <-answered:
		case <-time.After(wait):
			t.Error("the network does not answer any more")
		}
		cancel()
		<-done
		theirs.Close()
	})
}

// The speed on the way out and in, between two networks in one program.
func BenchmarkOut(b *testing.B) {
	benchmark(b, func(c *net.TCPConn) { io.Copy(io.Discard, c) }, func(c net.Conn, data []byte) error { _, err := c.Write(data); return err })
}

func BenchmarkIn(b *testing.B) {
	benchmark(b, func(c *net.TCPConn) {
		data := make([]byte, 1<<20)
		for {
			if _, err := c.Write(data); err != nil {
				return
			}
		}
	}, func(c net.Conn, data []byte) error { _, err := io.ReadFull(c, data); return err })
}

func benchmark(b *testing.B, serve func(*net.TCPConn), one func(net.Conn, []byte) error) {
	r := begin(b, Config{Allowed: nowhere, Resolver: listenTCP(b, serve)}, usual)
	c := r.mustDial(b)
	_ = c.SetDeadline(time.Time{})
	data := make([]byte, 1<<20)
	b.SetBytes(1 << 20)
	for b.Loop() {
		if err := one(c, data); err != nil {
			b.Fatal(err)
		}
	}
}
