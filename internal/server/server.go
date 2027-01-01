// Package server is the HTTP API used by the web UI.
package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/netip"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/agentkeys"
	"vps-control/internal/allowed"
	"vps-control/internal/browsers"
	"vps-control/internal/cloudflare"
	"vps-control/internal/domains"
	"vps-control/internal/dyndns"
	"vps-control/internal/github"
	"vps-control/internal/host"
	"vps-control/internal/monitor"
	"vps-control/internal/owndomains"
	"vps-control/internal/pool"
	"vps-control/internal/project"
	"vps-control/internal/secondstep"
	"vps-control/internal/store"
	"vps-control/internal/system"
	"vps-control/internal/tunnel"
	"vps-control/internal/update"
)

// Network is the tunnel that every request comes through.
type Network interface {
	Host() string
	Authorize(remoteAddr string) (tunnel.Caller, error)
	Devices(ctx context.Context, remoteAddr string) ([]tunnel.Device, error)
	AddDevice(person, name string) (file string, err error)
	RemoveDevice(name string) error
	ReplaceAgent() (file string, err error)
	Addresses() []string
	Endpoint() string
	SetEndpoint(addresses string) error
}

// DynDNS keeps a domain name pointed at the VPS.
type DynDNS interface {
	State() dyndns.State
	Configure(ctx context.Context, name string, takeOver bool) error
	Accepts(ctx context.Context, client cloudflare.Client, zones []cloudflare.Zone) error
	Refresh()
	Disconnect(ctx context.Context, remove bool) (left string, err error)
}

type Machine interface {
	monitor.Machine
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
	Network     Network
	Accounts    *accounts.Manager
	HostKey     HostKey
	Machine     Machine
	Projects    Projects
	Windows     Windows
	Cloudflare  Cloudflare
	GitHub      *github.Connection
	DynDNS      DynDNS
	Pool        Pool
	PoolAccess  *PoolAccess
	Domains     Domains
	OwnDomains  *owndomains.Manager
	StaticSites StaticSites
	Functions   Functions
	Apps        Apps
	Storage     Storage
	Backups     Backups
	Updates     Updates
	Store       *store.Store
	Monitor     *monitor.Monitor
	Stats       Stats
	UI          fs.FS
	SecondSteps *secondstep.Manager
	AgentKeys   *agentkeys.Manager
	Allowed     *allowed.List  // from where the owner may come through the internet
	Browsers    *browsers.List // and with what
	// PublicAddresses are those of the network that the VPS is in, as others see them.
	PublicAddresses func(context.Context) []netip.Addr
}

type server struct {
	Parts
	sessions *sessions
	requests requests
	previews previews
	shells   shells
	uploads  shells
	screens  screens
	orders   orders
	doors    map[string]*door
	tickets  tickets
	pending  pendingSteps
	codes    codeGate // of people on a device
	here     here
	changes  changes
	naming   naming
	agents   agentGate
	askers   askers

	// The tests replace these.
	firstWithin time.Duration
	keepFor     time.Duration
	openConsole func(cols, rows uint16, command ...string) (console, error)
}

// Sites are the handlers of the tunnel's ports, and of the doors to the internet.
type Sites struct{ Dashboard, PoolUI, PoolAPI, Previews, OwnerDoor, DevDoor http.Handler }

// New builds the handlers. Sessions and open sockets end when ctx does.
func New(ctx context.Context, parts Parts) Sites {
	s := build(ctx, parts)
	go s.keepHostInformed(ctx)
	return s.sites()
}

func build(ctx context.Context, parts Parts) *server {
	s := &server{Parts: parts, sessions: newSessions(ctx), requests: requests{open: map[*func()]struct{}{}}, firstWithin: firstWithin, keepFor: keepFor}
	s.doors = map[string]*door{domains.OwnerDoor: newDoor(), domains.DevDoor: newDoor()}
	s.openConsole = func(cols, rows uint16, command ...string) (console, error) {
		return s.Machine.OpenTerminal(cols, rows, command...)
	}
	s.orders.challenge = rand.Text()
	s.Windows.Obey(s.obey)
	s.StaticSites.Share(func(site string) string { return s.Accounts.SiteOwner(site).ID }, s.roomForSite)
	s.tellHost()
	return s
}

func (s *server) sites() Sites {
	private := s.routes()

	// Everything under /api/ and /ws/ needs a session because of where it is mounted, not because of
	// what the URL looks like. A new private route cannot be left open by mistake.
	public := http.NewServeMux()
	public.Handle("GET /api/login", api(s.loginForm))
	public.Handle("POST /api/login", api(s.login))
	public.HandleFunc("GET "+cloudflare.ReturnPath, cloudflareReturn)
	public.HandleFunc("GET "+github.ReturnPath, gitHubReturn)
	public.Handle("/api/", private.mux)
	public.Handle("/ws/", private.mux)
	s.serveAgents(public)
	public.Handle("/", http.FileServerFS(s.UI))

	return Sites{
		OwnerDoor: s.atDoor(domains.OwnerDoor, private.mux),
		DevDoor:   s.atDoor(domains.DevDoor, private.mux),
		Dashboard: s.guard(http.NewCrossOriginProtection().Handler(public)),
		PoolUI:    s.poolUI(),
		PoolAPI:   s.whileAllowed(s.ownersDevice, s.Pool.API()),
		Previews:  s.whileAllowed(s.ownersDevice, http.HandlerFunc(s.preview)),
	}
}

// routes lists all that needs a session, each with who may use it. See rule.
func (s *server) routes() *router {
	private := s.newRouter()
	private.handle("POST /api/logout", ownAccount, api(s.logout))
	private.handle("GET /api/me", ownAccount, api(s.me))
	private.handle("PUT /api/me/password", ownAccount, api(s.changePassword))
	private.handle("GET /api/second-step", anyMember, api(s.secondStep))
	private.handle("POST /api/second-step/begin", anyMember, api(s.beginSecondStep))
	private.handle("POST /api/second-step/confirm", anyMember, api(s.confirmSecondStep))
	private.handle("DELETE /api/second-step", anyMember, api(s.removeSecondStep))
	private.handle("DELETE /api/people/{person}/second-step", ownerOnly, api(s.resetSecondStep))
	private.handle("GET /api/addresses", ownerOnly, api(s.addresses))
	private.handle("POST /api/addresses/seen", ownerOnly, api(s.firstRunSeen))
	private.handle("PUT /api/addresses/base", ownerOnly, api(s.setBase))
	private.handle("DELETE /api/addresses/base", ownerOnly, api(s.removeBase))
	private.handle("PUT /api/addresses/doors/{door}", ownerOnly, api(s.setDoor))
	private.handle("POST /api/addresses/allowed", ownerOnly, api(s.allowAddress))
	private.handle("DELETE /api/addresses/allowed/{id}", ownerOnly, api(s.forbidAddress))
	private.handle("GET /api/browsers", ownerOnly, api(s.browsers))
	private.handle("DELETE /api/browsers/{id}", ownerOnly, api(s.removeBrowser))
	private.handle("POST /api/browsers/place", ownerOnly, api(s.reserveBrowser))
	private.handle("POST /api/browsers/requests/{id}", ownerOnly, api(s.approveBrowser))
	private.handle("DELETE /api/browsers/requests/{id}", ownerOnly, api(s.refuseBrowser))
	private.handle("GET /api/keys", anyMember, api(s.agentKeys))
	private.handle("POST /api/keys", anyMember, api(s.makeAgentKey))
	private.handle("DELETE /api/keys/{id}", anyMember, api(s.removeAgentKey))
	private.handle("GET /api/key", anyMember, api(s.ownKey))
	private.handle("GET /api/people", ownerOnly, api(s.people))
	private.handle("POST /api/people", ownerOnly, api(s.addPerson))
	private.handle("DELETE /api/people/{person}", ownerOnly, api(s.removePerson))
	private.handle("PUT /api/people/{person}/rights", ownerOnly, api(s.setRights))
	private.handle("PUT /api/people/{person}/site-rights", ownerOnly, api(s.setSiteRights))
	private.handle("PUT /api/people/{person}/limits", ownerOnly, api(s.setLimits))
	private.handle("PUT /api/people/{person}/function-limits", ownerOnly, api(s.setFunctionLimits))
	private.handle("PUT /api/people/{person}/state", ownerOnly, api(s.setPersonState))
	private.handle("POST /api/people/{person}/password", ownerOnly, api(s.resetPassword))
	private.handle("POST /api/people/{person}/sign-out", ownerOnly, api(s.signOutPerson))
	private.handle("GET /api/snapshot", ownerOnly, api(s.snapshot))
	private.handle("GET /api/history", ownerOnly, api(s.history))
	private.handle("GET /api/health", anyMember, api(s.health))
	private.handle("GET /api/stats", ownerOnly, api(s.vpsStats))
	private.handle("GET /api/events", ownerOnly, api(s.events))
	private.handle("GET /api/events/people", ownerOnly, api(s.eventPeople))
	private.handle("GET /api/devices", ownerOnly, api(s.devices))
	private.handle("POST /api/devices", ownerOnly, api(s.addDevice))
	private.handle("DELETE /api/devices/{name}", ownerOnly, api(s.removeDevice))
	private.handle("GET /api/endpoint", ownerOnly, api(s.endpoint))
	private.handle("PUT /api/endpoint", ownerOnly, api(s.setEndpoint))
	private.handle("GET /api/dyndns", ownerOnly, api(s.dynDNS))
	private.handle("PUT /api/dyndns", ownerOnly, api(s.setDynDNS))
	private.handle("GET /api/projects", anyMember, api(s.listProjects))
	private.handle("POST /api/projects", developer, api(s.createProject))
	private.handle("PUT /api/projects/{project}", ownProject, api(s.configureProject))
	private.handle("POST /api/projects/{project}/state", onProject(accounts.Manage), api(s.setProjectState))
	private.handle("DELETE /api/projects/{project}", ownProject, api(s.deleteProject))
	private.handle("PUT /api/projects/{project}/files", onProject(accounts.Manage), api(s.uploadFile))
	private.handle("POST /api/projects/{project}/open/{port}", ownerOnly, api(s.openProject))
	private.handle("PUT /api/projects/{project}/public/{port}", publisher, api(s.publishProject))
	private.handle("DELETE /api/projects/{project}/public/{port}", publisher, api(s.unpublishProject))
	private.handle("GET /api/projects/{project}/stats", onProject(accounts.View), api(s.projectStats))
	private.handle("GET /api/projects/{project}/containers", onProject(accounts.View), api(s.projectContainers))
	private.handle("POST /api/detect", developer, api(s.detect))
	private.handle("GET /api/projects/{project}/app", manager, api(s.app))
	private.handle("PUT /api/projects/{project}/app", manager, api(s.saveApp))
	private.handle("DELETE /api/projects/{project}/app", manager, api(s.disconnectApp))
	private.handle("PUT /api/projects/{project}/app/variables", manager, api(s.setVariables))
	private.handle("POST /api/projects/{project}/app/deploy", manager, api(s.deployApp))
	private.handle("POST /api/projects/{project}/app/version", manager, api(s.goToVersion))
	private.handle("GET /api/projects/{project}/app/log", manager, api(s.appLog))
	private.handle("GET /api/projects/{project}/app/output", manager, api(s.appOutput))
	private.handle("PUT /api/projects/{project}/app/databases/{database}", manager, api(s.addDatabase))
	private.handle("DELETE /api/projects/{project}/app/databases/{database}", manager, api(s.dropDatabase))
	private.handle("GET /api/domains", anyMember, api(s.domains))
	private.handle("PUT /api/projects/{project}/domains/{domain}", ownerOnly, api(s.setDomain)) // a name of the owner's in wrong hands could host a fake page
	private.handle("DELETE /api/projects/{project}/domains/{domain}", ownerOnly, api(s.removeDomain))
	private.handle("GET /api/own-domains", anyMember, api(s.ownDomains))
	private.handle("PUT /api/projects/{project}/own-domains/{domain}", ownProject, api(s.setOwnDomain))
	private.handle("DELETE /api/projects/{project}/own-domains/{domain}", ownProject, api(s.removeOwnDomain))
	private.handle("GET /api/my/cloudflare", anyMember, api(s.myCloudflare))
	private.handle("POST /api/my/cloudflare", anyMember, api(s.connectMyCloudflare))
	private.handle("DELETE /api/my/cloudflare", anyMember, api(s.disconnectMyCloudflare))
	private.handle("GET /api/cloudflare", ownerOnly, api(s.cloudflareState))
	private.handle("POST /api/cloudflare/sign-in", ownerOnly, api(s.signInToCloudflare))
	private.handle("POST /api/cloudflare/finish", ownerOnly, api(s.finishCloudflare))
	private.handle("POST /api/cloudflare/token", ownerOnly, api(s.setCloudflareToken))
	private.handle("PUT /api/cloudflare/client", ownerOnly, api(s.setCloudflareClient))
	private.handle("POST /api/cloudflare/repair", ownerOnly, api(s.repairCloudflare))
	private.handle("POST /api/cloudflare/disconnect", ownerOnly, api(s.disconnectCloudflare))
	private.handle("GET /api/github", anyMember, api(s.gitHubState))
	private.handle("DELETE /api/github", anyMember, api(s.disconnectGitHub))
	private.handle("POST /api/github/sign-in", anyMember, api(s.signInToGitHub))
	private.handle("POST /api/github/finish", anyMember, api(s.finishGitHub))
	private.handle("GET /api/github/repositories", anyMember, api(s.gitHubRepositories))
	private.handle("GET /api/github/branches", anyMember, api(s.gitHubBranches))
	private.handle("POST /api/github/app", ownerOnly, api(s.makeGitHubApp))
	private.handle("DELETE /api/github/app", ownerOnly, api(s.removeGitHubApp))
	private.handle("PUT /api/github/app/addresses", ownerOnly, api(s.gitHubAddressesAdded))
	private.handle("GET /api/backups", ownerOnly, api(s.backups))
	private.handle("PUT /api/backups", ownerOnly, api(s.saveBackupSettings))
	private.handle("POST /api/backups/run", ownerOnly, api(s.runBackups))
	private.handle("POST /api/backups/restore", ownerOnly, api(s.restoreEverything))
	private.handle("PUT /api/backups/place", ownerOnly, api(s.connectPlace))
	private.handle("DELETE /api/backups/place", ownerOnly, api(s.disconnectPlace))
	private.handle("POST /api/backups/place/test", ownerOnly, api(s.testPlace))
	private.handle("POST /api/backups/place/confirm", ownerOnly, api(s.confirmPassword))
	private.handle("POST /api/backups/place/start", ownerOnly, api(s.startCopies))
	private.handle("POST /api/backups/place/password", ownerOnly, api(s.showPassword))
	private.handle("GET /api/backups/folders/{name}", ownerOnly, api(s.folderVersions))
	private.handle("POST /api/backups/folders/{name}/restore", ownerOnly, api(s.restoreFolder))
	private.handle("DELETE /api/backups/folders/{name}/copies", ownerOnly, api(s.deleteFolderCopies))
	private.handle("GET /api/projects/{project}/backups", ownerOnly, api(s.projectVersions))
	private.handle("POST /api/projects/{project}/snapshots", ownerOnly, api(s.takeSnapshot))
	private.handle("DELETE /api/projects/{project}/snapshots/{snapshot}", ownerOnly, api(s.deleteSnapshot))
	private.handle("POST /api/projects/{project}/restore", ownerOnly, api(s.restoreProject))
	private.handle("DELETE /api/projects/{project}/copies", ownerOnly, api(s.deleteCopies))
	private.handle("GET /api/sites", anyMember, api(s.listSites))
	private.handle("POST /api/sites", developer, api(s.createSite))
	private.handle("PUT /api/sites/{name}", siteManager, api(s.updateSite))
	private.handle("DELETE /api/sites/{name}", ownSite, api(s.deleteSite))
	private.handle("POST /api/sites/{name}/deploy", siteManager, api(s.deploySite))
	private.handle("POST /api/sites/{name}/live", siteManager, api(s.goToDeployment))
	private.handle("GET /api/sites/{name}/log", siteManager, api(s.siteLog))
	private.handle("GET /api/sites/{name}/stats", onSite(accounts.View), api(s.siteStats))
	private.handle("POST /api/sites/{name}/open", ownerOnly, api(s.openSite))
	private.handle("PUT /api/sites/{name}/public", sitePublisher, api(s.publishSite))
	private.handle("DELETE /api/sites/{name}/public", sitePublisher, api(s.unpublishSite))
	private.handle("PUT /api/sites/{name}/domains/{domain}", ownerOnly, api(s.setSiteDomain))
	private.handle("DELETE /api/sites/{name}/domains/{domain}", ownerOnly, api(s.removeSiteDomain))
	private.handle("GET /api/functions", anyMember, api(s.listFunctions))
	private.handle("POST /api/functions", functionMaker, api(s.createFunction))
	private.handle("PUT /api/functions/{name}", s.functionHolder, api(s.updateFunction))
	private.handle("DELETE /api/functions/{name}", s.functionHolder, api(s.deleteFunction))
	private.handle("POST /api/functions/{name}/deploy", s.functionHolder, api(s.deployFunction))
	private.handle("POST /api/functions/{name}/back", s.functionHolder, api(s.functionBack))
	private.handle("GET /api/functions/{name}/env", s.functionHolder, api(s.functionEnv))
	private.handle("PUT /api/functions/{name}/env", s.functionHolder, api(s.setFunctionEnv))
	private.handle("POST /api/functions/{name}/try", s.functionHolder, api(s.tryFunction))
	private.handle("GET /api/functions/{name}/log", s.functionHolder, api(s.functionLog))
	private.handle("GET /api/functions/{name}/output", s.functionHolder, api(s.functionOutput))
	private.handle("GET /api/functions/{name}/stats", s.functionHolder, api(s.functionStats))
	private.handle("POST /api/functions/{name}/publish", s.functionHolder, api(s.publishFunction))
	private.handle("DELETE /api/functions/{name}/publish", s.functionHolder, api(s.unpublishFunction))
	private.handle("PUT /api/functions/{name}/domains/{domain}", ownerOnly, api(s.setFunctionDomain))
	private.handle("DELETE /api/functions/{name}/domains/{domain}", ownerOnly, api(s.removeFunctionDomain))
	private.handle("GET /api/storage", ownerOnly, api(s.storage))
	private.handle("POST /api/storage/buckets", ownerOnly, api(s.createBucket))
	private.handle("PUT /api/storage/buckets/{name}", ownerOnly, api(s.configureBucket))
	private.handle("DELETE /api/storage/buckets/{name}", ownerOnly, api(s.deleteBucket))
	private.handle("POST /api/storage/keys", ownerOnly, api(s.createStorageKey))
	private.handle("PUT /api/storage/keys/{id}", ownerOnly, api(s.setStorageRights))
	private.handle("DELETE /api/storage/keys/{id}", ownerOnly, api(s.deleteStorageKey))
	private.handle("PUT /api/storage/domains/{domain}", ownerOnly, api(s.setStorageDomain))
	private.handle("DELETE /api/storage/domains/{domain}", ownerOnly, api(s.removeStorageDomain))
	private.handle("PUT /api/projects/{project}/storage", ownerOnly, api(s.setProjectStorage))
	private.handle("PUT /api/projects/{project}/pool", ownerOnly, api(s.setProjectPool))
	private.handle("GET /api/host", ownerOnly, api(s.hostState))
	private.handle("PUT /api/host", ownerOnly, api(s.configureHost))
	private.handle("POST /api/host/agent", ownerOnly, api(s.replaceAgent))
	private.handle("GET /api/pool", ownerOnly, api(s.poolState))
	private.handle("POST /api/pool/on", ownerOnly, api(s.turnPoolOn))
	private.handle("POST /api/pool/off", ownerOnly, api(s.turnPoolOff))
	private.handle("POST /api/pool/open", ownerOnly, api(s.openPool))
	private.handle("POST /api/pool/erase", ownerOnly, api(s.erasePool))
	private.handle("POST /api/pool/keys", ownerOnly, api(s.addPoolKey))
	private.handle("PUT /api/pool/domains/{domain}", ownerOnly, api(s.setPoolDomain))
	private.handle("DELETE /api/pool/domains/{domain}", ownerOnly, api(s.removePoolDomain))
	private.handle("GET /api/containers", ownerOnly, api(s.containers))
	private.handle("POST /api/containers", ownerOnly, api(s.containerAction))
	private.handle("GET /api/containers/logs", ownerOnly, api(s.containerLogs))
	private.handle("GET /api/services", ownerOnly, api(s.services))
	private.handle("POST /api/services", ownerOnly, api(s.serviceAction))
	private.handle("GET /api/services/logs", ownerOnly, api(s.serviceLogs))
	private.handle("GET /api/processes", ownerOnly, api(s.processes))
	private.handle("GET /api/settings", ownerOnly, api(s.settings))
	private.handle("PUT /api/settings", ownerOnly, api(s.saveSettings))
	private.handle("POST /api/settings/telegram-test", ownerOnly, api(s.testTelegram))
	private.handle("GET /api/update", ownerOnly, api(s.updateState))
	private.handle("POST /api/update", ownerOnly, api(s.startUpdate))
	private.handle("POST /api/update/check", ownerOnly, api(s.checkUpdate))
	private.handle("POST /api/update/programs", ownerOnly, api(s.updatePrograms))
	private.handle("GET /ws/live", ownerOnly, http.HandlerFunc(s.live))
	private.handle("GET /ws/terminal", ownerOnly, http.HandlerFunc(s.machineTerminal))
	private.handle("GET /ws/projects/{project}/terminal", onProject(accounts.Manage), http.HandlerFunc(s.projectTerminal))
	return private
}

// guard runs before everything else: it sets security headers and turns away unknown hosts and devices.
func (s *server) guard(next http.Handler) http.Handler {
	policy := fmt.Sprintf("default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-src http://%s http://%s:%d; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"+gitHubForms,
		tunnel.LocalPool, s.Network.Host(), tunnel.PoolPort)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protect(w.Header(), policy)
		if r.Host != s.Network.Host() && r.Host != tunnel.LocalHost { // blocks DNS rebinding
			fail(w, errBadAddress)
			return
		}
		caller, err := s.caller(r)
		if err != nil {
			log.Printf("Refused %s: %v", r.RemoteAddr, err)
			fail(w, errBadDevice)
			return
		}
		if r.Method == http.MethodGet { // for programs, which have no session
			switch r.URL.Path {
			case tunnel.AddressesPath:
				reply(w, http.StatusOK, s.Network.Addresses())
				return
			case tunnel.VersionPath:
				reply(w, http.StatusOK, map[string]string{"version": s.version()})
				return
			}
		}
		if caller.Agent {
			s.agentOnly(w, r)
			return
		}
		next.ServeHTTP(w, limitBody(w, r))
	})
}

func protect(h http.Header, policy string) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	// Otherwise Firefox lets a page that the frame of Agent Pool has opened lead the dashboard to a copy of the sign-in page.
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", policy)
}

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
		if text, ok := value.(logText); ok && r.Header.Get("Accept") == "text/plain" { // for programs without JSON
			replyText(w, "text/plain", text.Text)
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
	var notNow pool.StateError
	var cloud cloudflare.InputError
	var other cloudflare.OtherVPSError
	switch {
	case errors.Is(err, host.ErrNoUpdater), errors.As(err, new(domains.TakenError)):
		status = http.StatusConflict
	case errors.As(err, &other):
		status = http.StatusConflict
		body["otherVPS"] = true
	case errors.Is(err, host.ErrNeedsRestart):
		status = http.StatusConflict
		body["needsRestart"] = true
	case errors.Is(err, errStartOver):
		status = http.StatusUnauthorized
		body["restart"] = true
	case errors.As(err, &notNow):
		status = http.StatusConflict
	case errors.As(err, &f):
		status = f.status
	case errors.As(err, &input), errors.As(err, &cloud), errors.As(err, &refused), errors.As(err, new(allowed.InputError)), errors.As(err, new(browsers.InputError)),
		errors.Is(err, secondstep.ErrWrongCode), errors.Is(err, secondstep.ErrIsOn), errors.Is(err, secondstep.ErrIsOff),
		errors.Is(err, system.ErrBadName), errors.Is(err, store.ErrBadRange),
		errors.Is(err, tunnel.ErrBadName), errors.Is(err, tunnel.ErrNameTaken), errors.Is(err, tunnel.ErrNoDevice), errors.Is(err, tunnel.ErrBadEndpoint),
		errors.Is(err, accounts.ErrNoPerson), errors.Is(err, accounts.ErrNameTaken), errors.Is(err, accounts.ErrBadName), errors.Is(err, accounts.ErrBadRight),
		errors.Is(err, accounts.ErrBadPassword), errors.Is(err, accounts.ErrSamePassword), errors.Is(err, accounts.ErrTooMany), errors.Is(err, accounts.ErrBadLimits), errors.Is(err, accounts.ErrOwnProject), errors.Is(err, accounts.ErrOwnSite),
		errors.Is(err, update.ErrRunning), errors.Is(err, update.ErrNoOffer):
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
