package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/host"
	"vps-control/internal/store"
)

// The administrator of the computer that runs the VPS can do what the owner can: the disk of the VPS is a file there. So
// that computer may set a new password for the owner, and update the VPS. An order comes through the agent, which is not
// trusted. What proves that it comes from the administrator is a signature with a key that only administrators there can
// read, over a challenge that works once.

// HostKey keeps the public part of that key, as a line of authorized_keys. "" is for a VPS that has none yet.
type HostKey interface {
	HostKey() string
	SetHostKey(line string) error
}

type orders struct {
	one sync.Mutex // at a time, so that only one key can be the first

	mu        sync.Mutex
	challenge string

	telling sync.Mutex // so that what is told last is the newest
}

const byHost = "The administrator of the host computer "

var (
	errUnknownKey = errors.New("The SSH key of this computer does not fit this VPS")
	errOldOrder   = errors.New("This order was signed for an earlier moment. Try again")
	errMalformed  = errors.New("The VPS does not know this order. It may need an update first")
)

// tellHost has to follow every change of what is in host.Owner.
func (s *server) tellHost() {
	s.orders.telling.Lock()
	defer s.orders.telling.Unlock()
	now := host.Owner{PasswordHash: s.Accounts.OwnerHash(), HostKey: s.HostKey.HostKey(), Challenge: s.orders.now()}
	if state, err := s.Updates.State(); err == nil {
		now.Version = state.Current
		if run := state.Run; run != nil {
			now.Update = &host.UpdateStatus{Stage: string(run.Stage), Version: run.Version, From: run.From, Error: run.Error, At: run.At}
		}
	}
	s.Windows.SetOwner(now)
}

func (o *orders) now() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.challenge
}

const informEvery = 2 * time.Second // costs next to nothing: it is only sent when it has changed

// keepHostInformed is for how an update goes, which nothing here hears of by itself.
func (s *server) keepHostInformed(ctx context.Context) {
	tick := time.NewTicker(informEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.tellHost()
		}
	}
}

// obey carries out an order, or says why not. What is refused gets no event: whoever has the agent could fill the history.
func (s *server) obey(ctx context.Context, o host.Order) error {
	s.orders.one.Lock()
	defer s.orders.one.Unlock()
	if err := s.orders.accept(o, s.HostKey.HostKey()); err != nil {
		return err
	}
	defer s.tellHost() // also the next challenge
	// An update that does not work puts the password and the key from before it back. The host would not know them.
	if s.Updates.IsRunning() {
		return errors.New("The update of the VPS is not finished yet. Try again in a minute")
	}
	switch o.Action {
	case host.OrderPassword:
		// Whoever forgot the password may have lost the phone too. Without a second step the door of the owner is closed.
		// It opens again only after a visit from a connected device, which can approve browsers anew.
		if err := errors.Join(s.SecondSteps.Remove(accounts.Owner), s.Browsers.RemoveAll()); err != nil {
			return err
		}
		if err := s.Accounts.SetOwnerHash(o.Body); err != nil {
			return err
		}
		s.endOldSessions()
		s.Monitor.Event(store.Auth, byHost+"set a new password for the dashboard", true)
		return s.Browsers.RemoveAll() // once more: a session from before could have approved one meanwhile
	case host.OrderUpdate:
		return s.updateByHost(ctx, o.Body)
	case host.OrderKey:
		return s.registerKey(o.Body)
	}
	return errMalformed
}

// accept uses the challenge up. Without a known key, only the order that brings the first one counts, from whoever is the
// first: the agent is the only one who can ask, and its own key file comes from the installer.
func (o *orders) accept(order host.Order, known string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if known == "" {
		if order.Action != host.OrderKey {
			return errors.New("The VPS does not know the SSH key of this computer yet")
		}
		return nil
	}
	if order.Action == host.OrderKey && order.Body == known { // again, because the answer got lost
		return nil
	}
	key, err := host.ParseKey(known)
	if err != nil {
		return err
	}
	if !order.IsSignedBy(key) {
		return errUnknownKey
	}
	if subtle.ConstantTimeCompare([]byte(order.Challenge), []byte(o.challenge)) != 1 {
		return errOldOrder
	}
	o.challenge = rand.Text()
	return nil
}

func (s *server) registerKey(line string) error {
	if _, err := host.ParseKey(line); err != nil {
		return err
	}
	before := s.HostKey.HostKey()
	if before == line {
		return nil
	}
	if err := s.HostKey.SetHostKey(line); err != nil {
		return err
	}
	message := byHost + "changed its SSH key"
	if before == "" {
		message = "The host computer has registered its SSH key. With it, its administrator can set a new password and update the VPS"
	}
	s.Monitor.Event(store.Auth, message, true)
	return nil
}

// updateByHost is the Update button, for a computer that may have heard of the version before this VPS.
func (s *server) updateByHost(ctx context.Context, version string) error {
	if state, err := s.Updates.State(); err != nil || state.Current == version {
		return err
	}
	if s.Updates.NewVersion() != version {
		if err := s.Updates.Check(ctx); err != nil {
			return err
		}
	}
	if err := s.beginUpdate(ctx, version); err != nil {
		return err
	}
	s.Monitor.Event(store.Action, byHost+"started the update to version "+version, true)
	return nil
}
