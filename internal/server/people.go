package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/store"
)

// loginForm tells the sign-in page what to ask for. The owner's own devices need no name. A member's do, and the page
// does not say whose they are.
func (s *server) loginForm(_ http.ResponseWriter, r *http.Request) (any, error) {
	if v, ok := visitOf(r); ok {
		return map[string]any{"asksName": v.door == domains.DevDoor, "door": v.door}, nil
	}
	caller, err := s.caller(r)
	if err != nil {
		return nil, errBadDevice
	}
	return map[string]any{"asksName": !caller.IsOwners(), "door": ""}, nil
}

// login only ever opens the account of the person whose device it is, so nobody can guess at the account of another.
func (s *server) login(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if v, ok := visitOf(r); ok {
		return s.loginAtDoor(r, v, in.Name, in.Password)
	}
	caller, err := s.caller(r)
	if err != nil {
		return nil, errBadDevice
	}
	if in.Name == "" && caller.IsOwners() {
		in.Name = accounts.Owner
	}
	p, justLocked, err := s.sessions.attempt(caller, func() (accounts.Person, error) {
		return s.Accounts.Verify(caller.Person, in.Name, in.Password)
	})
	if justLocked {
		s.Monitor.Event(store.Auth, "Locked sign-in from "+caller.Device+" for a short time after too many wrong passwords", false)
	}
	if err != nil {
		if errors.Is(err, accounts.ErrWrongPassword) && !caller.IsOwners() {
			return nil, failure{http.StatusUnauthorized, "Wrong name or password"}
		}
		return nil, signInFailure(err)
	}
	s.Monitor.EventBy(p.Name, store.Auth, "Signed in to the dashboard from "+caller.Device, true)
	return s.startSession(w, p, origin{device: caller.Device}), nil
}

func signInFailure(err error) error {
	var locked lockedError
	switch {
	case errors.As(err, &locked), errors.Is(err, errChecking), errors.Is(err, errCrowded):
		return failure{http.StatusTooManyRequests, err.Error()}
	case errors.Is(err, accounts.ErrWrongPassword), errors.Is(err, accounts.ErrExpired):
		return failure{http.StatusUnauthorized, err.Error()}
	}
	return err
}

// startSession sets the cookie, and returns the answer with the key.
func (s *server) startSession(w http.ResponseWriter, p accounts.Person, from origin) map[string]string {
	token, key := s.sessions.create(p, from)
	http.SetCookie(w, sessionCookie(from, token, int(sessionLife.Seconds())))
	return map[string]string{"key": key}
}

// logout ends all sessions on this device. One can be left over, when the browser has lost its cookie or its key, and would
// keep the page of Agent Pool open: see withOwnerSignedIn. At a door it is only the one of this browser, because nobody knows
// which others are on the same computer.
func (s *server) logout(w http.ResponseWriter, r *http.Request) (any, error) {
	mine := currentSession(r)
	s.sessions.endWhere(func(one session) bool { return one.from == mine.from && (mine.from.door == "" || one.key == mine.key) })
	http.SetCookie(w, sessionCookie(mine.from, "", -1))
	return nil, nil
}

// sessionCookie is not marked Secure in the tunnel: the browser sees plain HTTP, and WireGuard does the encryption. Programs at other
// ports of localhost get it too, but it is worth nothing without the key. See Security in docs/guide.md about a phone without
// WireGuard.
func sessionCookie(from origin, value string, maxAge int) *http.Cookie {
	c := &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if from.door != "" {
		c.Name, c.Secure = doorCookie, true
	}
	return c
}

// me tells the UI what to show. The server decides on each request again.
func (s *server) me(_ http.ResponseWriter, r *http.Request) (any, error) {
	p := visitor(r)
	limits, used := s.myLimits(r.Context(), p)
	return map[string]any{"name": p.Name, "isOwner": p.IsOwner(), "mustChoosePassword": p.MustChoosePassword(), "rights": rightsOf(p), "limits": limits, "used": used,
		"door": currentSession(r).from.door, "secondStep": s.SecondSteps.IsOn(p.ID)}, nil
}

func rightsOf(p accounts.Person) map[string]accounts.Right { return orNone(p.Rights) }

func orNone(rights map[string]accounts.Right) map[string]accounts.Right {
	if rights == nil {
		return map[string]accounts.Right{}
	}
	return rights
}

// changePassword ends all other sessions of the person, and gives this browser a new one.
func (s *server) changePassword(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Current  string `json:"current"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, err := s.verifyAgain(r, in.Current)
	if err != nil {
		return nil, err
	}
	if in.Password == in.Current {
		return nil, accounts.ErrSamePassword
	}
	if p, err = s.Accounts.SetPassword(p, in.Password); err != nil {
		return nil, err
	}
	if p.IsOwner() {
		s.tellHost()
	}
	key := s.startSession(w, p, currentSession(r).from)
	s.endOldSessions()
	s.event(r, store.Auth, "Changed their password", true)
	return key, nil
}

// verifyAgain asks somebody who is signed in for the password once more.
func (s *server) verifyAgain(r *http.Request, password string) (accounts.Person, error) {
	who := visitor(r)
	verify := func() (accounts.Person, error) { return s.Accounts.Verify(who.ID, who.Name, password) }
	var p accounts.Person
	var err error
	if v, ok := visitOf(r); ok {
		p, _, err = s.doors[v.door].attempt(r.Context(), v.place(), who.Name, verify)
	} else {
		caller, failed := s.caller(r)
		if failed != nil {
			return p, errBadDevice
		}
		p, _, err = s.sessions.attempt(caller, verify)
	}
	if errors.Is(err, accounts.ErrWrongPassword) {
		return p, badRequest("The current password is wrong") // a 401 would show the sign-in page
	}
	if err != nil {
		return p, signInFailure(err)
	}
	return p, nil
}

// endOldSessions has to follow every change of a person.
func (s *server) endOldSessions() {
	s.sessions.endWhere(func(one session) bool {
		now, ok := s.Accounts.Find(one.person.ID)
		return !ok || now.Epoch != one.person.Epoch
	})
	s.requests.checkAgain()
}

// personView never contains a password or its hash.
type personView struct {
	ID          string                    `json:"id"`
	Name        string                    `json:"name"`
	IsOwner     bool                      `json:"isOwner"`
	IsDisabled  bool                      `json:"isDisabled"`
	IsTemporary bool                      `json:"isTemporary"` // the password
	SecondStep  bool                      `json:"secondStep"`
	Rights      map[string]accounts.Right `json:"rights"`
	Devices     []string                  `json:"devices"`
	Limits      accounts.Limits           `json:"limits"`
	Own         []string                  `json:"own"` // projects
	SiteRights  map[string]accounts.Right `json:"siteRights"`
	OwnSites    []string                  `json:"ownSites"`
	// FunctionLimits is nil for the owner, who has none.
	FunctionLimits *accounts.FunctionLimits `json:"functionLimits"`
	OwnFunctions   []string                 `json:"ownFunctions"`
}

func (s *server) people(_ http.ResponseWriter, r *http.Request) (any, error) {
	devices, err := s.Network.Devices(r.Context(), r.RemoteAddr)
	if err != nil {
		return nil, err
	}
	list := []personView{}
	for _, p := range s.Accounts.People() {
		v := personView{ID: p.ID, Name: p.Name, IsOwner: p.IsOwner(), IsDisabled: p.Disabled, IsTemporary: p.MustChoosePassword(), SecondStep: s.SecondSteps.IsOn(p.ID), Rights: rightsOf(p), Devices: []string{}, Limits: p.Limits, Own: append([]string{}, p.Own...), SiteRights: orNone(p.SiteRights), OwnSites: append([]string{}, p.OwnSites...), OwnFunctions: []string{}}
		if !p.IsOwner() {
			v.FunctionLimits = new(p.MayFunctions())
		}
		for _, one := range s.Functions.List(p.ID) {
			v.OwnFunctions = append(v.OwnFunctions, one.Name)
		}
		for _, d := range devices {
			if d.Person == p.ID {
				v.Devices = append(v.Devices, d.Name)
			}
		}
		list = append(list, v)
	}
	return list, nil
}

func (s *server) addPerson(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name           string                   `json:"name"`
		Limits         *accounts.Limits         `json:"limits"`         // without them, the usual ones
		FunctionLimits *accounts.FunctionLimits `json:"functionLimits"` // without them, those of MayFunctions
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Limits == nil {
		in.Limits = &accounts.Usual
	}
	p, password, err := s.Accounts.Add(in.Name, *in.Limits, in.FunctionLimits)
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Added person "+p.Name, true)
	return map[string]string{"id": p.ID, "password": password}, nil
}

// member finds the person that a route is about. The owner is not one of them, so cannot be locked out here.
func (s *server) member(r *http.Request) (accounts.Person, error) {
	p, ok := s.Accounts.Find(r.PathValue("person"))
	if !ok || p.IsOwner() {
		return p, accounts.ErrNoPerson
	}
	return p, nil
}

func (s *server) setRights(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in map[string]accounts.Right
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	var given, more []string
	for name, right := range in {
		given = append(given, fmt.Sprintf("%s (%s)", name, right))
		if _, had := p.Rights[name]; !had {
			more = append(more, name)
		}
	}
	give := func() error { return s.Accounts.SetRights(p.ID, in) }
	if len(more) == 0 { // taking rights away must work even while Incus does not answer
		err = give()
	} else {
		slices.Sort(more)
		err = s.PoolAccess.Share(r.Context(), more, give)
	}
	if err != nil {
		return nil, err
	}
	s.requests.checkAgain()
	slices.Sort(given)
	s.event(r, store.Auth, "Set the permissions of "+p.Name+": "+cmp.Or(strings.Join(given, ", "), "none"), true)
	return nil, nil
}

func (s *server) setPersonState(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Disabled *bool `json:"disabled"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Disabled == nil {
		return nil, badRequest("The data sent is not valid")
	}
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	if err := s.Accounts.SetDisabled(p.ID, *in.Disabled); err != nil {
		return nil, err
	}
	if err := s.AgentKeys.EndOf(p.ID); err != nil { // or they would work again when the person is enabled
		return nil, err
	}
	s.endOldSessions()
	s.event(r, store.Auth, map[bool]string{true: "Disabled ", false: "Enabled "}[*in.Disabled]+p.Name, true)
	return nil, nil
}

func (s *server) resetPassword(_ http.ResponseWriter, r *http.Request) (any, error) {
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	password, err := s.Accounts.ResetPassword(p.ID)
	if err != nil {
		return nil, err
	}
	s.endOldSessions()
	s.event(r, store.Auth, "Reset the password of "+p.Name, true)
	return map[string]string{"password": password}, nil
}

// signOutPerson is also for the owner.
func (s *server) signOutPerson(_ http.ResponseWriter, r *http.Request) (any, error) {
	p, ok := s.Accounts.Find(r.PathValue("person"))
	if !ok {
		return nil, accounts.ErrNoPerson
	}
	if err := s.Accounts.SignOut(p.ID); err != nil {
		return nil, err
	}
	err := s.AgentKeys.EndOf(p.ID)
	s.endOldSessions()
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Signed out "+p.Name+" everywhere", true)
	return nil, nil
}

func (s *server) removePerson(_ http.ResponseWriter, r *http.Request) (any, error) {
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	devices, err := s.Network.Devices(r.Context(), r.RemoteAddr)
	if err != nil {
		return nil, err
	}
	// Their projects, sites and functions go on, and are the owner's from now on.
	// First the person: from then on their devices are refused, also if one of the deletions below fails.
	if err := s.Accounts.Remove(p.ID); err != nil {
		return nil, err
	}
	s.endOldSessions()
	s.event(r, store.Auth, "Removed person "+p.Name, true)
	if err := s.SecondSteps.Remove(p.ID); err != nil { // worth nothing any more
		log.Printf("Could not delete the second step of %s: %v", p.Name, err)
	}
	if err := s.AgentKeys.EndOf(p.ID); err != nil { // or they would work again when a backup brings the person back
		s.event(r, store.Alert, "The keys for agents of "+p.Name+": "+err.Error(), false)
	}
	s.forgetOwnCloudflare(r, p)
	if err := s.GitHub.Disconnect(context.WithoutCancel(r.Context()), p.ID); err != nil {
		s.event(r, store.Alert, "The GitHub account of "+p.Name+" could not be disconnected. Remove the GitHub App on the page GitHub to be sure: "+err.Error(), false)
	}
	for _, d := range devices {
		if d.Person != p.ID {
			continue
		}
		if err := s.Network.RemoveDevice(d.Name); err != nil {
			log.Printf("Could not delete the device %s: %v", d.Name, err)
			return nil, fmt.Errorf("%s is removed, but the device %s could not be deleted. Delete it on the Devices page", p.Name, d.Name)
		}
	}
	return nil, nil
}
