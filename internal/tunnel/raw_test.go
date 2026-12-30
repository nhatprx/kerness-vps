package tunnel

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// raw is a device in wrong hands: it writes its packets itself, and keeps to no rule. It remembers nothing of its
// connections, so what they cost is all on the side of the VPS.
type raw struct {
	from     netip.Addr
	out      chan []byte
	answered func(header.TCP) // for each packet of TCP that comes back
	events   chan tun.Event
}

func (r *raw) File() *os.File           { return nil }
func (r *raw) MTU() (int, error)        { return 1420, nil }
func (r *raw) Name() (string, error)    { return "raw", nil }
func (r *raw) Events() <-chan tun.Event { return r.events }
func (r *raw) BatchSize() int           { return 1 }
func (r *raw) Close() error             { close(r.out); close(r.events); return nil }

func (r *raw) Read(packets [][]byte, sizes []int, offset int) (int, error) {
	p, ok := <-r.out
	if !ok {
		return 0, os.ErrClosed
	}
	sizes[0] = copy(packets[0][offset:], p)
	return 1, nil
}

func (r *raw) Write(packets [][]byte, offset int) (int, error) {
	for _, p := range packets {
		if ip := header.IPv4(p[offset:]); ip.TransportProtocol() == header.TCPProtocolNumber {
			r.answered(header.TCP(ip.Payload()))
		}
	}
	return len(packets), nil
}

func rawDevice(t *testing.T, file string, answered func(header.TCP)) *raw {
	t.Helper()
	client, err := ParseClient(file)
	if err != nil {
		t.Fatal(err)
	}
	r := &raw{from: client.Address, out: make(chan []byte, 1024), answered: answered, events: make(chan tun.Event, 1)}
	dev := device.NewDevice(r, conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, "raw: "))
	t.Cleanup(dev.Close)
	if err := dev.IpcSet(fmt.Sprintf("private_key=%s\npublic_key=%s\nallowed_ip=%s/32\nendpoint=%s\n", client.PrivateKey.hex(), client.ServerKey.hex(), ServerIP, client.Endpoints[len(client.Endpoints)-1])); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	return r
}

// segment is a whole packet of TCP to the VPS.
func (r *raw) segment(port, to uint16, seq, ack uint32, flags header.TCPFlags, options, data []byte) []byte {
	size := header.IPv4MinimumSize + header.TCPMinimumSize + len(options) + len(data)
	p := make([]byte, size)
	source, target := tcpip.AddrFrom4(r.from.As4()), tcpip.AddrFrom4(ServerIP.As4())
	ip := header.IPv4(p)
	ip.Encode(&header.IPv4Fields{TotalLength: uint16(size), TTL: 64, Protocol: uint8(header.TCPProtocolNumber), SrcAddr: source, DstAddr: target})
	ip.SetChecksum(^ip.CalculateChecksum())
	tcp := header.TCP(p[header.IPv4MinimumSize:])
	tcp.Encode(&header.TCPFields{SrcPort: port, DstPort: to, SeqNum: seq, AckNum: ack, DataOffset: uint8(header.TCPMinimumSize + len(options)), Flags: flags, WindowSize: 65535})
	copy(tcp[header.TCPMinimumSize:], options)
	copy(tcp[header.TCPMinimumSize+len(options):], data)
	sum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, source, target, uint16(len(tcp)))
	tcp.SetChecksum(^checksum.Checksum(tcp, sum))
	return p
}

// newVPS is a tunnel with two devices of the owner.
func newVPS(t *testing.T) (server *Server, one, two string) {
	t.Helper()
	port := freePort(t)
	state := newState(t, (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	one, err1 := state.AddDevice("one")
	two, err2 := state.AddDevice("two")
	server, err3 := Listen(state, port)
	for _, err := range []error{err1, err2, err3} {
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(server.Close)
	return server, one, two
}

func within(d time.Duration, is func() bool) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if is() {
			return true
		}
	}
	return is()
}
