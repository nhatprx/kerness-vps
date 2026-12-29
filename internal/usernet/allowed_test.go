package usernet

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A computer at home with Docker, other virtual machines and the VPN of a company.
func TestAllowed(t *testing.T) {
	routes := []struct{ network, source string }{
		{"127.0.0.0/8", "127.0.0.1"},
		{"192.168.1.5/32", "192.168.1.5"}, // cable
		{"192.168.1.6/32", "192.168.1.6"}, // Wi-Fi
		{"192.168.1.7/32", "192.168.1.5"}, // a second address of the cable
		{"172.17.0.1/32", "172.17.0.1"},
		{"172.17.0.0/16", "172.17.0.1"},
		{"192.168.122.0/24", "192.168.122.1"},
		{"10.8.0.0/16", "10.8.0.77"},
		{"100.64.0.0/10", "100.101.102.103"},
		{"203.0.113.0/24", ""}, // no way there
		{"0.0.0.0/0", "192.168.1.5"},
	}
	source := func(to netip.Addr) (own netip.Addr) {
		for _, r := range routes {
			if netip.MustParsePrefix(r.network).Contains(to) {
				own, _ = netip.ParseAddr(r.source)
				return own
			}
		}
		return own
	}
	none := func(netip.Addr) bool { return false }
	ours := func(to netip.Addr) bool { return to == netip.MustParseAddr("192.168.1.7") }
	for to, want := range map[string]bool{
		"1.1.1.1":         true,
		"192.168.1.20":    true, // a NAS at home
		"10.99.0.1":       true, // behind the router
		"192.168.1.5":     false,
		"192.168.1.6":     false,
		"192.168.1.7":     false,
		"172.17.0.1":      false,
		"172.17.0.3":      false, // a container
		"192.168.122.40":  false, // another virtual machine
		"10.8.3.4":        false, // the company
		"100.70.1.1":      false,
		"127.0.0.1":       false,
		"127.9.9.9":       false,
		"0.0.0.0":         false,
		"169.254.169.254": false, // the secrets of a rented server
		"224.0.0.251":     false,
		"255.255.255.255": false,
		"10.213.76.9":     false,
		"203.0.113.5":     false,
		"2606:4700::1111": false,
		"::1":             false,
		"::ffff:1.1.1.1":  false,
	} {
		if got := allowed(netip.MustParseAddr(to), source, ours); got != want {
			t.Error(to, got)
		}
	}
	routes = routes[:len(routes)-1]
	if allowed(netip.MustParseAddr("8.8.8.8"), source, none) {
		t.Error("allowed without a network")
	}
}

// It says most on a computer with a second address in one network (ip addr add), which is the hardest one to notice.
func TestThisComputerIsRefused(t *testing.T) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addresses {
		if ip, ok := netip.AddrFromSlice(a.(*net.IPNet).IP); ok && Allowed(ip.Unmap()) {
			t.Error("the VPS reaches this computer at", ip)
		}
	}
}

// USERNET_REFUSED names something that only this computer reaches, such as "172.17.0.3:5432", a container without a
// published port. USERNET_ALLOWED names something in the internet or the home network. A test of the whole program sets them.
func TestContainerIsRefused(t *testing.T) {
	refused, open := os.Getenv("USERNET_REFUSED"), os.Getenv("USERNET_ALLOWED")
	if refused == "" || open == "" {
		t.Skip("USERNET_REFUSED and USERNET_ALLOWED are not set")
	}
	r := begin(t, Config{}, usual)
	for _, to := range []string{refused, open} {
		c, err := net.DialTimeout("tcp", to, wait)
		if err != nil {
			t.Fatal("this computer itself cannot reach it, that is no test:", err)
		}
		c.Close()
	}
	began := time.Now()
	if _, err := r.dial(t, refused); err == nil {
		t.Error("the VPS reached", refused)
	} else {
		t.Log(refused, err, "after", time.Since(began))
	}
	if _, err := r.dial(t, open); err != nil {
		t.Error("the VPS did not reach", open, err)
	}
}

func TestResolver(t *testing.T) {
	file := filepath.Join(t.TempDir(), "resolv.conf")
	for text, want := range map[string]string{
		"# nameserver 9.9.9.9\nsearch lan\nnameserver 127.0.0.53\nnameserver 1.1.1.1\n": "127.0.0.53:53",
		"nameserver\tfe80::1%eth0": "[fe80::1%eth0]:53",
		"nameserver\n":             "127.0.0.1:53",
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := resolver(file); got != want {
			t.Error(got, "want", want)
		}
	}
	if got := resolver(file + "x"); got != "127.0.0.1:53" {
		t.Error(got)
	}
}
