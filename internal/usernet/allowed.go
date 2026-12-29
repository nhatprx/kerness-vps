package usernet

import (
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
func Allowed(to netip.Addr) bool { return allowed(to, source) }

func allowed(to netip.Addr, source func(netip.Addr) netip.Addr) bool {
	if !to.Is4() || to.IsLoopback() || to.IsLinkLocalUnicast() || to.IsMulticast() || to.IsUnspecified() ||
		to == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || Subnet.Contains(to) {
		return false
	}
	// A network that only this computer knows has another address of ours in it. Towards ourselves, both ends are the same.
	own := source(to)
	return own.IsValid() && own != to && own == source(internet)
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
