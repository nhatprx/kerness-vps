package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"regexp"

	"vps-control/internal/domains"
	"vps-control/internal/pool"
	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// Pool is Agent Pool, a service of its own on the VPS that is off until the owner turns it on. All of it is for the
// owner only: it is for the accounts of one person.
type Pool interface {
	State(ctx context.Context, domain string) pool.State
	IsOn() bool
	TurnOn(ctx context.Context) error
	TurnOff(ctx context.Context) error
	Erase(ctx context.Context) error
	AddKey(ctx context.Context, name string, weeklyUSD *float64) (key string, err error)
	RemoveKey(ctx context.Context, name string) error
	Keys(ctx context.Context) (names []string, err error)
	SetAddress(ctx context.Context, hostname string) error
	UI() http.Handler
	API() http.Handler
}

// poolDomain is the name under which Agent Pool is shared, or "".
func (s *server) poolDomain() string {
	for _, d := range s.Domains.State().Domains {
		if d.Pool {
			return d.Name
		}
	}
	return ""
}

func (s *server) poolState(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Pool.State(r.Context(), s.poolDomain()), nil
}

func (s *server) turnPoolOn(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Turn on Agent Pool", s.Pool.TurnOn)
}

// turnPoolOff keeps the name: visitors get an error from Cloudflare until it is on again.
func (s *server) turnPoolOff(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Turn off Agent Pool", s.Pool.TurnOff)
}

func (s *server) erasePool(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Confirm != "delete" {
		return nil, badRequest("Type delete to agree")
	}
	if s.Pool.IsOn() { // before anything is taken away
		return nil, pool.ErrOn
	}
	return nil, s.logged(r, "Delete everything of Agent Pool", func(ctx context.Context) error {
		// The accounts go also when Cloudflare cannot be reached. The VPS keeps trying to remove the name, and only that.
		err := s.Domains.RemoveAll(ctx, domains.Domain{Pool: true})
		erased := s.Pool.Erase(ctx)
		if erased == nil {
			s.PoolAccess.Erased(ctx)
		}
		return errors.Join(err, erased)
	})
}

var errReserved = badRequest("Names that start with \"project\" and a space are for the instances. Choose another name")

func (s *server) addPoolKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name      string   `json:"name"`
		WeeklyUSD *float64 `json:"weeklyUsd"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if isReserved(in.Name) {
		return nil, errReserved
	}
	// Not with the request: when the browser leaves, Agent Pool makes the key all the same, and the events must say so.
	key, err := s.Pool.AddKey(context.WithoutCancel(r.Context()), in.Name, in.WeeklyUSD)
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Created an Agent Pool key for "+in.Name, true)
	return map[string]string{"key": key}, nil
}

func (s *server) setPoolDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in takeOver
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if s.Pool.State(r.Context(), s.poolDomain()).Condition != pool.Running {
		return nil, pool.ErrOff
	}
	d := domains.Domain{Name: r.PathValue("domain"), Pool: true}
	return nil, s.logged(r, "Connect "+d.Name+" to Agent Pool", func(ctx context.Context) error {
		if err := s.Domains.Set(ctx, d, in.TakeOver); err != nil {
			return err
		}
		s.namePool(ctx)
		return nil
	})
}

// removePoolDomain keeps the keys of the devices, because those with vps-connect use them too.
func (s *server) removePoolDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("domain")
	return nil, s.logged(r, "Remove domain "+name+" of Agent Pool", func(ctx context.Context) error {
		err := s.Domains.Remove(ctx, domains.Domain{Name: name, Pool: true})
		s.namePool(ctx)
		return err
	})
}

// namePool tells Agent Pool what it is called now. Only a text on its page depends on it, so a failure is no failure of
// the change: poolState tries again.
func (s *server) namePool(ctx context.Context) {
	if err := s.Pool.SetAddress(ctx, s.poolDomain()); err != nil && s.Pool.IsOn() {
		log.Printf("Agent Pool does not know its name yet: %v", err)
	}
}

// openPool gives the address of the page of Agent Pool for the way that this browser came. It works once.
func (s *server) openPool(_ http.ResponseWriter, r *http.Request) (any, error) {
	if _, ok := visitOf(r); ok {
		return nil, badRequest("Agent Pool opens only on a device that is connected with WireGuard")
	}
	host := cmp.Or(map[string]string{tunnel.LocalHost: tunnel.LocalPool}[r.Host], s.poolHost())
	return map[string]string{"url": "http://" + host + "/?pass=" + s.previews.add(pass{session: currentSession(r), isLink: true})}, nil
}

func (s *server) poolHost() string { return fmt.Sprintf("%s:%d", s.Network.Host(), tunnel.PoolPort) }

// poolFile and poolAPI are what the page of Agent Pool asks for after it has opened. Every other address could be the page
// itself in disguise, such as /index.html or //x/.
var (
	poolFile = regexp.MustCompile(`^/((css|js|fonts)/[\w./-]+|logo\.svg|favicon\.(svg|ico))$`)
	poolAPI  = regexp.MustCompile(`^/api/[\w./-]+$`)
)

// poolUI is the page of Agent Pool, on a port of its own: as another origin it cannot reach into the dashboard that
// shows it. The cookie of the dashboard proves nothing here, because every program at a port of localhost gets it. So the
// page opens only with a pass from openPool, on the same device. Its files are no secret, and its API wants a token that is
// only in the page.
func (s *server) poolUI() http.Handler {
	files := s.Pool.UI()
	calls := http.NewCrossOriginProtection().Handler(s.whileAllowed(s.withOwnerSignedIn, noReservedNames(s.Pool.UI())))
	host := s.poolHost()
	return s.whileAllowed(s.ownersDevice, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host && r.Host != tunnel.LocalPool { // blocks DNS rebinding
			fail(w, errBadAddress)
			return
		}
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("frame-ancestors http://%s http://%s", tunnel.LocalHost, s.Network.Host()))
		asked := r.URL.EscapedPath()
		isPlain := asked == path.Clean(asked)
		switch {
		case isPlain && poolAPI.MatchString(asked):
			calls.ServeHTTP(w, r)
			return
		case isPlain && poolFile.MatchString(asked) && r.Method == http.MethodGet:
			files.ServeHTTP(w, r)
			return
		}
		link, ok := s.previews.find(r.URL.Query().Get("pass"), "", true)
		if !ok || asked != "/" || r.Method != http.MethodGet {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Open Agent Pool from the dashboard", http.StatusUnauthorized)
			return
		}
		r = r.Clone(r.Context())
		r.URL.RawQuery = "" // Agent Pool does not get to see the pass
		s.whileAllowed(s.withLink(link), s.Pool.UI()).ServeHTTP(w, r)
	}))
}

// noReservedNames is for the page of Agent Pool, which can make keys too. One with the name of a project would end without a
// word as soon as somebody uses the switch of that project.
func noReservedNames(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/remote/device-add" {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
			if err != nil {
				fail(w, badRequest("The data sent is not valid"))
				return
			}
			var in map[string]any
			_ = json.Unmarshal(raw, &in) // Agent Pool itself says what is wrong with it
			if name, _ := in["name"].(string); isReserved(name) {
				fail(w, errReserved)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		next.ServeHTTP(w, r)
	})
}

// withOwnerSignedIn is for a page that is open already. It goes on only while the owner is signed in on this device, so
// signing out there also ends it.
func (s *server) withOwnerSignedIn(r *http.Request) (session, error) {
	caller, err := s.caller(r)
	if err != nil {
		return session{}, errBadDevice
	}
	found, ok := s.sessions.newestOn(caller.Device)
	if !ok || !s.stillAllowed(found, caller, r, ownerOnly) {
		return session{}, errNotSignedIn
	}
	return found, nil
}

func (s *server) withLink(link pass) check {
	return func(r *http.Request) (session, error) {
		caller, err := s.caller(r)
		if err != nil || !s.stillAllowed(link.session, caller, r, ownerOnly) {
			return session{}, errNotSignedIn
		}
		return link.session, nil
	}
}
