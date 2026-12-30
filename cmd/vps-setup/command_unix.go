//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"vps-control/internal/hostkey"

	"vps-control/internal/terminal"
)

// The command vps is a link to the installed vps-setup. That one asks for the rights of root by itself, with sudo and its real
// path, so it does not matter whether sudo knows the folder of the link.
//
// An update needs no copy of the link: the program that it leads to keeps its place.

func (h host) hasCommand() bool {
	to, err := os.Readlink(h.command)
	return err == nil && to == h.program("vps-setup")
}

func (g guest) typed() string { return npx }
func (h host) typed() string {
	if h.hasCommand() {
		return commandName
	}
	return npx
}

// addCommand comes last in an update, when nothing can fail any more: version 1.0.0 does not take it away again.
func (h host) addCommand(ctx context.Context) error {
	if !h.hasCommand() {
		if exists(h.command) {
			return fmt.Errorf("There is another program at %s, and it stays as it is. To start this one, type %s", h.command, h.program("vps-setup"))
		}
		if err := os.Symlink(h.program("vps-setup"), h.command); err != nil { // never over a file that has come since
			return err
		}
	}
	folders := filepath.SplitList(os.Getenv("PATH"))
	if owner, err := h.system.owner(ctx); err == nil && owner != nil { // sudo has another PATH, and most systems put these first
		folders = append([]string{filepath.Join(owner.home, ".local/bin"), filepath.Join(owner.home, "bin")}, folders...)
	}
	if other := foreignCommand(folders, h.command); other != "" {
		return fmt.Errorf("Another program has this name, and is found first: %s. It stays as it is. To start this one, type %s", other, h.command)
	}
	return nil
}

// foreignCommand is another vps in one of the folders before ours, or "".
func foreignCommand(folders []string, ours string) string {
	for _, folder := range folders {
		file := filepath.Join(folder, commandName)
		if file == ours {
			break
		}
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 && filepath.IsAbs(folder) {
			return file
		}
	}
	return ""
}

func (h host) commandTrace() trace {
	return trace{
		name: "The command vps",
		found: func(context.Context) ([]finding, error) {
			if !h.hasCommand() {
				return nil, nil
			}
			return []finding{{text: h.command}}, nil
		},
		remove: func(context.Context, *terminal.Step) error {
			if !h.hasCommand() {
				return nil
			}
			return removeFile(h.command)
		},
	}
}

// --- Whether the VPS starts with the computer

// decidedFile says that the owner decides it. Without it, the VPS is as version 1.0.0 has made it, and starts with the computer
// although nobody has asked for that. Its name does not end with .json, or it would be the settings of a VPS.
func (p places) decidedFile() string { return filepath.Join(p.settings, "autostart-decided") }

func (g guest) autostart(context.Context, vps) (bool, error)  { return false, errNone }
func (g guest) setAutostart(context.Context, vps, bool) error { return errNone }

func (h host) autostart(_ context.Context, v vps) (bool, error) {
	return h.system.startsAtBoot(v.Name), nil
}

func (h host) setAutostart(ctx context.Context, v vps, isOn bool) error {
	if err := h.system.setStartsAtBoot(ctx, v.Name, isOn); err != nil {
		return err
	}
	return h.place(h.decidedFile(), nil, 0o644, "")
}

// settleAutostart turns it off once, after that the owner decides. It leaves a VPS that runs alone. Like addCommand, it comes
// last in an update.
func (h host) settleAutostart(ctx context.Context) (hasChanged bool, err error) {
	if exists(h.decidedFile()) {
		return false, nil
	}
	if h.system.startsAtBoot(usualName) {
		if err := h.system.setStartsAtBoot(ctx, usualName, false); err != nil {
			return false, err
		}
		hasChanged = true
	}
	return hasChanged, h.place(h.decidedFile(), nil, 0o644, "")
}

// lastSteps are those that must not make an installation fail, or an update.
func (h host) lastSteps(ctx context.Context, warn func(string)) {
	if store, err := h.keys(vps{}); err == nil {
		_ = store.TellSpare()
	}
	if err := h.addCommand(ctx); err != nil {
		warn(noCommand + err.Error())
	}
	if hasChanged, err := h.settleAutostart(ctx); err != nil {
		warn(noAutostart + err.Error())
	} else if hasChanged {
		warn(autostartIsOff)
	}
}

// ordersFolder is next to the trigger, see internal/hostkey.
const ordersFolder = "orders"

func (g guest) keys(vps) (hostkey.Store, error) { return hostkey.Store{}, errNone }

func (h host) keys(vps) (hostkey.Store, error) {
	return hostkey.Store{Folder: h.data, Agent: filepath.Join(filepath.Dir(h.trigger), ordersFolder)}, nil
}
