package tunnel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/tun/netstack"
)

const (
	// LocalHost is where vps-connect serves the dashboard on the owner's computer.
	LocalHost = "localhost:8787"
	// LocalSSH leads to the SSH server of the VPS.
	LocalSSH = "127.0.0.1:8722"
	// LocalPool is the page of Agent Pool, and LocalPoolAPI what tools such as Claude Code call.
	LocalPool    = "localhost:8788"
	LocalPoolAPI = "localhost:8789"
	// LocalSites is for the static sites. Each has a name of its own in front of it.
	LocalSites = "localhost:8791"
	// AddressesPath tells a connected device where else the VPS can be reached.
	AddressesPath = "/addresses"
	// VersionPath tells a connected device which version of the programs belongs to this VPS.
	VersionPath = "/version"

	answerWithin = 4 * time.Second // per address
	// Every address that does not answer costs time, so a VPS in wrong hands must not add any number of them.
	maxAnnounced = maxEndpoints + 1 // with the VPS's own address
	maxLearned   = maxAnnounced + 1 // with the one that worked
)

// Forward is a port of this computer that leads to one of the VPS.
type Forward struct {
	Name, Local string
	port        uint16
}

// Forwards are passed on as they are, unlike the dashboard.
var Forwards = []Forward{
	{"SSH", LocalSSH, sshPort},
	{"Agent Pool", LocalPool, PoolPort},
	{"Agent Pool API", LocalPoolAPI, poolAPIPort},
	{"Sites", LocalSites, sitesPort},
}

// ErrNoAnswer hides which of many reasons it was: WireGuard never reports a wrong key or address.
var ErrNoAnswer = errors.New("The VPS does not answer. Check that it is running, and that this computer is online")

// Client is one device's side of the tunnel. Its text form is a standard WireGuard file,
// so the official WireGuard apps can use it as well. Those only use the first address.
type Client struct {
	PrivateKey key
	Address    netip.Addr
	ServerKey  key
	Endpoints  []string // tried in this order
}

// At returns the same client with another address of the VPS.
func (c Client) At(ip netip.Addr) Client { return c.AtPort(netip.AddrPortFrom(ip, Port)) }

// AtPort is At for a computer that passes another port than the usual one on to its VPS.
func (c Client) AtPort(address netip.AddrPort) Client {
	c.Endpoints = []string{address.String()}
	return c
}

const allEndpoints = "# Endpoints" // a comment to other WireGuard programs

func (c Client) String() string {
	return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s/32
MTU = %d

[Peer]
PublicKey = %s
AllowedIPs = %s/32
Endpoint = %s
%s = %s
PersistentKeepalive = %d
`, c.PrivateKey, c.Address, mtu, c.ServerKey, ServerIP, c.Endpoints[0], allEndpoints, strings.Join(c.Endpoints, ", "), keepAlive)
}

// ParseClient reads what String writes.
func ParseClient(file string) (Client, error) {
	var c Client
	values := map[string]string{}
	lines := bufio.NewScanner(strings.NewReader(file))
	for lines.Scan() {
		if name, value, ok := strings.Cut(lines.Text(), "="); ok {
			values[strings.TrimSpace(name)] = strings.TrimSpace(value)
		}
	}
	list := values[allEndpoints]
	if list == "" {
		list = values["Endpoint"]
	}
	address, err1 := netip.ParsePrefix(values["Address"])
	endpoints, err2 := parseEndpoints(list, Port)
	err := errors.Join(err1, err2, c.PrivateKey.UnmarshalText([]byte(values["PrivateKey"])), c.ServerKey.UnmarshalText([]byte(values["PublicKey"])))
	if err != nil {
		return c, errors.New("This is not a valid key file")
	}
	c.Address, c.Endpoints = address.Addr(), endpoints
	return c, nil
}

// KeyFile is a Client on disk. The addresses that the VPS has now go into a file next to it. The key file itself is
// never written again: a power cut at that moment would destroy the only copy of the key.
type KeyFile struct {
	path    string
	client  Client
	learned []string
}

// AddressesFile is where the current addresses for a key file are kept.
func AddressesFile(keyFile string) string { return keyFile + ".addresses" }

func OpenKeyFile(path string) (*KeyFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	client, err := ParseClient(string(raw))
	f := &KeyFile{path: path, client: client}
	if raw, err := os.ReadFile(AddressesFile(path)); err == nil {
		f.learned, _ = parseEndpoints(strings.TrimSpace(string(raw)), Port) // the key file has addresses as well
		f.learned = f.learned[max(0, len(f.learned)-maxLearned):]           // the one that worked is last, unless the VPS named it too
	}
	return f, err
}

// endpoints are all known addresses, the newest first.
func (f *KeyFile) endpoints() []string {
	list := slices.Clone(f.learned)
	for _, endpoint := range f.client.Endpoints {
		if !slices.Contains(list, endpoint) {
			list = append(list, endpoint)
		}
	}
	return list
}

// Connection is an open client tunnel.
type Connection struct {
	Endpoint string // the address that answered
	net      *netstack.Net
	Close    func()
}

// Connect uses the first address that answers. It then learns the current addresses for the next time,
// so that devices follow when the VPS moves.
func (f *KeyFile) Connect(ctx context.Context) (*Connection, error) {
	for _, endpoint := range f.endpoints() {
		conn, err := f.client.try(ctx, endpoint)
		if err != nil {
			continue
		}
		f.learn(ctx, conn)
		return conn, nil
	}
	return nil, errors.Join(ErrNoAnswer, ctx.Err())
}

// try starts afresh for every address: WireGuard waits before it calls again, even when the address changed.
func (c Client) try(ctx context.Context, endpoint string) (*Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	address, err := resolve(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	dev, stack, err := start(c.Address, fmt.Sprintf("private_key=%s\npublic_key=%s\nallowed_ip=%s/32\nendpoint=%s\npersistent_keepalive_interval=%d\n",
		c.PrivateKey.hex(), c.ServerKey.hex(), ServerIP, address, keepAlive))
	if err != nil {
		return nil, err
	}
	conn := &Connection{Endpoint: endpoint, net: stack, Close: dev.Close}
	if err := conn.Check(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Check makes sure that the VPS answers.
func (c *Connection) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	probe, err := c.Dial(ctx, "", "")
	if err != nil {
		return err
	}
	return probe.Close()
}

// learn is a convenience: when it fails, the known addresses stay.
func (f *KeyFile) learn(ctx context.Context, conn *Connection) {
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ServerIP.String()+AddressesPath, nil)
	if err != nil {
		return
	}
	transport := &http.Transport{DialContext: conn.Dial, DisableKeepAlives: true}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	var list []string
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&list) != nil {
		return
	}
	endpoints, err := parseEndpoints(strings.Join(list, ","), Port)
	if err != nil || len(endpoints) > maxAnnounced {
		return
	}
	// Never drop the address that works right now.
	if !slices.Contains(endpoints, conn.Endpoint) {
		endpoints = append(endpoints, conn.Endpoint)
	}
	if slices.Equal(endpoints, f.learned) {
		return
	}
	f.learned = endpoints
	_ = os.WriteFile(AddressesFile(f.path), []byte(strings.Join(endpoints, ", ")+"\n"), 0o600)
}

// Dial opens a connection to the dashboard, whatever address is asked for.
func (c *Connection) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return c.net.DialContextTCPAddrPort(ctx, netip.AddrPortFrom(ServerIP, httpPort))
}

// DialForward opens a connection to the other end of f.
func (c *Connection) DialForward(ctx context.Context, f Forward) (net.Conn, error) {
	return c.net.DialContextTCPAddrPort(ctx, netip.AddrPortFrom(ServerIP, f.port))
}

// resolve turns a host name into an address, which is what WireGuard needs.
func resolve(ctx context.Context, endpoint string) (string, error) {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return "", ErrBadEndpoint
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return "", fmt.Errorf("Could not find the address %s: %w", host, err)
	}
	for _, ip := range ips { // prefer IPv4: home IPv6 is often firewalled
		if ip.Unmap().Is4() {
			return net.JoinHostPort(ip.Unmap().String(), port), nil
		}
	}
	return net.JoinHostPort(ips[0].String(), port), nil
}
