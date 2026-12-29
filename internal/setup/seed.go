package setup

import (
	"crypto/rand"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"vps-control/internal/config"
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
// SSH takes keys only, and there are none until the owner adds one. The password of root is for the window of Hyper-V.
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
runcmd: # only ever runs once, so a unit does the work. Lets go of the CD, because Windows cannot take it out while it is in use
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

// Seed is what makes a plain Ubuntu into the owner's VPS.
type Seed struct {
	CD             []byte // for the first start; holds the private key of the VPS
	Windows, Agent tunnel.Client
}

// Server is what the owner chose for the VPS.
type Server struct {
	Name         string `json:"server"`
	PasswordHash string `json:"passwordHash"` // of the dashboard
	RootHash     string `json:"rootHash"`
}

var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// CheckName accepts what Linux takes as the name of a computer.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return errors.New("Use 1 to 32 small letters, digits and hyphens, with no hyphen at either end")
	}
	return nil
}

var validHash = regexp.MustCompile(`^\$2a\$[0-9]{2}\$[./A-Za-z0-9]{53}$`)

// MaxRootPassword is in bytes. What comes after would not count.
const MaxRootPassword = 72

// HashRoot returns the password in a form that Linux knows.
func HashRoot(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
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
	dir, err := os.MkdirTemp(parent, seedFolder)
	if err != nil {
		return s, err
	}
	defer os.RemoveAll(dir)
	state, err := tunnel.LoadState(dir)
	if err != nil {
		return s, err
	}
	// The address is only known once the VPS runs, see Client.At.
	if err := state.SetEndpoint("vps.invalid"); err != nil {
		return s, err
	}
	windows, err1 := state.AddDevice("windows")
	agent, err2 := state.AddAgent()
	if err := errors.Join(err1, err2); err != nil {
		return s, err
	}
	state.Endpoint = ""
	if err := errors.Join(state.Save(), config.Save(dir, config.Config{PasswordHash: server.PasswordHash})); err != nil {
		return s, err
	}
	files := map[string][]byte{
		"user-data": []byte(strings.NewReplacer("@NAME@", server.Name, "@ROOT@", server.RootHash).Replace(userData)), "meta-data": []byte("instance-id: vps-" + strings.ToLower(rand.Text()) + "\n"), "first-boot.sh": firstBoot,
		"vps-setup.service": setupUnit,
	}
	for name, content := range programs {
		files[name] = content
	}
	for _, name := range []string{"config.json", "tunnel.json"} {
		if files[name], err = os.ReadFile(filepath.Join(dir, name)); err != nil {
			return s, err
		}
	}
	s.CD = iso("CIDATA", files)
	s.Windows, err1 = tunnel.ParseClient(windows)
	s.Agent, err2 = tunnel.ParseClient(agent)
	return s, errors.Join(err1, err2)
}
