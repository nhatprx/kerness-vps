package setup

import (
	"crypto/rand"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"vps-control/internal/config"
	"vps-control/internal/tunnel"
)

// Script holds what the installer does with Windows and Hyper-V. See agent.RunScript.
//
//go:embed setup.ps1
var Script []byte

//go:embed first-boot.sh
var firstBoot []byte

// The first login needs no password of its own: this user runs the dashboard, whose rights equal root's anyway.
// SSH takes keys only, and there are none until the owner adds one.
const userData = `#cloud-config
hostname: vps
ssh_pwauth: false
disable_root: true
users:
  - name: vps
    gecos: VPS Control
    shell: /bin/bash
    lock_passwd: true
    sudo: ALL=(ALL) NOPASSWD:ALL
runcmd: # lets go of the CD first, because Windows cannot take it out while it is in use
  - install -d -m 700 /run/vps-cd /run/vps-setup
  - mount -o ro /dev/disk/by-label/CIDATA /run/vps-cd
  - cp /run/vps-cd/* /run/vps-setup/
  - umount /run/vps-cd
  - eject /dev/disk/by-label/CIDATA || true
  - sh /run/vps-setup/first-boot.sh
  - rm -rf /run/vps-setup
`

// Seed is what makes a plain Ubuntu into the owner's VPS.
type Seed struct {
	CD             []byte // for the first start; holds the private key of the VPS
	Windows, Agent tunnel.Client
}

// NewSeed makes new keys, for a moment also in a directory below parent, which has to be private. programs is what deploy/install.sh needs next to it, by file name.
func NewSeed(parent, passwordHash string, programs map[string][]byte) (Seed, error) {
	var s Seed
	dir, err := os.MkdirTemp(parent, "seed-")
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
	if err := errors.Join(state.Save(), config.Save(dir, config.Config{PasswordHash: passwordHash})); err != nil {
		return s, err
	}
	files := map[string][]byte{
		"user-data": []byte(userData), "meta-data": []byte("instance-id: vps-" + strings.ToLower(rand.Text()) + "\n"), "first-boot.sh": firstBoot,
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
