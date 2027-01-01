package server

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/agentkeys"
	"vps-control/internal/apps"
	"vps-control/internal/project"
)

// A key for an agent (internal/agentkeys) stands for its person on a request that has no session. It is worth less than the
// person in three ways: it works only on the routes of agentRoutes, only for the projects of the key, and never for
// anything about the VPS itself, also when it is the owner's. Where it works is where the person could be signed in: at a
// door, or on a device of theirs.

// agentRoute opens a route to keys. The guide for agents lists what is here, so a new line needs nothing else there. But
// think first: what a key can do, somebody can do who found it in a repository. TestWhatKeysCanDo has a list of its own.
type agentRoute struct {
	pattern, what string
	isCreating    bool // only for a key that may make projects
}

var agentRoutes = []agentRoute{
	{pattern: "GET /api/key", what: "What this key may do, and the limits of its person"},
	{pattern: "GET /api/projects", what: "The instances of this key, with their state"},
	{pattern: "POST /api/projects", what: "Make an instance", isCreating: true},
	{pattern: "POST /api/detect", what: "Find out how a repository would be built"},
	{pattern: "POST /api/projects/{project}/state", what: "Start or restart an instance"},
	{pattern: "GET /api/projects/{project}/app", what: "The app of an instance, with its deployments"},
	{pattern: "PUT /api/projects/{project}/app", what: "Connect a repository, or change how it is built"},
	{pattern: "PUT /api/projects/{project}/app/variables", what: "Set variables. The others stay"},
	{pattern: "POST /api/projects/{project}/app/deploy", what: "Build and start the newest commit"},
	{pattern: "GET /api/projects/{project}/app/log", what: "The log of a deployment"},
	{pattern: "GET /api/projects/{project}/app/output", what: "What the app has written lately"},
	{pattern: "PUT /api/projects/{project}/app/databases/{database}", what: "Add a database"},
	{pattern: "GET /api/projects/{project}/stats", what: "What an instance has used, with the range 1h, 24h, 7d or 30d"},
	{pattern: "GET /api/sites", what: "The static sites of this key, with their deployments"},
	{pattern: "POST /api/sites", what: "Make a static site", isCreating: true},
	{pattern: "PUT /api/sites/{name}", what: "Change the repository or the build of a static site"},
	{pattern: "POST /api/sites/{name}/deploy", what: "Build the newest commit of a static site"},
	{pattern: "GET /api/sites/{name}/log", what: "The log of a deployment of a static site"},
	{pattern: "GET /api/functions", what: "The functions of this key, with their deployments and last runs"},
	{pattern: "POST /api/functions", what: "Make a function", isCreating: true},
	{pattern: "PUT /api/functions/{name}", what: "Change the code, the limits or the schedules of a function"},
	{pattern: "POST /api/functions/{name}/deploy", what: "Deploy a function again"},
	{pattern: "GET /api/functions/{name}/env", what: "The names of its variables"},
	{pattern: "PUT /api/functions/{name}/env", what: "Set its variables. The others stay"},
	{pattern: "POST /api/functions/{name}/try", what: "Call a function once"},
	{pattern: "GET /api/functions/{name}/log", what: "The log of a deployment of a function"},
	{pattern: "GET /api/functions/{name}/output", what: "What a function has written lately"},
	{pattern: "GET /api/functions/{name}/stats", what: "How often a function was called, with the same ranges"},
	// Not the lists of repositories and branches at GitHub: an agent knows its own, and the others are none of its business.
}

func openToAgents(pattern string) *agentRoute {
	if i := slices.IndexFunc(agentRoutes, func(r agentRoute) bool { return r.pattern == pattern }); i >= 0 {
		return &agentRoutes[i]
	}
	return nil
}

const (
	maxOfKey     = 180 // requests of one key within lockTime
	maxWrongKeys = 30  // from one place within lockTime
)

var (
	errBadKey      = failure{http.StatusUnauthorized, "This key does not work. It is wrong, has ended or was taken back"}
	errNotForKeys  = failure{http.StatusForbidden, "This key may not do this. GET /agents.md says what it can do. The rest is for the person whose key it is"}
	errNoGitHub    = failure{http.StatusForbidden, "This key may not use private repositories through GitHub. The person can connect this one in the dashboard, or make a key that may"}
	errTooManyKeys = failure{http.StatusTooManyRequests, "Too many requests. Wait a minute, and then ask less often"}
)

// secretOf finds the key in a request. Any other text there is a wrong key: such a request never gets the rights of a
// cookie that came with it.
func secretOf(r *http.Request) (secret string, ok bool) {
	kind, secret, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	return strings.TrimSpace(secret), strings.EqualFold(kind, "Bearer")
}

// agentOf returns the key that sent a request, or nil for a person.
func agentOf(r *http.Request) *agentkeys.Key { return currentSession(r).agent }

// seesVPS says whether the sender of a request may read what an error tells about the VPS and Cloudflare.
func seesVPS(r *http.Request) bool { return visitor(r).IsOwner() && agentOf(r) == nil }

// forAgent keeps what an error says about the VPS away from agents, where people get all of it.
func forAgent(r *http.Request, err error) error {
	if agentOf(r) == nil {
		return err
	}
	return appError(r, err)
}

// signedInOrKey is signedIn, and also lets keys in if the route is open to them.
func (s *server) signedInOrKey(allowed rule, open *agentRoute) check {
	people := s.signedIn(allowed)
	return func(r *http.Request) (session, error) {
		secret, ok := secretOf(r)
		if !ok {
			return people(r)
		}
		from, isTheirs, err := s.cameFrom(r)
		if err != nil {
			return session{}, errBadDevice
		}
		key, ok := s.AgentKeys.Find(secret)
		if !ok {
			return session{}, errBadKey
		}
		p, ok := s.Accounts.Find(key.Person)
		if !ok || !isTheirs(p) {
			return session{}, errBadKey
		}
		if open == nil || allowed == nil || !allowed(p, r) || open.isCreating && !key.MayCreate {
			return session{}, errNotForKeys
		}
		if name := subjectOf(r); name != "" && !s.covers(key, p, name) {
			return session{}, errNotForKeys
		}
		return session{ctx: s.sessions.base, person: p, from: from, agent: &key}, nil
	}
}

// subjectOf is the project, the site or the function that a route opened to keys is about. They share their names.
func subjectOf(r *http.Request) string { return cmp.Or(r.PathValue("project"), r.PathValue("name")) }

// covers says whether a project, a site or a function is one of a key, and one that its person may manage now. The owner may do all, so
// their keys leave out what belongs to developers.
func (s *server) covers(key agentkeys.Key, p accounts.Person, name string) bool {
	return (key.All || slices.Contains(key.Projects, name)) && (p.May(accounts.Manage, name) || p.MaySite(accounts.Manage, name) || p.OwnsFunction(s.Functions.PersonOf(name))) && !(p.IsOwner() && s.isOfMember(name))
}

func (s *server) isOfMember(name string) bool {
	creating := s.changes.get(name).person
	return creating != "" && creating != accounts.Owner || !s.Accounts.FunctionOwner(s.Functions.PersonOf(name)).IsOwner() ||
		slices.ContainsFunc(s.Accounts.People()[1:], func(p accounts.Person) bool {
			return slices.Contains(p.Own, name) || slices.Contains(p.OwnSites, name)
		})
}

// keyMayStill is the part of mayStill about the key.
func (s *server) keyMayStill(r *http.Request) error { return s.keyStillCovers(r, subjectOf(r)) }

// keyStillCovers is for a project that is not in the path. Without a name, it only asks whether the key still works.
func (s *server) keyStillCovers(r *http.Request, name string) error {
	before := agentOf(r)
	if before == nil {
		return nil
	}
	key, ok := s.AgentKeys.Get(before.ID)
	if !ok || name != "" && !s.covers(key, visitor(r), name) {
		return errNotForKeys
	}
	return nil
}

// agentGate counts requests. Nothing here locks a person or a device out: a right key passes whatever others have tried,
// and signing in has counts of its own.
type agentGate struct {
	mu           sync.Mutex
	keys, wrongs limiter
}

func (g *agentGate) count(counted *limiter, most int, who string) (isTooMany bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	counted.most = most
	now := time.Now()
	if counted.wait(who, now) > 0 {
		return true
	}
	counted.count(who, now)
	return false
}

// slowAgents runs once for a request, unlike a check.
func (s *server) slowAgents(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret, ok := secretOf(r); ok {
			isTooMany := false
			if key, ok := s.AgentKeys.Find(secret); ok {
				isTooMany = s.agents.count(&s.agents.keys, maxOfKey, key.ID)
			} else if place, ok := s.placeOf(r); ok {
				isTooMany = s.agents.count(&s.agents.wrongs, maxWrongKeys, place)
			}
			if isTooMany {
				w.Header().Set("Retry-After", "60")
				fail(w, errTooManyKeys)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// placeOf is what wrong keys are counted by.
func (s *server) placeOf(r *http.Request) (place string, ok bool) {
	if v, ok := visitOf(r); ok {
		return v.door + " " + v.place(), true
	}
	caller, err := s.caller(r)
	return caller.Device, err == nil
}

// asAgent ends a request together with its key, and notes when the key was used.
func (s *server) asAgent(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key := agentOf(r); key != nil {
			s.AgentKeys.Used(key.ID)
			ctx, cancel := context.WithDeadline(r.Context(), time.UnixMilli(key.Until))
			defer cancel()
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

// viewForAgent has only the projects of the key, and nothing about the VPS.
func (s *server) viewForAgent(key agentkeys.Key, p accounts.Person, list project.List) projectList {
	out := s.viewProjects(p, list)
	out.Capacity = project.Capacity{}
	out.Projects = slices.DeleteFunc(out.Projects, func(v projectView) bool { return !s.covers(key, p, v.Name) })
	for i := range out.Projects {
		out.Projects[i].CanPublish = false // that is for the person
	}
	return out
}

// sitesForAgent is the same for sites.
func (s *server) sitesForAgent(key agentkeys.Key, p accounts.Person) []siteView {
	list := slices.DeleteFunc(s.viewSites(p), func(v siteView) bool { return !s.covers(key, p, v.Name) })
	for i := range list {
		list[i].CanPublish = false
	}
	return list
}

// mayRead refuses to choose or look into a private repository with the GitHub account of the person, unless the key is for that. With
// an app of its own next to it, a stolen key could read all their code. before are those that were chosen already.
func mayRead(r *http.Request, before, wanted []string) error {
	if key := agentOf(r); key == nil || key.MayReadGitHub {
		return nil
	}
	for _, one := range wanted {
		if !slices.ContainsFunc(before, func(known string) bool { return strings.EqualFold(known, one) }) {
			return errNoGitHub
		}
	}
	return nil
}

// throughGitHub are the repositories of an app that come through the GitHub App.
func throughGitHub(c apps.Config) (list []string) {
	for _, one := range append([]apps.Source{{Repository: c.Repository, Via: c.Via}}, c.Extra...) {
		if one.Via != "" {
			list = append(list, one.Repository)
		}
	}
	return list
}
