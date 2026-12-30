package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/tunnel"
)

const (
	cookieName  = "vps_session"
	sessionLife = 7 * 24 * time.Hour

	// A browser sends the cookie to every port of localhost, so each program there gets to see it. The key it gives to nobody
	// else than the page: it is kept with the origin, and the page itself has to send it along.
	keyHeader = "X-Vps-Key"
	// A page cannot set a header for a socket. It names protocols instead, and the server chooses the one without the key.
	socketProtocol = "vps"
	keyProtocol    = "vps-key."

	lockTime    = time.Minute
	maxFailures = 5
	// More than one device can reach within lockTime, so that a single stolen key cannot keep its person out.
	maxFailuresOfPerson = 20
	// Right passwords are limited too: each costs a slow check, a session and an event.
	maxSignIns  = 20 // of a device within lockTime
	maxSessions = 20 // of a person at a time
)

// session ends when its context does: at the deadline, on logout, or when the server stops. It is also over when the
// person has another epoch by now.
type session struct {
	ctx    context.Context
	end    context.CancelFunc
	key    string          // what a request needs besides the cookie
	person accounts.Person // as they were when they signed in
	device string          // the only one that can use it
	began  time.Time
}

type sessions struct {
	base context.Context

	mu   sync.Mutex
	live map[string]session

	loginMu  sync.Mutex      // for what follows; not held during a check, which is slow
	checking map[string]bool // devices with a password being checked
	devices  limiter
	people   limiter
	signIns  limiter
}

func newSessions(base context.Context) *sessions {
	return &sessions{base: base, live: map[string]session{}, checking: map[string]bool{},
		devices: limiter{most: maxFailures}, people: limiter{most: maxFailuresOfPerson}, signIns: limiter{most: maxSignIns}}
}

// limiter counts wrong passwords, or sign-ins. Most of them within lockTime lock the key for as long.
type limiter struct {
	most int
	keys map[string]tries
}

type tries struct {
	count int
	until time.Time // when they are forgotten, or when the lock ends
}

func (l *limiter) wait(key string, now time.Time) time.Duration {
	if f := l.keys[key]; f.count >= l.most {
		return max(0, f.until.Sub(now))
	}
	return 0
}

func (l *limiter) count(key string, now time.Time) (justLocked bool) {
	if l.keys == nil {
		l.keys = map[string]tries{}
	}
	f := l.keys[key]
	if !now.Before(f.until) {
		f = tries{until: now.Add(lockTime)}
	}
	if f.count++; f.count == l.most {
		f.until, justLocked = now.Add(lockTime), true
	}
	l.keys[key] = f
	return justLocked
}

type lockedError struct {
	of   string
	wait time.Duration
}

func (e lockedError) Error() string {
	return fmt.Sprintf("Too many %s. Try again in %.0f seconds.", e.of, math.Ceil(e.wait.Seconds()))
}

var errChecking = errors.New("Another password from this device is being checked. Try again in a moment.")

// attempt checks a password within the limits of the device and its person. justLocked is true on the attempt that
// triggers a lock. A device has one check at a time: its guesses are then all counted, and it cannot fill the queue in
// which everybody waits for the next check.
func (s *sessions) attempt(caller tunnel.Caller, verify func() (accounts.Person, error)) (p accounts.Person, justLocked bool, err error) {
	if err := s.begin(caller); err != nil {
		return p, false, err
	}
	defer func() {
		s.loginMu.Lock()
		defer s.loginMu.Unlock()
		delete(s.checking, caller.Device)
		now := time.Now()
		switch {
		case errors.Is(err, accounts.ErrWrongPassword):
			device, person := s.devices.count(caller.Device, now), s.people.count(caller.Person, now)
			justLocked = device || person
		case err == nil:
			delete(s.devices.keys, caller.Device)
			delete(s.people.keys, caller.Person)
			s.signIns.count(caller.Device, now)
		}
	}()
	p, err = verify()
	return p, false, err
}

// begin takes the turn of a device, unless it has to wait.
func (s *sessions) begin(caller tunnel.Caller) error {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := time.Now()
	if wait := max(s.devices.wait(caller.Device, now), s.people.wait(caller.Person, now)); wait > 0 {
		return lockedError{"wrong passwords", wait}
	}
	if wait := s.signIns.wait(caller.Device, now); wait > 0 {
		return lockedError{"sign-ins", wait}
	}
	if s.checking[caller.Device] {
		return errChecking
	}
	s.checking[caller.Device] = true
	return nil
}

// create returns the token for the cookie, and the key for the page.
func (s *sessions) create(p accounts.Person, device string) (token, key string) {
	token, key = rand.Text(), rand.Text()
	ctx, end := context.WithTimeout(s.base, sessionLife)
	s.mu.Lock()
	s.makeRoom(p.ID)
	s.live[token] = session{ctx, end, key, p, device, time.Now()}
	s.mu.Unlock()
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.live, token)
	})
	return token, key
}

// makeRoom ends the oldest sessions of a person who has the most.
func (s *sessions) makeRoom(person string) {
	var theirs []session
	for _, one := range s.live {
		if one.person.ID == person && one.ctx.Err() == nil {
			theirs = append(theirs, one)
		}
	}
	slices.SortFunc(theirs, func(a, b session) int { return a.began.Compare(b.began) })
	for _, one := range theirs[:max(0, len(theirs)-maxSessions+1)] {
		one.end()
	}
}

// find needs the cookie and the key of the same session.
func (s *sessions) find(r *http.Request) (session, bool) {
	key := []byte(keyOf(r))
	s.mu.Lock()
	defer s.mu.Unlock()
	// A page on another port of localhost can add a cookie of the same name, which the browser may send first. It must not
	// lock the owner out.
	for _, cookie := range r.CookiesNamed(cookieName) {
		found, ok := s.live[cookie.Value]
		if ok && subtle.ConstantTimeCompare(key, []byte(found.key)) == 1 && found.ctx.Err() == nil {
			return found, true
		}
	}
	return session{}, false
}

func keyOf(r *http.Request) string {
	if !strings.HasPrefix(r.URL.Path, "/ws/") {
		return r.Header.Get(keyHeader)
	}
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for name := range strings.SplitSeq(line, ",") {
			if key, ok := strings.CutPrefix(strings.TrimSpace(name), keyProtocol); ok {
				return key
			}
		}
	}
	return ""
}

func (s *sessions) newestOn(device string) (newest session, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, one := range s.live {
		if one.device == device && one.ctx.Err() == nil && (!ok || one.began.After(newest.began)) {
			newest, ok = one, true
		}
	}
	return newest, ok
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
