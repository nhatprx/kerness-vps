//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	vm "vps-control/internal/machine"
	"vps-control/internal/tunnel"
)

const currentKey = "current" // the file of cmd/vps-connect with the name of the key that is in use

func (g guest) keyOf(_ context.Context, name string) (string, bool, error) {
	return "", false, notKnown(name)
}

// keyOf also works with sudo: then it is about the person who typed that.
func (h host) keyOf(ctx context.Context, name string) (file string, isInUse bool, err error) {
	client, isKnown := h.recordedKey(name)
	if !isKnown {
		return "", false, notKnown(name)
	}
	folder := h.config
	if h.isRoot {
		owner, err := h.system.owner(ctx)
		if err != nil {
			return "", false, err
		}
		if owner != nil {
			folder = connectFolder(owner.home)
		}
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return "", false, noKeyFor(name) // there is no VPS Connect
	}
	defer root.Close()
	current := currentIn(root, ".")
	keys := slices.DeleteFunc(keysIn(root, ".", ""), func(k keyFile) bool { return !k.isFor([]tunnel.Client{client}) })
	if i := slices.IndexFunc(keys, func(k keyFile) bool { return k.name == current }); i > 0 {
		keys = keys[i:]
	}
	if len(keys) == 0 {
		return "", false, noKeyFor(name)
	}
	return filepath.Join(folder, keys[0].name), keys[0].name == current, nil
}

// readKeyFile does not leave the home folder on the way to a key that VPS Connect has: root would read whatever a link there
// leads to. Any other file is one that somebody has typed.
func readKeyFile(p person, file string) ([]byte, error) {
	if !isInside(file, connectFolder(p.home)) {
		return os.ReadFile(file)
	}
	root, err := os.OpenRoot(p.home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rel, err := filepath.Rel(p.home, file)
	if err != nil {
		return nil, err
	}
	return readPlain(root, rel)
}

// currentIn is the name of the key file that VPS Connect in this folder uses.
func currentIn(root *os.Root, folder string) string {
	raw, err := readPlain(root, filepath.Join(folder, currentKey))
	if err != nil {
		return deviceKey // as in old versions
	}
	return filepath.Base(strings.TrimSpace(string(raw)))
}

// record is the public key of a VPS. Everybody can read it, so that open finds the key of VPS Connect without rights.
func (p places) record(name string) string { return filepath.Join(p.settings, name+".pub") }

func (h host) recordKey(name string, client tunnel.Client) error {
	return h.place(h.record(name), []byte(client.ServerKey.String()), 0o644, "")
}

// recordKeyOfAgent is for an installation from before 1.1.0, which wrote down nothing.
func (h host) recordKeyOfAgent() error {
	client, err := readKey(filepath.Join(h.settings, agentKey))
	if err != nil || h.unfinished() == usualName { // then the agent can still be for the VPS before this one
		return nil
	}
	return h.recordKey(usualName, client)
}

// recordedKey knows only the public key of the VPS. isThere is false without a record, or with one that is damaged.
func (h host) recordedKey(name string) (client tunnel.Client, isThere bool) {
	raw, err := os.ReadFile(h.record(name))
	return client, err == nil && client.ServerKey.UnmarshalText(raw) == nil
}

// portsBut are the UDP ports of all VPSs here but one. One that is off does not hold its port, and still needs it.
// Without the settings of one, nobody knows which port to leave alone.
func (h host) portsBut(except string) (ports []uint16, err error) {
	names, err := h.names()
	for _, name := range names {
		if name == except {
			continue
		}
		switch s, e := vm.Load(h.settingsOf(name)); {
		case e == nil:
			ports = append(ports, s.Port)
		case !errors.Is(e, fs.ErrNotExist):
			err = errors.Join(err, fmt.Errorf("The settings of %s cannot be used, see %s: %w", name, h.settingsOf(name), e))
		}
	}
	return ports, err
}
