package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/unixtest"
)

func newState(t *testing.T, endpoint string) *State {
	t.Helper()
	s, err := LoadState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetEndpoint(endpoint); err != nil {
		t.Fatal(err)
	}
	return s
}

func freePort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func get(t *testing.T, file string, wait time.Duration) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key.conf")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := OpenKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	conn, err := key.Connect(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://dashboard/", nil)
	res, err := (&http.Client{Transport: &http.Transport{DialContext: conn.Dial}}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return string(body), err
}

// Runs both ends of the real tunnel over loopback.
func TestTunnel(t *testing.T) {
	port := freePort(t)
	state := newState(t, (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	mac, err := state.AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	server, err := Listen(state, port)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	listener, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, err := server.Authorize(r.RemoteAddr)
		if err != nil {
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == AddressesPath {
			json.NewEncoder(w).Encode(server.Addresses())
			return
		}
		if caller.Agent {
			io.WriteString(w, "agent ")
		}
		list, _ := server.Devices(r.Context(), r.RemoteAddr)
		for _, d := range list {
			if d.Current && d.Online {
				io.WriteString(w, "hello "+d.Name)
			}
		}
	}))

	if got, err := get(t, mac, 10*time.Second); err != nil || got != "hello mac" {
		t.Fatalf("first device: %q, %v", got, err)
	}
	ipad, err := server.AddDevice("m-1", "ipad")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := get(t, ipad, 10*time.Second); err != nil || got != "hello ipad" {
		t.Fatalf("device added while running: %q, %v", got, err)
	}
	stranger, err := newState(t, state.Endpoint).AddDevice("stranger")
	if err != nil {
		t.Fatal(err)
	}
	// Right server key, unknown device key.
	forged, _ := ParseClient(stranger)
	forged.ServerKey, _ = state.PrivateKey.public()
	if got, err := get(t, forged.String(), 2*time.Second); err == nil {
		t.Errorf("an unknown key got %q", got)
	}
	// A known device that claims another device's address.
	spoofed, _ := ParseClient(ipad)
	spoofed.Address = netip.MustParseAddr("10.213.77.2")
	if got, err := get(t, spoofed.String(), 2*time.Second); err == nil {
		t.Errorf("a spoofed address got %q", got)
	}
	if err := server.RemoveDevice("ipad"); err != nil {
		t.Fatal(err)
	}
	if got, err := get(t, ipad, 2*time.Second); err == nil {
		t.Errorf("a removed device got %q", got)
	}
	if got, err := get(t, mac, 10*time.Second); err != nil || got != "hello mac" {
		t.Errorf("the other device after a removal: %q, %v", got, err)
	}

	oldAgent, err := server.ReplaceAgent()
	if err != nil {
		t.Fatal(err)
	}
	newAgent, err := server.ReplaceAgent()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := get(t, newAgent, 10*time.Second); err != nil || got != "agent hello "+AgentName {
		t.Errorf("the agent: %q, %v", got, err)
	}
	if got, err := get(t, oldAgent, 2*time.Second); err == nil {
		t.Errorf("the replaced agent key got %q", got)
	}

	saved, err := LoadState(filepath.Dir(state.path))
	if err != nil || len(saved.Peers) != 2 || !saved.Peers[1].Agent || saved.PrivateKey != state.PrivateKey {
		t.Errorf("saved state: %d devices, %v", len(saved.Peers), err)
	}
	raw, _ := os.ReadFile(state.path)
	macKey, _ := ParseClient(mac)
	if strings.Contains(string(raw), macKey.PrivateKey.String()) {
		t.Error("a device's private key was stored on the server")
	}
	if info, err := os.Stat(state.path); err != nil || !unixtest.HasMode(info, 0o600) {
		t.Errorf("mode = %v, %v; want 600", info.Mode(), err)
	}
}

func TestAddDevice(t *testing.T) {
	s := newState(t, "vps.example.com")
	if _, err := s.AddDeviceOf("", "x"); err == nil {
		t.Error("a device without a person")
	}
	if _, err := s.AddDeviceOf("m-1", OwnersFirst); !errors.Is(err, ErrNameTaken) || s.HasDeviceOf("m-1") {
		t.Errorf("a member took the name of the owner's first device: %v", err)
	}
	for _, name := range []string{"", "Mac", "a b", "-a", "../x", "a\nb", strings.Repeat("a", 32)} {
		if _, err := s.AddDevice(name); !errors.Is(err, ErrBadName) {
			t.Errorf("AddDevice(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"a", "b"} {
		if _, err := s.AddDevice(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddDevice("a"); !errors.Is(err, ErrNameTaken) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := s.AddDevice(AgentName); !errors.Is(err, ErrNameTaken) {
		t.Errorf("a device took the agent's name: %v", err)
	}
	if s.Peers[0].IP == s.Peers[1].IP {
		t.Error("two devices share an address")
	}
}

// The VPS adds its own address to those of the owner, and the key file has to stay valid then.
func TestManyAddresses(t *testing.T) {
	list := make([]string, maxEndpoints)
	for i := range list {
		list[i] = fmt.Sprintf("vps%d.example.com", i)
	}
	state := newState(t, strings.Join(list, ","))
	file, err := state.AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseClient(file); err != nil {
		t.Error(err)
	}
	if state.SetEndpoint(strings.Join(append(list, "one.more"), ",")) == nil {
		t.Error("too many addresses were accepted")
	}
}

func TestSetEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.5": "203.0.113.5:51820", "vps.example.com:443": "vps.example.com:443",
		"192.0.2.1, vps.example.com ,192.0.2.1": "192.0.2.1:51820, vps.example.com:51820", "192.0.2.1,,": "", "192.0.2.1, a b": "",
		"2001:db8::1": "[2001:db8::1]:51820", "[2001:db8::1]:9": "[2001:db8::1]:9",
		"": "", "a b": "", "host:0": "", "host:99999": "", "x\nPostUp = id": "", "https://a.example": "",
	} {
		s := &State{}
		err := s.SetEndpoint(in)
		if s.Endpoint != want || (err == nil) != (want != "") {
			t.Errorf("SetEndpoint(%q) = %q, %v; want %q", in, s.Endpoint, err, want)
		}
	}
}

// Another port than the usual one leads to a VPS when the computer or the router has more than one.
func TestPortFromOutside(t *testing.T) {
	dir := t.TempDir()
	write := func(raw string) *State {
		if err := os.WriteFile(filepath.Join(dir, "tunnel.json"), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := LoadState(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	key, _ := newKey()
	old := write(`{"privateKey":"` + key.String() + `","endpoint":"","peers":null}`)
	if err := errors.Join(old.SetEndpoint("vps.example.com"), old.Save()); err != nil || old.Endpoint != "vps.example.com:51820" {
		t.Errorf("a file from before there was a port: %q, %v", old.Endpoint, err)
	}
	if raw, _ := os.ReadFile(old.path); strings.Contains(string(raw), `"port"`) {
		t.Errorf("it changed for no reason: %s", raw)
	}
	s := write(`{"privateKey":"` + key.String() + `","endpoint":"","port":51821,"peers":null}`)
	if err := errors.Join(s.SetEndpoint("vps.example.com, 192.0.2.1:443"), s.Save()); err != nil || s.Endpoint != "vps.example.com:51821, 192.0.2.1:443" {
		t.Errorf("the addresses are %q, %v", s.Endpoint, err)
	}
	if s, err := LoadState(dir); err != nil || s.Port != 51821 {
		t.Errorf("saved %+v, %v", s, err)
	}
	// In the network at home nothing is between the devices and the VPS.
	if own := ownAddress(); own != "" && !strings.HasSuffix(own, ":51820") {
		t.Errorf("at home devices call %s", own)
	}
}

// On Linux and macOS the VPS has an address that only its computer knows.
func TestNoDeviceGetsAnAddressFromInside(t *testing.T) {
	const inside = "10.213.76.2:51820"
	own, before := inside, ownAddress
	ownAddress = func() string { return own }
	t.Cleanup(func() { ownAddress = before })
	s := newState(t, "192.0.2.5")
	if got := s.endpoints(); !slices.Equal(got, []string{"192.0.2.5:51820"}) {
		t.Errorf("behind a computer: %q", got)
	}
	own = "192.0.2.9:51820"
	if got := s.endpoints(); !slices.Equal(got, []string{"192.0.2.9:51820", "192.0.2.5:51820"}) {
		t.Errorf("with an address of its own: %q", got)
	}
	for _, bad := range []string{"10.213.76.2", "vps.example.com, 10.213.76.1:9", "::ffff:10.213.76.2"} {
		if err := s.SetEndpoint(bad); !errors.Is(err, ErrBadEndpoint) || s.Endpoint != "192.0.2.5:51820" {
			t.Errorf("%s: %v, now %s", bad, err, s.Endpoint)
		}
	}
	s.Endpoint, own = inside, inside
	if got := s.endpoints(); len(got) != 0 {
		t.Errorf("from an old file: %q", got)
	}
	for _, own = range []string{inside, ""} { // the second is a VPS without a network
		if _, err := s.AddDevice("mac"); !errors.Is(err, ErrBadEndpoint) || len(s.Peers) != 0 {
			t.Errorf("a key without an address: %v", err)
		}
	}
}

// The computer that runs the VPS says what these are, so they are checked like everything from outside.
func TestHomeAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.20:51820": "192.168.1.20:51820", "10.0.0.5:51821": "10.0.0.5:51821", "203.0.113.5:9": "203.0.113.5:9",
		"[2001:db8::1]:51820": "[2001:db8::1]:51820", "[::ffff:192.168.1.20]:51820": "192.168.1.20:51820",
		"": "", "192.168.1.20": "", "192.168.1.20:0": "", "192.168.1.20:70000": "", "vps.example.com:51820": "",
		"192.168.1.20:51820\nPostUp = id": "", "127.0.0.1:51820": "", "[::1]:51820": "", "0.0.0.0:51820": "", "[::]:51820": "",
		"169.254.169.254:80": "", "[fe80::1%eth0]:51820": "", "[2001:db8::1%eth0]:51820": "", "224.0.0.1:51820": "", "255.255.255.255:51820": "",
		"[::ffff:127.0.0.1]:51820": "", "10.213.76.2:51820": "", "[::ffff:10.213.76.2]:51820": "", "10.213.77.1:51820": "",
	} {
		if got := HomeAddresses([]string{in}); strings.Join(got, " ") != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	list := []string{"a", "192.0.2.1:1", "127.0.0.1:1", "192.0.2.1:1", "192.0.2.2:1", "192.0.2.3:1", "192.0.2.4:1", "192.0.2.5:1"}
	if got := HomeAddresses(list); !slices.Equal(got, []string{"192.0.2.1:1", "192.0.2.2:1", "192.0.2.3:1", "192.0.2.4:1"}) {
		t.Errorf("of many: %q", got)
	}
}

// Behind a Linux or macOS computer, key files and the devices that are connected get the address of the computer.
func TestAddressOfTheComputer(t *testing.T) {
	own, before := "10.213.76.2:51820", ownAddress
	ownAddress = func() string { return own }
	t.Cleanup(func() { ownAddress = before })
	s := newState(t, "192.0.2.5:51821, vps.example.com")
	server := &Server{state: s}
	if got := server.Addresses(); !slices.Equal(got, []string{"192.0.2.5:51821", "vps.example.com:51820"}) {
		t.Errorf("before the agent said anything: %q", got)
	}
	var home []string
	server.UseHome(func() []string { return home })
	home = []string{"192.0.2.9:51821", "10.213.76.1:51820"}
	want := []string{"192.0.2.9:51821", "192.0.2.5:51821", "vps.example.com:51820"}
	if got := server.Addresses(); !slices.Equal(got, want) || len(home) != 2 || home[0] != "192.0.2.9:51821" || home[1] != "10.213.76.1:51820" {
		t.Errorf("moved: %q, and the list of the agent is %q now", got, home)
	}
	file, err := s.AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	if client, err := ParseClient(file); err != nil || !slices.Equal(client.Endpoints, want) || strings.Contains(file, "10.213.76.") {
		t.Errorf("the key file has %q, %v", client.Endpoints, err)
	}
	home = []string{"192.0.2.5:51821"} // the owner entered the same one
	if got := server.Addresses(); !slices.Equal(got, want[1:]) {
		t.Errorf("the same address: %q", got)
	}
	home, own = nil, "192.0.2.7:51820" // as under Hyper-V
	if got := server.Addresses(); len(got) != 3 || got[0] != own {
		t.Errorf("with an address of its own: %q", got)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(s.path); strings.Contains(string(raw), "192.0.2.9") {
		t.Errorf("saved with what only the agent knows: %s", raw)
	}
}

func TestAtPort(t *testing.T) {
	file, err := newState(t, "vps.example.com").AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	client, err := ParseClient(file)
	if err != nil {
		t.Fatal(err)
	}
	for want, moved := range map[string]Client{
		"127.0.0.1:51821":     client.AtPort(netip.MustParseAddrPort("127.0.0.1:51821")),
		"[2001:db8::1]:51821": client.AtPort(netip.MustParseAddrPort("[2001:db8::1]:51821")),
		"127.0.0.1:51820":     client.At(netip.MustParseAddr("127.0.0.1")),
	} {
		again, err := ParseClient(moved.String())
		if err != nil || !slices.Equal(again.Endpoints, []string{want}) || again.PrivateKey != client.PrivateKey {
			t.Errorf("%q, %v; want %s", again.Endpoints, err, want)
		}
	}
	if len(client.Endpoints) == 0 || !slices.Contains(client.Endpoints, "vps.example.com:51820") {
		t.Errorf("the first one changed: %q", client.Endpoints)
	}
}

// A device tries every address, and learns new ones from the VPS.
func TestDeviceFollowsTheVPS(t *testing.T) {
	port := freePort(t)
	works := (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String()
	state := newState(t, "127.0.0.1:9, "+works)
	file, err := state.AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	server, err := Listen(state, port)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	listener, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `["vps.example.com:51820"]`)
	}))
	client, _ := ParseClient(file)
	client.Endpoints = []string{"127.0.0.1:9", works} // leaves out the address of this machine
	path := filepath.Join(t.TempDir(), "key.conf")
	if err := os.WriteFile(path, []byte(client.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := OpenKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := key.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if conn.Endpoint != works || conn.Check(t.Context()) != nil {
		t.Errorf("connected to %s", conn.Endpoint)
	}
	saved, err := OpenKeyFile(path)
	if want := []string{"vps.example.com:51820", works}; err != nil || !slices.Equal(saved.learned, want) {
		t.Errorf("saved %v, %v; want %v", saved.learned, err, want)
	}
	if now, err := os.ReadFile(path); err != nil || string(now) != client.String() {
		t.Error("the key file was written again")
	}
	// A power cut can leave anything in the file with addresses.
	if err := os.WriteFile(AddressesFile(path), []byte("\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if saved, err = OpenKeyFile(path); err != nil || !slices.Equal(saved.endpoints(), client.Endpoints) {
		t.Errorf("after damage: %v, %v", saved.endpoints(), err)
	}
}

// A VPS in wrong hands must not give its devices so many addresses that they are busy for hours.
func TestDeviceLearnsOnlyAFewAddresses(t *testing.T) {
	port := freePort(t)
	works := (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String()
	state := newState(t, works)
	file, err := state.AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	server, err := Listen(state, port)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	listener, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	var list []string // what the VPS says
	go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(list) }))
	client, _ := ParseClient(file)
	client.Endpoints = []string{works} // leaves out the address of this machine
	path := filepath.Join(t.TempDir(), "key.conf")
	if err := os.WriteFile(path, []byte(client.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	many := make([]string, 500)
	for i := range many {
		many[i] = fmt.Sprintf("vps%d.example.com:51820", i)
	}
	key, err := OpenKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	list = many
	conn, err := key.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, tc := range []struct {
		says, learns []string
	}{
		{many, nil},
		{many[:maxAnnounced+1], nil},
		{many[:maxAnnounced], append(slices.Clone(many[:maxAnnounced]), works)}, // the most that a real one says
	} {
		list = tc.says
		key.learn(t.Context(), conn)
		if saved, err := OpenKeyFile(path); err != nil || !slices.Equal(saved.learned, tc.learns) {
			t.Errorf("after %d addresses it has %v, %v", len(tc.says), saved.learned, err)
		}
	}
	// A file from before there was a limit. The address that worked is its last one.
	if err := os.WriteFile(AddressesFile(path), []byte(strings.Join(append(many, "moved.example.com:51820"), ", ")), 0o600); err != nil {
		t.Fatal(err)
	}
	if saved, err := OpenKeyFile(path); err != nil || len(saved.learned) != maxLearned || saved.learned[maxLearned-1] != "moved.example.com:51820" {
		t.Errorf("from a long file: %v, %v", saved.learned, err)
	}
}

// SSH goes through the tunnel for the owner's devices, and for nobody else's.
func TestSSH(t *testing.T) {
	port := freePort(t)
	state := newState(t, (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	mac, err1 := state.AddDevice("mac")
	agent, err2 := state.AddAgent()
	member, err5 := state.AddDeviceOf("m-1", "member")
	server, err3 := Listen(state, port)
	sshd, err4 := net.Listen("tcp", "127.0.0.1:0")
	if err := errors.Join(err1, err2, err3, err4, err5); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	defer sshd.Close()
	go func() {
		for {
			c, err := sshd.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	web, err := server.HTTP() // what clients use to see whether the VPS answers
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(web, http.NotFoundHandler())
	go server.ServeSSH(sshd.Addr().String())

	for file, want := range map[string]string{mac: "hello", agent: "", member: ""} {
		client, err := ParseClient(file)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := (&KeyFile{path: filepath.Join(t.TempDir(), "k"), client: client}).Connect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ssh, err := conn.DialForward(t.Context(), Forwards[0])
		if err != nil {
			t.Fatal(err)
		}
		ssh.SetDeadline(time.Now().Add(5 * time.Second))
		ssh.Write([]byte("hello"))
		got := make([]byte, 5)
		n, _ := io.ReadFull(ssh, got)
		if string(got[:n]) != want {
			t.Errorf("got %q, want %q", got[:n], want)
		}
		ssh.Close()
		conn.Close()
	}
}

// goneConn is a connection that was reset before it was accepted.
type goneConn struct{ net.Conn }

func (goneConn) RemoteAddr() net.Addr { return nil }

func TestResetBeforeAccept(t *testing.T) {
	if (&Server{state: &State{}}).isOwners(goneConn{}) {
		t.Error("a connection from nowhere got to the SSH server")
	}
}

// The VPS is not a router: a device that asks for the whole network still reaches only the VPS itself.
func TestDevicesCannotReachEachOther(t *testing.T) {
	port := freePort(t)
	state := newState(t, (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	mac, err1 := state.AddDevice("mac")
	member, err2 := state.AddDeviceOf("m-1", "member")
	server, err3 := Listen(state, port)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	web, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(web, http.NotFoundHandler())
	connect := func(file string) (*Client, *Connection) {
		client, err := ParseClient(file)
		if err != nil {
			t.Fatal(err)
		}
		dev, stack, err := start(client.Address, fmt.Sprintf("private_key=%s\npublic_key=%s\nallowed_ip=0.0.0.0/0\nendpoint=127.0.0.1:%d\n", client.PrivateKey.hex(), client.ServerKey.hex(), port))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(dev.Close)
		conn := &Connection{net: stack}
		if err := conn.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		return &client, conn
	}
	owner, theirs := connect(mac)
	listener, err := theirs.net.ListenTCP(&net.TCPAddr{Port: 5000})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	local, err := net.Listen("tcp", "127.0.0.1:0") // stands for Agent Pool and SSH on the VPS
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	_, attacker := connect(member)
	for _, target := range []netip.AddrPort{netip.AddrPortFrom(owner.Address, 5000), local.Addr().(*net.TCPAddr).AddrPort()} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		if conn, err := attacker.net.DialContextTCPAddrPort(ctx, target); err == nil {
			conn.Close()
			t.Errorf("a member reached %s", target)
		}
		cancel()
	}
}

// Devices from before there were members are the owner's.
func TestOldDevicesAreTheOwners(t *testing.T) {
	s := newState(t, "vps.example.com")
	_, err1 := s.AddDevice("mac")
	_, err2 := s.AddAgent()
	_, err3 := s.AddDeviceOf("m-1", "member")
	s.Peers[0].Person = "" // as it was saved then
	if err := errors.Join(err1, err2, err3, s.Save()); err != nil {
		t.Fatal(err)
	}
	old, err := LoadState(filepath.Dir(s.path))
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{state: old}
	for i, want := range []Caller{{Device: "mac", Person: accounts.Owner}, {Device: AgentName, Agent: true}, {Device: "member", Person: "m-1"}} {
		got, err := server.Authorize(netip.AddrPortFrom(old.Peers[i].IP, 1).String())
		if err != nil || got != want || got.IsOwners() != (i == 0) {
			t.Errorf("%+v, %v; want %+v", got, err, want)
		}
	}
}

// A device that cannot be deleted because the disk is full stays in the list, so that it can be tried again. It must
// never be gone from the list only, and back after a restart.
func TestFailedRemovalCanBeTriedAgain(t *testing.T) {
	state := newState(t, "192.0.2.1")
	for _, name := range []string{"mac", "lost"} {
		if _, err := state.AddDevice(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := state.Save(); err != nil {
		t.Fatal(err)
	}
	server, err := Listen(state, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	const lost = "10.213.77.3:1"
	blocked := state.path + ".tmp" // a folder in place of the file makes Save fail
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := server.RemoveDevice("lost"); err == nil {
		t.Fatal("removed without saving")
	}
	if caller, err := server.Authorize(lost); err != nil || caller.Device != "lost" {
		t.Errorf("after the failure: %+v, %v", caller, err)
	}
	if err := errors.Join(os.Remove(blocked), server.RemoveDevice("lost")); err != nil {
		t.Fatalf("second try: %v", err)
	}
	if _, err := server.Authorize(lost); !errors.Is(err, ErrNoDevice) {
		t.Errorf("still let in: %v", err)
	}
	if report, err := server.device.IpcGet(); err != nil || strings.Count(report, "public_key=") != 1 {
		t.Errorf("WireGuard still knows the device: %v", err)
	}
	if again, err := LoadState(filepath.Dir(state.path)); err != nil || again.find("lost") >= 0 || again.find("mac") < 0 {
		t.Errorf("after a restart: %v, %v", again.Peers, err)
	}
}
