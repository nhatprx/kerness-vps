package main

import (
	"context"
	"errors"
	"regexp"
	"strings"

	wire "vps-control/internal/host"
	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
	"vps-control/internal/terminal"
)

// usualName is the main VPS. Its folder keeps this name, whatever somebody calls it in Hyper-V.
const usualName = "vps"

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
	isUnfinished() bool // it did not get to its end. Works without them too
	needsRights() bool
	now() (n wire.Now, hasVPS bool) // what everybody may see of the VPS. hasVPS is false where only VPS Connect is
	status() []terminal.Row         // what everybody can see
	list(context.Context) ([]vps, error)
	keys(vps) (hostkey.Store, error)  // makes sure that only administrators can use the folder
	spareNote() string                // the file that says that a spare key was saved. See hasSpare
	installed(context.Context) string // the version of the programs here that work, or "". Those of a person compare by themselves
	// add asks what it needs. It tells atStop how to take back what it makes before the installation begins.
	add(ctx context.Context, o options, atStop func(putBack func())) error
	resume(ctx context.Context, atStop func(putBack func())) error // goes on with an installation, and asks nothing that was answered before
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

var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

func checkName(name string) error {
	if !validName.MatchString(name) {
		return errors.New("The name can only have small letters, digits and hyphens")
	}
	// Setup has folders of its own next to those of the VPSs.
	for _, own := range []string{"keys-", "drive-", "agent-", "seed-"} {
		if strings.HasPrefix(name, own) {
			return errors.New("The name cannot begin with " + own)
		}
	}
	return nil
}
