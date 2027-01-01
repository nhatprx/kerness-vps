package server

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"vps-control/internal/accounts"
	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// rule decides who may use a route. A route without one refuses everybody. The rules are:
//
//	ownerOnly          whatever is about the VPS itself, or about other people
//	onProject(right)   one project, which the pattern of the route calls {project}
//	ownProject         a project of the person's own; developer and publisher are next to what they are for
//	onSite, ownSite    the same for a static site, which the pattern calls {name}; see siteowners.go
//	functionHolder     a function of the person's own. functionMaker is next to it
//	anyMember          answers to all, so the handler must leave out what visitor(r) may not see
//	ownAccount         a person's own account, also before they have chosen a password
//
// A key for an agent is refused by every route that is not in agentRoutes, whatever its rule says.
type rule func(p accounts.Person, r *http.Request) bool

func ownerOnly(p accounts.Person, _ *http.Request) bool { return p.IsOwner() }
func anyMember(p accounts.Person, _ *http.Request) bool { return !p.MustChoosePassword() }
func ownAccount(accounts.Person, *http.Request) bool    { return true }

func onProject(right accounts.Right) rule {
	return func(p accounts.Person, r *http.Request) bool { return p.May(right, r.PathValue("project")) }
}

// router is where every route behind the sign-in is made, together with its rule.
type router struct {
	server *server
	mux    *http.ServeMux
	routes map[string]rule // for the tests
}

func (s *server) newRouter() *router {
	rt := &router{s, http.NewServeMux(), map[string]rule{}}
	// Strangers must not learn which routes exist.
	rt.mux.Handle("/", s.slowAgents(s.whileAllowed(s.signedInOrKey(ownAccount, nil), http.NotFoundHandler())))
	return rt
}

func (rt *router) handle(pattern string, allowed rule, handler http.Handler) {
	rt.routes[pattern] = allowed
	s := rt.server
	rt.mux.Handle(pattern, s.slowAgents(s.whileAllowed(s.signedInOrKey(allowed, openToAgents(pattern)), s.asAgent(s.unlessUpdating(handler)))))
}

var (
	errNotSignedIn = failure{http.StatusUnauthorized, "You are not signed in"}
	errNotAllowed  = failure{http.StatusForbidden, "You do not have permission for this. Ask the owner of the VPS"}
	errBadDevice   = failure{http.StatusForbidden, "This device is not allowed"}
	errBadAddress  = failure{http.StatusForbidden, "This address is not allowed"}
)

// caller names the device of a request, and refuses unknown ones and those of people who are disabled or gone.
func (s *server) caller(r *http.Request) (tunnel.Caller, error) {
	if _, ok := visitOf(r); ok {
		return tunnel.Caller{}, errors.New("this came through a door, and from no device")
	}
	caller, err := s.Network.Authorize(r.RemoteAddr)
	if err != nil || caller.Agent {
		return caller, err
	}
	if p, ok := s.Accounts.Find(caller.Person); !ok || p.Disabled {
		return tunnel.Caller{}, errors.New("the person of the device " + caller.Device + " is disabled or gone")
	}
	return caller, nil
}

// check finds out who sends a request, or why it is refused. It must not change the request: it runs again while the
// request is being answered.
type check func(r *http.Request) (session, error)

// signedIn asks for the cookie and the key of a session that began in this place, and then for the rule.
func (s *server) signedIn(allowed rule) check {
	return func(r *http.Request) (session, error) {
		from, isTheirs, err := s.cameFrom(r)
		if err != nil {
			return session{}, errBadDevice
		}
		found, ok := s.sessions.find(r)
		if !ok || !from.isApproved() || found.from != from || !isTheirs(found.person) {
			return session{}, errNotSignedIn
		}
		// As the person is now, not as they were when they signed in.
		now, ok := s.Accounts.Find(found.person.ID)
		if !ok || now.Epoch != found.person.Epoch {
			return session{}, errNotSignedIn
		}
		found.person = now
		if allowed == nil || !allowed(now, r) {
			return session{}, errNotAllowed
		}
		return found, nil
	}
}

// cameFrom names the place of a request. isTheirs tells who may be signed in there.
func (s *server) cameFrom(r *http.Request) (from origin, isTheirs func(accounts.Person) bool, err error) {
	if v, ok := visitOf(r); ok {
		from, err = s.enter(v, r.Host)
		return from, func(p accounts.Person) bool { return s.mayUseDoor(p, v.door) }, err
	}
	caller, err := s.caller(r)
	return origin{device: caller.Device}, func(p accounts.Person) bool { return p.ID == caller.Person }, err
}

// ownersDevice is for programs, which have no session.
func (s *server) ownersDevice(r *http.Request) (session, error) {
	caller, err := s.caller(r)
	if err != nil || !caller.IsOwners() {
		return session{}, errBadDevice
	}
	return session{ctx: s.sessions.base}, nil
}

type sessionKey struct{}

func currentSession(r *http.Request) session { return r.Context().Value(sessionKey{}).(session) }

// visitor is the person who sent a request that has passed its rule.
func visitor(r *http.Request) accounts.Person { return currentSession(r).person }

// requests are those being answered right now, so that losing a right also ends what goes on for long, such as a
// terminal or live output.
type requests struct {
	mu   sync.Mutex
	open map[*func()]struct{}
}

func (q *requests) add(again func()) (done func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.open[&again] = struct{}{}
	return func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		delete(q.open, &again)
	}
}

// checkAgain has to follow every change of people, rights, sessions or devices.
func (q *requests) checkAgain() {
	q.mu.Lock()
	var list []func()
	for again := range q.open {
		list = append(list, *again)
	}
	q.mu.Unlock()
	for _, again := range list {
		again()
	}
}

// whileAllowed passes a request on if it is allowed, and cancels its context as soon as it no longer is.
func (s *server) whileAllowed(allowed check, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		// Added before the first check: a right taken away in between is then noticed here or there.
		defer s.requests.add(func() {
			if _, err := allowed(r); err != nil {
				cancel()
			}
		})()
		found, err := allowed(r)
		if err != nil {
			fail(w, err)
			return
		}
		defer context.AfterFunc(found.ctx, cancel)()
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, sessionKey{}, found)))
	})
}

// event records what the sender of a request did.
func (s *server) event(r *http.Request, kind store.EventKind, message string, ok bool) {
	if key := agentOf(r); key != nil {
		message = "Key " + key.Name + ": " + message
	}
	s.Monitor.EventBy(visitor(r).Name, kind, message, ok)
}
