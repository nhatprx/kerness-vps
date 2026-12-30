package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"gvisor.dev/gvisor/pkg/tcpip"

	"vps-control/internal/accounts"
)

const (
	httpPort = 80
	sshPort  = 22
	// PoolPort is for the page of Agent Pool, and the next one for its API.
	PoolPort    = 8788
	poolAPIPort = 8789
	sitesPort   = 8791
	// WireGuard renews its keys every two minutes while in use, so silence for longer means offline.
	onlineWithin = 3 * time.Minute
)

// Server is the VPS side of the tunnel.
type Server struct {
	device *device.Device
	card   *card

	mu    sync.Mutex
	state *State
}

type Device struct {
	Name      string `json:"name"`
	IP        string `json:"ip"`
	Agent     bool   `json:"agent"`
	Person    string `json:"person"`  // the ID of its person; "" for the agent
	Current   bool   `json:"current"` // the device that is asking
	Online    bool   `json:"online"`
	LastSeen  *int64 `json:"lastSeen"` // null when it has not connected since the dashboard started
	CreatedAt int64  `json:"createdAt"`
}

func Listen(state *State, port int) (*Server, error) {
	var settings strings.Builder
	fmt.Fprintf(&settings, "private_key=%s\nlisten_port=%d\n", state.PrivateKey.hex(), port)
	for _, p := range state.Peers {
		settings.WriteString(p.allow())
	}
	card, err := newCard()
	if err != nil {
		return nil, err
	}
	dev, err := turnOn(card, settings.String())
	if err != nil {
		return nil, err
	}
	return &Server{device: dev, card: card, state: state}, nil
}

// allow lets a peer in, and only from its own address: WireGuard drops packets that claim another one.
func (p peer) allow() string {
	return fmt.Sprintf("public_key=%s\nallowed_ip=%s/32\n", p.PublicKey.hex(), p.IP)
}

// start is for a device. The VPS has a card of its own.
func start(ip netip.Addr, settings string) (*device.Device, *netstack.Net, error) {
	tun, stack, err := netstack.CreateNetTUN([]netip.Addr{ip}, nil, mtu)
	if err != nil {
		return nil, nil, err
	}
	dev, err := turnOn(tun, settings)
	return dev, stack, err
}

func turnOn(card tun.Device, settings string) (*device.Device, error) {
	dev := device.NewDevice(card, newBind(), device.NewLogger(device.LogLevelError, "WireGuard: "))
	if err := errors.Join(dev.IpcSet(settings), dev.Up()); err != nil {
		dev.Close()
		return nil, fmt.Errorf("Could not start WireGuard: %w", err)
	}
	return dev, nil
}

func (s *Server) Host() string { return ServerIP.String() }
func (s *Server) Close()       { s.device.Close() }

// HTTP accepts connections that arrive through the tunnel. No socket is opened on the VPS itself.
func (s *Server) HTTP() (net.Listener, error) {
	return s.card.listen(httpPort)
}

// Pool and PoolAPI are HTTP for Agent Pool.
func (s *Server) Pool() (net.Listener, error) {
	return s.card.listen(PoolPort)
}
func (s *Server) PoolAPI() (net.Listener, error) {
	return s.card.listen(poolAPIPort)
}

// Sites is HTTP for the static sites, as their owner sees them before they have a domain.
func (s *Server) Sites() (net.Listener, error) {
	return s.card.listen(sitesPort)
}

// ServeSSH passes connections to port 22 on to the SSH server of the VPS, so that SSH needs no open port either.
// The SSH server still asks for its own key. Only the owner's devices get there.
func (s *Server) ServeSSH(sshServer string) error {
	listener, err := s.card.listen(sshPort)
	if err != nil {
		return err
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		if !s.isOwners(conn) {
			conn.Close()
			continue
		}
		go func() {
			local, err := net.DialTimeout("tcp", sshServer, answerWithin)
			if err != nil {
				conn.Close()
				return
			}
			Join(conn, local)
		}()
	}
}

func (s *Server) isOwners(conn net.Conn) bool {
	remote := conn.RemoteAddr()
	if remote == nil { // the other end reset it before it was accepted
		return false
	}
	caller, err := s.Authorize(remote.String())
	return err == nil && caller.IsOwners()
}

// Answers checks that the dashboard replies to a request through the tunnel's own network. What it says does not matter.
func (s *Server) Answers(ctx context.Context) error {
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: s.card.dial}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.Host()+"/", nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// Join copies both ways until one side ends, and closes both.
func Join(a, b net.Conn) {
	var once sync.Once
	end := func() { a.Close(); b.Close() }
	go func() { defer once.Do(end); _, _ = io.Copy(a, b) }()
	defer once.Do(end)
	_, _ = io.Copy(b, a)
}

// Caller is the device at the other end of a connection. The zero value is nobody's.
type Caller struct {
	Device string
	Person string // the ID; "" for the agent
	Agent  bool
}

func (c Caller) IsOwners() bool { return !c.Agent && c.Person == accounts.Owner }

// Authorize accepts registered devices only. WireGuard already guarantees that the address is genuine;
// this also cuts off requests still in flight when a device is removed.
func (s *Server) Authorize(remoteAddr string) (Caller, error) {
	remote, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return Caller{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.state.Peers {
		if p.IP == remote.Addr() {
			return Caller{Device: p.Name, Person: p.Person, Agent: p.Agent}, nil
		}
	}
	return Caller{}, ErrNoDevice
}

// Missing are the devices of an older state that this one does not have, each with the ID of its person.
func (s *Server) Missing(old *State) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	missing := map[string]string{}
	for _, p := range old.Peers {
		if !p.Agent && s.state.find(p.Name) < 0 {
			missing[p.Name] = p.Person
		}
	}
	return missing
}

// AddDevice lets a new device of a person in and returns its configuration file.
func (s *Server) AddDevice(person, name string) (file string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(func() (string, error) { return s.state.AddDeviceOf(person, name) })
}

// ReplaceAgent returns a new configuration file for the agent. The previous one stops working.
func (s *Server) ReplaceAgent() (file string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.remove(AgentName); err != nil && !errors.Is(err, ErrNoDevice) {
		return "", err
	}
	return s.add(s.state.AddAgent)
}

func (s *Server) add(register func() (string, error)) (file string, err error) {
	before := s.state.Peers
	if file, err = register(); err != nil {
		return "", err
	}
	if err = s.state.Save(); err == nil {
		err = s.device.IpcSet(s.state.Peers[len(before)].allow())
	}
	if err != nil {
		s.state.Peers = before
		return "", errors.Join(err, s.state.Save())
	}
	return file, nil
}

// RemoveDevice cuts a device off at once.
func (s *Server) RemoveDevice(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remove(name)
}

func (s *Server) remove(name string) error {
	i := s.state.find(name)
	if i < 0 {
		return ErrNoDevice
	}
	// Saved first: a device that is gone from the list but not from the file would be let in again after a restart.
	before := s.state.Peers
	s.state.Peers = append(before[:i:i], before[i+1:]...)
	if err := s.state.Save(); err != nil {
		s.state.Peers = before // still in the list, so that the owner can try again
		return err
	}
	err := s.device.IpcSet(fmt.Sprintf("public_key=%s\nremove=true\n", before[i].PublicKey.hex()))
	s.card.forget(tcpip.AddrFrom4(before[i].IP.As4()))
	return err
}

func (s *Server) Devices(_ context.Context, remoteAddr string) ([]Device, error) {
	report, err := s.device.IpcGet()
	if err != nil {
		return nil, err
	}
	seen := handshakes(report)
	remote, _ := netip.ParseAddrPort(remoteAddr)
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []Device{}
	for _, p := range s.state.Peers {
		d := Device{Name: p.Name, IP: p.IP.String(), Agent: p.Agent, Person: p.Person, Current: p.IP == remote.Addr(), CreatedAt: p.CreatedAt.UnixMilli()}
		if at, ok := seen[p.PublicKey.hex()]; ok {
			ms := at.UnixMilli()
			d.LastSeen, d.Online = &ms, time.Since(at) < onlineWithin
		}
		list = append(list, d)
	}
	return list, nil
}

// handshakes reads each peer's last handshake from WireGuard's status report.
func handshakes(report string) map[string]time.Time {
	seen := map[string]time.Time{}
	peer := ""
	for line := range strings.Lines(report) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch name {
		case "public_key":
			peer = value
		case "last_handshake_time_sec":
			if sec, err := strconv.ParseInt(value, 10, 64); err == nil && sec > 0 {
				seen[peer] = time.Unix(sec, 0)
			}
		}
	}
	return seen
}

// UseHome makes the tunnel give out these addresses for the home network, in place of the VPS's own one while there are any.
// They have to come from HomeAddresses.
func (s *Server) UseHome(addresses func() []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.home = addresses
}

// Addresses tells devices where to call from now on.
func (s *Server) Addresses() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.endpoints()
}

// Endpoint returns the addresses that the owner has set.
func (s *Server) Endpoint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Endpoint
}

func (s *Server) SetEndpoint(addresses string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.state.SetEndpoint(addresses); err != nil {
		return err
	}
	return s.state.Save()
}
