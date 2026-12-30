package main

import (
	"context"
	"errors"

	"vps-control/internal/hostkey"
	"vps-control/internal/terminal"
)

// Turning a VPS on or off, a new password, an update and the autostart need the SSH key of this computer. The first two also
// need the password of the dashboard.

const lookingForKey = "Looking for the SSH key"

// errNoHostKey says what to do, because nothing else helps.
func errNoHostKey(spare string) error {
	return errors.New("No SSH key detected on this computer, so this cannot be done here. Plug in the USB stick with " + spare + " and try again")
}

// findKey is the first part of everything that needs the key. The line is for the pages that follow. A VPS that is still of
// version 1.0.0 knows no key, and then err is hostkey.ErrNotYet.
func (a *app) findKey(ctx context.Context, v vps, title string) (store hostkey.Store, line terminal.Line, err error) {
	var found hostkey.Found
	err = a.screen.Busy(terminal.Page{Title: title}, lookingForKey, func() (err error) {
		if store, err = a.machine.keys(v); err != nil {
			return err
		}
		owner, err := store.Owner()
		if err != nil {
			return err
		}
		if owner.PasswordHash == "" {
			return hostkey.ErrNotYet
		}
		if owner.HostKey == "" { // since an update from version 1.0.0
			if v.isOn() { // without it, the VPS goes on as before, and a later command gives it
				_ = within(ctx, newsWithin, func(ctx context.Context) error { return giveHostKey(ctx, store) })
			}
			if _, err := store.Make(); err != nil && !errors.Is(err, hostkey.ErrHasKey) {
				return err
			}
		}
		if found, err = store.Find(hostkey.Spares()); err == nil {
			return nil
		}
		if m, ok := a.machine.(interface {
			spares(context.Context) ([]string, func())
		}); ok {
			places, letGo := m.spares(ctx)
			defer letGo()
			found, err = store.Find(places)
		}
		return err
	})
	if errors.Is(err, hostkey.ErrNoKey) || errors.Is(err, hostkey.ErrOtherKey) {
		err = errNoHostKey(store.SpareFile())
	}
	if err == nil && found.From != "" { // so there is a spare one
		_ = noteSpare(a.machine, v)
	}
	line = terminal.Line{Light: terminal.On, Text: "SSH key detected", Detail: store.KeyFile()}
	if found.From != "" {
		line.Detail += ", put back from " + found.From
	}
	return store, line, err
}

// askOwner asks for the password of the dashboard until it is right. why is what it is needed for.
func (a *app) askOwner(v vps, store hostkey.Store, key terminal.Line, why string) error {
	page := terminal.Page{Title: "Password of " + v.Name, Text: why, Top: []terminal.Line{key}}
	field := terminal.Field{Name: "Password", IsSecret: true, Hint: "the one of the dashboard"}
	_, err := a.screen.Fill(page, []terminal.Field{field}, func(values []string, _ int) string {
		if values[0] == "" {
			return "Type the password of the dashboard."
		}
		if err := store.CheckPassword(values[0]); err != nil {
			return err.Error()
		}
		return ""
	})
	return err
}
