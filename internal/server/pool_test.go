package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/pool"
	"vps-control/internal/tunnel"
)

type fakePool struct {
	*fakeMachine
	streaming chan struct{}
}

func (f fakePool) State(_ context.Context, domain string) pool.State {
	if !f.IsOn() {
		return pool.State{Condition: pool.Off, Domain: domain}
	}
	return pool.State{Condition: pool.Running, Proxy: true, Accounts: 3, Domain: domain}
}
func (f fakePool) IsOn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.isPoolOn
}
func (f fakePool) turn(isOn bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.isPoolOn = isOn
}
func (f fakePool) TurnOn(context.Context) error {
	f.turn(true)
	return errors.Join(f.record("pool on"), f.poolFails)
}
func (f fakePool) TurnOff(context.Context) error {
	f.turn(false)
	return errors.Join(f.record("pool off"), f.poolFails)
}
func (f fakePool) Erase(context.Context) error {
	return errors.Join(f.record("pool erase"), f.poolFails)
}
func (f fakePool) AddKey(_ context.Context, name string, weeklyUSD *float64) (string, error) {
	if name == "" {
		return "", pool.RefusedError{Reason: "no name"}
	}
	if isReserved(name) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.keyFails != nil {
			return "", f.keyFails
		}
		if f.poolKeys[name] > 0 {
			return "", pool.RefusedError{Reason: "already exists"}
		}
		if f.poolKeys == nil {
			f.poolKeys = map[string]int{}
		}
		f.made++
		f.poolKeys[name] = f.made
		return fmt.Sprintf("key %d of %s", f.made, name), nil
	}
	if weeklyUSD != nil {
		return "limited key of " + name, nil
	}
	return "key of " + name, nil
}
func (f fakePool) RemoveKey(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.isPoolOn {
		return pool.ErrOff
	}
	if f.keyFails == nil {
		delete(f.poolKeys, name)
	}
	return f.keyFails
}
func (f fakePool) Keys(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.isPoolOn {
		return nil, pool.ErrOff
	}
	return append(slices.Collect(maps.Keys(f.poolKeys)), "laptop"), f.keyFails
}
func (f fakePool) SetAddress(_ context.Context, name string) error {
	if !f.IsOn() {
		return pool.ErrOff
	}
	return f.record("pool is", name)
}
func (fakePool) API() http.Handler { return text("the API") }

// UI never ends for /api/proxy/stream, until the request is cancelled.
func (p fakePool) UI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/proxy/stream" {
			close(p.streaming)
			<-r.Context().Done()
			return
		}
		if r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusTeapot)
		}
		io.WriteString(w, "the page of the pool")
		io.Copy(w, r.Body)
	})
}

func TestPool(t *testing.T) {
	f := newLoggedInServer(t)
	is := func(want string) {
		t.Helper()
		if got := f.expect(200, "GET", "/api/pool", ""); got != want+"\n" {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	did := func(want ...string) {
		t.Helper()
		if got := f.machine.recorded(); !reflect.DeepEqual(got, want) {
			t.Errorf("did %q, want %q", got, want)
		}
		f.machine.actions = nil
	}
	is(`{"condition":"off","proxy":false,"accounts":0,"domain":""}`)
	f.expect(409, "PUT", "/api/pool/domains/pool.example.com", `{"takeOver":false}`)
	did()
	f.expect(200, "POST", "/api/pool/on", "")
	did("pool on\n")
	is(`{"condition":"running","proxy":true,"accounts":3,"domain":""}`)

	f.expect(409, "PUT", "/api/pool/domains/other.example.com", `{"takeOver":false}`)
	did()
	f.expect(200, "PUT", "/api/pool/domains/pool.example.com", `{"takeOver":false}`)
	did("domain {pool.example.com  0 false  true}\n", "pool is pool.example.com\n")
	is(`{"condition":"running","proxy":true,"accounts":3,"domain":"pool.example.com"}`)

	f.expect(409, "POST", "/api/pool/erase", `{"confirm":"delete"}`) // before its name is taken away
	did()
	f.expect(200, "POST", "/api/pool/off", "")
	is(`{"condition":"off","proxy":false,"accounts":0,"domain":"pool.example.com"}`)
	for _, body := range []string{"{}", `{"confirm":"Delete"}`, `{"confirm":"delete","more":1}`} {
		f.expect(400, "POST", "/api/pool/erase", body)
	}
	did("pool off\n")

	f.machine.domainFails = errors.New("Cloudflare is away")
	if got := f.expect(502, "POST", "/api/pool/erase", `{"confirm":"delete"}`); !strings.Contains(got, "Cloudflare is away") {
		t.Errorf("got %s", got)
	}
	did("pool erase\n") // the accounts do not wait for Cloudflare
	f.machine.domainFails = nil
	f.expect(200, "POST", "/api/pool/erase", `{"confirm":"delete"}`)
	did("remove domains of {  0 false  true}\n", "pool erase\n")
	is(`{"condition":"off","proxy":false,"accounts":0,"domain":""}`)

	f.machine.poolFails = errors.New("It does not start")
	f.expect(502, "POST", "/api/pool/on", "")
	if got := f.expect(200, "GET", "/api/events", ""); !strings.Contains(got, "Turn on Agent Pool: It does not start") {
		t.Errorf("events: %s", got)
	}
	for _, path := range []string{"install", "check", "remove", "codex"} { // of the time when it was downloaded
		f.expect(404, "POST", "/api/pool/"+path, "{}")
	}
}

func TestRemovingTheNameOfThePool(t *testing.T) {
	f := newLoggedInServer(t)
	f.machine.sharedAs = "pool.example.com"
	f.expect(200, "DELETE", "/api/pool/domains/pool.example.com", "") // also while it is off
	f.machine.isPoolOn, f.machine.sharedAs = true, "pool.example.com"
	f.expect(200, "DELETE", "/api/pool/domains/pool.example.com", "")
	f.machine.sharedAs, f.machine.domainFails = "pool.example.com", errors.New("Cloudflare is away")
	f.expect(502, "DELETE", "/api/pool/domains/pool.example.com", "")
	const removed = "remove domain {pool.example.com  0 false  true}\n"
	if got, want := f.machine.recorded(), []string{removed, removed, "pool is \n", "pool is pool.example.com\n"}; !reflect.DeepEqual(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
}

// The address from the dashboard opens the page once, soon, and only on the device where it was made.
func TestPoolOpensWithAPass(t *testing.T) {
	passwordHash() // a sync.Once must not first run inside the bubble
	synctest.Test(t, func(t *testing.T) {
		f := newHandler(t)
		f.signIn()
		open := func(from string) string {
			t.Helper()
			w := f.do(f.handler, "POST", "http://"+from+"/api/pool/open", "")
			var got struct{ URL string }
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			return got.URL
		}
		look := func(address string) int { t.Helper(); return f.do(f.sites.PoolUI, "GET", address, "").Code }

		for from, want := range map[string]string{tunnel.LocalHost: "http://" + tunnel.LocalPool + "/?pass=", "vps.test": "http://vps.test:8788/?pass="} {
			address := open(from)
			if !strings.HasPrefix(address, want) || len(address) < len(want)+20 {
				t.Errorf("from %s: %s", from, address)
			}
			if got := f.do(f.sites.PoolUI, "GET", address, ""); got.Code != 200 || got.Body.String() != "the page of the pool" { // and no pass in its address
				t.Errorf("%s = %d %s", address, got.Code, got.Body)
			}
			if got := look(address); got != 401 {
				t.Errorf("a second time = %d", got)
			}
		}
		for name, change := range map[string]func(address string) string{
			"no pass":      func(a string) string { a, _, _ = strings.Cut(a, "?"); return a },
			"another pass": func(a string) string { return a + "x" },
			"another file": func(a string) string { return strings.Replace(a, "/?", "/index.html?", 1) },
			"in disguise":  func(a string) string { return strings.Replace(a, "/?", "//x/?", 1) },
			"too late":     func(a string) string { time.Sleep(linkWithin + time.Second); return a },
			"signed out": func(a string) string {
				f.do(f.handler, "POST", "http://vps.test/api/logout", "")
				synctest.Wait()
				f.signIn()
				return a
			},
			"another device": func(a string) string {
				f.network.callers["192.0.2.1:1234"] = tunnel.Caller{Device: "ipad", Person: accounts.Owner}
				return a
			},
		} {
			delete(f.network.callers, "192.0.2.1:1234") // where the requests of httptest come from
			if got := look(change(open("vps.test"))); got != 401 {
				t.Errorf("%s = %d, want 401", name, got)
			}
		}
	})
}

func text(s string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, s) })
}

// Whatever could be the page has its token in it, so it needs a pass. The cookie is no help: every port of localhost gets it.
func TestOnlyThePoolPageNeedsAPass(t *testing.T) {
	f := newLoggedInServer(t)
	cookie := f.cookie()
	send := func(method, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.Method, r.Host = method, tunnel.LocalPool
		at, err := url.ParseRequestURI(target)
		if err != nil {
			t.Fatal(err)
		}
		r.URL = at
		r.AddCookie(cookie)
		r.Header.Set(keyHeader, f.key)
		w := httptest.NewRecorder()
		f.sites.PoolUI.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{
		"/", "/?pass=", "/?pass=x", "/index.html", "//", "//x/", "//x/index.html", "/./index.html", "/js/../index.html", "/js/%2e%2e/index.html", "/%69ndex.html",
		"/js/..", "/js//index.html", "/api/..", "/api/../index.html", "/api/%2e%2e/", "/js/..%5cindex.html", "/js/.%2e/", "/unknown", "/js", "/css/", "http://localhost:8788//x/",
	} {
		if w := send("GET", path); w.Code != 401 || strings.TrimSpace(w.Body.String()) != "Open Agent Pool from the dashboard" {
			t.Errorf("%s = %d %s", path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/css/hosted.css", "/js/base/server-api.mjs", "/fonts/questrial-latin-ext.woff2", "/logo.svg", "/favicon.svg", "/favicon.ico", "/api/overview", "/api/jobs/3/stream"} {
		if w := send("GET", path); w.Code != 200 {
			t.Errorf("%s = %d %s", path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/", "/js/base/server-api.mjs"} {
		if w := send("POST", path); w.Code != 401 {
			t.Errorf("POST %s = %d", path, w.Code)
		}
	}
}

// What the real page asks for must get through.
func TestTheFilesOfThePoolAreKnown(t *testing.T) {
	const folder = "../../agent-pool/src/ui"
	if _, err := os.Stat(folder); err != nil {
		t.Skip("this copy of the repository has no Agent Pool")
	}
	found := 0
	err := fs.WalkDir(os.DirFS(folder), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasPrefix(name, "css/") || strings.HasPrefix(name, "js/")) {
			if found++; !poolFile.MatchString("/" + name) {
				t.Errorf("%s does not get through", name)
			}
		}
		return err
	})
	if err != nil || found < 20 {
		t.Errorf("%d files, %v", found, err)
	}
	hosted, err := os.ReadFile("../../agent-pool/src/server/hosted.mjs")
	if err != nil {
		t.Fatal(err)
	}
	calls := regexp.MustCompile(`'(?:GET|POST) (/[^']*)'`).FindAllSubmatch(hosted, -1)
	for _, call := range calls {
		if !poolAPI.Match(call[1]) {
			t.Errorf("%s does not get through", call[1])
		}
	}
	if len(calls) < 20 {
		t.Errorf("%d calls", len(calls))
	}
}

func TestPoolPageEndsWithTheSessionOfTheDashboard(t *testing.T) {
	f := newLoggedInServer(t)
	send := func(change func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/run", nil) // without a cookie: Agent Pool asks for the token of its page
		r.Host = tunnel.LocalPool
		change(r)
		w := httptest.NewRecorder()
		f.sites.PoolUI.ServeHTTP(w, r)
		return w
	}
	f.expect(200, "POST", "/api/login", loginBody(password)) // the page had lost its key, and the first session goes on
	w := send(func(*http.Request) {})
	if w.Code != 200 || w.Body.String() != "the page of the pool" {
		t.Errorf("signed in = %d %s", w.Code, w.Body)
	}
	if policy := w.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors http://"+tunnel.LocalHost+" ") {
		t.Errorf("others may frame the page: %q", policy)
	}
	for name, tc := range map[string]struct {
		want   int
		change func(*http.Request)
	}{
		"other host":    {403, func(r *http.Request) { r.Host = "evil.example" }},
		"the dashboard": {403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }},
		"other site":    {403, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }},
	} {
		if w := send(tc.change); w.Code != tc.want {
			t.Errorf("%s = %d, want %d", name, w.Code, tc.want)
		}
	}

	ended := make(chan struct{})
	go func() {
		defer close(ended)
		send(func(r *http.Request) { r.Method, r.URL.Path = "GET", "/api/proxy/stream" })
	}()
	<-f.pool.streaming
	f.expect(200, "POST", "/api/logout", "")
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("a live output is still open after logout")
	}
	if w := send(func(*http.Request) {}); w.Code != 401 {
		t.Errorf("signed out = %d", w.Code)
	}
}

// The switch of the project shop would end a device of that name.
func TestThePoolPageMakesNoKeyForAProject(t *testing.T) {
	f := newLoggedInServer(t)
	send := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Host = tunnel.LocalPool
		w := httptest.NewRecorder()
		f.sites.PoolUI.ServeHTTP(w, r)
		return w
	}
	for _, body := range []string{`{"name":"project shop","weeklyUsd":""}`, `{"name":" Project shop"}`} {
		if w := send("/api/remote/device-add", body); w.Code != 400 || !strings.Contains(w.Body.String(), "are for the instances") {
			t.Errorf("%s = %d %s", body, w.Code, w.Body)
		}
	}
	if w := send("/api/remote/device-add", strings.Repeat(" ", 1<<20)); w.Code != 400 {
		t.Errorf("a big one = %d", w.Code)
	}
	for path, body := range map[string]string{
		"/api/remote/device-add": `{"name":"projector"}`, "/api/remote/device-remove": `{"name":"project shop"}`, "/api/run": "not JSON",
	} {
		if w := send(path, body); w.Code != 200 || w.Body.String() != "the page of the pool"+body {
			t.Errorf("%s = %d %s", path, w.Code, w.Body)
		}
	}
}

func TestPoolIsForDevicesOnly(t *testing.T) {
	f := newLoggedInServer(t)
	status := func(h http.Handler) int {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = tunnel.LocalPool
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := status(f.sites.PoolAPI); got != 200 {
		t.Errorf("a device = %d, want 200", got)
	}
	f.network.agent = true
	if ui, api := status(f.sites.PoolUI), status(f.sites.PoolAPI); ui != 403 || api != 403 {
		t.Errorf("the agent = %d and %d, want 403", ui, api)
	}
	f.network.agent, f.network.refuse = false, tunnel.ErrNoDevice
	if ui, api := status(f.sites.PoolUI), status(f.sites.PoolAPI); ui != 403 || api != 403 {
		t.Errorf("a stranger = %d and %d, want 403", ui, api)
	}
}

func TestPoolKeyIsNotLogged(t *testing.T) {
	f := newLoggedInServer(t)
	if got := f.expect(200, "POST", "/api/pool/keys", `{"name":"laptop","weeklyUsd":null}`); !strings.Contains(got, "\"key of laptop") {
		t.Errorf("got %s", got)
	}
	if got := f.expect(200, "POST", "/api/pool/keys", `{"name":"phone","weeklyUsd":2.5}`); !strings.Contains(got, "limited key of phone") {
		t.Errorf("got %s", got)
	}
	if got := f.expect(200, "GET", "/api/events", ""); !strings.Contains(got, "laptop") || strings.Contains(got, "key of") {
		t.Errorf("events: %s", got)
	}
	f.expect(400, "POST", "/api/pool/keys", `{"name":""}`)
	for _, name := range []string{"project shop", "  Project shop", "\ufeffproject shop"} { // see PoolAccess
		if got := f.expect(400, "POST", "/api/pool/keys", fmt.Sprintf(`{"name":%q}`, name)); !strings.Contains(got, "are for the instances") {
			t.Errorf("%q: %s", name, got)
		}
	}
	f.expect(200, "POST", "/api/pool/keys", `{"name":"projector"}`)
}
