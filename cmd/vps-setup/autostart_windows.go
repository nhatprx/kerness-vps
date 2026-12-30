package main

import (
	"context"
	"errors"

	"golang.org/x/sys/windows/registry"
)

// What Hyper-V does with a machine when Windows starts, in its own words.
const (
	startsWithWindows = "Start"
	staysOff          = "Nothing"
)

// autostartDecided is a value next to our entry in the list of apps. Without it, the machine is as version 1.0.0 has made it,
// and starts with Windows although nobody has asked for that.
const autostartDecided = "AutostartDecided"

func (in installer) autostart(ctx context.Context, v vps) (isOn bool, err error) {
	var action string
	err = in.do(ctx, request{Action: "autostart", ID: v.ID}, &action)
	return action != staysOff, err // Hyper-V has a third one, which starts what was on
}

func (in installer) setAutostart(ctx context.Context, v vps, isOn bool) error {
	action := staysOff
	if isOn {
		action = startsWithWindows
	}
	if err := in.do(ctx, request{Action: "autostart", ID: v.ID, AutoStart: action}, nil); err != nil {
		return err
	}
	key, err := in.pc.machine.open(appsKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) { // see notRegistered
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetDWordValue(autostartDecided, 1)
}

// settleAutostart turns it off once, after that the owner decides. Like addCommand, it comes last in an update.
func (in installer) settleAutostart(ctx context.Context) (hasChanged bool, err error) {
	if isDecided, err := in.pc.machine.hasValue(appsKey, autostartDecided); isDecided || err != nil {
		return false, err
	}
	all, err := in.list(ctx)
	if err != nil {
		return false, err
	}
	for _, v := range all {
		if !v.IsMain || v.ID == "" {
			continue
		}
		wasOn, err := in.autostart(ctx, v)
		if err != nil {
			return false, err
		}
		return wasOn, in.setAutostart(ctx, v, false)
	}
	return false, errors.New("There is no virtual machine")
}
