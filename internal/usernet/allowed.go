package usernet

import (
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"strings"
)

// Allowed tells where the VPS may go: the internet and the home network, like any other computer there. What only this
// computer can reach is refused, because the connections of the VPS begin here: the computer itself, its containers and
// other virtual machines, and networks behind a VPN.
//
// It is worked out for each connection, because networks come and go.
func Allowed(to netip.Addr) bool { return allowed(to, source, ours) }

func allowed(to netip.Addr, source func(netip.Addr) netip.Addr, ours func(netip.Addr) bool) bool {
	if !to.Is4() || to.IsLoopback() || to.IsLinkLocalUnicast() || to.IsMulticast() || to.IsUnspecified() ||
		to == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || Subnet.Contains(to) {
		return false
	}
	// A network that only this computer knows has another address of ours in it. Towards ourselves, both ends are the same,
	// but not always: Linux goes to a second address in one network from the first one. So those are looked up as well.
	own := source(to)
	return own.IsValid() && own != to && own == source(internet) && !ours(to)
}

// ours tells whether packets to an address end up at this computer. When that cannot be found out, they do.
func ours(to netip.Addr) bool {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	for _, a := range addresses {
		if n, ok := a.(*net.IPNet); ok && (n.IP.Equal(to.AsSlice()) || isForAll(to, n)) {
			return true
		}
	}
	return false
}

// isForAll tells whether an address is the last one of a network, which everybody there listens to, or the first one, which
// some systems take for the same.
func isForAll(to netip.Addr, n *net.IPNet) bool {
	ones, bits := n.Mask.Size()
	if bits != 32 || ones > 30 || !n.Contains(to.AsSlice()) { // smaller networks have no such addresses
		return false
	}
	all := uint32(1)<<(32-ones) - 1
	b := to.As4()
	machine := binary.BigEndian.Uint32(b[:]) & all
	return machine == 0 || machine == all
}

var internet = netip.MustParseAddr("192.0.2.1") // reserved for documentation, so it goes the way of all the rest

// source is the address that this computer uses towards another one, or none when there is no way. It sends nothing.
func source(to netip.Addr) netip.Addr {
	conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(to, 9)))
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
}

// Resolver is the name server of this computer. It is looked up each time, because it changes with the network.
func Resolver() string { return resolver("/etc/resolv.conf") }

func resolver(file string) string {
	raw, _ := os.ReadFile(file)
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "nameserver" {
			return net.JoinHostPort(f[1], "53")
		}
	}
	return "127.0.0.1:53" // as the C library does it
}
