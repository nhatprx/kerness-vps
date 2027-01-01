package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"vps-control/internal/accounts"
	"vps-control/internal/agentkeys"
	"vps-control/internal/allowed"
	"vps-control/internal/backups"
	"vps-control/internal/browsers"
	"vps-control/internal/cloudflare"
	"vps-control/internal/config"
	"vps-control/internal/domains"
	"vps-control/internal/dyndns"
	"vps-control/internal/functions"
	"vps-control/internal/host"
	"vps-control/internal/monitor"
	"vps-control/internal/owndomains"
	"vps-control/internal/project"
	"vps-control/internal/secondstep"
	"vps-control/internal/store"
	"vps-control/internal/system"
	"vps-control/internal/tunnel"
	"vps-control/internal/unixtest"
	"vps-control/internal/update"
)

const (
	password = "a long test password"
	vpsName  = "my-vps"
)

var passwordHash = sync.OnceValue(func() string { return config.HashPassword(password) })

// fakeNetwork takes every connection for the owner's Mac, unless it is known by its address.
type fakeNetwork struct {
	host   string
	refuse error
	agent  bool

	mu      sync.Mutex
	callers map[string]tunnel.Caller // by remote address
	devices []tunnel.Device
	keep    error // why no device can be removed
}

func (n *fakeNetwork) Host() string { return n.host }
func (n *fakeNetwork) Authorize(remote string) (tunnel.Caller, error) {
	if n.agent || n.refuse != nil {
		return tunnel.Caller{Device: tunnel.AgentName, Agent: n.agent}, n.refuse
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	caller, ok := n.callers[remote]
	if !ok {
		caller = tunnel.Caller{Device: "mac", Person: accounts.Owner}
	}
	if !slices.ContainsFunc(n.devices, func(d tunnel.Device) bool { return d.Name == caller.Device }) {
		return tunnel.Caller{}, tunnel.ErrNoDevice
	}
	return caller, nil
}
func (n *fakeNetwork) ReplaceAgent() (string, error) { return "file of the agent", nil }
func (n *fakeNetwork) Devices(context.Context, string) ([]tunnel.Device, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.devices), nil
}
func (n *fakeNetwork) AddDevice(person, name string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if slices.ContainsFunc(n.devices, func(d tunnel.Device) bool { return d.Name == name }) {
		return "", tunnel.ErrNameTaken
	}
	n.devices = append(n.devices, tunnel.Device{Name: name, Person: person})
	return "file of " + name, nil
}
func (n *fakeNetwork) RemoveDevice(name string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.keep != nil {
		return n.keep
	}
	n.devices = slices.DeleteFunc(n.devices, func(d tunnel.Device) bool { return d.Name == name })
	return nil
}
func (n *fakeNetwork) Addresses() []string      { return []string{"192.0.2.7:51820"} }
func (n *fakeNetwork) Endpoint() string         { return "vps.example.com:51820" }
func (n *fakeNetwork) SetEndpoint(string) error { return nil }

type fakeNames struct{}

func (fakeNames) State() dyndns.State { return dyndns.State{Name: "vps.example.com"} }
func (fakeNames) Configure(_ context.Context, name string, takeOver bool) error {
	switch {
	case name == "bad":
		return cloudflare.ErrBadName
	case name == "other.example.com" && !takeOver:
		return cloudflare.OtherVPSError(name)
	}
	return nil
}
func (fakeNames) Accepts(context.Context, cloudflare.Client, []cloudflare.Zone) error { return nil }
func (fakeNames) Refresh()                                                            {}
func (fakeNames) Disconnect(context.Context, bool) (string, error)                    { return "", nil }

type fakeDomains struct{ *fakeMachine }

// printed is what the tests compare, so that a new field of Domain does not change all of them.
func printed(d domains.Domain) any {
	if d.Function != "" {
		return "function " + d.Function + " " + d.Name
	}
	return struct {
		Name, Project string
		Port          int
		Storage       bool
		Site          string
		Pool          bool
	}{d.Name, d.Project, d.Port, d.Storage, d.Site, d.Pool}
}
func (f fakeDomains) Publish(_ context.Context, _ string, d domains.Domain) (string, error) {
	return "", f.record("publish", printed(d))
}
func (f fakeDomains) Unpublish(_ context.Context, d domains.Domain) error {
	return f.record("unpublish", printed(d))
}
func (f fakeDomains) MoveAutomatic(context.Context, string) error { return f.record("move") }

func (f fakeDomains) State() domains.State {
	s := domains.State{Error: new("secret-bank.example.com fails"), Domains: []domains.Domain{{Name: "shop.example.com", Project: "shop", Port: 80}, {Name: "secret-bank.example.com", Project: "bank", Port: 80}}}
	if f.sharedAs != "" {
		s.Domains = append(s.Domains, domains.Domain{Name: f.sharedAs, Pool: true})
	}
	return s
}
func (f fakeDomains) Set(_ context.Context, d domains.Domain, takeOver bool) error {
	if d.Name == "other.example.com" && !takeOver {
		return cloudflare.OtherVPSError(d.Name)
	}
	if d.Pool {
		f.sharedAs = d.Name
	}
	return f.record("domain", printed(d))
}
func (f fakeDomains) Remove(_ context.Context, d domains.Domain) error {
	if f.domainFails != nil {
		return f.domainFails
	}
	if d.Pool {
		f.sharedAs = ""
	}
	return f.record("remove domain", printed(d))
}
func (f fakeDomains) RemoveAll(_ context.Context, of domains.Domain) error {
	if f.domainFails != nil {
		return f.domainFails
	}
	if of.Pool {
		f.sharedAs = ""
	}
	return f.record("remove domains of", printed(of))
}
func (fakeDomains) Accepts(context.Context, cloudflare.Client, []cloudflare.Zone) error { return nil }
func (f fakeDomains) Repair(context.Context) error                                      { return f.record("repair") }
func (f fakeDomains) Disconnect(context.Context) ([]string, error) {
	return nil, f.record("disconnect")
}

// Without a main domain. The tests of the doors have the real ones.
func (fakeDomains) Base() string                                       { return "" }
func (fakeDomains) DoorName(string) string                             { return "" }
func (fakeDomains) Taken() []string                                    { return nil }
func (fakeDomains) LookUpName(context.Context, string) (string, error) { return "", nil }
func (fakeDomains) AddressOf(domains.Domain) (string, bool)            { return "", false }
func (fakeDomains) Doors() []domains.Door                              { return nil }
func (f fakeDomains) SetBase(context.Context, string, map[string]string, bool) error {
	return f.record("base")
}
func (f fakeDomains) SetDoor(context.Context, string, bool, bool) error { return f.record("door") }
func (f fakeDomains) RemoveBase(context.Context) error                  { return f.record("no base") }

type fakeUpdates struct{ *fakeMachine }

func (f fakeUpdates) IsRunning() bool { return f.isUpdating }

func (f fakeUpdates) State() (update.State, error) {
	return update.State{Current: "1.0.0", Run: f.lastUpdate, IsRunning: f.isUpdating}, nil
}
func (fakeUpdates) Check(context.Context) error { return errors.New("no network") }
func (f fakeUpdates) Start(_ context.Context, version string) error {
	if version != "1.2.0" {
		return update.ErrNoOffer
	}
	return f.record("update", version)
}
func (fakeUpdates) NewVersion() string { return "1.2.0" }

// fakeMachine records actions instead of running them. Only OpenTerminal is real.
type fakeMachine struct {
	real               system.Machine
	mu                 sync.Mutex
	actions            []string
	told               []host.Owner // to the host computer
	isUpdating         bool
	lastUpdate         *update.Status
	programs           *host.Programs
	hostFails          error // when it is asked for an update
	isBusy             bool  // with a project
	isBuilding         bool  // a site
	isSaving           bool  // a backup
	isPoolOn           bool
	poolFails          error          // when it is turned on, off or deleted
	keyFails           error          // when a key is made or taken back
	poolKeys           map[string]int // how often each name was given to a new key, 0 when it was taken back
	made               int            // keys of projects
	noPoolData         bool
	saveFails          error  // when a snapshot is restored
	appears            string // the project that is there after that all the same
	incusFails         error
	usesPool           map[string]bool // by project
	moreProjects, gone []string
	sharedAs           string
	domainFails        error
	sizes              map[string]project.Limits // by project
	creating           func()                    // runs while a project is being made
	saved              []backups.Item
}

func (f *fakeMachine) record(parts ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, fmt.Sprintln(parts...))
	return nil
}

func (f *fakeMachine) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.actions
}

func (*fakeMachine) Metrics() (system.Metrics, error) { return system.Metrics{}, nil }
func (*fakeMachine) Containers(context.Context, bool) ([]system.Container, error) {
	return []system.Container{}, nil
}
func (f *fakeMachine) ContainerAction(_ context.Context, name string, verb system.Verb) error {
	return f.record("container", name, verb)
}
func (*fakeMachine) ContainerLogs(context.Context, string) (string, error) {
	return "", system.ErrBadName
}
func (*fakeMachine) Services(context.Context) ([]system.Service, error) {
	return []system.Service{}, nil
}
func (f *fakeMachine) ServiceAction(_ context.Context, name string, verb system.Verb) error {
	return f.record("service", name, verb)
}
func (*fakeMachine) ServiceLogs(context.Context, string) (string, error) { return "logs", nil }
func (*fakeMachine) Processes(context.Context) ([]system.Process, error) {
	return []system.Process{}, nil
}
func (f *fakeMachine) OpenTerminal(cols, rows uint16, command ...string) (*system.Terminal, error) {
	return f.real.OpenTerminal(cols, rows, command...)
}

// fakeProjects records actions on the machine that it belongs to.
type fakeProjects struct{ *fakeMachine }

func (f fakeProjects) List(context.Context) (project.List, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.incusFails != nil {
		return project.List{}, f.incusFails
	}
	list := project.List{Capacity: project.Capacity{CPU: 77}}
	for _, name := range append([]string{"bank", "blog", "shop"}, f.moreProjects...) {
		if !slices.Contains(f.gone, name) {
			list.Projects = append(list.Projects, project.Project{Name: name, Pool: f.usesPool[name], Limits: f.sizes[name]})
		}
	}
	return list, nil
}
func (f fakeProjects) SetPool(_ context.Context, name string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.incusFails != nil {
		return f.incusFails
	}
	if f.usesPool == nil {
		f.usesPool = map[string]bool{}
	}
	f.usesPool[name] = on
	return nil
}
func (f fakeProjects) IsBusy() bool { return f.isBusy }
func (f fakeProjects) Create(_ context.Context, name, image string, l project.Limits) error {
	if name == "" {
		return project.ErrBadName
	}
	if f.creating != nil {
		f.creating()
	}
	f.mu.Lock()
	f.moreProjects = append(f.moreProjects, name)
	f.resize(name, l)
	f.mu.Unlock()
	return f.record("create", name, image, l)
}
func (f fakeProjects) Configure(_ context.Context, name string, l project.Limits) error {
	f.mu.Lock()
	f.resize(name, l)
	f.mu.Unlock()
	return f.record("configure", name, l)
}
func (f *fakeMachine) resize(name string, l project.Limits) {
	if f.sizes == nil {
		f.sizes = map[string]project.Limits{}
	}
	f.sizes[name] = l
}
func (f fakeProjects) Start(_ context.Context, name string) error   { return f.record("start", name) }
func (f fakeProjects) Stop(_ context.Context, name string) error    { return f.record("stop", name) }
func (f fakeProjects) Restart(_ context.Context, name string) error { return f.record("restart", name) }
func (f fakeProjects) Delete(_ context.Context, name string) error {
	delete(f.usesPool, name)
	f.mu.Lock()
	f.moreProjects = slices.DeleteFunc(f.moreProjects, func(one string) bool { return one == name })
	f.mu.Unlock()
	return f.record("delete", name)
}
func (f fakeProjects) SetStorage(_ context.Context, name string, on bool) error {
	return f.record("storage of", name, on)
}
func (f fakeProjects) Shell(_ context.Context, name string) ([]string, error) {
	return []string{"sh", "-c", "echo shell of " + name + "; cat"}, nil
}

func (f fakeProjects) Put(_ context.Context, name string, p project.Part) error {
	if p.Path == "/root/there" && !p.IsReplace {
		return project.ErrFileThere
	}
	size, err := io.Copy(io.Discard, p.Content)
	return errors.Join(err, f.record("put", name, p.Path, p.ID, p.Offset, p.Size, size, p.IsLast))
}

func (f fakeProjects) OpenView(_ context.Context, name string, port int) error {
	return f.record("view", name, port)
}

// fakeWindows needs a restart for every change.
type fakeWindows struct{ *fakeMachine }

func (fakeWindows) Serve(ctx context.Context, conn *websocket.Conn) {
	_ = conn.Write(ctx, websocket.MessageText, []byte("hello agent"))
}
func (fakeWindows) Machine() *host.Machine                    { return nil }
func (fakeWindows) SetGuest(host.Guest)                       {}
func (fakeWindows) State(context.Context) (host.State, error) { return host.State{}, nil }
func (f fakeWindows) Configure(_ context.Context, c host.Config, restart bool) (bool, error) {
	if !restart {
		return false, host.ErrNeedsRestart
	}
	return true, f.record("host", c)
}
func (f fakeWindows) SetOwner(o host.Owner) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.told = append(f.told, o)
}
func (fakeWindows) Obey(func(context.Context, host.Order) error) {}
func (f fakeWindows) Programs() *host.Programs                   { return f.programs }
func (f fakeWindows) UpdatePrograms(context.Context) error {
	if f.hostFails != nil {
		return f.hostFails
	}
	return f.record("update of the host")
}

type fixture struct {
	t       *testing.T
	network *fakeNetwork
	machine *fakeMachine
	store   *store.Store
	server  *server
	config  string // the folder of the settings
	handler http.Handler
	sites   Sites
	pool    fakePool
	access  *PoolAccess
	url     string
	client  *http.Client // trusts the test certificate and keeps cookies
	key     string       // of the session, as the page would keep it
	session *http.Cookie // only for do
}

// newHandler builds the real handler without a listener, for use inside synctest.
func newHandler(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f := &fixture{t: t, network: &fakeNetwork{host: "vps.test", callers: map[string]tunnel.Caller{}, devices: []tunnel.Device{{Name: "mac", Person: accounts.Owner, Current: true}, {Name: "ipad", Person: accounts.Owner}}}, machine: &fakeMachine{}, store: st}
	f.pool = fakePool{f.machine, make(chan struct{})}
	ui := fstest.MapFS{"index.html": {Data: []byte("the page")}}
	f.config = t.TempDir()
	settings := config.Keep(f.config, config.Config{PasswordHash: passwordHash()})
	people, err := accounts.New(st, passwordHash(), settings.SetPasswordHash)
	if err != nil {
		t.Fatal(err)
	}
	steps, err1 := secondstep.New(st)
	list, err2 := allowed.New(st)
	agents, err3 := agentkeys.New(st, people.Stamp)
	known, err4 := browsers.New(st)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		t.Fatal(err)
	}
	f.access, err = NewPoolAccess(PoolAccessParts{
		Store: st, Projects: fakeProjects{f.machine}, Pool: f.pool, Accounts: people, HasData: func() bool { return !f.machine.noPoolData },
		Notice: func(message string, ok bool) { f.server.Monitor.Event(store.Action, message, ok) },
	})
	if err != nil {
		t.Fatal(err)
	}
	own, err := owndomains.New(owndomains.Parts{
		Store: st, Projects: fakeTunnels{f.machine}, People: people, Dir: f.config, Cloud: cloudflare.Endpoints{API: "http://127.0.0.1:1"}, IsPaused: func() bool { return false },
		Notice: func(message string, ok bool) { f.server.Monitor.Event(store.Action, message, ok) },
		IsOwners: func(name string) bool {
			return NamesOfOwner(f.server.Cloudflare, f.server.Domains, f.server.DynDNS)(name)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.server = build(ctx, Parts{
		OwnDomains: own,
		PoolAccess: f.access,
		Network:    f.network, Machine: f.machine, Projects: fakeProjects{f.machine}, Windows: fakeWindows{f.machine}, Cloudflare: noCloudflare(t), GitHub: noGitHub(t), DynDNS: fakeNames{}, Pool: f.pool, Domains: fakeDomains{f.machine}, StaticSites: fakeSites{f.machine}, Apps: fakeApps{f.machine}, Functions: madeFunctions{f.machine, new(sync.Mutex), map[string]*functions.View{}, new(error)}, Storage: fakeStorage{f.machine}, Backups: fakeBackups{f.machine}, Updates: fakeUpdates{f.machine},
		Stats: fakeStats{f.machine},
		Store: st, Monitor: monitor.New(vpsName, st, f.machine, fakeWindows{}), Accounts: people, HostKey: settings, UI: ui,
		SecondSteps: steps, AgentKeys: agents, Allowed: list, Browsers: known, PublicAddresses: func(context.Context) []netip.Addr { return []netip.Addr{netip.MustParseAddr(homeAddress)} },
	})
	f.sites = f.server.sites()
	f.handler = f.sites.Dashboard
	return f
}

// do sends a request without a listener, with the session that signIn has begun.
func (f *fixture) do(h http.Handler, method, address, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, address, strings.NewReader(body))
	if f.session != nil {
		r.AddCookie(f.session)
		r.Header.Set(keyHeader, f.key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func (f *fixture) signIn() *httptest.ResponseRecorder {
	f.t.Helper()
	f.session = nil
	w := f.do(f.handler, "POST", "https://vps.test/api/login", loginBody(password))
	if w.Code != 200 {
		f.t.Fatalf("sign-in = %d %s", w.Code, w.Body)
	}
	f.session, f.key = w.Result().Cookies()[0], keyIn(f.t, w.Body.String())
	return w
}

// newServer serves the handler over TLS, so that the test client treats it as any other site.
func newServer(t *testing.T) *fixture {
	t.Helper()
	f := newHandler(t)
	srv := httptest.NewUnstartedServer(f.handler)
	f.network.host = srv.Listener.Addr().String()
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.url, f.client = srv.URL, srv.Client()
	f.client.Jar, _ = cookiejar.New(nil)
	return f
}

func newLoggedInServer(t *testing.T) *fixture {
	t.Helper()
	f := newServer(t)
	f.expect(200, "POST", "/api/login", loginBody(password))
	return f
}

func loginBody(password string) string { return fmt.Sprintf(`{"password":%q}`, password) }

func (f *fixture) request(method, path, body string) *http.Request {
	f.t.Helper()
	req, err := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	switch {
	case f.key == "":
	case strings.HasPrefix(path, "/ws/"):
		req.Header.Set("Sec-WebSocket-Protocol", socketProtocol+", "+keyProtocol+f.key)
	default:
		req.Header.Set(keyHeader, f.key)
	}
	return req
}

func (f *fixture) send(req *http.Request) (*http.Response, string) {
	f.t.Helper()
	res, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	return res, string(body)
}

func (f *fixture) expect(status int, method, path, body string) string {
	f.t.Helper()
	res, got := f.send(f.request(method, path, body))
	if res.StatusCode == 200 && (path == "/api/login" && method == "POST" || path == "/api/me/password") {
		f.key = keyIn(f.t, got)
	}
	if res.StatusCode != status {
		f.t.Errorf("%s %s %s = %d %s, want %d", method, path, body, res.StatusCode, got, status)
	}
	return got
}

// keyIn reads the key out of the answer to a sign-in.
func keyIn(t *testing.T, answer string) string {
	t.Helper()
	var got struct{ Key string }
	if err := json.Unmarshal([]byte(answer), &got); err != nil || len(got.Key) < 20 {
		t.Fatalf("no key in %q: %v", answer, err)
	}
	return got.Key
}

// cookie is the one of the session.
func (f *fixture) cookie() *http.Cookie {
	f.t.Helper()
	cookies := f.client.Jar.Cookies(f.request("GET", "/", "").URL)
	if len(cookies) != 1 {
		f.t.Fatalf("cookies: %v", cookies)
	}
	return cookies[0]
}

func (f *fixture) dial(path, origin string) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(f.t.Context(), 10*time.Second)
	defer cancel()
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	var protocols []string
	if f.key != "" {
		protocols = []string{socketProtocol, keyProtocol + f.key}
	}
	conn, res, err := websocket.Dial(ctx, f.url+path, &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: header, Subprotocols: protocols})
	if err == nil {
		f.t.Cleanup(func() { conn.CloseNow() })
	}
	return conn, res, err
}

func (f *fixture) mustDial(path string) *websocket.Conn {
	f.t.Helper()
	conn, _, err := f.dial(path, f.url)
	if err != nil {
		f.t.Fatal(err)
	}
	return conn
}

func TestAbsoluteFormRequestTarget(t *testing.T) {
	f := newServer(t)
	for _, tc := range []struct {
		host, path string
		want       int
	}{
		{f.network.host, "/api/snapshot", 401},
		{f.network.host, "/%61pi/snapshot", 401},
		{f.network.host, "/ws/terminal", 401},
		{"evil.example", "/api/snapshot", 403},
	} {
		conn, err := tls.Dial("tcp", f.network.host, f.client.Transport.(*http.Transport).TLSClientConfig)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		// The allowed Host header must not rescue a target that names another host.
		fmt.Fprintf(conn, "GET https://%s%s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", tc.host, tc.path, f.network.host)
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Errorf("https://%s%s = %d, want %d", tc.host, tc.path, res.StatusCode, tc.want)
		}
	}
}

func TestUnknownHostsAndDevicesAreRefused(t *testing.T) {
	f := newLoggedInServer(t)
	for _, path := range []string{"/", "/api/snapshot", "/ws/live"} {
		req := f.request("GET", path, "")
		req.Host = "evil.example"
		if res, _ := f.send(req); res.StatusCode != 403 {
			t.Errorf("wrong Host on %s = %d, want 403", path, res.StatusCode)
		}
	}
	f.network.refuse = errors.New("secret reason")
	for _, path := range []string{"/", "/api/snapshot", "/ws/live"} {
		if body := f.expect(403, "GET", path, ""); strings.Contains(body, "secret reason") {
			t.Errorf("%s tells a stranger why it was refused: %s", path, body)
		}
	}
	f.expect(403, "POST", "/api/login", loginBody(password))
}

func TestCrossOriginIsRefused(t *testing.T) {
	f := newLoggedInServer(t)
	for _, header := range [][2]string{{"Origin", "https://evil.example"}, {"Sec-Fetch-Site", "cross-site"}} {
		req := f.request("POST", "/api/services", `{"name":"nginx.service","verb":"restart"}`)
		req.Header.Set(header[0], header[1])
		if res, _ := f.send(req); res.StatusCode != 403 {
			t.Errorf("POST with %s = %d, want 403", header, res.StatusCode)
		}
	}
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("a cross-origin request ran %q", got)
	}
	for _, path := range []string{"/ws/live", "/ws/terminal"} {
		if _, res, err := f.dial(path, "https://evil.example"); err == nil || res == nil || res.StatusCode != 403 {
			t.Errorf("cross-origin websocket %s: err = %v, want a 403", path, err)
		}
	}
}

// webMachine has one container.
type webMachine struct {
	*fakeMachine
	state atomic.Value
}

func (m *webMachine) Containers(context.Context, bool) ([]system.Container, error) {
	return []system.Container{{Name: "web", State: m.state.Load().(string)}}, nil
}

// Stopped in the dashboard and started over SSH right away, so that the monitor never sees it stopped.
func TestCrashAfterAStopAndAQuickStart(t *testing.T) {
	passwordHash() // a sync.Once must not first run inside the bubble
	synctest.Test(t, func(t *testing.T) {
		f := newHandler(t)
		machine := &webMachine{fakeMachine: f.machine}
		machine.state.Store("running")
		f.server.Monitor = monitor.New(vpsName, f.store, machine, fakeWindows{})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); f.server.Monitor.Run(ctx) }()
		defer func() { cancel(); <-done }()
		time.Sleep(time.Second) // the monitor has looked once
		f.signIn()
		if w := f.do(f.handler, "POST", "https://vps.test/api/containers", `{"name":"web","verb":"stop"}`); w.Code != 200 {
			t.Fatalf("stop = %d", w.Code)
		}
		time.Sleep(5 * time.Minute)
		machine.state.Store("exited")
		time.Sleep(5 * time.Minute)
		if s, err := f.server.Monitor.Snapshot(); err != nil || !slices.Equal(s.ActiveAlerts, []string{"Container web stopped"}) {
			t.Errorf("alerts = %v, %v", s.ActiveAlerts, err)
		}
	})
}

func TestLoginLockAndSessionLifetime(t *testing.T) {
	passwordHash() // a sync.Once must not first run inside the bubble
	synctest.Test(t, func(t *testing.T) {
		f := newHandler(t)
		login := func(password string, want int) {
			t.Helper()
			if w := f.do(f.handler, "POST", "https://vps.test/api/login", loginBody(password)); w.Code != want {
				t.Errorf("login with %q = %d, want %d", password, w.Code, want)
			}
		}
		for range maxFailures {
			login("wrong", 401)
		}
		login(password, 429)
		time.Sleep(lockTime - time.Second)
		login(password, 429)
		time.Sleep(2 * time.Second)

		cookies := f.signIn().Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("cookies = %v, want one", cookies)
		}
		if c := cookies[0]; !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || strings.Contains(c.String(), f.key) {
			t.Errorf("unsafe cookie: %v", c)
		}
		time.Sleep(sessionLife - time.Second)
		if w := f.do(f.handler, "GET", "https://vps.test/api/snapshot", ""); w.Code != 200 {
			t.Errorf("just before the deadline = %d, want 200", w.Code)
		}
		time.Sleep(2 * time.Second)
		if w := f.do(f.handler, "GET", "https://vps.test/api/snapshot", ""); w.Code != 401 {
			t.Errorf("after the deadline = %d, want 401", w.Code)
		}
	})
}

func TestLogoutEndsSessionAndSockets(t *testing.T) {
	useShell(t)
	f := newLoggedInServer(t)
	req := f.request("GET", "/api/snapshot", "")
	cookie := f.client.Jar.Cookies(req.URL)[0]

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	live, term := f.mustDial("/ws/live"), f.mustDial("/ws/terminal")
	var snapshot struct{ VMName, NewVersion string }
	_, raw, err := live.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.VMName != vpsName || snapshot.NewVersion != "1.2.0" {
		t.Errorf("live sent %s (%v), want a snapshot of %s", raw, err, vpsName)
	}
	write(t, ctx, term, message{Type: "size", Cols: 80, Rows: 24})
	if _, _, err := term.Read(ctx); err != nil { // the prompt: the shell is running
		t.Fatal(err)
	}

	f.expect(200, "POST", "/api/logout", "")
	for name, conn := range map[string]*websocket.Conn{"live": live, "terminal": term} {
		if _, err := readAll(ctx, conn); ctx.Err() != nil {
			t.Errorf("%s socket is still open after logout: %v", name, err)
		}
	}
	// The browser forgot the cookie; the server must have forgotten it too.
	req.AddCookie(cookie)
	if res, _ := f.send(req); res.StatusCode != 401 {
		t.Errorf("old cookie after logout = %d, want 401", res.StatusCode)
	}
}

// The VPS goes off and on with the command vps on its host. From inside, nobody could turn it on again.
func TestDashboardCannotTurnTheVPSOff(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(404, "POST", "/api/vm/power", `{"action":"restart"}`)
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("ran %q", got)
	}
}

// settingsBody is a valid request with some fields replaced. A nil value is sent as null.
func settingsBody(t *testing.T, change map[string]any) string {
	t.Helper()
	fields := map[string]any{"cpuPercent": 90, "memPercent": 90, "diskPercent": 85, "sustainMinutes": 5, "telegramChatId": "1", "sites": []string{}}
	for k, v := range change {
		fields[k] = v
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTelegramToken(t *testing.T) {
	const token = "123456:very-Secret_token"
	f := newLoggedInServer(t)
	for _, step := range []struct {
		name   string
		change map[string]any
		want   string
	}{
		{"set", map[string]any{"telegramToken": token}, token},
		{"absent keeps it", nil, token},
		{"null removes it", map[string]any{"telegramToken": nil}, ""},
	} {
		body := f.expect(200, "PUT", "/api/settings", settingsBody(t, step.change))
		if stored, err := f.store.TelegramToken(); err != nil || stored != step.want {
			t.Errorf("%s: stored %q (%v), want %q", step.name, stored, err, step.want)
		}
		if has := fmt.Sprintf(`"hasTelegramToken":%v`, step.want != ""); !strings.Contains(body, has) {
			t.Errorf("%s: reply %s lacks %s", step.name, body, has)
		}
		for _, path := range []string{"/api/settings", "/api/snapshot", "/api/events"} {
			body += f.expect(200, "GET", path, "")
		}
		if strings.Contains(body, token) {
			t.Errorf("%s: a reply contains the token: %s", step.name, body)
		}
	}
}

func TestDashboardDoesNotStopItself(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(400, "POST", "/api/services", `{"name":"vps-control.service","verb":"stop"}`)
	f.expect(200, "POST", "/api/services", `{"name":"vps-control.service","verb":"restart"}`)
}

func TestInvalidSettingsAreRefused(t *testing.T) {
	f := newLoggedInServer(t)
	before, err := f.store.Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []map[string]any{
		{"cpuPercent": 9}, {"memPercent": 101}, {"diskPercent": "85"}, {"sustainMinutes": 0}, {"sustainMinutes": 61},
		{"telegramChatId": strings.Repeat("1", 65)}, {"telegramToken": "no-colon"}, {"telegramToken": "1:a/../b"}, {"telegramToken": 5},
		{"sites": []string{"ftp://a.example"}}, {"sites": []string{"file:///etc/passwd"}}, {"sites": []string{"https://"}}, {"sites": make([]string, 51)},
		{"unknown": 1},
	} {
		f.expect(400, "PUT", "/api/settings", settingsBody(t, change))
	}
	if after, err := f.store.Settings(); err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("settings changed to %+v (%v)", after, err)
	}
}

func useShell(t *testing.T) {
	unixtest.Needs(t, "a pseudo terminal")
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir()) // no personal profile
}

func write(t *testing.T, ctx context.Context, conn *websocket.Conn, m message) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
}

// readAll returns everything received until the connection closes.
func readAll(ctx context.Context, conn *websocket.Conn) (string, error) {
	var out strings.Builder
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return out.String(), err
		}
		out.Write(raw)
	}
}

func TestTerminal(t *testing.T) {
	useShell(t)
	f := newLoggedInServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	conn := f.mustDial("/ws/terminal")
	write(t, ctx, conn, message{Type: "size", Cols: 101, Rows: 41})
	// The sum proves that the shell ran the line; the terminal echoes only the text itself.
	write(t, ctx, conn, message{Type: "data", Data: "echo sum=$((40+2)); stty size; exit\n"})
	out, err := readAll(ctx, conn)
	if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure {
		t.Errorf("after the shell exits: %v, want a normal closure", err)
	}
	for _, want := range []string{"sum=42", "41 101"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}

	conn = f.mustDial("/ws/terminal")
	write(t, ctx, conn, message{Type: "data", Data: "echo hi\n"})
	if _, err := readAll(ctx, conn); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Errorf("without a size first: %v, want a policy violation", err)
	}
}

// Terminals are programs on the VPS itself, so nobody can fill it with them. The limit is for each person.
func TestLimitOfTerminals(t *testing.T) {
	useShell(t)
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage"}`)
	var first *websocket.Conn
	for i := range maxTerminals { // also those that have not sent their size yet
		conn := lan.mustDial("/ws/projects/shop/terminal")
		if i == 0 {
			first = conn
		}
	}
	if _, res, err := lan.dial("/ws/projects/shop/terminal", f.url); err == nil || res == nil || res.StatusCode != 429 {
		t.Errorf("one terminal too many: %v, want a 429", err)
	}
	f.openShell("shop")
	first.CloseNow()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, _, err := lan.dial("/ws/projects/shop/terminal", f.url); err == nil {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("no new terminal after one was closed: %v", err)
		}
	}
}

func TestSilentTerminalIsClosed(t *testing.T) {
	f := newLoggedInServer(t)
	f.server.firstWithin = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := readAll(ctx, f.mustDial("/ws/terminal")); ctx.Err() != nil {
		t.Errorf("still open without a size: %v", err)
	}
}

// A program that never reads its input fills the terminal's buffer; logout must still end the shell.
func TestLogoutEndsStuckTerminal(t *testing.T) {
	useShell(t)
	f := newLoggedInServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn := f.mustDial("/ws/terminal")
	conn.SetReadLimit(-1)
	write(t, ctx, conn, message{Type: "size", Cols: 80, Rows: 24})
	write(t, ctx, conn, message{Type: "data", Data: "stty raw -echo; echo rea''dy; sleep 60\n"})
	for out := ""; !strings.Contains(out, "ready"); {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out += string(raw)
	}
	go func() { // with small buffers these get stuck too
		big, _ := json.Marshal(message{Type: "data", Data: strings.Repeat("x", 100<<10)})
		for range 4 {
			if conn.Write(ctx, websocket.MessageText, big) != nil {
				return
			}
		}
	}()
	time.Sleep(200 * time.Millisecond) // let the server reach the blocking write
	f.expect(http.StatusOK, "POST", "/api/logout", "")
	for {
		events, err := f.store.Events()
		if err != nil {
			t.Fatal(err)
		}
		if events[0].Message == "Closed terminal" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("the terminal is still open after logout")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestDevices(t *testing.T) {
	f := newLoggedInServer(t)
	if body := f.expect(200, "POST", "/api/devices", `{"name":"phone","person":"owner"}`); !strings.Contains(body, "file of phone") {
		t.Errorf("new device: %s", body)
	}
	f.expect(400, "POST", "/api/devices", `{"name":"ipad","person":"owner"}`)
	f.expect(400, "POST", "/api/devices", `{"name":"tv"}`) // nobody's
	f.expect(400, "DELETE", "/api/devices/mac", "")        // the device in use
	f.expect(200, "DELETE", "/api/devices/ipad", "")
}

// Whoever deletes a lost device wants it out, also while the change cannot be saved.
func TestFailedDeletionStillSignsOut(t *testing.T) {
	f := newLoggedInServer(t)
	ipad := f.as(tunnel.Caller{Device: "ipad", Person: accounts.Owner})
	ipad.expect(200, "POST", "/api/login", loginBody(password))
	f.network.keep = errors.New("the disk is full")
	f.expect(502, "DELETE", "/api/devices/ipad", "")
	ipad.expect(401, "GET", "/api/snapshot", "")
	f.expect(200, "GET", "/api/snapshot", "")
}

func TestEvents(t *testing.T) {
	f := newLoggedInServer(t) // the first event: the owner has signed in
	for range 250 {
		f.server.Monitor.EventBy("lan", store.Auth, "Signed in", true)
	}
	f.server.Monitor.Event(store.Alert, "The disk is full", false)
	get := func(query string) (list []store.Event) {
		t.Helper()
		if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/events"+query, "")), &list); err != nil {
			t.Fatal(err)
		}
		return list
	}
	newest := get("")
	if len(newest) != 200 || newest[0].Kind != store.Alert {
		t.Fatalf("%d events, the first is %+v", len(newest), newest[0])
	}
	older := get(fmt.Sprintf("?before=%d", newest[199].ID))
	if len(older) != 52 || older[0].ID != newest[199].ID-1 || older[51].Person != accounts.Owner {
		t.Errorf("%d older events", len(older))
	}
	for query, want := range map[string]int{"?person=owner": 1, "?person=": 1, "?kind=alert": 1, "?person=lan&kind=alert": 0, "?person=lan": 200} {
		if got := get(query); len(got) != want {
			t.Errorf("%s: %d events, want %d", query, len(got), want)
		}
	}
	if got := f.expect(200, "GET", "/api/events/people", ""); got != "[\"lan\",\"owner\"]\n" {
		t.Errorf("people: %s", got)
	}
	f.expect(400, "GET", "/api/events?before=x", "")
}

// Without it, a page that Agent Pool opens can lead the tab of the dashboard away in Firefox.
func TestOtherPagesCannotReachTheDashboard(t *testing.T) {
	f := newServer(t)
	for _, path := range []string{"/", "/api/snapshot"} {
		if res, _ := f.send(f.request("GET", path, "")); res.Header.Get("Cross-Origin-Opener-Policy") != "same-origin" {
			t.Errorf("%s: Cross-Origin-Opener-Policy = %q", path, res.Header.Get("Cross-Origin-Opener-Policy"))
		}
	}
}

func TestLocalhostOfConnectIsAllowed(t *testing.T) {
	f := newServer(t)
	req := f.request("GET", "/api/snapshot", "")
	req.Host = tunnel.LocalHost
	if res, _ := f.send(req); res.StatusCode != 401 {
		t.Errorf("status = %d, want 401", res.StatusCode)
	}
}

// The agent's key opens its own endpoint and nothing else, and other keys do not open that endpoint.
func TestAgentAndDashboardAreSeparate(t *testing.T) {
	f := newLoggedInServer(t)
	if _, res, err := f.dial(host.Path, ""); err == nil || res == nil || res.StatusCode != 404 {
		t.Errorf("a device reached the agent's endpoint: %v", err)
	}
	f.network.agent = true
	for _, r := range f.routes() {
		f.expect(403, r.method, r.path, "{}")
	}
	f.expect(403, "GET", "/", "")
	f.expect(403, "POST", "/api/login", loginBody(password))
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("the agent ran %q", got)
	}
	conn, _, err := f.dial(host.Path, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, raw, err := conn.Read(t.Context()); err != nil || string(raw) != "hello agent" {
		t.Errorf("the agent's endpoint: %q, %v", raw, err)
	}
}

// Programs ask for the addresses without a password, but a stranger gets nothing.
func TestAddresses(t *testing.T) {
	f := newServer(t)
	for _, agent := range []bool{false, true} {
		f.network.agent = agent
		if body := f.expect(200, "GET", tunnel.AddressesPath, ""); !strings.Contains(body, "192.0.2.7:51820") {
			t.Errorf("addresses: %s", body)
		}
	}
	f.network.refuse = tunnel.ErrNoDevice
	f.expect(403, "GET", tunnel.AddressesPath, "")
}

func TestProjects(t *testing.T) {
	useShell(t)
	f := newLoggedInServer(t)
	f.expect(200, "POST", "/api/projects", `{"name":"new","image":"debian/13","limits":{"cpu":2,"memoryGB":3,"diskGB":10}}`)
	f.expect(400, "POST", "/api/projects", `{"name":""}`)
	f.expect(200, "PUT", "/api/projects/shop", `{"cpu":1,"memoryGB":2,"diskGB":20}`)
	f.expect(200, "POST", "/api/projects/shop/state", `{"verb":"restart"}`)
	f.expect(400, "POST", "/api/projects/shop/state", `{"verb":"explode"}`)
	f.expect(400, "DELETE", "/api/projects/shop", `{"confirm":"shoe"}`)
	f.expect(200, "DELETE", "/api/projects/shop", `{"confirm":"shop"}`)
	want := []string{"forget app new\n", "forget statistics project new\n", "create new debian/13 {2 3 10}\n", "configure shop {1 2 20}\n", "restart shop\n", "delete shop\n", "forget app shop\n", "forget statistics project shop\n", "remove domains of { shop 0 false  false}\n"}
	if got := f.machine.recorded(); !reflect.DeepEqual(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn := f.mustDial("/ws/projects/shop/terminal")
	write(t, ctx, conn, message{Type: "size", Cols: 80, Rows: 24})
	if _, out, err := conn.Read(ctx); !strings.Contains(string(out), "shell of shop") {
		t.Errorf("terminal of a project: %q, %v", out, err)
	}
}

func TestHostAsksBeforeRestart(t *testing.T) {
	f := newLoggedInServer(t)
	if body := f.expect(409, "PUT", "/api/host", `{"cpu":8,"minGB":2,"maxGB":16}`); !strings.Contains(body, `"needsRestart":true`) {
		t.Errorf("reply: %s", body)
	}
	if body := f.expect(200, "PUT", "/api/host", `{"cpu":8,"minGB":2,"maxGB":16,"restart":true}`); !strings.Contains(body, `"restarting":true`) {
		t.Errorf("reply: %s", body)
	}
	f.expect(200, "PUT", "/api/host", `{"cpu":8,"minGB":4,"maxGB":4,"restart":true}`)
	if got, want := f.machine.recorded(), []string{"host {8 2 16}\n", "host {8 4 4}\n"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
	if got := f.expect(200, "GET", "/api/events", ""); !strings.Contains(got, "8 vCPU and 2 to 16 GB RAM") || !strings.Contains(got, "8 vCPU and 4 GB RAM") {
		t.Errorf("events: %s", got)
	}
}

func TestDynDNS(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(400, "PUT", "/api/dyndns", `{"name":"bad"}`)
	f.expect(200, "PUT", "/api/dyndns", `{"name":"vps.example.com"}`)
	f.expect(400, "PUT", "/api/dyndns", `{"name":"vps.example.com","token":"from an old page"}`)
	if body := f.expect(409, "PUT", "/api/dyndns", `{"name":"other.example.com"}`); !strings.Contains(body, `"otherVPS":true`) || !strings.Contains(body, "other.example.com") {
		t.Errorf("a name of another VPS: %s", body)
	}
	f.expect(200, "PUT", "/api/dyndns", `{"name":"other.example.com","takeOver":true}`)
}

func TestDomains(t *testing.T) {
	f := newLoggedInServer(t)
	f.machine.isPoolOn = true
	var want []string
	for path, of := range map[string]string{"projects/shop": "shop 3000 false  false", "sites/pages": " 0 false pages false", "storage": " 0 true  false", "pool": " 0 false  true"} {
		port := ""
		if strings.HasPrefix(path, "projects") {
			port = `"port":3000,`
		}
		f.expect(200, "PUT", "/api/"+path+"/domains/a.example.com", "{"+port+`"takeOver":false}`)
		f.expect(400, "PUT", "/api/"+path+"/domains/a.example.com", "{"+port+`"token":"from an old page"}`)
		if body := f.expect(409, "PUT", "/api/"+path+"/domains/other.example.com", "{"+port+`"takeOver":false}`); !strings.Contains(body, `"otherVPS":true`) {
			t.Errorf("a name of another VPS: %s", body)
		}
		f.expect(200, "PUT", "/api/"+path+"/domains/other.example.com", "{"+port+`"takeOver":true}`)
		f.expect(200, "DELETE", "/api/"+path+"/domains/a.example.com", "")
		want = append(want, "domain {a.example.com "+of+"}\n", "domain {other.example.com "+of+"}\n", "remove domain {a.example.com "+strings.Replace(of, "3000", "0", 1)+"}\n")
	}
	got := slices.DeleteFunc(f.machine.recorded(), func(did string) bool { return strings.HasPrefix(did, "pool is ") }) // see TestPool
	if !reflect.DeepEqual(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	f.expect(404, "DELETE", "/api/domains", "")
}

func TestUpdate(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(400, "POST", "/api/update", `{"version":"1.1.0"}`)
	f.expect(404, "POST", "/api/update/key", "") // of the time when updates needed a deploy key
	if got := f.expect(200, "GET", "/api/update", "") + f.expect(200, "GET", "/api/snapshot", ""); strings.Contains(got, "deployKey") || !strings.Contains(got, `"newVersion":"1.2.0"`) || !strings.Contains(got, `"vmName"`) {
		t.Errorf("got %s", got)
	}
	f.expect(200, "POST", "/api/update/check", "") // a failed check is part of the state
	for _, isBusy := range []*bool{&f.machine.isBusy, &f.machine.isBuilding, &f.machine.isSaving} {
		*isBusy = true
		f.expect(409, "POST", "/api/update", `{"version":"1.2.0"}`)
		*isBusy = false
	}
	f.expect(200, "POST", "/api/update", `{"version":"1.2.0"}`)
	if got, want := f.machine.recorded(), []string{"update 1.2.0\n"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}
}

func TestUpdateOfTheHostComputer(t *testing.T) {
	f := newLoggedInServer(t)
	if got := f.expect(200, "GET", "/api/update", ""); !strings.Contains(got, `"programs":null`) || !strings.Contains(got, `"current":"1.0.0"`) {
		t.Errorf("without an agent: %s", got)
	}
	f.machine.programs = &host.Programs{IsConnected: true, Version: "0.9.0", CanUpdate: true, Run: &host.UpdateStatus{Stage: "installing", Version: "1.0.0", From: "0.9.0", At: 5}}
	const want = `"programs":{"isConnected":true,"version":"0.9.0","canUpdate":true,"run":{"stage":"installing","version":"1.0.0","from":"0.9.0","at":5}}`
	for _, r := range [][3]string{{"GET", "", ""}, {"POST", "/check", ""}, {"POST", "", `{"version":"1.2.0"}`}} { // the page shows each answer
		if got := f.expect(200, r[0], "/api/update"+r[1], r[2]); !strings.Contains(got, want) {
			t.Errorf("%s: got %s", r[1], got)
		}
	}
	f.machine.actions = nil
	f.expect(200, "POST", "/api/update/programs", "")
	for err, want := range map[error]int{host.ErrNoUpdater: 409, host.ErrOffline: 502, errors.New("too soon"): 502} {
		f.machine.hostFails = err
		if got := f.expect(want, "POST", "/api/update/programs", ""); !strings.Contains(got, err.Error()) {
			t.Errorf("got %s", got)
		}
	}
	if got := f.machine.recorded(); !slices.Equal(got, []string{"update of the host\n"}) {
		t.Errorf("did %q", got)
	}
	if got := f.expect(200, "GET", "/api/events", ""); strings.Count(got, "programs on the host computer") != 1 {
		t.Errorf("events: %s", got)
	}
}

// Programs ask without a password. vps-connect does not go back, so it must not hear of a version that the VPS may still
// leave again.
func TestVersion(t *testing.T) {
	f := newServer(t)
	is := func(when, want string) {
		t.Helper()
		if got := f.expect(200, "GET", tunnel.VersionPath, ""); got != `{"version":"`+want+`"}`+"\n" {
			t.Errorf("%s: %s", when, got)
		}
	}
	is("never updated", "1.0.0")
	f.machine.isUpdating, f.machine.lastUpdate = true, &update.Status{Stage: update.Checking}
	is("during an update", "")
	f.machine.isUpdating = false
	is("cut off", "")
	for _, stage := range []update.Stage{update.Done, update.Refused, update.Undone} {
		f.machine.lastUpdate.Stage = stage
		is(string(stage), "1.0.0")
	}
	f.network.agent = true
	is("the agent", "1.0.0")
	f.network.agent = false
	f.expect(404, "POST", tunnel.VersionPath, "")
	req := f.request("GET", tunnel.VersionPath, "")
	req.Host = "evil.example"
	if res, body := f.send(req); res.StatusCode != 403 || strings.Contains(body, "1.0.0") {
		t.Errorf("another name = %d %s", res.StatusCode, body)
	}
	f.network.refuse = tunnel.ErrNoDevice
	if body := f.expect(403, "GET", tunnel.VersionPath, ""); strings.Contains(body, "1.0.0") {
		t.Errorf("a stranger: %s", body)
	}
}

// Going back to the old version would undo these, such as the removal of a device.
func TestNoChangesWhileAnUpdateIsRunning(t *testing.T) {
	f := newLoggedInServer(t)
	f.machine.isUpdating = true
	for _, r := range f.routes() {
		if r.method != "GET" && r.path != "/api/logout" {
			f.expect(503, r.method, r.path, "{}")
		}
	}
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("ran %q", got)
	}
	f.expect(200, "GET", "/api/devices", "")
	f.expect(200, "POST", "/api/logout", "")
}
