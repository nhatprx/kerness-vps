// Package machine runs a VPS on Linux and macOS. Hyper-V is a service of Windows that keeps virtual machines running by
// itself. QEMU and vfkit are only programs, so each VPS gets a small program of ours beside it, the supervisor: it starts
// the virtual machine and stops it cleanly, is the cable of its network card, and keeps its console.
package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Settings are written by setup as root. Neither the VPS nor the agent can change them.
type Settings struct {
	Name          string `json:"name"`
	Port          uint16 `json:"port"`               // the UDP port of this computer that leads to the VPS
	Folder        string `json:"folder"`             // disk.raw, efi, seed.iso, share.json
	Hypervisor    string `json:"hypervisor"`         // the full path of QEMU or vfkit
	Firmware      string `json:"firmware,omitempty"` // of QEMU on arm64, which has none of its own
	LimitCPU      int    `json:"limitCPU"`
	LimitMemoryGB int    `json:"limitMemoryGB"`

	file string // where Load has found them
}

// latest are the settings with the limits of this moment. Setup lowers those of a VPS that runs when it makes one more.
func (s Settings) latest() Settings {
	if fresh, err := Load(s.file); err == nil {
		s.LimitCPU, s.LimitMemoryGB = fresh.LimitCPU, fresh.LimitMemoryGB
	}
	return s
}

// Share is what the VPS has of this computer.
type Share struct {
	CPU      int `json:"cpu"`
	MemoryGB int `json:"memoryGB"`
}

func (s Share) String() string { return fmt.Sprintf("%d vCPU and %d GB RAM", s.CPU, s.MemoryGB) }

// The states of a VPS.
const (
	Starting = "starting" // also while it waits to be started again
	Running  = "running"
	Stopping = "stopping"
	Stopped  = "stopped" // somebody asked for that. It is on again when the program that runs it starts the next time
)

// Status is what the supervisor tells.
type Status struct {
	State         string `json:"state"`
	CPU           int    `json:"cpu"`
	MemoryGB      int    `json:"memoryGB"`
	MemoryUsed    uint64 `json:"memoryUsed"` // what the virtual machine takes from this computer now, in bytes
	Port          uint16 `json:"port"`
	LimitCPU      int    `json:"limitCPU"`
	LimitMemoryGB int    `json:"limitMemoryGB"`
	Error         string `json:"error"` // why it does not run
}

var goodName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// Load reads the settings of a VPS.
func Load(file string) (Settings, error) {
	var s Settings
	raw, err := os.ReadFile(file)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("Could not read %s: %w", file, err)
	}
	s.file = file
	return s, s.check()
}

func (s Settings) check() error {
	switch {
	case !goodName.MatchString(s.Name):
		return fmt.Errorf("The settings of the VPS have a wrong name: %q", s.Name)
	case s.Port == 0:
		return errors.New("The settings of the VPS have no port")
	case !filepath.IsAbs(s.Folder) || !filepath.IsAbs(s.Hypervisor) || s.Firmware != "" && !filepath.IsAbs(s.Firmware):
		return errors.New("The settings of the VPS need full paths")
	case s.LimitCPU < 1 || s.LimitMemoryGB < 1:
		return errors.New("The settings of the VPS have no limits")
	}
	return nil
}

// allows is the last check of a share. The agent has looked at it too, but the agent talks to the VPS.
func (s Settings) allows(want Share) error {
	if want.CPU < 1 || want.CPU > s.LimitCPU {
		return fmt.Errorf("vCPU must be from 1 to %d", s.LimitCPU)
	}
	if want.MemoryGB < 1 || want.MemoryGB > s.LimitMemoryGB {
		return fmt.Errorf("RAM must be from 1 to %d GB", s.LimitMemoryGB)
	}
	return nil
}

func (s Settings) path(file string) string { return filepath.Join(s.Folder, file) }

// share reads what the VPS has. A file that is damaged must not keep the owner from the VPS, so there is always an answer,
// and it is never above the limits.
func (s Settings) share() (Share, error) {
	usual := Share{min(2, s.LimitCPU), min(4, s.LimitMemoryGB)}
	raw, err := os.ReadFile(s.path("share.json"))
	if err != nil {
		return usual, err
	}
	var got Share
	if err := json.Unmarshal(raw, &got); err != nil {
		return usual, err
	}
	if got.CPU < 1 || got.MemoryGB < 1 {
		return usual, errors.New("it has no numbers")
	}
	return Share{min(got.CPU, s.LimitCPU), min(got.MemoryGB, s.LimitMemoryGB)}, nil
}

// write makes a private file that is still whole after a power cut.
func write(file string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = out.Write(append(raw, '\n'))
	return errors.Join(err, out.Sync(), out.Close())
}

// isLocked tells from the last words of a hypervisor whether another one still has the disk.
func isLocked(words string) bool {
	return strings.Contains(words, "Is another process using the image") || strings.Contains(words, "storage device attachment is invalid")
}
