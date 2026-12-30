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

// newGuest needs the folder for caches of this person, and the file that starts VPS Connect. They differ per system.
func newGuest(cache, unit string) guest {
	config, _ := os.UserConfigDir()
	self, _ := os.Executable()
	return guest{config: filepath.Join(config, product), cache: filepath.Join(cache, "vps-controller"), unit: unit, self: self, runConnect: runConnect}
}

var (
	errNotYet = errors.New("This computer cannot have a VPS of its own yet. Today, only Windows with Hyper-V can.\n" +
		"To open the dashboard of a VPS that you have, use its key file:\n  " + npx + " connect KEY_FILE.conf")
	errNone = errors.New("There is no VPS on this computer")
)

func (g guest) isHere() bool                            { return exists(g.config) || exists(g.unit) }
func (g guest) isUnfinished() bool                      { return false }
func (g guest) needsRights() bool                       { return false }
func (g guest) list(context.Context) ([]vps, error)     { return nil, nil }
func (g guest) installed(context.Context) string        { return "" } // VPS Connect compares by itself
func (g guest) add(context.Context, options) error      { return errNotYet }
func (g guest) resume(context.Context) error            { return errNotYet }
func (g guest) installPrograms(context.Context) error   { return errNotYet }
func (g guest) start(context.Context, vps) error        { return errNone }
func (g guest) stop(context.Context, vps) error         { return errNone }
func (g guest) console(context.Context, vps) error      { return errNone }
func (g guest) tracesOf(vps) [][]trace                  { return nil }
func (g guest) former(name string) vps                  { return vps{Name: name} }
func (g guest) obstacles(context.Context, string) error { return nil }
func (g guest) reach(context.Context, vps, func(func())) (connection, error) {
	return connection{}, errNoKey
}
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
	return "The VPS itself stays as it is. " + allKeysGo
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
