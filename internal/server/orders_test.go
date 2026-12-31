package server

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"vps-control/internal/accounts"
	"vps-control/internal/config"
	"vps-control/internal/host"
	"vps-control/internal/update"
)

type administrator struct {
	f       *fixture
	private ed25519.PrivateKey
	line    string // the public key
}

func newAdministrator(t *testing.T, f *fixture) administrator {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return administrator{f, private, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) + " the host"}
}

// known is what the host computer was told last.
func (f *fixture) known() host.Owner {
	f.machine.mu.Lock()
	defer f.machine.mu.Unlock()
	return f.machine.told[len(f.machine.told)-1]
}

func (a administrator) sign(action, body string) host.Order {
	o := host.Order{ID: "1", Action: action, Body: body, Challenge: a.f.known().Challenge}
	o.Signature = ed25519.Sign(a.private, o.SignedText())
	return o
}

func (a administrator) order(action, body string) error {
	return a.f.server.obey(a.f.t.Context(), a.sign(action, body))
}

func (f *fixture) hasEvent(part string) bool {
	f.t.Helper()
	list, err := f.store.Events()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range list {
		if strings.Contains(e.Message, part) {
			return true
		}
	}
	return false
}

const otherPassword = "another long password"

func registered(t *testing.T) (*fixture, administrator) {
	t.Helper()
	f := newLoggedInServer(t)
	a := newAdministrator(t, f)
	if err := f.server.obey(t.Context(), host.Order{Action: host.OrderKey, Body: a.line}); err != nil {
		t.Fatal(err)
	}
	return f, a
}

func TestFirstKeyWins(t *testing.T) {
	f := newHandler(t)
	first, second := newAdministrator(t, f), newAdministrator(t, f)
	if err := first.order(host.OrderPassword, config.HashPassword(otherPassword)); err == nil {
		t.Error("an order without a known key")
	}
	if err := f.server.obey(t.Context(), host.Order{Action: host.OrderKey, Body: "ssh-ed25519 AAAA"}); !errors.Is(err, host.ErrBadKey) {
		t.Errorf("a damaged key: %v", err)
	}
	offer := func(a administrator) error {
		return f.server.obey(t.Context(), host.Order{Action: host.OrderKey, Body: a.line})
	}
	if err := offer(first); err != nil || f.known().HostKey != first.line || !f.hasEvent("registered its SSH key") {
		t.Errorf("%v, %+v", err, f.known())
	}
	if err := offer(first); err != nil {
		t.Errorf("the same once more: %v", err)
	}
	if err := offer(second); !errors.Is(err, errUnknownKey) || f.known().HostKey != first.line {
		t.Errorf("a second one: %v", err)
	}
	if err := second.order(host.OrderKey, second.line); !errors.Is(err, errUnknownKey) {
		t.Errorf("signed by itself: %v", err)
	}
	if saved, err := config.Load(f.config); err != nil || saved.HostKey != first.line || saved.PasswordHash != passwordHash() {
		t.Errorf("saved %+v, %v", saved, err)
	}

	if err := first.order(host.OrderKey, second.line); err != nil || f.known().HostKey != second.line || !f.hasEvent("changed its SSH key") {
		t.Errorf("changed by the old one: %v", err)
	}
	if err := first.order(host.OrderKey, first.line); !errors.Is(err, errUnknownKey) {
		t.Errorf("the old key still works: %v", err)
	}
}

// Whoever is in with the old password is often the reason for the new one.
func TestPasswordByTheHostEndsTerminals(t *testing.T) {
	useShell(t)
	f, admin := registered(t)
	shell := f.openShell("shop")
	if err := admin.order(host.OrderPassword, config.HashPassword(otherPassword)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := readAll(ctx, shell); ctx.Err() != nil {
		t.Errorf("the terminal still runs: %v", err)
	}
}

func TestPasswordByTheHost(t *testing.T) {
	f, admin := registered(t)
	for _, bad := range []string{"", otherPassword, "argon2id:00:00", config.HashPassword(otherPassword) + "\n"} {
		if err := admin.order(host.OrderPassword, bad); !errors.Is(err, accounts.ErrBadPassword) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	f.expect(200, "GET", "/api/me", "")
	hash := config.HashPassword(otherPassword)
	if err := admin.order(host.OrderPassword, hash); err != nil {
		t.Fatal(err)
	}
	if f.known().PasswordHash != hash || !f.hasEvent("set a new password") {
		t.Errorf("%+v", f.known())
	}
	if saved, err := config.Load(f.config); err != nil || saved.PasswordHash != hash || saved.HostKey != admin.line {
		t.Errorf("saved %+v, %v", saved, err)
	}
	f.expect(401, "GET", "/api/me", "") // everybody is signed out
	f.expect(401, "POST", "/api/login", loginBody(password))
	f.expect(200, "POST", "/api/login", loginBody(otherPassword))
}

func TestOrdersCountOnce(t *testing.T) {
	f, admin := registered(t)
	order := admin.sign(host.OrderPassword, config.HashPassword(otherPassword))
	changed := order
	changed.Body = config.HashPassword("somebody else's password")
	if err := f.server.obey(t.Context(), changed); !errors.Is(err, errUnknownKey) {
		t.Errorf("a changed order: %v", err)
	}
	if err := f.server.obey(t.Context(), order); err != nil {
		t.Fatal(err)
	}
	if err := f.server.obey(t.Context(), order); !errors.Is(err, errOldOrder) {
		t.Errorf("a second time: %v", err)
	}
	if err := admin.order("reboot", ""); !errors.Is(err, errMalformed) {
		t.Errorf("an unknown one: %v", err)
	}
	before := f.known().Challenge
	if err := newAdministrator(t, f).order(host.OrderUpdate, "1.2.0"); !errors.Is(err, errUnknownKey) || f.known().Challenge != before {
		t.Errorf("a stranger's: %v", err) // and it does not use up the challenge of the administrator
	}
}

func TestUpdateByTheHost(t *testing.T) {
	f, admin := registered(t)
	if err := admin.order(host.OrderUpdate, "1.0.0"); err != nil { // it has that
		t.Error(err)
	}
	if err := admin.order(host.OrderUpdate, "1.3.0"); err == nil || !strings.Contains(err.Error(), "no network") { // the VPS looks for itself
		t.Errorf("%v", err)
	}
	f.machine.isBusy = true
	if err := admin.order(host.OrderUpdate, "1.2.0"); err == nil || !strings.Contains(err.Error(), "working on an instance") {
		t.Errorf("%v", err)
	}
	f.machine.isBusy = false
	if len(f.machine.recorded()) != 0 {
		t.Fatalf("%q", f.machine.recorded())
	}
	if err := admin.order(host.OrderUpdate, "1.2.0"); err != nil || !f.hasEvent("administrator of the host computer started the update to version 1.2.0") {
		t.Errorf("%v", err)
	}
	if got := fmt.Sprint(f.machine.recorded()); got != "[update 1.2.0\n]" {
		t.Errorf("%q", got)
	}
}

// An update that goes back also brings the settings of before back, so a new password or key would be gone.
func TestNoOrdersDuringAnUpdate(t *testing.T) {
	f, admin := registered(t)
	f.machine.isUpdating = true
	for action, body := range map[string]string{host.OrderPassword: config.HashPassword(otherPassword), host.OrderKey: newAdministrator(t, f).line, host.OrderUpdate: "1.2.0"} {
		if err := admin.order(action, body); err == nil || !strings.Contains(err.Error(), "not finished") {
			t.Errorf("%s: %v", action, err)
		}
	}
	if f.known().HostKey != admin.line || f.known().PasswordHash != passwordHash() {
		t.Errorf("%+v", f.known())
	}
}

func TestHostKnowsTheOwner(t *testing.T) {
	f := newLoggedInServer(t)
	if o := f.known(); o.PasswordHash != passwordHash() || o.Challenge == "" || o.Version != "1.0.0" || o.HostKey != "" || o.Update != nil {
		t.Errorf("%+v", o)
	}
	f.expect(200, "PUT", "/api/me/password", fmt.Sprintf(`{"current":%q,"password":%q}`, password, otherPassword))
	if o := f.known(); !config.VerifyPassword(otherPassword, o.PasswordHash) {
		t.Error("the new password did not reach the host at once")
	}
	f.machine.lastUpdate = &update.Status{Stage: update.Undone, Version: "1.2.0", From: "1.0.0", Error: "why", At: 7}
	f.server.tellHost()
	if u := f.known().Update; u == nil || *u != (host.UpdateStatus{Stage: "undone", Version: "1.2.0", From: "1.0.0", Error: "why", At: 7}) {
		t.Errorf("%+v", u)
	}
}
