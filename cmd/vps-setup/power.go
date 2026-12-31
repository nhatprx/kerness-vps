package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/config"
	orders "vps-control/internal/host"
	"vps-control/internal/hostkey"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

// Tests do not wait that long.
var (
	dashboardWithin = 2 * time.Minute
	orderWithin     = 5 * time.Minute // for a VPS that was just turned on
	// oneOrder is less than the minute after which the agent refuses an order, so it is written again before that.
	oneOrder = 45 * time.Second
	// offWithin is for a VPS that is still starting: Hyper-V cannot shut it down before Ubuntu listens.
	offWithin = time.Minute
)

const (
	stepKey       = "SSH key"
	stepMachine   = "Virtual machine"
	stepUbuntu    = "Ubuntu"
	stepDashboard = "Dashboard"
)

var (
	errOnlyFiles = errors.New("Only files are left of this VPS")
	errNoneFits  = errors.New("There is nothing to do")
)

func (v vps) isOff() bool {
	for _, state := range []string{"off", "saved", "stopped"} {
		if strings.HasPrefix(v.State, state) { // an error can come after it
			return true
		}
	}
	return false
}

func (v vps) isOn() bool { return !v.isOff() }

// wish says which VPS a command is for.
type wish struct {
	title, text string
	fits        func(vps) bool
}

// choose asks only when there are several. A VPS that was named, or is the only one, comes back also when it does not fit.
func (a *app) choose(ctx context.Context, name string, w wish) (vps, error) {
	if name != "" {
		v, err := a.pick(ctx, name)
		if err == nil && v.ID == "" {
			err = errOnlyFiles
		}
		return v, err
	}
	list, err := a.machines(ctx)
	if err != nil {
		return vps{}, err
	}
	if len(list) == 1 {
		return list[0], nil
	}
	if !slices.ContainsFunc(list, w.fits) {
		return vps{}, errNoneFits
	}
	slices.SortStableFunc(list, func(a, b vps) int { return cmp.Compare(order(w.fits(a)), order(w.fits(b))) })
	var choices []terminal.Choice
	for _, v := range list {
		c := terminal.Choice{Light: terminal.On, Name: v.Name, Detail: "running"}
		if v.isOff() {
			c.Light, c.Detail = terminal.Off, "off"
		}
		if !w.fits(v) {
			c.No = v.Name + " is " + c.Detail + " already. Choose another one, or press Esc."
			c.Detail += " already"
		}
		choices = append(choices, c)
	}
	chosen, err := a.screen.Pick(terminal.Page{Title: w.title, Text: w.text}, choices, 0)
	if err != nil {
		return vps{}, err
	}
	return list[chosen], nil
}

func order(isFirst bool) int {
	if isFirst {
		return 0
	}
	return 1
}

// machines are the VPSs that are more than files.
func (a *app) machines(ctx context.Context) ([]vps, error) {
	list, err := a.machine.list(ctx)
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(slices.Clone(list), func(v vps) bool { return v.ID == "" })
	if len(list) == 0 {
		return nil, notHere("There is no VPS on this computer")
	}
	return list, nil
}

func (a *app) done(title string, rows ...terminal.Row) (int, error) {
	_, err := a.screen.Done(title, "", rows...)
	return failed(err)
}

// opens says whether the dashboard at localhost is that of this VPS. VPS Connect uses one key at a time, and open changes it.
func (a *app) opens(ctx context.Context, v vps) bool {
	if v.hasTwin || v.hasNoScreen {
		return false
	}
	file, isInUse, err := a.machine.keyOf(ctx, v.own())
	if err != nil || file == "" { // nobody knows, as with a VPS from before 1.2.0. Then it is the first one
		return v.IsMain
	}
	return isInUse
}

func (a *app) addressOf(ctx context.Context, v vps) []terminal.Row {
	if v.hasNoScreen {
		return nil
	}
	if !a.opens(ctx, v) {
		return []terminal.Row{{Name: "Dashboard", Text: "To see it on this computer, type: " + a.machine.typed() + " open " + v.own()}}
	}
	return []terminal.Row{{Name: "Dashboard", Text: a.dashboard}}
}

func (a *app) start(ctx context.Context, o options) (int, error) {
	v, err := a.choose(ctx, o.name, wish{title: "Which VPS should start?", fits: vps.isOff})
	switch {
	case errors.Is(err, errNoneFits):
		return a.done("Everything runs already", terminal.Row{Name: "Dashboard", Text: a.dashboard})
	case err != nil:
		return failed(err)
	case v.isOn():
		return a.done(v.Name+" runs already", a.addressOf(ctx, v)...)
	}
	store, key, err := a.findKey(ctx, v, "Password of "+v.Name)
	isOld := errors.Is(err, hostkey.ErrNotYet) // version 1.0.0 is in it, and nobody here can know its password
	if err != nil && !isOld {
		return failed(err)
	}
	if !isOld {
		if err := a.askOwner(v, store, key, "It is needed to turn this VPS on."); err != nil {
			return failed(err)
		}
	}
	names := []string{stepKey, a.part(stepMachine)}
	if isOld {
		names = names[1:]
	}
	if a.opens(ctx, v) {
		names = append(names, stepDashboard)
	}
	if isOld {
		names = append(names, stepKey)
	}
	steps := a.screen.Work(terminal.Page{Title: "Starting " + v.Name}, names...)
	defer steps.End()
	if !isOld {
		a.keyStep(steps, store)
	}
	answers, err := a.turnOn(ctx, v, steps)
	if err != nil {
		return failed(err)
	}
	if isOld {
		_ = steps.Run(stepKey, func(step *terminal.Step) error {
			step.Detail("asking the VPS whether it knows keys")
			if isOld = errors.Is(giveHostKey(ctx, store), hostkey.ErrNotYet); isOld {
				step.Result("this VPS is too old for one")
			}
			return nil
		})
	} else if owner, err := store.Owner(); err == nil && owner.HostKey == "" {
		_ = giveHostKey(ctx, store) // the next command tries again
	}
	steps.End()
	rows := a.addressOf(ctx, v)
	if a.opens(ctx, v) {
		rows = append(rows, terminal.Row{Name: "Open it", Text: a.machine.typed() + " open"})
	}
	if isOld {
		rows = append(rows, terminal.Row{Name: "Password", Text: "Nobody was asked for it, because this VPS is still of version 1.0.0. Press Update in its dashboard to change that."})
	}
	return a.itRuns(ctx, v, answers, v.Name+" runs", rows)
}

// itRuns also says when the dashboard does not answer yet.
func (a *app) itRuns(ctx context.Context, v vps, answers bool, title string, rows []terminal.Row) (int, error) {
	if !answers && a.opens(ctx, v) {
		title = v.Name + " is on, but its dashboard does not answer here yet"
		rows = append(rows, terminal.Row{Name: "What now", Text: "Give it another minute. If it stays like that, look whether VPS Connect runs on this computer: " + a.machine.typed() + " status"})
	}
	return a.done(title, rows...)
}

// keyStep is for the list, because findKey has done the work.
func (a *app) keyStep(steps *terminal.Steps, store hostkey.Store) {
	_ = steps.Run(stepKey, func(step *terminal.Step) error {
		text := "detected"
		if owner, err := store.Owner(); err == nil && owner.HostKey != "" {
			text = "detected, and it fits"
		}
		step.Result(text)
		return nil
	})
}

// turnOn also waits for the dashboard, when this computer opens it.
func (a *app) turnOn(ctx context.Context, v vps, steps *terminal.Steps) (answers bool, err error) {
	err = steps.Run(a.part(stepMachine), func(step *terminal.Step) error { step.Result("on"); return a.machine.start(ctx, v) })
	if err != nil || !a.opens(ctx, v) {
		return false, err
	}
	err = steps.Run(stepDashboard, func(step *terminal.Step) error {
		step.Detail("Ubuntu starts its services")
		step.Result("does not answer yet")
		for end := time.Now().Add(dashboardWithin); time.Now().Before(end); {
			if answers = a.answers(ctx); answers {
				step.Result("answers")
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(min(time.Second, dashboardWithin)):
			}
		}
		return nil
	})
	return answers, err
}

func (a *app) turnOff(ctx context.Context, v vps, steps *terminal.Steps) error {
	return steps.Run(a.part(stepUbuntu), func(step *terminal.Step) error {
		step.Detail("closing the instances and shutting down")
		step.Result("shut down")
		if a.isWhole() {
			step.Detail("closing the instances")
			step.Result("stopped. Ubuntu runs on")
		}
		return a.machine.stop(ctx, v)
	})
}

func (a *app) stop(ctx context.Context, o options) (int, error) {
	turnOn := terminal.Row{Name: "Turn it on", Text: a.machine.typed() + " start"}
	v, err := a.choose(ctx, o.name, wish{title: "Which VPS should stop?", text: "Its websites and instances are not reachable until you start it again.", fits: vps.isOn})
	switch {
	case errors.Is(err, errNoneFits):
		return a.done("Everything is off already", turnOn)
	case err != nil:
		return failed(err)
	case v.isOff():
		return a.done(v.Name+" is off already", turnOn)
	}
	store, key, err := a.findKey(ctx, v, "Password of "+v.Name)
	if err == nil {
		err = a.askOwner(v, store, key, "It is needed to turn this VPS off.")
	}
	if err != nil {
		return failed(err)
	}
	steps := a.screen.Work(terminal.Page{Title: "Stopping " + v.Name}, stepKey, a.part(stepUbuntu))
	defer steps.End()
	a.keyStep(steps, store)
	if err := a.turnOff(ctx, v, steps); err != nil {
		return failed(err)
	}
	steps.End()
	return a.done(v.Name+" is off", terminal.Row{Name: "Data", Text: "All of it is kept."}, turnOn)
}

func (a *app) restart(ctx context.Context, o options) (int, error) {
	v, err := a.choose(ctx, o.name, wish{title: "Which VPS should restart?", text: "Its websites and instances are not reachable for about a minute.", fits: vps.isOn})
	switch {
	case errors.Is(err, errNoneFits):
		return a.done("Everything is off", terminal.Row{Name: "Turn it on", Text: a.machine.typed() + " start"})
	case err != nil:
		return failed(err)
	case v.isOff():
		return a.done(v.Name+" is off", terminal.Row{Name: "Turn it on", Text: a.machine.typed() + " start"})
	}
	store, key, err := a.findKey(ctx, v, "Password of "+v.Name)
	if err == nil {
		err = a.askOwner(v, store, key, "It is needed to restart this VPS.")
	}
	if err != nil {
		return failed(err)
	}
	names := []string{stepKey, a.part(stepUbuntu), a.part(stepMachine)}
	if a.opens(ctx, v) {
		names = append(names, stepDashboard)
	}
	steps := a.screen.Work(terminal.Page{Title: "Restarting " + v.Name}, names...)
	defer steps.End()
	a.keyStep(steps, store)
	if err := a.turnOff(ctx, v, steps); err != nil {
		return failed(err)
	}
	answers, err := a.turnOn(ctx, v, steps)
	if err != nil {
		return failed(err)
	}
	steps.End()
	return a.itRuns(ctx, v, answers, v.Name+" runs again", a.addressOf(ctx, v))
}

// errTooOldForPassword names the way that every version has.
var errTooOldForPassword = errors.New("This VPS is still of version 1.0.0, and does not take a new password from here. If you can still sign in, press Update in its dashboard. " +
	"Otherwise its screen is the way: see \"Forgot the password of the dashboard?\" in the guide of VPS Control")

func (a *app) resetPassword(ctx context.Context, o options) (int, error) {
	v, err := a.choose(ctx, o.name, wish{title: "Which VPS needs a new password?", fits: func(vps) bool { return true }})
	if err != nil {
		return failed(err)
	}
	title := "New password for " + v.Name
	store, key, err := a.findKey(ctx, v, title)
	if errors.Is(err, hostkey.ErrNotYet) {
		err = errTooOldForPassword
	}
	if err != nil {
		return failed(err)
	}
	password, err := a.screen.AskNewPassword(terminal.Page{Title: title, Top: []terminal.Line{key},
		Text: "The SSH key proves that you may do this. Everybody who is signed in to the dashboard has to sign in again."}, config.MinPasswordLength, setup.MaxRootPassword)
	if err != nil {
		return failed(err)
	}
	if err := a.changePassword(ctx, v, store, config.HashPassword(password)); err != nil {
		return failed(err)
	}
	rows := a.addressOf(ctx, v)
	if v.isOff() {
		rows = []terminal.Row{{Name: "Turn it on", Text: a.machine.typed() + " start"}}
	}
	if a.isWhole() {
		return a.done("The new password works", append(rows, terminal.Row{Name: "Ubuntu", Text: "The accounts of this PC keep the passwords that they have."})...)
	}
	return a.done("The new password works", append(rows, terminal.Row{Name: "On its screen", Text: "root keeps the password that it has. That is only for " + a.machine.typed() + " console."})...)
}

// changePassword turns a VPS on that is off, and off again whatever happens.
func (a *app) changePassword(ctx context.Context, v vps, store hostkey.Store, hash string) error {
	turnOn, change, turnOff := "Turn "+v.Name+" on", "Password of "+v.Name, "Turn "+v.Name+" off again"
	names := []string{stepKey, change}
	if v.isOff() {
		names = []string{stepKey, turnOn, change, turnOff}
	}
	steps := a.screen.Work(terminal.Page{Title: "Changing the password"}, names...)
	defer steps.End()
	a.keyStep(steps, store)
	order := func() error {
		return steps.Run(change, func(step *terminal.Step) error {
			step.Result("changed")
			if v.isOff() {
				step.Detail("waiting until the VPS is ready")
			}
			if err := a.orderPassword(ctx, v, store, hash); err != nil {
				return err
			}
			if !knows(store, hash) {
				step.Warn("This computer has not heard of the new password yet. It does as soon as the VPS runs for a moment")
			}
			return nil
		})
	}
	if v.isOn() {
		return order()
	}
	off, isStopped := context.WithoutCancel(ctx), false
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var power sync.Mutex // so that Ctrl+C turns it off after it was turned on, and never before
	a.undo.add(func() {
		cancel()
		power.Lock() // for good: this is the end of the program
		if !isStopped {
			a.screen.Say("", "Turning "+v.Name+" off again.")
			if err := a.stopAgain(off, v); err != nil {
				a.screen.Warn("Could not turn " + v.Name + " off again: " + err.Error())
			}
		}
	})
	err := steps.Run(turnOn, func(step *terminal.Step) error {
		power.Lock()
		defer power.Unlock()
		step.Result("only for this")
		return cmp.Or(ctx.Err(), a.machine.start(ctx, v))
	})
	if err == nil {
		err = ctx.Err() // whoever pressed Ctrl+C meanwhile wants no new password any more
	}
	if err == nil {
		err = order()
	}
	err = errors.Join(err, steps.Run(turnOff, func(step *terminal.Step) error {
		power.Lock()
		defer power.Unlock()
		step.Result("off")
		err := a.stopAgain(off, v)
		isStopped = err == nil
		return err
	}))
	a.undo.forget()
	return err
}

// stopAgain is for a VPS that was turned on only a moment ago.
func (a *app) stopAgain(ctx context.Context, v vps) error {
	for end := time.Now().Add(offWithin); ; time.Sleep(min(offWithin/10, 3*time.Second)) {
		if err := a.machine.stop(ctx, v); err == nil || time.Now().After(end) {
			return err
		}
	}
}

// orderPassword sends the hash, and never the password. While nobody has taken the order, it can be sent again.
func (a *app) orderPassword(ctx context.Context, v vps, store hostkey.Store, hash string) error {
	ctx, cancel := context.WithTimeout(ctx, orderWithin)
	defer cancel()
	for {
		err := within(ctx, oneOrder, func(ctx context.Context) error {
			if owner, err := store.Owner(); err == nil && owner.HostKey == "" {
				if err := store.Offer(ctx); err != nil {
					return err
				}
			}
			return store.Order(ctx, orders.OrderPassword, hash)
		})
		if errors.Is(err, hostkey.ErrNotReached) && v.isOff() && ctx.Err() == nil { // it still starts
			continue
		}
		if err == nil {
			_ = store.ForgetTries() // whoever has forgotten the old one does not have to wait
		}
		return err
	}
}

// knows waits until the new password is also here, where start and stop compare with it. After that the VPS may go off.
func knows(store hostkey.Store, hash string) bool {
	for end := time.Now().Add(newsWithin); ; time.Sleep(min(newsWithin, 200*time.Millisecond)) {
		if owner, err := store.Owner(); err == nil && owner.PasswordHash == hash {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

func within(ctx context.Context, d time.Duration, do func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return do(ctx)
}

const withComputer = "Start with the computer"

// autostart is about every VPS here.
func (a *app) autostart(ctx context.Context, o options) (int, error) {
	list, err := a.machines(ctx)
	if err != nil {
		return exitFailed, err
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
		return a.done(withComputer, rows...)
	}
	for _, v := range list { // before the first change, and each has a key of its own
		if _, _, err := a.findKey(ctx, v, withComputer); err != nil {
			if len(list) > 1 {
				err = fmt.Errorf("%s: %w", v.Name, err)
			}
			return failed(err)
		}
	}
	isOn := o.turn == "on"
	err = a.screen.Busy(terminal.Page{Title: withComputer}, "Changing it", func() (err error) {
		for _, v := range list {
			err = errors.Join(err, a.machine.setAutostart(ctx, v, isOn))
		}
		return err
	})
	if err != nil {
		return failed(err)
	}
	title, text := "No VPS starts by itself", "After a power cut, websites stay away until you run "+a.machine.typed()+" start."
	if isOn {
		title, text = "Every VPS starts with this computer", "No password is asked then."
	}
	return a.done(title, terminal.Row{Name: stepKey, Text: "detected, and it fits"}, terminal.Row{Name: "Good to know", Text: text})
}
