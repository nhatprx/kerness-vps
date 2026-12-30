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
// answer then costs a place as well. The other devices notice nothing.
func TestSilentConnectionsCountUntilTheyAreGone(t *testing.T) {
	server, one, two := newVPS(t)
	web, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(web, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("hello")) }))
	var in, refused int
	answers := make(chan header.TCP, 10000)
	r := rawDevice(t, one, func(p header.TCP) { answers <- append(header.TCP(nil), p...) })
	const calls = 2000
	go func() {
		for i := range calls {
			r.out <- r.segment(uint16(2000+i), httpPort, 1000, 0, header.TCPFlagSyn, nil, nil)
			time.Sleep(200 * time.Microsecond)
		}
	}()
	for end := time.After(10 * time.Second); in+refused < calls; {
		select {
		case p := <-answers:
			switch {
			case p.Flags().Contains(header.TCPFlagRst):
				refused++
			case p.Flags().Contains(header.TCPFlagSyn):
				in++
				r.out <- r.segment(p.DestinationPort(), httpPort, p.AckNumber(), p.SequenceNumber()+1, header.TCPFlagAck, nil, []byte("GET / HTTP/1.0\r\n\r\n"))
			}
		case <-end:
			t.Fatalf("%d got in, %d were refused", in, refused)
		}
	}
	time.Sleep(time.Second) // the dashboard has answered and closed them all
	if open := server.card.open.count(); in != 171 || open != 171 {
		t.Errorf("%d connections got in, and %d still take memory", in, open)
	}
	if got, err := get(t, two, 5*time.Second); got != "hello" {
		t.Errorf("another device got %q, %v", got, err)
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
	for _, first := range []string{"the device", "the dashboard"} {
		var theirs []net.Conn
		for {
			c, err := conn.Dial(t.Context(), "", "")
			if err != nil {
				break
			}
			theirs = append(theirs, c)
		}
		if len(theirs) < 160 {
			t.Errorf("only %d connections", len(theirs))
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
		if !within(10*time.Second, func() bool { return server.card.open.count() == 0 && server.card.fast.count() == 0 }) {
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
