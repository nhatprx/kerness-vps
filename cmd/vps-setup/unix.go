//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"vps-control/internal/elevate"
	"vps-control/internal/terminal"
)

// guest is a computer that cannot have a VPS yet. It can only connect to one.
type guest struct {
	config, cache string // folders of this person
	unit          string // the file that starts VPS Connect
	self          string
	runConnect    func(args ...string) (int, error)
}

func newMachine(*terminal.Screen) machine {
	home, _ := os.UserHomeDir()
	config, _ := os.UserConfigDir()
	self, _ := os.Executable()
	g := guest{config: filepath.Join(config, product), self: self, runConnect: runConnect}
	if runtime.GOOS == "darwin" {
		g.unit = filepath.Join(home, "Library", "LaunchAgents", "vps-control.connect.plist")
		g.cache = filepath.Join(home, "Library", "Caches", "vps-controller")
		return g
	}
	g.unit = filepath.Join(config, "systemd", "user", "vps-connect.service")
	caches := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(caches) { // like the launcher in npm/ does it
		caches = filepath.Join(home, ".cache")
	}
	g.cache = filepath.Join(caches, "vps-controller")
	return g
}

var (
	errNotYet = errors.New("This computer cannot have a VPS of its own yet. Today, only Windows with Hyper-V can.\n" +
		"To open the dashboard of a VPS that you have, use its key file:\n  " + npx + " connect KEY_FILE.conf")
	errNone = errors.New("There is no VPS on this computer")
)

func (g guest) isHere() bool                                  { return exists(g.config) || exists(g.unit) }
func (g guest) needsRights() bool                             { return false }
func (g guest) list(context.Context) ([]vps, error)           { return nil, nil }
func (g guest) add(context.Context, options) error            { return errNotYet }
func (g guest) resume(context.Context) error                  { return errNotYet }
func (g guest) start(context.Context, vps) error              { return errNone }
func (g guest) stop(context.Context, vps) error               { return errNone }
func (g guest) console(context.Context, vps) error            { return errNone }
func (g guest) tracesOf(vps) []trace                          { return nil }
func (g guest) former(name string) vps                        { return vps{Name: name} }
func (g guest) obstacles(context.Context, string) error       { return nil }
func (g guest) connect(context.Context, string) (bool, error) { return false, nil }

func (g guest) questions(context.Context, bool) ([]trace, []terminal.Row, error) {
	return nil, nil, nil
}

// update brings VPS Connect up to date, which is all there is.
func (g guest) update(context.Context) error {
	if !g.isHere() {
		return errors.New("There is nothing of VPS Control on this computer")
	}
	code, err := g.runConnect("connect") // it keeps its key
	if err == nil && code != exitDone {
		err = errors.New("Could not update VPS Connect")
	}
	return err
}

func (g guest) elsewhere() []terminal.Row { return nil }

func (g guest) warning() string {
	return "VPS Connect and its key go from this computer. The VPS itself stays as it is."
}

func (g guest) status() []terminal.Row {
	text := "not installed"
	if g.isHere() {
		text = "installed"
	}
	return []terminal.Row{{Name: "VPS Connect", Text: text}}
}

func (g guest) open(address string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "open"
	}
	return exec.Command(program, address).Run()
}

func (g guest) mayUninstall() error {
	if person, err := elevate.Person(); err != nil || person != nil {
		return errors.Join(errors.New("Run this without sudo. VPS Connect belongs to you, and not to root"), err)
	}
	return nil
}

func (g guest) traces() []trace {
	return []trace{
		{
			name:  "VPS Connect",
			found: func(context.Context) ([]finding, error) { return findAll(g.config, g.unit) },
			remove: func(context.Context, *terminal.Step) error {
				if code, err := g.runConnect("disconnect"); err != nil || code != exitGone {
					return errors.Join(errors.New("Could not remove it"), err)
				}
				return nil
			},
		},
		{
			name: "Downloads",
			found: func(context.Context) ([]finding, error) {
				list, err := findAll(g.cache)
				if len(list) > 0 && isBelow(g.self, g.cache) {
					list[0].stays = "This program runs from there. The command that started it deletes the folder at the end"
				}
				return list, err
			},
			remove: func(context.Context, *terminal.Step) error { return os.RemoveAll(g.cache) },
		},
	}
}
