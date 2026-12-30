package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"vps-control/internal/agent"
	wire "vps-control/internal/host"
	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
	"vps-control/internal/terminal"
)

// usualName is the main VPS. Its folder keeps this name, whatever somebody calls it in Hyper-V. All VPSs share the programs on
// this computer, but each has its own part of VPS Agent and its own SSH key. Those of the main one are where 1.0.1 has put them.
const usualName = "vps"

// mainVPS is enough to find what belongs to it.
var mainVPS = vps{Name: usualName, IsMain: true}

// own is the name of what this VPS has here. Somebody can have given its machine another name in Hyper-V.
func (v vps) own() string {
	switch {
	case v.IsMain:
		return usualName
	case v.Folder != "":
		return filepath.Base(v.Folder)
	}
	return v.Name
}

// words come after a command that is for this VPS. The main one needs none.
func (v vps) words() string {
	if v.IsMain {
		return ""
	}
	return " " + v.own()
}

// sshFolder and the name of a VPS are the folder with its SSH key, next to those of the VPSs. The key of the main one is in the
// folder above, as before there were several.
const sshFolder = "ssh-"

// spareNameFor lets the spare keys of several VPSs be on one USB stick.
func spareNameFor(name string) string {
	if name == usualName {
		return hostkey.SpareName
	}
	return strings.TrimSuffix(hostkey.SpareName, ".txt") + "-" + name + ".txt"
}

type vps struct {
	Name, State string
	Folder      string
	ID          string // of the virtual machine, or "" when only files are left
	CPU         int
	MemoryGB    float64
	DiskGB      float64
	IsMain      bool
	// hasTwin says that another VPS has a folder with this name, and what setup keeps under that name is for that one.
	hasTwin bool
	// hasNoScreen says that nobody on this computer opens the dashboard.
	hasNoScreen bool
}

// machine is what one operating system knows about its VPSs. The commands and their texts are the same everywhere.
type machine interface {
	isHere() bool       // whether add has begun its work on this computer. Works without administrator rights
	unfinished() string // the VPS whose installation did not get to its end, or "". Works without them too
	needsRights() bool
	now() (n wire.Now, hasVPS bool) // what everybody may see of the main VPS. hasVPS is false where only VPS Connect is
	others() []wire.Now             // the same of the VPSs next to it
	status() []terminal.Row         // what everybody can see
	list(context.Context) ([]vps, error)
	keys(vps) (hostkey.Store, error)  // makes sure that only administrators can use the folder. Each VPS has a key of its own
	spareNote(vps) string             // the file that says that a spare key was saved. See hasSpare
	installed(context.Context) string // the version of the programs here that work, or "". Those of a person compare by themselves
	// add asks what it needs. It tells atStop how to take back what it makes before the installation begins.
	add(ctx context.Context, o options, atStop func(putBack func())) error
	resume(ctx context.Context, o options, atStop func(putBack func())) error // goes on with an installation, and asks nothing that was answered before
	// hold is for whatever makes or removes a VPS. Only one program at a time can have it, and it ends with that program.
	hold() (unlock func(), err error)
	start(context.Context, vps) error
	stop(context.Context, vps) error
	autostart(context.Context, vps) (isOn bool, err error) // whether it starts with the computer
	setAutostart(ctx context.Context, v vps, isOn bool) error
	console(context.Context, vps) error
	update(context.Context) error                   // installs the programs of this very version
	updateStatus() (*hostupdate.Status, error)      // how far the last update of the programs by themselves came. nil without one
	startUpdater(context.Context) error             // of the programs on this computer. No error when it runs already
	installPrograms(context.Context) error          // the part of update that is for the computer, and not for a person
	runService(ctx context.Context, now bool) error // started by the system. With now, it looks for a new version of the programs
	open(address string) error                      // in the browser, without administrator rights
	typed() string                                  // what starts this program in a terminal of this computer
	// connect installs VPS Connect without the rights that this program has. When it does not need to, isDone is false.
	connect(ctx context.Context, keyFile string) (isDone bool, err error)
	// keyOf finds the key that VPS Connect of this person has for a VPS here. file is "" when nothing says which one it is.
	keyOf(ctx context.Context, name string) (file string, isInUse bool, err error)

	// reach connects to the dashboard of a VPS, or returns errNoKey. It tells atStop how to put back what it changes for
	// that, before it does.
	reach(ctx context.Context, v vps, atStop func(putBack func())) (connection, error)

	// obstacles stop a removal before anything is deleted. Without a folder it is about everything.
	obstacles(ctx context.Context, folder string) error
	warning() string           // what somebody has to know before he agrees to remove everything
	elsewhere() []terminal.Row // what no program on this computer can remove
	traces() []trace
	tracesOf(vps) [][]trace // each part only goes when the one before is gone
	former(name string) vps // one that is not in the list any more, for tracesOf
	// questions are about settings of the computer that setup has changed. It returns what to do, and what stays.
	questions(ctx context.Context, isQuiet bool) (work []trace, stays []terminal.Row, err error)
	// mayUninstall is an error for somebody who cannot see what to remove.
	mayUninstall() error
}

var errBusy = errors.New("Another window makes or removes a VPS at this moment. Wait until it is done, or stop it there with Ctrl+C")

var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// ownNames are folders and files that setup has next to those of the VPSs: update and origin on Windows, agent and computer on
// Linux and macOS. device is the key of the main VPS at VPS Connect, and windows the one that it takes over from setup. The
// rest means something else to the system itself. The rule is the same everywhere, so that nobody has to know the system.
var (
	ownNames  = regexp.MustCompile(`^(update|origin|agent|computer|device|windows|localhost|con|prn|aux|nul|com[0-9]|lpt[0-9])$`)
	ownStarts = regexp.MustCompile(`^(keys|drive|agent|seed|ssh)-`)
)

func checkName(name string) error {
	if !validName.MatchString(name) {
		return errors.New("The name can have up to 32 small letters, digits and hyphens, with no hyphen at either end")
	}
	if start := ownStarts.FindString(name); start != "" {
		return errors.New("The name cannot begin with " + start)
	}
	if ownNames.MatchString(name) {
		return errors.New("The name " + name + " is already in use for something else. Choose another one")
	}
	return nil
}

// notKnown is for keyOf. The main VPS can be from a version that did not write down its key, and then the dashboard is its.
func notKnown(name string) error {
	if name == usualName {
		return nil
	}
	return fmt.Errorf("There is no VPS called %s on this computer. The command status shows which ones there are", name)
}

func noKeyFor(name string) error {
	return fmt.Errorf("You have no key for %s on this computer. Its dashboard makes one, on the page Devices, and the command connect takes it", name)
}

// What a VPS next to the main one gets. It is little, because the main one keeps what it has.
const (
	anotherCPU    = agent.LeastCPU
	anotherMemory = agent.LeastMemoryGB
	anotherDisk   = 40 // GB
)

// fitsAnother is about one more VPS, when there are others already. Each needs as much as the first one with its computer.
func fitsAnother(memoryGB, others int) error {
	if least := 8 * (others + 1); memoryGB < least {
		return fmt.Errorf("For one more VPS, this computer needs at least %d GB of memory, and it has %d GB", least, memoryGB)
	}
	return nil
}
