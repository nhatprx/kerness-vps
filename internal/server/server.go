// Package server is the HTTP API used by the web UI.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"

	"vps-control/internal/cloudflare"
	"vps-control/internal/dyndns"
	"vps-control/internal/host"
	"vps-control/internal/monitor"
	"vps-control/internal/pool"
	"vps-control/internal/project"
	"vps-control/internal/store"
	"vps-control/internal/system"
	"vps-control/internal/tunnel"
)

// Network is the tunnel that every request comes through.
type Network interface {
	Host() string
	Authorize(remoteAddr string) (agent bool, err error)
	Devices(ctx context.Context, remoteAddr string) ([]tunnel.Device, error)
	AddDevice(name string) (file string, err error)
	RemoveDevice(name string) error
	ReplaceAgent() (file string, err error)
	Addresses() []string
	Endpoint() string
	SetEndpoint(addresses string) error
}

// DynDNS keeps a domain name pointed at the VPS.
type DynDNS interface {
	State() dyndns.State
	Configure(ctx context.Context, name, token string) error
}

type Machine interface {
	monitor.Machine
	Power(ctx context.Context, action system.PowerAction) error
	ContainerAction(ctx context.Context, name string, verb system.Verb) error
	ContainerLogs(ctx context.Context, name string) (string, error)
	Services(ctx context.Context) ([]system.Service, error)
	ServiceAction(ctx context.Context, name string, verb system.Verb) error
	ServiceLogs(ctx context.Context, name string) (string, error)
	Processes(ctx context.Context) ([]system.Process, error)
	OpenTerminal(cols, rows uint16, command ...string) (*system.Terminal, error)
}

// Parts is what the dashboard is made of.
type Parts struct {
	Network      Network
	Machine      Machine
	Projects     Projects
	Windows      Windows
	DynDNS       DynDNS
	Pool         Pool
	Domains      Domains
	Storage      Storage
	Store        *store.Store
	Monitor      *monitor.Monitor
	PasswordHash string
	UI           fs.FS
}

type server struct {
	Parts
	sessions *sessions
}

// Sites are the handlers of the tunnel's ports.
type Sites struct{ Dashboard, PoolUI, PoolAPI http.Handler }

// New builds the handlers. Sessions and open sockets end when ctx does.
func New(ctx context.Context, parts Parts) Sites {
	s := &server{parts, &sessions{base: ctx, passwordHash: parts.PasswordHash, live: map[string]session{}}}

	private := http.NewServeMux()
	private.Handle("POST /api/logout", api(s.logout))
	private.Handle("GET /api/snapshot", api(s.snapshot))
	private.Handle("GET /api/history", api(s.history))
	private.Handle("GET /api/events", api(s.events))
	private.Handle("GET /api/devices", api(s.devices))
	private.Handle("POST /api/devices", api(s.addDevice))
	private.Handle("DELETE /api/devices/{name}", api(s.removeDevice))
	private.Handle("GET /api/endpoint", api(s.endpoint))
	private.Handle("PUT /api/endpoint", api(s.setEndpoint))
	private.Handle("GET /api/dyndns", api(s.dynDNS))
	private.Handle("PUT /api/dyndns", api(s.setDynDNS))
	private.Handle("POST /api/vm/power", api(s.power))
	private.Handle("GET /api/projects", api(s.listProjects))
	private.Handle("POST /api/projects", api(s.createProject))
	private.Handle("PUT /api/projects/{name}", api(s.configureProject))
	private.Handle("POST /api/projects/{name}/state", api(s.setProjectState))
	private.Handle("DELETE /api/projects/{name}", api(s.deleteProject))
	private.Handle("GET /api/domains", api(s.domains))
	private.Handle("PUT /api/domains/{name}", api(s.setDomain))
	private.Handle("DELETE /api/domains/{name}", api(s.removeDomain))
	private.Handle("DELETE /api/domains", api(s.disconnectDomains))
	private.Handle("GET /api/storage", api(s.storage))
	private.Handle("POST /api/storage/buckets", api(s.createBucket))
	private.Handle("PUT /api/storage/buckets/{name}", api(s.configureBucket))
	private.Handle("DELETE /api/storage/buckets/{name}", api(s.deleteBucket))
	private.Handle("POST /api/storage/keys", api(s.createStorageKey))
	private.Handle("PUT /api/storage/keys/{id}", api(s.setStorageRights))
	private.Handle("DELETE /api/storage/keys/{id}", api(s.deleteStorageKey))
	private.Handle("PUT /api/storage/projects/{name}", api(s.setProjectStorage))
	private.Handle("PUT /api/storage/domains/{name}", api(s.setStorageDomain))
	private.Handle("GET /api/host", api(s.hostState))
	private.Handle("PUT /api/host", api(s.configureHost))
	private.Handle("POST /api/host/agent", api(s.replaceAgent))
	private.Handle("GET /api/pool", api(s.poolState))
	private.Handle("POST /api/pool/keys", api(s.addPoolKey))
	private.Handle("POST /api/pool/codex", api(s.finishCodex))
	private.Handle("GET /api/containers", api(s.containers))
	private.Handle("POST /api/containers", api(s.containerAction))
	private.Handle("GET /api/containers/logs", api(s.containerLogs))
	private.Handle("GET /api/services", api(s.services))
	private.Handle("POST /api/services", api(s.serviceAction))
	private.Handle("GET /api/services/logs", api(s.serviceLogs))
	private.Handle("GET /api/processes", api(s.processes))
	private.Handle("GET /api/settings", api(s.settings))
	private.Handle("PUT /api/settings", api(s.saveSettings))
	private.Handle("POST /api/settings/telegram-test", api(s.testTelegram))
	private.HandleFunc("GET /ws/live", s.live)
	private.HandleFunc("GET /ws/terminal", s.terminal)

	// Everything under /api/ and /ws/ needs a session because of where it is mounted, not because of
	// what the URL looks like. A new private route cannot be left open by mistake.
	public := http.NewServeMux()
	public.Handle("POST /api/login", api(s.login))
	public.Handle("/api/", s.requireSession(private))
	public.Handle("/ws/", s.requireSession(private))
	public.Handle("/", http.FileServerFS(s.UI))

	return Sites{
		Dashboard: s.guard(http.NewCrossOriginProtection().Handler(public)),
		PoolUI:    s.poolUI(),
		PoolAPI:   s.devicesOnly(s.Pool.API()),
	}
}

// guard runs before everything else: it sets security headers and turns away unknown hosts and devices.
func (s *server) guard(next http.Handler) http.Handler {
	policy := fmt.Sprintf("default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-src http://%s http://%s:%d; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
		tunnel.LocalPool, s.Network.Host(), tunnel.PoolPort)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", policy)
		if r.Host != s.Network.Host() && r.Host != tunnel.LocalHost { // blocks DNS rebinding
			fail(w, failure{http.StatusForbidden, "This address is not allowed"})
			return
		}
		agent, err := s.Network.Authorize(r.RemoteAddr)
		if err != nil {
			log.Printf("Refused %s: %v", r.RemoteAddr, err)
			fail(w, failure{http.StatusForbidden, "This device is not allowed"})
			return
		}
		if r.URL.Path == tunnel.AddressesPath && r.Method == http.MethodGet { // for programs, which have no session
			reply(w, http.StatusOK, s.Network.Addresses())
			return
		}
		if agent {
			s.agentOnly(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		next.ServeHTTP(w, r)
	})
}

type sessionKey struct{}

func (s *server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		found, ok := s.sessions.find(r)
		if !ok {
			fail(w, failure{http.StatusUnauthorized, "You are not signed in"})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, found)))
	})
}

func currentSession(r *http.Request) session { return r.Context().Value(sessionKey{}).(session) }

// failure is an error with a specific HTTP status.
type failure struct {
	status  int
	message string
}

func (f failure) Error() string { return f.message }

func badRequest(message string) error { return failure{http.StatusBadRequest, message} }

// api adapts a function returning a value or an error to JSON over HTTP.
func api(handle func(http.ResponseWriter, *http.Request) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value, err := handle(w, r)
		if err != nil {
			fail(w, err)
			return
		}
		if value == nil {
			value = map[string]bool{"ok": true}
		}
		reply(w, http.StatusOK, value)
	})
}

func fail(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway // the machine, not the request, is at fault
	body := map[string]any{"error": err.Error()}
	var f failure
	var input project.InputError
	var refused pool.RefusedError
	switch {
	case errors.Is(err, host.ErrNeedsRestart):
		status = http.StatusConflict
		body["needsRestart"] = true
	case errors.As(err, &f):
		status = f.status
	case errors.As(err, &input), errors.As(err, &refused), errors.Is(err, pool.ErrBadAddress), errors.Is(err, pool.ErrNoSignIn), errors.Is(err, pool.ErrOldAddress),
		errors.Is(err, system.ErrBadName), errors.Is(err, store.ErrBadRange),
		errors.Is(err, tunnel.ErrBadName), errors.Is(err, tunnel.ErrNameTaken), errors.Is(err, tunnel.ErrNoDevice), errors.Is(err, tunnel.ErrBadEndpoint),
		errors.Is(err, cloudflare.ErrBadName), errors.Is(err, cloudflare.ErrBadToken):
		status = http.StatusBadRequest
	}
	reply(w, status, body)
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value) // the client is gone if this fails
}

func decode(r *http.Request, into any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return badRequest("The data sent is not valid")
	}
	return nil
}
