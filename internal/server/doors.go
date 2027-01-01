package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/github"
	"vps-control/internal/store"
)

// The doors are the two ways to the dashboard through the internet, see internal/domains/doors.go. cloudflared brings the
// requests to a socket for each of them, and nobody else can open these sockets. So the socket tells which door it is, and
// what cloudflared says about the visitor is true. Nothing here uses the network address of a request, and nothing outside
// of this file believes a header.

// visitorHeader is set by Cloudflare. It replaces what a visitor sends under this name.
const visitorHeader = "CF-Connecting-IP"

// visit is a request that came through a door.
type visit struct {
	door    string
	address netip.Addr
	browser string // the hash of the token that came along, at the door of the owner. See browsers.go
}

type visitKey struct{}

func visitOf(r *http.Request) (visit, bool) {
	v, ok := r.Context().Value(visitKey{}).(visit)
	return v, ok
}

// place is what tries are counted by. A home has a whole network of IPv6 addresses, and can use any of them.
func (v visit) place() string {
	if v.address.Is4() {
		return v.address.String()
	}
	network, _ := v.address.Prefix(64)
	return network.String()
}

var errClosed = errors.New("this door is closed")

// enter decides whether a visitor may see anything at all, and names the origin of a session there. It runs for each
// request, and again while one is being answered.
func (s *server) enter(v visit, host string) (origin, error) {
	if name := s.Domains.DoorName(v.door); name == "" || host != name {
		return origin{}, errClosed
	}
	at := origin{door: v.door}
	if v.door == domains.DevDoor {
		return at, nil
	}
	entry, ok := s.Allowed.Find(v.address)
	if !ok || v.door != domains.OwnerDoor || !s.SecondSteps.IsOn(accounts.Owner) {
		return origin{}, errClosed
	}
	at.entry = entry
	at.browser, _ = s.Browsers.Find(v.browser)
	return at, nil
}

// mayUseDoor tells who may be signed in at a door: the owner at theirs, the members at the other one, and everybody only
// while they have a second step.
func (s *server) mayUseDoor(p accounts.Person, door string) bool {
	return p.IsOwner() == (door == domains.OwnerDoor) && !p.Disabled && s.SecondSteps.IsOn(p.ID)
}

// atDoor is the dashboard as it can be reached through a door. private has the routes that need a session.
func (s *server) atDoor(door string, private http.Handler) http.Handler {
	public := http.NewServeMux()
	public.Handle("GET /api/login", api(s.loginForm))
	public.Handle("POST /api/login", api(s.login))
	public.Handle("POST /api/login/setup", api(s.loginSetup))
	public.Handle("POST /api/login/code", api(s.loginCode))
	public.HandleFunc("GET "+github.ReturnPath, gitHubReturn)
	public.Handle("/api/", private)
	public.Handle("/ws/", private)
	s.serveAgents(public)
	public.Handle("/", http.FileServerFS(s.UI))
	forms, unknown := "", http.Handler(nil)
	if door == domains.OwnerDoor {
		forms = gitHubForms
		public.Handle("POST "+askPath, api(s.askForBrowser))
		unknown = http.NewCrossOriginProtection().Handler(s.forUnknown(private))
	}
	known := http.NewCrossOriginProtection().Handler(public)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// Cloudflare would keep files such as scripts, and give them to everybody without asking here.
		h.Set("Cloudflare-CDN-Cache-Control", "no-store")
		h.Set("Cache-Control", "no-store")
		address, ok := visitorOf(r)
		v := visit{door: door, address: address}
		if door == domains.OwnerDoor {
			v.browser = browserOf(r)
		}
		at, err := s.enter(v, r.Host)
		if !ok || err != nil {
			w.WriteHeader(http.StatusForbidden) // and not a word about what is here
			return
		}
		if door == domains.OwnerDoor {
			s.Allowed.Used(address)
		}
		protect(h, fmt.Sprintf("default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' wss://%s; frame-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'%s", r.Host, forms))
		h.Set("Strict-Transport-Security", "max-age=31536000")
		// Browsers only believe the line above when they come with HTTPS, which Cloudflare does not ask for by itself.
		if r.Header.Get("X-Forwarded-Proto") == "http" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		next := known
		if !at.isApproved() {
			next = unknown
		} else if strings.HasPrefix(r.URL.Path, "/assets/") { // their names change with their content
			h.Set("Cache-Control", "private, max-age=31536000, immutable")
		}
		if at.browser != "" {
			s.Browsers.Used(at.browser, address.String())
			if r.URL.Path == "/" {
				keepBrowser(w, r)
			}
		}
		r = r.WithContext(context.WithValue(r.Context(), visitKey{}, v))
		next.ServeHTTP(w, limitBody(w, r))
	})
}

// visitorOf reads the address that Cloudflare names. More than one, or something else, is refused.
func visitorOf(r *http.Request) (netip.Addr, bool) {
	values := r.Header.Values(visitorHeader)
	if len(values) != 1 {
		return netip.Addr{}, false
	}
	address, err := netip.ParseAddr(values[0])
	return address.Unmap(), err == nil && address.Zone() == ""
}

const (
	// Checking a password takes a while, and one is checked at a time. So a door never has more than one in the queue that it
	// shares with the devices of the owner, and turns away whom it cannot serve soon.
	maxWaiting = 8

	maxWrongCodes = 10 // of a person, whose password somebody has by then
	codesWithin   = time.Hour
	doorTellEvery = 10 * time.Minute // strangers must not fill the history

	ticketLife     = 5 * time.Minute
	maxTickets     = 5 // of a person
	maxTicketTries = 5
)

var (
	errCrowded   = errors.New("Many people are signing in right now. Try again in a moment.")
	errStartOver = errors.New("This took too long, or there were too many wrong codes. Sign in again")
	errWrongCode = failure{http.StatusUnauthorized, "Wrong code"}
)

type door struct {
	gate
	waiting, turn chan struct{}
	codes         codeGate

	toldMu sync.Mutex
	told   time.Time
}

func newDoor() *door {
	return &door{gate: newGate(), waiting: make(chan struct{}, maxWaiting), turn: make(chan struct{}, 1)}
}

func (d *door) attempt(ctx context.Context, place, person string, verify func() (accounts.Person, error)) (accounts.Person, bool, error) {
	return d.gate.attempt(place, person, func() (accounts.Person, error) {
		select {
		case d.waiting <- struct{}{}:
			defer func() { <-d.waiting }()
		default:
			return accounts.Person{}, errCrowded
		}
		select {
		case d.turn <- struct{}{}:
			defer func() { <-d.turn }()
			return verify()
		case <-ctx.Done():
			return accounts.Person{}, errCrowded
		}
	})
}

func (d *door) mayTell() bool {
	d.toldMu.Lock()
	defer d.toldMu.Unlock()
	if time.Since(d.told) < doorTellEvery {
		return false
	}
	d.told = time.Now()
	return true
}

// codeGate counts the wrong codes of each person in one place.
type codeGate struct {
	mu    sync.Mutex
	tries limiter
}

func (g *codeGate) check(person string, verify func() error) (justLocked bool, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tries.most, g.tries.within = maxWrongCodes, codesWithin
	now := time.Now()
	if wait := g.tries.wait(person, now); wait > 0 {
		return false, lockedError{"wrong codes", wait}
	}
	if err = verify(); err == nil {
		delete(g.tries.keys, person)
	} else if isWrongCode(err) {
		justLocked = g.tries.count(person, now)
	}
	return justLocked, err
}

// ticket is given to somebody whose password was right, for the second step.
type ticket struct {
	visit
	person  accounts.Person // as they were then
	until   time.Time
	isSetup bool   // when they have no second step yet
	secret  string // of the new one, once it was asked for
	wrong   int    // codes
}

type tickets struct {
	mu   sync.Mutex
	open map[string]*ticket
}

func (t *tickets) add(one ticket) (token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open == nil {
		t.open = map[string]*ticket{}
	}
	now, theirs, oldest := time.Now(), 0, ""
	for token, old := range t.open {
		switch {
		case !now.Before(old.until):
			delete(t.open, token)
		case old.person.ID == one.person.ID:
			if theirs++; oldest == "" || old.until.Before(t.open[oldest].until) {
				oldest = token
			}
		}
	}
	if theirs >= maxTickets {
		delete(t.open, oldest)
	}
	token = randomText()
	one.until = now.Add(ticketLife)
	t.open[token] = &one
	return token
}

// find gives a ticket only to where it was given out. use changes it, and says whether it is over.
func (t *tickets) find(token string, v visit, use func(*ticket) (isOver bool)) (ticket, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	one, ok := t.open[token]
	if !ok || !time.Now().Before(one.until) || one.door != v.door || one.browser != v.browser || one.place() != v.place() {
		return ticket{}, false
	}
	if use != nil && use(one) {
		delete(t.open, token)
	}
	return *one, true
}

// stillOpen finds a ticket whose person has not changed since.
func (s *server) stillOpen(token string, v visit, use func(*ticket) bool) (ticket, bool) {
	t, ok := s.tickets.find(token, v, use)
	if !ok {
		return t, false
	}
	now, isThere := s.Accounts.Find(t.person.ID)
	return t, isThere && !now.Disabled && now.Epoch == t.person.Epoch && t.isSetup == !s.SecondSteps.IsOn(t.person.ID)
}

func (s *server) loginAtDoor(r *http.Request, v visit, name, password string) (any, error) {
	d := s.doors[v.door]
	verify := func() (accounts.Person, error) { return s.Accounts.VerifyMember(name, password) }
	if v.door == domains.OwnerDoor {
		if name == "" {
			name = accounts.Owner
		}
		verify = func() (accounts.Person, error) { return s.Accounts.Verify(accounts.Owner, name, password) }
	}
	who := strings.ToLower(strings.TrimSpace(name))
	if len(who) > 31 { // no name is that long, so this keeps nothing long in memory
		who = ""
	}
	p, justLocked, err := d.attempt(r.Context(), v.place(), who, verify)
	if justLocked && d.mayTell() {
		s.Monitor.Event(store.Auth, "Locked sign-in at "+r.Host+" from "+v.address.String()+" for a short time after too many wrong passwords", false)
	}
	if errors.Is(err, accounts.ErrWrongPassword) {
		return nil, failure{http.StatusUnauthorized, "Wrong name or password"}
	}
	if err != nil {
		return nil, signInFailure(err)
	}
	isSetup := !s.SecondSteps.IsOn(p.ID)
	if isSetup && v.door == domains.OwnerDoor { // only on a device
		return nil, errStartOver
	}
	next := map[bool]string{true: "setup", false: "code"}[isSetup]
	return map[string]string{"next": next, "ticket": s.tickets.add(ticket{visit: v, person: p, isSetup: isSetup})}, nil
}

// loginSetup gives the secret for the app. The same ticket always gets the same one, also when the page was loaded again.
func (s *server) loginSetup(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Ticket string `json:"ticket"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	v, _ := visitOf(r)
	t, ok := s.stillOpen(in.Ticket, v, func(t *ticket) bool {
		if t.isSetup && t.secret == "" {
			t.secret = newSecret()
		}
		return false
	})
	if !ok || !t.isSetup {
		return nil, errStartOver
	}
	return s.secretFor(t.person, t.secret), nil
}

// loginCode is the end of a sign-in at a door.
func (s *server) loginCode(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Ticket string `json:"ticket"`
		Code   string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	v, _ := visitOf(r)
	t, ok := s.stillOpen(in.Ticket, v, nil)
	if !ok || t.isSetup && t.secret == "" {
		return nil, errStartOver
	}
	var recovery []string
	var err error
	if t.isSetup {
		recovery, err = s.SecondSteps.TurnOn(t.person.ID, t.secret, in.Code)
	} else {
		err = s.checkCode(&s.doors[v.door].codes, t.person, in.Code, " at "+r.Host)
	}
	if isWrongCode(err) {
		if t, _ := s.tickets.find(in.Ticket, v, func(t *ticket) bool { t.wrong++; return t.wrong >= maxTicketTries }); t.wrong >= maxTicketTries {
			return nil, errStartOver
		}
		return nil, errWrongCode
	}
	if err != nil {
		return nil, signInFailure(err)
	}
	if _, isMine := s.tickets.find(in.Ticket, v, func(*ticket) bool { return true }); !isMine {
		return nil, errStartOver
	}
	from, err := s.enter(v, r.Host) // it may be closed by now
	if err != nil || !from.isApproved() {
		return nil, errBadAddress
	}
	if t.isSetup {
		s.Monitor.EventBy(t.person.Name, store.Auth, "Set up an authenticator app", true)
	}
	s.Monitor.EventBy(t.person.Name, store.Auth, "Signed in to the dashboard from "+v.address.String()+" at "+r.Host, true)
	answer := map[string]any{"key": s.startSession(w, t.person, from)["key"]}
	if recovery != nil {
		answer["recovery"] = recovery
	}
	return answer, nil
}

// closeDoors ends all sessions at the doors with these names, or at every door.
func (s *server) closeDoors(doors ...string) {
	s.sessions.endWhere(func(one session) bool {
		for _, door := range doors {
			if one.from.door == door {
				return true
			}
		}
		return len(doors) == 0 && one.from.door != ""
	})
	s.requests.checkAgain()
}
