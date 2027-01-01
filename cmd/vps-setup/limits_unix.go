//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"vps-control/internal/agent"
	vm "vps-control/internal/machine"
)

// hostMemory is what the computer keeps for itself next to several VPSs, in GB. Without that, the system would end the largest
// program when the memory is full, which is the main VPS.
const hostMemory = 4

// limitNextTo is the most memory that the main VPS can have, with this many others.
func limitNextTo(others, memoryGB int) int {
	_, limit := agent.Share(0, memoryGB)
	if others == 0 {
		return limit
	}
	return max(agent.LeastMemoryGB, min(limit, memoryGB-hostMemory-others*anotherMemory))
}

// hasMemory is about one more VPS.
func (h host) hasMemory(p plan, f facts) error {
	if h.isSmall || p.isMain() {
		return nil
	}
	if err := fitsAnother(f.memoryGB, f.others+1); err != nil {
		return err
	}
	return h.mainLeaves(f)
}

// mainLeaves is an error when the main VPS has more now than it could have next to one more.
func (h host) mainLeaves(f facts) error {
	s, err := vm.Load(h.settingsOf(usualName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var has vm.Share
	raw, _ := os.ReadFile(filepath.Join(s.Folder, "share.json")) // without it, the VPS gets the least
	_ = json.Unmarshal(raw, &has)
	if limit := limitNextTo(f.others+1, f.memoryGB); has.MemoryGB > limit {
		return fmt.Errorf("The VPS %s has %d GB of memory, and with one more VPS on this computer it can have %d GB. Give it less in its dashboard, in Settings under VPS resources, then try again", usualName, has.MemoryGB, limit)
	}
	return nil
}

// lessForMain tells the owner what one more VPS costs the main one.
func (h host) lessForMain(p plan, f facts) string {
	s, err := vm.Load(h.settingsOf(usualName))
	limit := limitNextTo(f.others+1, f.memoryGB)
	if err != nil || p.isMain() || s.LimitMemoryGB <= limit {
		return ""
	}
	return fmt.Sprintf("From now on, the dashboard can give %s up to %d GB, and not %d GB, so that there is enough for all", usualName, limit, s.LimitMemoryGB)
}

// countOthers counts the VPSs next to the main one.
func (h host) countOthers(except string) (count int) {
	names, _ := h.names()
	for _, name := range names {
		if name != usualName && name != except && exists(h.settingsOf(name)) {
			count++
		}
	}
	return count
}

// newLimit is what the main VPS can have next to this many others. A limit that is lower than setup makes it is from the owner,
// and stays.
func (h host) newLimit(others int) (s vm.Settings, isNew bool, err error) {
	s, err = vm.Load(h.settingsOf(usualName))
	if errors.Is(err, fs.ErrNotExist) {
		return s, false, nil
	}
	bytes, err2 := h.system.memory()
	if err := errors.Join(err, err2); err != nil {
		return s, false, err
	}
	memory := int((bytes + gigabyte/2) / gigabyte)
	limit, before := limitNextTo(others, memory), s.LimitMemoryGB
	if limit < before || limit > before && before == limitNextTo(others+1, memory) {
		s.LimitMemoryGB = limit
		return s, true, nil
	}
	return s, false, nil
}

func (h host) givesBack(name string) bool {
	_, isNew, err := h.newLimit(h.countOthers(name))
	return name != usualName && (isNew || err != nil)
}

// limitMain gives the main VPS its limit for the VPSs that are here now. It runs on, and has what it had. Its settings are last,
// so that another try sees that something was left to do.
func (h host) limitMain(ctx context.Context) error {
	s, isNew, err := h.newLimit(h.countOthers(""))
	if err != nil || !isNew {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if h.hasAgent(usualName) {
		if err := errors.Join(h.tellAgent(s), h.system.restartAgent(ctx)); err != nil {
			return err
		}
	}
	return h.place(h.settingsOf(usualName), raw, 0o640, machineAccount)
}

func (h host) tellAgent(s vm.Settings) error {
	raw, err := json.Marshal(agent.Settings{VMName: s.Name, LimitCPU: s.LimitCPU, LimitMemoryGB: s.LimitMemoryGB, Port: s.Port})
	if err != nil {
		return err
	}
	return h.place(filepath.Join(h.agentConfig(s.Name), agentSettings), raw, 0o644, "")
}

// ruleOf is how computer.json names a rule of the firewall. That of the main VPS has no name, as in 1.0.0.
func ruleOf(rule, name string) string {
	if name == usualName {
		return rule
	}
	return rule + " " + name
}
