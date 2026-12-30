//go:build unix

package usernet

import (
	"net"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

func init() {
	datagramPair = func(t testing.TB) (Link, Link) {
		pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		var links [2]Link
		for i, fd := range pair {
			file := os.NewFile(uintptr(fd), "card")
			conn, err := net.FileConn(file)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			links[i] = Datagrams(conn.(*net.UnixConn))
		}
		return links[0], links[1]
	}
}

func TestDatagrams(t *testing.T) {
	ours, theirs := datagramPair(t)
	outside := listenUDP(t)
	r := startOn(t, ours, theirs, Config{Allowed: nowhere, Outside: outside}, usual)
	r.wireGuard(t)
	device := call(t, r.at)
	for _, c := range []net.Conn{outside, device} { // without this, macOS sends at most 9216 bytes at once
		if err := c.(*net.UDPConn).SetWriteBuffer(1 << 17); err != nil {
			t.Fatal(err)
		}
	}
	big := strings.Repeat("x", 60000)
	if got := ask(device, big); got != strings.ToUpper(big) {
		t.Errorf("%.80q", got)
	}
}

// Linux knows all of 127.0.0.0/8 as its own, so it can play a computer with several addresses.
func TestAnswersComeFromTheAddressThatWasAsked(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs 127.0.0.2")
	}
	for _, network := range []string{"udp", "udp4"} {
		c, err := net.ListenUDP(network, nil)
		if err != nil {
			t.Fatal(err)
		}
		r := begin(t, Config{Allowed: nowhere, Outside: c}, usual)
		r.wireGuard(t)
		_, port, _ := net.SplitHostPort(r.at)
		for _, address := range []string{"127.0.0.1", "127.0.0.2", "::1"} {
			if network == "udp4" && address == "::1" {
				continue
			}
			// This socket drops what comes from another address, like a router.
			if got := ask(call(t, net.JoinHostPort(address, port)), "device"); got != "DEVICE" {
				t.Error(network, address, got)
			}
		}
	}
}

// A connection to an address that is allowed, all the way. It needs a port at every address, so not on Windows.
func TestAllowedAddress(t *testing.T) {
	own := source(internet)
	if !own.IsValid() {
		t.Skip("needs a network")
	}
	l, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("hello"))
			c.Close()
		}
	}()
	echo, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		b := make([]byte, 99)
		for {
			n, from, err := echo.ReadFrom(b)
			if err != nil {
				return
			}
			echo.WriteTo(b[:n], from)
		}
	}()
	web := netip.AddrPortFrom(own, uint16(l.Addr().(*net.TCPAddr).Port)).String()
	open := begin(t, Config{Allowed: func(to netip.Addr) bool { return to == own }}, usual)
	c, err := open.dial(t, web)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 99)
	if n, _ := c.Read(b); string(b[:n]) != "hello" {
		t.Errorf("%q", b[:n])
	}
	u, err := gonet.DialUDP(open.Stack, nil, at(netip.AddrPortFrom(own, uint16(echo.LocalAddr().(*net.UDPAddr).Port)).String()), ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	if got := ask(u, "over UDP"); got != "over UDP" {
		t.Error(got)
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	usually := begin(t, Config{}, usual)
	for _, a := range addresses {
		if ip := a.(*net.IPNet).IP.To4(); ip != nil && !ip.IsLoopback() {
			to := net.JoinHostPort(ip.String(), strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
			if _, err := usually.dial(t, to); err == nil {
				t.Error("without a word about it, the VPS reaches this computer at", ip)
			}
		}
	}
}

// A network of this computer can change after Allowed was asked. The system then refuses what goes to everybody there.
func TestNothingGoesToEverybody(t *testing.T) {
	own := source(internet)
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var all netip.Addr
	for _, a := range addresses {
		if n := a.(*net.IPNet); own.IsValid() && n.IP.Equal(own.AsSlice()) {
			last := own.As4()
			for i, mask := range n.Mask[len(n.Mask)-4:] {
				last[i] |= ^mask
			}
			all = netip.AddrFrom4(last)
		}
	}
	if !all.IsValid() || all == own {
		t.Skip("needs a network with others in it")
	}
	service, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	to := netip.AddrPortFrom(all, uint16(service.LocalAddr().(*net.UDPAddr).Port)).String()
	r := begin(t, Config{Allowed: func(netip.Addr) bool { return true }}, usual)
	c, err := gonet.DialUDP(r.Stack, nil, at(to), ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("from the VPS"))
	b := make([]byte, 99)
	_ = service.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if n, _, err := service.ReadFrom(b); err == nil {
		t.Errorf("a service of this computer got %q at %s", b[:n], to)
	}
}
