package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/agentkeys"
	"vps-control/internal/domains"
	"vps-control/internal/tunnel"
)

const (
	cookieName  = "vps_session"
	doorCookie  = "__Host-vps_session" // browsers take it only from this very name, and send it only with HTTPS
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
	from   origin          // the only place where it can be used
	began  time.Time
	agent  *agentkeys.Key // of a request with a key, which has no session. nil for people
}

// origin is where a session began: on a device in the tunnel, or at a door to the internet. A session of one place is worth
// nothing at another.
type origin struct {
	device string // "" at a door
	door   string // "" in the tunnel
	entry  string // of the list of allowed addresses, at the door of the owner

	browser string // of the list of approved ones, at the same door. "" for one that is unknown
}

// isApproved is not asked of a program with a key, which is no browser.
func (at origin) isApproved() bool { return at.door != domains.OwnerDoor || at.browser != "" }

type sessions struct {
	base context.Context

	mu   sync.Mutex
	live map[string]session

	devices gate
}

// gate counts the tries of a way in. Each way has its own, so that nobody can lock somebody out at another one.
type gate struct {
	mu       sync.Mutex      // not held during a check, which is slow
	checking map[string]bool // places with a password being checked
	places   limiter         // devices, or addresses
	people   limiter
	signIns  limiter
}

func newGate() gate {
	return gate{checking: map[string]bool{}, places: limiter{most: maxFailures}, people: limiter{most: maxFailuresOfPerson}, signIns: limiter{most: maxSignIns}}
}

func newSessions(base context.Context) *sessions {
	return &sessions{base: base, live: map[string]session{}, devices: newGate()}
}

// limiter counts wrong passwords, or sign-ins. Most of them within a time lock the key for as long.
type limiter struct {
	most   int
	within time.Duration // 0 for lockTime
	keys   map[string]tries
}

// maxKeys is far more than there are devices, and than there can be slow checks of a password within lockTime.
const maxKeys = 5000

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
	l.makeRoom(key, now)
	within := cmp.Or(l.within, lockTime)
	f := l.keys[key]
	if !now.Before(f.until) {
		f = tries{until: now.Add(within)}
	}
	if f.count++; f.count == l.most {
		f.until, justLocked = now.Add(within), true
	}
	l.keys[key] = f
	return justLocked
}

// makeRoom forgets what is over, because on the internet there is no end of new keys.
func (l *limiter) makeRoom(key string, now time.Time) {
	if _, ok := l.keys[key]; ok || len(l.keys) < maxKeys {
		return
	}
	maps.DeleteFunc(l.keys, func(_ string, f tries) bool { return !now.Before(f.until) })
	for len(l.keys) >= maxKeys {
		first := ""
		for one, f := range l.keys {
			if first == "" || f.until.Before(l.keys[first].until) {
				first = one
			}
		}
		delete(l.keys, first)
	}
}

type lockedError struct {
	of   string
	wait time.Duration
}

func (e lockedError) Error() string {
	if e.wait > 2*time.Minute {
		return fmt.Sprintf("Too many %s. Try again in %.0f minutes.", e.of, math.Ceil(e.wait.Minutes()))
	}
	return fmt.Sprintf("Too many %s. Try again in %.0f seconds.", e.of, math.Ceil(e.wait.Seconds()))
}

var errChecking = errors.New("Another password from this device is being checked. Try again in a moment.")

// attempt is for a device in the tunnel.
func (s *sessions) attempt(caller tunnel.Caller, verify func() (accounts.Person, error)) (p accounts.Person, justLocked bool, err error) {
	return s.devices.attempt(caller.Device, caller.Person, verify)
}

// attempt checks a password within the limits of the place and the person. justLocked is true on the attempt that
// triggers a lock. A place has one check at a time: its guesses are then all counted, and it cannot fill the queue in
// which everybody waits for the next check.
func (g *gate) attempt(place, person string, verify func() (accounts.Person, error)) (p accounts.Person, justLocked bool, err error) {
	if err := g.begin(place, person); err != nil {
		return p, false, err
	}
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.checking, place)
		now := time.Now()
		switch {
		case errors.Is(err, accounts.ErrWrongPassword):
			ofPlace, ofPerson := g.places.count(place, now), g.people.count(person, now)
			justLocked = ofPlace || ofPerson
		case err == nil:
			delete(g.places.keys, place)
			delete(g.people.keys, person)
			g.signIns.count(place, now)
		}
	}()
	p, err = verify()
	return p, false, err
}

// begin takes the turn of a place, unless it has to wait.
func (g *gate) begin(place, person string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if wait := max(g.places.wait(place, now), g.people.wait(person, now)); wait > 0 {
		return lockedError{"wrong passwords", wait}
	}
	if wait := g.signIns.wait(place, now); wait > 0 {
		return lockedError{"sign-ins", wait}
	}
	if g.checking[place] {
		return errChecking
	}
	g.checking[place] = true
	return nil
}

// create returns the token for the cookie, and the key for the page.
func (s *sessions) create(p accounts.Person, from origin) (token, key string) {
	token, key = rand.Text(), rand.Text()
	ctx, end := context.WithTimeout(s.base, sessionLife)
	s.mu.Lock()
	s.makeRoom(p.ID)
	s.live[token] = session{ctx: ctx, end: end, key: key, person: p, from: from, began: time.Now()}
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
	key, name := []byte(keyOf(r)), cookieName
	if _, ok := visitOf(r); ok {
		name = doorCookie
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A page on another port of localhost can add a cookie of the same name, which the browser may send first. It must not
	// lock the owner out.
	for _, cookie := range r.CookiesNamed(name) {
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
		if one.from == (origin{device: device}) && one.ctx.Err() == nil && (!ok || one.began.After(newest.began)) {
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
