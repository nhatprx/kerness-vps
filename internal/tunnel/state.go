// Package tunnel is the only way to reach the dashboard: a WireGuard network that lives inside the program.
// It needs no account, no outside service and no root rights.
package tunnel

import (
	"cmp"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/config"
)

const (
	// Port is the UDP port that WireGuard listens on inside the VPS. Outside it may be another one, see State.Port.
	Port = 51820
	// mtu leaves room for WireGuard to run inside another VPN whose own MTU is 1280.
	mtu       = 1200
	keepAlive = 25 // seconds; keeps the path through home routers open
)

var (
	subnet = netip.MustParsePrefix("10.213.77.0/24")
	// ServerIP is the dashboard's address inside the tunnel.
	ServerIP = subnet.Addr().Next()
	// inside is the network between a Linux or macOS computer and its VPS. It exists only in one program of that computer.
	inside = netip.MustParsePrefix("10.213.76.0/24")

	deviceName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

	ErrBadName     = errors.New("A device name can only have lowercase letters a to z, numbers and hyphens. It starts with a letter or number and has at most 31 characters")
	ErrNameTaken   = errors.New("There is already a device with this name")
	ErrNoDevice    = errors.New("This device does not exist")
	ErrBadEndpoint = errors.New("Addresses must be IPs or domain names, with or without a port, with commas between them. Example: 203.0.113.5, vps.example.com:51820")
	errInside      = fmt.Errorf("Your devices cannot reach %s: only the computer that runs the VPS knows these addresses. %w", inside, ErrBadEndpoint)
	errNoAddress   = fmt.Errorf("First enter an address where your devices reach the VPS. %w", ErrBadEndpoint)
	errNoPerson    = errors.New("A device must belong to a person")
	errFull        = errors.New("There are no addresses left for new devices")
)

// key is a WireGuard key: 32 bytes, written as base64 in files.
type key [32]byte

func (k key) MarshalText() ([]byte, error) { return []byte(k.String()), nil }
func (k key) String() string               { return base64.StdEncoding.EncodeToString(k[:]) }
func (k key) hex() string                  { return hex.EncodeToString(k[:]) }

func (k *key) UnmarshalText(text []byte) error {
	raw, err := base64.StdEncoding.DecodeString(string(text))
	if err != nil || len(raw) != len(k) {
		return errors.New("This WireGuard key is not valid")
	}
	copy(k[:], raw)
	return nil
}

func newKey() (key, error) {
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return key{}, err
	}
	return key(private.Bytes()), nil
}

func (k key) public() (key, error) {
	private, err := ecdh.X25519().NewPrivateKey(k[:])
	if err != nil {
		return key{}, err
	}
	return key(private.PublicKey().Bytes()), nil
}

type peer struct {
	Name      string     `json:"name"`
	PublicKey key        `json:"publicKey"`
	IP        netip.Addr `json:"ip"`
	CreatedAt time.Time  `json:"createdAt"`
	// Agent marks the agent on the computer that runs the VPS. It may only use its own endpoint, not the dashboard.
	Agent bool `json:"agent,omitempty"`
	// Person is the ID of the person whose device this is. Only the agent has none.
	Person string `json:"person,omitempty"`
}

// AgentName is the device name of the agent. It is also this on Linux and macOS, because installed VPSs know it.
const AgentName = "windows-agent"

// State is everything the tunnel remembers. Devices' private keys are never part of it.
type State struct {
	PrivateKey key    `json:"privateKey"`
	Endpoint   string `json:"endpoint"` // where devices call, as host:port, with commas between several
	// Port is where devices call when an address has no port of its own. It is 0 for the usual one. A computer with
	// several VPSs, or with another program on the usual port, passes this one on to the VPS.
	Port  uint16 `json:"port,omitempty"`
	Peers []peer `json:"peers"`

	path string
	home func() []string // see Server.UseHome
}

// LoadState returns an empty, unsaved state when dir has none.
func LoadState(dir string) (*State, error) {
	s := &State{path: filepath.Join(dir, "tunnel.json")}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.PrivateKey, err = newKey()
		return s, err
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, s); err != nil {
		return nil, fmt.Errorf("Could not read %s: %w", s.path, err)
	}
	for i, p := range s.Peers {
		if p.Person == "" && !p.Agent { // from before there were members
			s.Peers[i].Person = accounts.Owner
		}
	}
	return s, nil
}

// HasDeviceOf tells whether a person can connect at all.
func (s *State) HasDeviceOf(person string) bool {
	return slices.ContainsFunc(s.Peers, func(p peer) bool { return p.Person == person })
}

func (s *State) Save() error { return config.WriteJSON(s.path, s) }

// SetEndpoint accepts one or more addresses with commas in between, each with or without a port.
func (s *State) SetEndpoint(addresses string) error {
	list, err := parseEndpoints(addresses, cmp.Or(s.Port, Port))
	switch {
	case len(list) > maxEndpoints:
		err = ErrBadEndpoint
	case slices.ContainsFunc(list, isInside):
		err = errInside
	}
	if err == nil {
		s.Endpoint = strings.Join(list, ", ")
	}
	return err
}

const maxEndpoints = 8

// parseEndpoints gives addresses without a port this one.
func parseEndpoints(addresses string, usual uint16) ([]string, error) {
	var list []string
	for address := range strings.SplitSeq(addresses, ",") {
		address = strings.TrimSpace(address)
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			host, port = strings.Trim(address, "[]"), strconv.Itoa(int(usual))
		}
		number, err := strconv.ParseUint(port, 10, 16)
		_, ipErr := netip.ParseAddr(host)
		if err != nil || number == 0 || (ipErr != nil && !hostname.MatchString(host)) {
			return nil, ErrBadEndpoint
		}
		if endpoint := net.JoinHostPort(host, port); !slices.Contains(list, endpoint) {
			list = append(list, endpoint)
		}
	}
	return list, nil
}

// isInside finds addresses that exist only on the computer that runs the VPS. A device would wait for each of them in vain.
func isInside(endpoint string) bool {
	host, _, _ := net.SplitHostPort(endpoint)
	ip, err := netip.ParseAddr(host)
	return err == nil && inside.Contains(ip.Unmap())
}

// maxHome is how many addresses the computer that runs the VPS can have at home.
const maxHome = 4

// HomeAddresses keeps those of the addresses that devices at home can call, each as IP:PORT. The computer that runs the VPS
// says them. A wrong one only costs a device time: the key of the VPS decides whom it talks to.
func HomeAddresses(addresses []string) []string {
	var list []string
	for _, text := range addresses {
		address, err := netip.ParseAddrPort(text)
		ip := address.Addr().Unmap()
		if err != nil || address.Port() == 0 || !ip.IsGlobalUnicast() || ip.Zone() != "" || inside.Contains(ip) || subnet.Contains(ip) {
			continue
		}
		if text = netip.AddrPortFrom(ip, address.Port()).String(); len(list) < maxHome && !slices.Contains(list, text) {
			list = append(list, text)
		}
	}
	return list
}

// endpoints starts with the addresses in the home network, which are the shortest way for devices there. They are the VPS's
// own one, or those of its computer when that passes a port on to the VPS.
func (s *State) endpoints() []string {
	list, _ := parseEndpoints(s.Endpoint, cmp.Or(s.Port, Port)) // was checked when it was set
	list = slices.DeleteFunc(list, isInside)                    // an owner can also write into the file
	var home []string
	if s.home != nil {
		home = slices.Clone(s.home())
	}
	if len(home) == 0 {
		home = []string{ownAddress()}
	}
	home = slices.DeleteFunc(home, func(address string) bool {
		return address == "" || isInside(address) || slices.Contains(list, address)
	})
	return append(home, list...)
}

// ownAddress is the VPS's. Its port is the one inside, because nothing is between it and the VPS.
var ownAddress = func() string { return OwnAddress(Port) } // a test can change it

// OwnAddress is the address that this computer uses towards the internet, with a port of it, or "" without a network.
// It sends nothing.
func OwnAddress(port uint16) string {
	conn, err := net.Dial("udp4", "192.0.2.1:9") // an address reserved for documentation
	if err != nil {
		return ""
	}
	defer conn.Close()
	return net.JoinHostPort(conn.LocalAddr().(*net.UDPAddr).IP.String(), strconv.Itoa(int(port)))
}

var hostname = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// OwnersFirst is the device that "vps-control setup" makes when the owner has none. No member can take its name.
const OwnersFirst = "first"

// AddDevice registers a device of the owner and returns its configuration file, which holds the only copy of its private key.
func (s *State) AddDevice(name string) (file string, err error) {
	return s.AddDeviceOf(accounts.Owner, name)
}

// AddDeviceOf is AddDevice for any person.
func (s *State) AddDeviceOf(person, name string) (file string, err error) {
	if person == "" {
		return "", errNoPerson
	}
	if name == AgentName || (name == OwnersFirst && person != accounts.Owner) {
		return "", ErrNameTaken
	}
	return s.add(peer{Name: name, Person: person})
}

// AddAgent is AddDevice for the agent.
func (s *State) AddAgent() (file string, err error) { return s.add(peer{Name: AgentName, Agent: true}) }

func (s *State) add(p peer) (file string, err error) {
	if !deviceName.MatchString(p.Name) {
		return "", ErrBadName
	}
	if s.find(p.Name) >= 0 {
		return "", ErrNameTaken
	}
	endpoints := s.endpoints()
	if len(endpoints) == 0 {
		return "", errNoAddress
	}
	ip, err := s.freeIP()
	if err != nil {
		return "", err
	}
	private, err := newKey()
	if err != nil {
		return "", err
	}
	public, err := private.public()
	if err != nil {
		return "", err
	}
	server, err := s.PrivateKey.public()
	if err != nil {
		return "", err
	}
	p.PublicKey, p.IP, p.CreatedAt = public, ip, time.Now()
	s.Peers = append(s.Peers, p)
	return Client{PrivateKey: private, Address: ip, ServerKey: server, Endpoints: endpoints}.String(), nil
}

func (s *State) find(name string) int {
	return slices.IndexFunc(s.Peers, func(p peer) bool { return p.Name == name })
}

func (s *State) freeIP() (netip.Addr, error) {
	last := netip.MustParseAddr("10.213.77.254")
	for ip := ServerIP.Next(); ip.Compare(last) <= 0; ip = ip.Next() {
		if !slices.ContainsFunc(s.Peers, func(p peer) bool { return p.IP == ip }) {
			return ip, nil
		}
	}
	return netip.Addr{}, errFull
}
