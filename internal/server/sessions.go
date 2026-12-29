package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/tunnel"
)

const (
	cookieName  = "vps_session"
	sessionLife = 7 * 24 * time.Hour

	lockTime    = time.Minute
	maxFailures = 5
	// More than one device can reach within lockTime, so that a single stolen key cannot keep its person out.
	maxFailuresOfPerson = 20
)

// session ends when its context does: at the deadline, on logout, or when the server stops. It is also over when the
// person has another epoch by now.
type session struct {
	ctx    context.Context
	end    context.CancelFunc
	person accounts.Person // as they were when they signed in
	device string          // the only one that can use it
}

type sessions struct {
	base context.Context

	mu   sync.Mutex
	live map[string]session

	loginMu sync.Mutex // one password check at a time, so that guesses made at once are all counted
	devices limiter
	people  limiter
}

func newSessions(base context.Context) *sessions {
	return &sessions{base: base, live: map[string]session{}, devices: limiter{most: maxFailures}, people: limiter{most: maxFailuresOfPerson}}
}

// limiter counts wrong passwords. Most of them within lockTime lock the key for as long.
type limiter struct {
	most int
	keys map[string]failures
}

type failures struct {
	count int
	until time.Time // when they are forgotten, or when the lock ends
}

func (l *limiter) wait(key string, now time.Time) time.Duration {
	if f := l.keys[key]; f.count >= l.most {
		return max(0, f.until.Sub(now))
	}
	return 0
}

func (l *limiter) fail(key string, now time.Time) (justLocked bool) {
	if l.keys == nil {
		l.keys = map[string]failures{}
	}
	f := l.keys[key]
	if !now.Before(f.until) {
		f = failures{until: now.Add(lockTime)}
	}
	if f.count++; f.count == l.most {
		f.until, justLocked = now.Add(lockTime), true
	}
	l.keys[key] = f
	return justLocked
}

type lockedError struct{ wait time.Duration }

func (e lockedError) Error() string {
	return fmt.Sprintf("Too many wrong passwords. Try again in %.0f seconds.", math.Ceil(e.wait.Seconds()))
}

// attempt checks a password within the limits of the device and its person. justLocked is true on the attempt that
// triggers a lock.
func (s *sessions) attempt(caller tunnel.Caller, verify func() (accounts.Person, error)) (p accounts.Person, justLocked bool, err error) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := time.Now()
	if wait := max(s.devices.wait(caller.Device, now), s.people.wait(caller.Person, now)); wait > 0 {
		return p, false, lockedError{wait}
	}
	p, err = verify()
	if errors.Is(err, accounts.ErrWrongPassword) {
		device, person := s.devices.fail(caller.Device, now), s.people.fail(caller.Person, now)
		return p, device || person, err
	}
	if err == nil {
		delete(s.devices.keys, caller.Device)
		delete(s.people.keys, caller.Person)
	}
	return p, false, err
}

func (s *sessions) create(p accounts.Person, device string) (token string) {
	token = rand.Text()
	ctx, end := context.WithTimeout(s.base, sessionLife)
	s.mu.Lock()
	s.live[token] = session{ctx, end, p, device}
	s.mu.Unlock()
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.live, token)
	})
	return token
}

func (s *sessions) find(r *http.Request) (session, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.live[cookie.Value]
	return found, ok && found.ctx.Err() == nil
}

// endWhere ends sessions for good.
func (s *sessions) endWhere(isOver func(session) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, one := range s.live {
		if isOver(one) {
			one.end() // AfterFunc runs on its own, so it can wait for mu
		}
	}
}
