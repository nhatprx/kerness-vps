//go:build !windows

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"vps-control/internal/agent"
	wire "vps-control/internal/host"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// One VPS Agent looks after all VPSs here, and has two folders for each: one that it only reads, and one with the files that it
// writes. Those of the main VPS are where version 1.0.0 has put them. See cmd/vps-agent, which knows the same names.

const agentSettings = "agent.json"

func (p places) agentConfig(name string) string {
	if name == usualName {
		return p.settings
	}
	return filepath.Join(p.settings, agent.OthersFolder, name)
}

func (p places) agentState(name string) string {
	if name == usualName {
		return filepath.Dir(p.trigger)
	}
	return filepath.Join(filepath.Dir(p.trigger), agent.OthersFolder, name)
}

// agentFile is the key with which the agent connects to this VPS.
func (p places) agentFile(name string) string { return filepath.Join(p.agentConfig(name), agentKey) }

func (p places) hasAgent(name string) bool { return exists(p.agentFile(name)) }

func (p places) othersWithAgent() (names []string) {
	entries, _ := os.ReadDir(filepath.Join(p.settings, agent.OthersFolder))
	for _, entry := range entries {
		if name := entry.Name(); checkName(name) == nil && p.hasAgent(name) {
			names = append(names, name)
		}
	}
	return names
}

// withAgent are all VPSs that the agent looks after.
func (p places) withAgent() (names []string) {
	if p.hasAgent(usualName) {
		names = []string{usualName}
	}
	return append(names, p.othersWithAgent()...)
}

// agentStays says whether another VPS than this one needs VPS Agent, and the updater with it.
func (p places) agentStays(name string) bool {
	for _, other := range p.withAgent() {
		if other != name {
			return true
		}
	}
	return false
}

// makeAgentState makes what the agent may write about one VPS. It can put links and anything else into the folder for orders,
// so this program writes nothing there, and only internal/hostkey does, which knows that. Above it, the agent has no rights.
// What is in it stays: the VPS may be off now, and then nothing else here knows the password for it.
func (h host) makeAgentState(name string) error {
	state := h.agentState(name)
	if err := os.MkdirAll(state, 0o755); err != nil {
		return err
	}
	if now := filepath.Join(state, wire.NowFile); !exists(now) {
		if err := h.place(now, nil, 0o644, agentAccount); err != nil {
			return err
		}
	}
	uid, gid, err := h.system.ids(agentAccount)
	if err != nil {
		return err
	}
	orders := filepath.Join(state, ordersFolder)
	if err := os.Mkdir(orders, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return os.Chown(orders, uid, gid)
}

// agentPartTrace is about one VPS. The agent itself stays for the others.
func (h host) agentPartTrace(name string) trace {
	config, state := []string{h.agentConfig(name)}, []string{h.agentState(name)}
	if name == usualName { // these folders have more in them
		key := h.agentFile(name)
		config = []string{key, tunnel.AddressesFile(key), filepath.Join(h.settings, agentSettings)}
		state = []string{filepath.Join(state[0], wire.NowFile), filepath.Join(state[0], ordersFolder), filepath.Join(state[0], spareNoteFile)}
	}
	remove := func(paths []string) (err error) {
		for _, path := range paths {
			err = errors.Join(err, os.RemoveAll(path))
		}
		return err
	}
	return trace{
		name:  "VPS Agent",
		found: func(context.Context) ([]finding, error) { return findAll(append(config, state...)...) },
		remove: func(ctx context.Context, _ *terminal.Step) error {
			// The agent forgets this VPS first, or it could write one of its files again.
			if err := errors.Join(remove(config), h.system.restartAgent(ctx)); err != nil {
				return err
			}
			if err := remove(state); err != nil {
				return err
			}
			for _, folder := range []string{h.settings, filepath.Dir(h.trigger)} {
				_ = os.Remove(filepath.Join(folder, agent.OthersFolder)) // only when it is empty
			}
			return nil
		},
	}
}
