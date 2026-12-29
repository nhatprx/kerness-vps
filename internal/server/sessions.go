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

	"vps-control/internal/config"
)

const (
	cookieName  = "vps_session"
	sessionLife = 7 * 24 * time.Hour
	maxFailures = 5
	lockTime    = time.Minute
)

// session ends when its context does: at the deadline, on logout, or when the server stops.
type session struct {
	ctx context.Context
	end context.CancelFunc
}

type sessions struct {
	base         context.Context
	passwordHash string

	mu   sync.Mutex
	live map[string]session

	loginMu     sync.Mutex // one password check at a time: argon2 is deliberately expensive
	failures    int
	lockedUntil time.Time
}

var errWrongPassword = errors.New("Wrong password")

type lockedError struct{ wait time.Duration }

func (e lockedError) Error() string {
	return fmt.Sprintf("Too many wrong passwords. Try again in %.0f seconds.", math.Ceil(e.wait.Seconds()))
}

// login returns a new session token. justLocked is true on the attempt that triggers the lock.
func (s *sessions) login(password string) (token string, justLocked bool, err error) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if wait := time.Until(s.lockedUntil); wait > 0 {
		return "", false, lockedError{wait}
	}
	if !config.VerifyPassword(password, s.passwordHash) {
		s.failures++
		if s.failures >= maxFailures {
			s.failures, s.lockedUntil = 0, time.Now().Add(lockTime)
			return "", true, errWrongPassword
		}
		return "", false, errWrongPassword
	}
	s.failures = 0
	return s.create(), false, nil
}

func (s *sessions) create() string {
	token := rand.Text()
	ctx, end := context.WithTimeout(s.base, sessionLife)
	s.mu.Lock()
	s.live[token] = session{ctx, end}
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
