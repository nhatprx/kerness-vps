package setup

import (
	"cmp"
	"crypto/rand"
	_ "embed"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"vps-control/internal/config"
	"vps-control/internal/host"
	"vps-control/internal/tunnel"
)

// Script holds what the installer does with Windows and Hyper-V. See agent.RunScript.
//
//go:embed setup.ps1
var Script []byte

//go:embed first-boot.sh
var firstBoot []byte

//go:embed vps-setup.service
var setupUnit []byte

// The first login needs no password of its own: this user runs the dashboard, whose rights equal root's anyway.
// SSH takes keys only, and there are none until the owner adds one. The password of root is for the screen of the VPS: the
// window of Hyper-V, or the command "console".
const userData = `#cloud-config
hostname: @NAME@
ssh_pwauth: false
disable_root: true
users:
  - name: vps
    gecos: VPS Control
    shell: /bin/bash
    lock_passwd: true
    sudo: ALL=(ALL) NOPASSWD:ALL
chpasswd:
  expire: false
  users:
    - {name: root, password: "@ROOT@", type: hash}
runcmd: # only ever runs once, so a unit does the work. Lets go of the CD, because it cannot be taken out while it is in use
  - install -d -m 700 /run/vps-cd /var/lib/vps-setup
  - mount -o ro /dev/disk/by-label/CIDATA /run/vps-cd
  - cp /run/vps-cd/* /var/lib/vps-setup/
  - install -m 644 /run/vps-cd/vps-setup.service /etc/systemd/system/
  - systemctl enable vps-setup.service
  - sync
  - umount /run/vps-cd
  - eject /dev/disk/by-label/CIDATA || true
  - systemctl start --no-block vps-setup.service
`

// CardAddress is the MAC address of the network card that a VPS has on Linux and macOS. Each VPS is alone in its network, so
// all of them have the same one.
const CardAddress = "52:54:00:4d:01:01"

// The network that internal/usernet makes on Linux and macOS. There is no DHCP in it.
const networkConfig = `version: 2
ethernets:
  vps:
    match: {macaddress: "` + CardAddress + `"}
    set-name: eth0
    addresses: [10.213.76.2/24]
    routes: [{to: default, via: 10.213.76.1}]
    nameservers: {addresses: [10.213.76.1]}
`

// Seed is what makes a plain Ubuntu into the owner's VPS.
type Seed struct {
	CD []byte // for the first start; holds the private key of the VPS
	// The keys of the computer that runs the VPS, whatever its system is. It calls 127.0.0.1 when it passes a port on, and
	// otherwise the address that the VPS says, see tunnel.Client.At and AtPort.
	Windows, Agent tunnel.Client
}

// Server is what the owner chose for the VPS.
type Server struct {
	Name         string `json:"server"`
	PasswordHash string `json:"passwordHash"` // of the dashboard
	RootHash     string `json:"rootHash"`
	// Port is the UDP port that devices call from outside, or 0 for the usual one.
	Port uint16 `json:"port,omitempty"`
	// Computer is the address at home of the computer that runs the VPS, if that passes Port on to the VPS. So it is on Linux
	// and macOS, where the VPS has no address of its own. Hyper-V connects the VPS to the home network, and this stays empty.
	Computer netip.Addr `json:"computer,omitzero"`
	// HostKey is the public key whose orders the VPS obeys, see internal/host. Without one, the VPS takes the first that it is
	// offered.
	HostKey string `json:"hostKey,omitempty"`
}

// The installer keeps folders with these names next to those of the VPSs.
var ourNames = regexp.MustCompile(`^(keys|drive|agent|seed)-`)

var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// CheckName accepts what Linux takes as the name of a computer.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return errors.New("Use 1 to 32 small letters, digits and hyphens, with no hyphen at either end")
	}
	if ours := ourNames.FindString(name); ours != "" {
		return errors.New("Names that start with " + ours + " are for the installer itself. Please choose another one")
	}
	return nil
}

var validHash = regexp.MustCompile(`^\$2a\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)

// MaxRootPassword is in bytes. What comes after would not count.
const MaxRootPassword = 72

// RootCost is lower in tests that install many times: with -race, one password takes half a second.
var RootCost = 12

// HashRoot returns the password in a form that Linux knows.
func HashRoot(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), RootCost)
	return string(hash), err
}

// NewSeed makes new keys, for a moment also in a directory below parent, which has to be private. programs is what deploy/install.sh needs next to it, by file name.
func NewSeed(parent string, server Server, programs map[string][]byte) (Seed, error) {
	var s Seed
	if err := CheckName(server.Name); err != nil {
		return s, err
	}
	if !validHash.MatchString(server.RootHash) {
		return s, errors.New("The password of root is not valid")
	}
	files, windows, agent, err := NewState(parent, server)
	if err != nil {
		return s, err
	}
	s.Windows, s.Agent = windows, agent
	for name, content := range map[string][]byte{
		"user-data": []byte(strings.NewReplacer("@NAME@", server.Name, "@ROOT@", server.RootHash).Replace(userData)), "meta-data": []byte("instance-id: vps-" + strings.ToLower(rand.Text()) + "\n"), "first-boot.sh": firstBoot,
		"vps-setup.service": setupUnit,
	} {
		files[name] = content
	}
	if server.Computer.IsValid() {
		files["network-config"] = []byte(networkConfig)
	}
	for name, content := range programs {
		files[name] = content
	}
	s.CD = iso("CIDATA", files)
	return s, nil
}

// NewState makes the keys of a VPS and of the computer that runs it: the first files of the dashboard by their names, and the
// two keys that Seed explains. It uses a directory below parent for a moment, which has to be private.
func NewState(parent string, server Server) (files map[string][]byte, computer, agent tunnel.Client, err error) {
	fail := func(err error) (map[string][]byte, tunnel.Client, tunnel.Client, error) {
		return nil, tunnel.Client{}, tunnel.Client{}, err
	}
	if server.HostKey != "" {
		if _, err := host.ParseKey(server.HostKey); err != nil {
			return fail(err)
		}
	}
	dir, err := os.MkdirTemp(parent, SeedFolder)
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(dir)
	state, err := tunnel.LoadState(dir)
	if err != nil {
		return fail(err)
	}
	state.Port = server.Port
	passedOn := server.Computer.IsValid()
	address := "vps.invalid" // is only known once the VPS runs, see Client.At
	if passedOn {
		address = server.Computer.Unmap().String()
	}
	if err := state.SetEndpoint(address); err != nil {
		return fail(err)
	}
	computerText, err1 := state.AddDevice(deviceName(runtime.GOOS))
	agentText, err2 := state.AddAgent()
	if err := errors.Join(err1, err2); err != nil {
		return fail(err)
	}
	if !passedOn {
		state.Endpoint = ""
	}
	if err := errors.Join(state.Save(), config.Save(dir, config.Config{PasswordHash: server.PasswordHash, HostKey: server.HostKey})); err != nil {
		return fail(err)
	}
	files = map[string][]byte{}
	for _, name := range StateFiles {
		if files[name], err = os.ReadFile(filepath.Join(dir, name)); err != nil {
			return fail(err)
		}
	}
	computer, err1 = tunnel.ParseClient(computerText)
	agent, err2 = tunnel.ParseClient(agentText)
	if passedOn {
		// The addresses above also have the one of this computer with the port inside the VPS, where nobody listens.
		to := netip.AddrPortFrom(server.Computer.Unmap(), cmp.Or(server.Port, tunnel.Port))
		computer, agent = computer.AtPort(to), agent.AtPort(to)
	}
	return files, computer, agent, errors.Join(err1, err2)
}

// StateFiles are what the dashboard has at its first start.
var StateFiles = []string{"config.json", "tunnel.json"}

// deviceName is what the page Devices calls the computer that runs the VPS.
func deviceName(system string) string {
	if system == "darwin" {
		return "mac"
	}
	return system
}
