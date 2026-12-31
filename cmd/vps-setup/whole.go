package main

import (
	"cmp"
	"context"
	"errors"

	"golang.org/x/crypto/ssh"

	"vps-control/internal/release"
	"vps-control/internal/terminal"
)

// One installer for two ways: the VPS is a virtual machine on this computer, or this computer is the VPS itself. The second
// one is in whole_linux.go. After the installation it is only another machine, with the same commands.

const (
	inMachine = "In a virtual machine"
	wholePC   = "The whole PC is the VPS"
)

// noWhole begins every reason why a computer cannot be the VPS itself.
const noWhole = "The whole PC can only be the VPS when it runs Ubuntu 24.04 or newer. "

const noWholeMac = noWhole + "This one runs macOS. Choose the virtual machine, or install Ubuntu on a PC of its own first."

// wholeWay is a machine that asks how this computer runs the VPS. mayBeWhole returns the machine for the second way, or why
// there is none.
type wholeWay interface {
	mayBeWhole(context.Context) (whole machine, why string)
}

// addHere asks first how this computer runs the VPS. One that has a VPS already has decided that.
func (a *app) addHere(ctx context.Context, o options) error {
	way, asks := a.machine.(wholeWay)
	if _, hasVPS := a.machine.now(); hasVPS || len(a.machine.others()) > 0 || !asks || a.lacksRights() { // without rights, add starts this program again with them
		return a.machine.add(ctx, o, a.undo.add)
	}
	usual := a.machine
	itself, why := way.mayBeWhole(ctx)
	page := terminal.Page{Title: "How should this PC run the VPS?", Text: "Both have the same dashboard and the same commands."}
	choices := []terminal.Choice{
		{Name: inMachine, Detail: "you go on using this PC as before", Tag: "usual"},
		{Name: wholePC, Detail: "for a PC that is only a server", No: why},
	}
	if why != "" {
		choices[1].Tag = "not here" // Enter says why
	}
	return a.screen.Full(cmp.Or(release.Version, "development"), func() error {
		for at := 0; ; {
			chosen, err := windowOf(a.screen).Pick(page, choices, at)
			if err != nil {
				return err
			}
			if at, a.machine = chosen, usual; chosen == 1 {
				a.machine = itself
			}
			if err = a.machine.add(ctx, o, a.undo.add); !errors.Is(err, terminal.ErrBack) {
				return err
			}
		}
	})
}

// isWhole is also true for a program without rights, which only shows how the VPS is.
func (a *app) isWhole() bool {
	m, ok := a.machine.(interface{ isWhole() bool })
	return ok && m.isWhole()
}

// part is what a step is called on a PC that is the VPS itself: Ubuntu runs on when the VPS stops.
func (a *app) part(step string) string {
	if !a.isWhole() {
		return step
	}
	return map[string]string{stepMachine: "VPS Control", stepUbuntu: "Instances and VPS Control"}[step]
}

// opensHere is false for a PC without a screen: nobody can open the dashboard there, so nobody waits for it.
func (v vps) opensHere() bool { return v.IsMain && !v.hasNoScreen }

// fingerprint is what of a key everybody may see.
func fingerprint(public string) string {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(public))
	if err != nil {
		return "not known"
	}
	return ssh.FingerprintSHA256(key)
}
