package tunnel

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

func TestShares(t *testing.T) {
	s := &shares{most: 512, sure: 8}
	device := func(i int) tcpip.Address { return tcpip.AddrFrom4([4]byte{10, 213, 77, byte(i)}) }
	fill := func(i int) (count int) {
		for s.take(device(i)) {
			count++
		}
		return count
	}
	if got := fill(2); got != 171 {
		t.Errorf("one device alone has %d places", got)
	}
	if got := fill(3); got != 114 {
		t.Errorf("the next one has %d places", got)
	}
	for i := 4; i < 100; i++ {
		if got := fill(i); got < 8 {
			t.Fatalf("device %d has only %d places", i, got)
		}
	}
	for i := 2; i < 100; i++ {
		for s.of[device(i)] > 0 {
			s.give(device(i))
		}
	}
	if s.taken != 0 || len(s.of) != 0 {
		t.Errorf("%d places are lost, of %d devices", s.taken, len(s.of))
	}
	if got := fill(2); got != 171 {
		t.Errorf("%d places after all were free again", got)
	}
}

func (s *shares) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.taken
}

// A device can open connections and then keep silent for ever, also after the dashboard has closed them. What waits for its
// answer then costs a place as well. At the limit a new one ends an older one, but not thousands of times. The other
// devices notice nothing.
func TestSilentConnectionsMakeRoomForNewOnes(t *testing.T) {
	server, one, two := newVPS(t)
	web, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("hello")) }))
	var refused int
	in := map[uint16]bool{}
	answers := make(chan header.TCP, 10000)
	r := rawDevice(t, one, func(p header.TCP) { answers <- append(header.TCP(nil), p...) })
	const calls = 2000
	started := time.Now()
	go func() {
		for i := range calls {
			r.out <- r.segment(uint16(2000+i), httpPort, 1000, 0, header.TCPFlagSyn, nil, nil)
			time.Sleep(200 * time.Microsecond)
		}
	}()
	for end := time.After(10 * time.Second); len(in)+refused < calls; {
		select {
		case p := <-answers:
			switch port := p.DestinationPort(); {
			case p.Flags().Contains(header.TCPFlagRst):
				if !in[port] { // else it made room
					refused++
				}
			case p.Flags().Contains(header.TCPFlagSyn):
				in[port] = true
				r.out <- r.segment(p.DestinationPort(), httpPort, p.AckNumber(), p.SequenceNumber()+1, header.TCPFlagAck, nil, []byte("GET / HTTP/1.0\r\n\r\n"))
			}
		case <-end:
			t.Fatalf("%d got in, %d were refused", len(in), refused)
		}
	}
	if most := 171 * (2 + int(time.Since(started)/young)); len(in) < 171 || len(in) > most || refused == 0 {
		t.Errorf("%d connections got in, and %d were refused", len(in), refused)
	}
	time.Sleep(young) // the dashboard has answered and closed them all
	if open, held := server.card.open.count(), len(server.card.endpoints()); open != 171 || held != 171 {
		t.Errorf("%d connections have a place, and %d take memory", open, held)
	}
	r.out <- r.segment(9000, httpPort, 1000, 0, header.TCPFlagSyn, nil, nil)
	for p := range answers {
		if p.DestinationPort() == 9000 {
			if !p.Flags().Contains(header.TCPFlagSyn) {
				t.Error("a new connection was refused")
			}
			break
		}
	}
	if got, err := get(t, two, 5*time.Second); got != "hello" {
		t.Errorf("another device got %q, %v", got, err)
	}
}

func (c *card) endpoints() []stack.TransportEndpoint {
	return append(c.stack.RegisteredEndpoints(), c.stack.CleanupEndpoints()...)
}

// silentDevice opens connections and acknowledges nothing after that.
type silentDevice struct {
	t       *testing.T
	raw     *raw
	web     net.Listener
	answers chan header.TCP
}

func newSilentDevice(t *testing.T, server *Server, file string) *silentDevice {
	t.Helper()
	web, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	d := &silentDevice{t: t, web: web, answers: make(chan header.TCP, 10000)}
	d.raw = rawDevice(t, file, func(p header.TCP) { d.answers <- append(header.TCP(nil), p...) })
	return d
}

// open returns the side of the VPS, and what it sent before.
func (d *silentDevice) open(port uint16) (*call, header.TCP) {
	d.t.Helper()
	d.raw.out <- d.raw.segment(port, httpPort, 1000, 0, header.TCPFlagSyn, nil, nil)
	p := d.next(port, header.TCPFlagSyn)
	d.raw.out <- d.raw.segment(port, httpPort, 1001, p.SequenceNumber()+1, header.TCPFlagAck, nil, nil)
	conn, err := d.web.Accept()
	if err != nil {
		d.t.Fatal(err)
	}
	return conn.(*call), p
}

func (d *silentDevice) next(port uint16, flags header.TCPFlags) header.TCP {
	d.t.Helper()
	for end := time.After(5 * time.Second); ; {
		select {
		case p := <-d.answers:
			if p.DestinationPort() == port && p.Flags().Contains(flags) {
				return p
			}
		case <-end:
			d.t.Fatalf("no %s for port %d", flags, port)
		}
	}
}

func (k *call) isOpen() bool { return k.ep.EndpointState() == tcp.StateEstablished }

// The connections of vps-connect itself must stay, and also a terminal where nobody types, for as long as another one can go.
func TestWhichConnectionMakesRoom(t *testing.T) {
	server, one, _ := newVPS(t)
	d := newSilentDevice(t, server, one)
	var calls []*call
	for i := range 171 {
		k, _ := d.open(uint16(2000 + i))
		server.card.mu.Lock()
		k.opened += time.Duration(i) // the clock of Windows gives some of them the same time
		server.card.mu.Unlock()
		calls = append(calls, k)
	}
	if _, err := calls[80].Write([]byte("hello")); err != nil { // nobody acknowledges it
		t.Fatal(err)
	}
	time.Sleep(stuck + 500*time.Millisecond)
	now := time.Since(began)
	for i, silent := range map[int]time.Duration{30: 2 * time.Hour, 40: time.Hour} {
		calls[i].used.Store(int64(now - silent))
	}
	for i, test := range []struct {
		name string
		want int
	}{{"waits in vain", 80}, {"silent for the longest", 30}, {"silent for long", 40}, {"the newest, as all are in use", 170}} {
		k, _ := d.open(uint16(3000 + i))
		for at, before := range calls {
			if before != nil && before.isOpen() == (at == test.want) {
				t.Errorf("%s: the connection %d is open: %v", test.name, at, before.isOpen())
			}
		}
		calls[test.want] = nil
		server.card.mu.Lock()
		k.opened = 0 // not the newest
		server.card.mu.Unlock()
	}
	if open := server.card.open.count(); open != 171 {
		t.Errorf("%d places are taken", open)
	}
}

// The next device gets the address of one that was removed.
func TestARemovedDeviceLeavesNothing(t *testing.T) {
	server, one, _ := newVPS(t)
	d := newSilentDevice(t, server, one)
	for i := range 20 {
		d.open(uint16(2000 + i))
	}
	d.raw.out <- d.raw.segment(3000, httpPort, 1000, 0, header.TCPFlagSyn, nil, nil) // half open
	d.next(3000, header.TCPFlagSyn)
	if err := server.RemoveDevice("one"); err != nil {
		t.Fatal(err)
	}
	if !within(2*time.Second, func() bool { return server.card.open.count() == 0 && len(server.card.endpoints()) == 0 }) {
		t.Errorf("%d places are taken, %d connections are left", server.card.open.count(), len(server.card.endpoints()))
	}
}

// A browser holds connections that it does not use. The one that it uses must be fast all the same.
func TestOnlyWhoMovesMuchIsFast(t *testing.T) {
	server, one, _ := newVPS(t)
	d := newSilentDevice(t, server, one)
	var calls []*call
	for i := range 13 {
		k, _ := d.open(uint16(2000 + i))
		calls = append(calls, k)
	}
	write := func(k *call, size int) {
		t.Helper()
		if _, err := k.Write(make([]byte, size)); err != nil {
			t.Error(err)
		}
	}
	check := func(when string, k *call, isFast bool, most int) {
		t.Helper()
		server.card.mu.Lock()
		defer server.card.mu.Unlock()
		if got := server.card.fast.count(); k.isFast != isFast || got != most {
			t.Errorf("%s: it is fast: %v, together %d", when, k.isFast, got)
		}
	}
	write(calls[0], 1000)
	check("a little", calls[0], false, 0)
	for _, k := range calls[:11] {
		write(k, 40<<10)
	}
	check("much", calls[10], true, 11)
	write(calls[11], 40<<10)
	check("all places are in use", calls[11], false, 11)
	time.Sleep(idle + 200*time.Millisecond)
	write(calls[11], 40<<10)
	check("the others are idle", calls[11], true, 11)
	for i, k := range calls[:12] {
		if i == 5 {
			k.ep.SocketOptions().SetReceiveBufferSize(2*waiting, true) // it grows like this when the device sends much
		} else if k.isFast {
			go k.Write(make([]byte, 1<<20)) // the device does not take it
		}
	}
	time.Sleep(idle + 200*time.Millisecond)
	write(calls[12], 40<<10)
	check("the others hold much memory", calls[12], false, 11)
	if size := calls[12].ep.SocketOptions().GetSendBufferSize(); size != waiting || !calls[12].isCapped {
		t.Errorf("%d bytes may wait without a fast place, and it can grow: %v", size, !calls[12].isCapped)
	}
}

// After both sides have ended a connection, it still takes memory for a second.
func TestAPlaceIsTakenDuringTimeWait(t *testing.T) {
	server, one, _ := newVPS(t)
	d := newSilentDevice(t, server, one)
	k, p := d.open(2000)
	k.Close()
	d.next(2000, header.TCPFlagFin)
	d.raw.out <- d.raw.segment(2000, httpPort, 1001, p.SequenceNumber()+2, header.TCPFlagAck|header.TCPFlagFin, nil, nil)
	if !within(500*time.Millisecond, func() bool { return k.ep.EndpointState() == tcp.StateTimeWait }) {
		t.Fatal(k.ep.EndpointState())
	}
	time.Sleep(300 * time.Millisecond)
	if open := server.card.open.count(); open != 1 {
		t.Errorf("%d places are taken", open)
	}
	if !within(5*time.Second, func() bool { return server.card.open.count() == 0 && len(server.card.endpoints()) == 0 }) {
		t.Error("the place is not free again")
	}
}

// All kinds of an end give the place back, and nobody gets in at a port where nobody listens.
func TestPlacesAreFreeAgain(t *testing.T) {
	server, one, _ := newVPS(t)
	web, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	ends := make(chan net.Conn, 1000)
	go func() {
		for {
			conn, err := web.Accept()
			if err != nil {
				return
			}
			ends <- conn
		}
	}()
	client, err := ParseClient(one)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := client.try(t.Context(), client.Endpoints[len(client.Endpoints)-1])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	(<-ends).Close()
	free := func() bool { return server.card.open.count() == 0 && server.card.fast.count() == 0 }
	if !within(10*time.Second, free) {
		t.Fatal("the first connection still has a place")
	}
	for _, first := range []string{"the device", "the dashboard"} {
		var theirs []net.Conn
		for range 171 {
			c, err := conn.Dial(t.Context(), "", "")
			if err != nil {
				t.Fatal(err)
			}
			theirs = append(theirs, c)
		}
		for _, c := range theirs {
			ours := <-ends
			if first == "the device" {
				c.Close()
				ours.Close()
			} else {
				ours.Close()
				c.Close()
			}
		}
		if !within(10*time.Second, free) {
			t.Errorf("%s ended first: %d places are still taken", first, server.card.open.count())
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if c, err := conn.DialForward(ctx, Forwards[0]); err == nil || ctx.Err() != nil {
		t.Errorf("%v, %v at a port without a listener", c, err)
	}
	web.Close()
	if c, err := conn.Dial(ctx, "", ""); err == nil || ctx.Err() != nil {
		t.Errorf("%v, %v at a closed listener", c, err)
	}
	if c, err := web.Accept(); err == nil {
		t.Error("a closed listener gave", c)
	}
}

func TestPasses(t *testing.T) {
	packet := func(protocol, fragment, rest string) string {
		return "E\x00\x00" + string(rune(20+len(rest))) + "\x00\x00" + fragment + "\x40" + protocol + "\x00\x00\x0a\xd5\x4d\x02\x0a\xd5\x4d\x01" + rest
	}
	tcp := strings.Repeat("\x00", 12) + "\x50" + strings.Repeat("\x00", 7)
	for _, test := range []struct {
		name, packet string
		want         bool
	}{
		{"nothing", "", false},
		{"not whole", packet("\x06", "\x00\x00", "")[:19], false},
		{"IPv6", "\x60" + strings.Repeat("\x00", 60), false},
		{"TCP", packet("\x06", "\x00\x00", tcp), true},
		{"TCP that must not be cut", packet("\x06", "\x40\x00", tcp), true},
		{"a first fragment", packet("\x06", "\x20\x00", tcp), false},
		{"a later fragment", packet("\x06", "\x20\x01", tcp), false},
		{"the last fragment", packet("\x06", "\x00\x01", tcp), false},
		{"a ping", packet("\x01", "\x00\x00", "\x08\x00\x00\x00\x00\x00\x00\x00"), true},
		{"packets are too big", packet("\x01", "\x00\x00", "\x03\x04\x00\x00\x00\x00\x00\x01"), false},
		{"half a ping", packet("\x01", "\x00\x00", "\x08"), false},
		{"a header that is longer than its packet", "O" + packet("\x01", "\x00\x00", "\x08\x00\x00\x00")[1:], false},
	} {
		if got := passes([]byte(test.packet)); got != test.want {
			t.Errorf("%s: %v", test.name, got)
		}
	}
}

// With a tiny size of packets, some hundred bytes of memory would wait for each byte.
func TestTinyPacketsAreRefused(t *testing.T) {
	server, one, _ := newVPS(t)
	web, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(web, http.NotFoundHandler())
	answers := make(chan header.TCP, 100)
	r := rawDevice(t, one, func(p header.TCP) { answers <- append(header.TCP(nil), p...) })
	for port, size := range map[uint16]uint16{2000: 48, 2001: 536} {
		r.out <- r.segment(port, httpPort, 1000, 0, header.TCPFlagSyn, []byte{2, 4, byte(size >> 8), byte(size)}, nil)
		for refused, done := false, time.After(3*time.Second); ; {
			select {
			case p := <-answers:
				if p.Flags().Contains(header.TCPFlagSyn) {
					r.out <- r.segment(port, httpPort, p.AckNumber(), p.SequenceNumber()+1, header.TCPFlagAck, nil, nil)
				}
				if refused = p.Flags().Contains(header.TCPFlagRst); !refused {
					continue
				}
			case <-done:
			}
			if refused != (size < smallestPacket) {
				t.Errorf("packets of %d bytes: refused is %v", size, refused)
			}
			break
		}
	}
}
