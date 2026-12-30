package server

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/secondstep"
	"vps-control/internal/store"
)

func randomText() string { return rand.Text() }
func newSecret() string  { return secondstep.NewSecret() }

func isWrongCode(err error) bool { return errors.Is(err, secondstep.ErrWrongCode) }

// setupLife is how long somebody who is signed in may take from the QR code to the first code.
const setupLife = 15 * time.Minute

// pendingSteps are secrets that wait for their first code, by person.
type pendingSteps struct {
	mu   sync.Mutex
	open map[string]pendingStep
}

type pendingStep struct {
	secret string
	until  time.Time
}

func (p *pendingSteps) begin(person string) (secret string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.open == nil {
		p.open = map[string]pendingStep{}
	}
	p.open[person] = pendingStep{newSecret(), time.Now().Add(setupLife)}
	return p.open[person].secret
}

func (p *pendingSteps) find(person string) (secret string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	one, ok := p.open[person]
	return one.secret, ok && time.Now().Before(one.until)
}

func (p *pendingSteps) end(person string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.open, person)
}

func (s *server) secretFor(p accounts.Person, secret string) map[string]string {
	account := p.Name
	if base := s.Domains.Base(); base != "" {
		account += "@" + base
	}
	return map[string]string{"secret": secret, "uri": secondstep.Address(secret, account)}
}

func (s *server) secondStep(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := visitor(r).ID
	return map[string]any{"isOn": s.SecondSteps.IsOn(id), "left": s.SecondSteps.Left(id)}, nil
}

func (s *server) beginSecondStep(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p := visitor(r)
	if s.SecondSteps.IsOn(p.ID) {
		return nil, secondstep.ErrIsOn
	}
	if _, err := s.verifyAgain(r, in.Password); err != nil {
		return nil, err
	}
	return s.secretFor(p, s.pending.begin(p.ID)), nil
}

func (s *server) confirmSecondStep(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p := visitor(r)
	secret, ok := s.pending.find(p.ID)
	if !ok {
		return nil, badRequest("This took too long. Begin again")
	}
	recovery, err := s.SecondSteps.TurnOn(p.ID, secret, in.Code)
	if err != nil {
		return nil, err
	}
	s.pending.end(p.ID)
	s.event(r, store.Auth, "Set up an authenticator app", true)
	return map[string][]string{"recovery": recovery}, nil
}

func (s *server) removeSecondStep(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, err := s.verifyAgain(r, in.Password)
	if err != nil {
		return nil, err
	}
	codes := &s.codes
	if v, ok := visitOf(r); ok {
		codes = &s.doors[v.door].codes
	}
	if err := s.checkCode(codes, p, in.Code, ""); err != nil {
		if isWrongCode(err) {
			return nil, err // a 401 would show the sign-in page
		}
		return nil, signInFailure(err)
	}
	if err := s.dropSecondStep(p); err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Turned off the authenticator app", true)
	return nil, nil
}

// resetSecondStep is for a member who has lost the app and the recovery codes. They set up a new one at the next sign-in.
func (s *server) resetSecondStep(_ http.ResponseWriter, r *http.Request) (any, error) {
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	if err := s.dropSecondStep(p); err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Reset the authenticator app of "+p.Name, true)
	return nil, nil
}

func (s *server) dropSecondStep(p accounts.Person) error {
	if err := s.SecondSteps.Remove(p.ID); err != nil {
		return err
	}
	s.sessions.endWhere(func(one session) bool { return one.from.door != "" && one.person.ID == p.ID })
	s.requests.checkAgain()
	return nil
}

// checkCode takes a code of somebody whose password was right. where is for the event.
func (s *server) checkCode(codes *codeGate, p accounts.Person, code, where string) error {
	isRecovery := false
	justLocked, err := codes.check(p.ID, func() (err error) {
		isRecovery, err = s.SecondSteps.Check(p.ID, code)
		return err
	})
	if justLocked {
		s.Monitor.Event(store.Auth, fmt.Sprintf("Somebody with the password of %s typed %d wrong codes%s. If that was not %s, change the password", p.Name, maxWrongCodes, where, p.Name), false)
	}
	if err == nil && isRecovery {
		s.Monitor.EventBy(p.Name, store.Auth, fmt.Sprintf("Used a recovery code%s. %d are left", where, s.SecondSteps.Left(p.ID)), true)
	}
	return err
}
