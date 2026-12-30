package main

import (
	"context"
	"errors"
	"slices"

	"vps-control/internal/terminal"
)

func (a *app) start(ctx context.Context, o options) (int, error) {
	return a.work(ctx, o.name, "Turn on %s", "%s is on. Its dashboard answers in about a minute", a.machine.start)
}

func (a *app) stop(ctx context.Context, o options) (int, error) {
	return a.work(ctx, o.name, "Shut down %s", "%s is off", a.machine.stop)
}

func (a *app) restart(ctx context.Context, o options) (int, error) {
	return a.work(ctx, o.name, "Restart %s", "%s is on again. Its dashboard answers in about a minute", func(ctx context.Context, v vps) error {
		if err := a.machine.stop(ctx, v); err != nil {
			return err
		}
		return a.machine.start(ctx, v)
	})
}

// autostart is about every VPS here.
func (a *app) autostart(ctx context.Context, o options) (int, error) {
	list, err := a.machine.list(ctx)
	if err != nil {
		return exitFailed, err
	}
	list = slices.DeleteFunc(slices.Clone(list), func(v vps) bool { return v.ID == "" })
	if len(list) == 0 {
		return exitFailed, notHere("There is no VPS on this computer")
	}
	if o.turn == "" {
		var rows []terminal.Row
		for _, v := range list {
			isOn, err := a.machine.autostart(ctx, v)
			if err != nil {
				return exitFailed, err
			}
			rows = append(rows, terminal.Row{Name: v.Name, Text: map[bool]string{true: "on", false: "off"}[isOn]})
		}
		a.screen.Card("Start with the computer", "", rows...)
		return exitDone, nil
	}
	isOn := o.turn == "on"
	const changing = "Start with the computer"
	steps := a.screen.Steps(changing)
	err = steps.Run(changing, func(*terminal.Step) (err error) {
		for _, v := range list {
			err = errors.Join(err, a.machine.setAutostart(ctx, v, isOn))
		}
		return err
	})
	steps.End()
	if err != nil {
		return failed(err)
	}
	if isOn {
		a.screen.Success("Every VPS starts with this computer")
	} else {
		a.screen.Success("No VPS starts by itself", terminal.Row{Name: "Good to know", Text: "After a power cut, websites stay away until you run " + a.machine.typed() + " start."})
	}
	return exitDone, nil
}
