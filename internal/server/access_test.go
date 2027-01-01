package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"vps-control/internal/accounts"
	"vps-control/internal/host"
	"vps-control/internal/tunnel"
)

type sample struct{ pattern, method, path string }

var wildcard = regexp.MustCompile(`\{(\w+)\}`)

// routes makes one request for each route that is really registered.
func (f *fixture) routes() []sample {
	var list []sample
	for pattern := range f.server.routes().routes {
		method, path, _ := strings.Cut(pattern, " ")
		path = wildcard.ReplaceAllStringFunc(path, func(name string) string {
			switch name {
			case "{project}":
				return "bank"
			case "{person}":
				return "m-none"
			case "{port}":
				return "3000"
			}
			return "ipad"
		})
		list = append(list, sample{pattern, method, path})
	}
	slices.SortFunc(list, func(a, b sample) int { return strings.Compare(a.pattern, b.pattern) })
	// What ends the session comes last.
	last := slices.IndexFunc(list, func(r sample) bool { return r.pattern == "POST /api/logout" })
	list = append(slices.Delete(list, last, last+1), sample{"POST /api/logout", "POST", "/api/logout"})
	return list
}

// as returns the same server seen by another person, whose connections come from their own device.
func (f *fixture) as(caller tunnel.Caller) *fixture {
	other := *f
	other.key = ""
	transport := f.client.Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := new(net.Dialer).DialContext(ctx, network, address)
		if err == nil {
			f.network.mu.Lock()
			f.network.callers[conn.LocalAddr().String()] = caller
			f.network.mu.Unlock()
		}
		return conn, err
	}
	f.t.Cleanup(transport.CloseIdleConnections)
	other.client = &http.Client{Transport: transport}
	other.client.Jar, _ = cookiejar.New(nil)
	return &other
}

const memberPassword = "the password of a member"

// newMember signs somebody in on their own device "NAME-pc", with a password of their own. f is the owner.
func (f *fixture) newMember(name, rights string) (member *fixture, id string) {
	f.t.Helper()
	var made struct{ ID, Password string }
	if err := json.Unmarshal([]byte(f.expect(200, "POST", "/api/people", fmt.Sprintf(`{"name":%q,"limits":{"projects":0}}`, name))), &made); err != nil {
		f.t.Fatal(err)
	}
	device := name + "-pc"
	f.expect(200, "POST", "/api/devices", fmt.Sprintf(`{"name":%q,"person":%q}`, device, made.ID))
	f.expect(200, "PUT", "/api/people/"+made.ID+"/rights", rights)
	member = f.as(tunnel.Caller{Device: device, Person: made.ID})
	member.expect(200, "POST", "/api/login", memberLogin(name, made.Password))
	member.expect(200, "PUT", "/api/me/password", fmt.Sprintf(`{"current":%q,"password":%q}`, made.Password, memberPassword))
	return member, made.ID
}

func memberLogin(name, password string) string {
	return fmt.Sprintf(`{"name":%q,"password":%q}`, name, password)
}

// openToMembers are the only routes that a member without any right can use. Whatever is added to it must leave out
// what the visitor may not see.
var openToMembers = []string{
	"GET /api/domains", "GET /api/functions", "GET /api/health", "GET /api/me", "GET /api/projects", "GET /api/sites", "POST /api/logout", "PUT /api/me/password",
	"GET /api/github", "DELETE /api/github", "POST /api/github/sign-in", "POST /api/github/finish", "GET /api/github/repositories", "GET /api/github/branches", // with their own account
	"GET /api/second-step", "POST /api/second-step/begin", "POST /api/second-step/confirm", "DELETE /api/second-step", // their own
	"GET /api/keys", "POST /api/keys", "DELETE /api/keys/{id}", "GET /api/key", // too
	"GET /api/own-domains", "GET /api/my/cloudflare", "POST /api/my/cloudflare", "DELETE /api/my/cloudflare",
}

func TestEveryRouteNeedsASession(t *testing.T) {
	f := newServer(t)
	for _, r := range f.routes() {
		f.expect(401, r.method, r.path, "{}")
		// The same path with the first letter percent-encoded: /%61pi/... and /%77s/...
		f.expect(401, r.method, fmt.Sprintf("/%%%x%s", r.path[1], r.path[2:]), "{}")
	}
	f.expect(401, "GET", "/api/no-such-route", "")
	for _, path := range []string{"/ws/live", "/%77s/live", "/ws/terminal", "/%77s/terminal", "/ws/projects/shop/terminal"} {
		if _, res, err := f.dial(path, f.url); err == nil || res == nil || res.StatusCode != 401 {
			t.Errorf("websocket %s: err = %v, want a 401", path, err)
		}
	}
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("actions ran without a session: %q", got)
	}
	if got := f.expect(200, "GET", "/", ""); got != "the page" {
		t.Errorf("the login page is not public: %q", got)
	}
}

// The cookie goes to every port of localhost, so it is worth nothing without the key, and the key nothing without it.
func TestEveryRouteNeedsTheCookieAndItsKey(t *testing.T) {
	f := newLoggedInServer(t)
	mine := f.key
	f.expect(200, "POST", "/api/login", loginBody(password)) // a second session, on the same device
	cookie, other := f.cookie(), mine
	f.client.Jar = nil
	send := func(r sample, cookie, key string) int {
		t.Helper()
		if strings.HasPrefix(r.path, "/ws/") {
			opt := &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: http.Header{"Origin": {f.url}, "Cookie": {cookieName + "=" + cookie}, keyHeader: {key}}, Subprotocols: []string{socketProtocol, keyProtocol + key}}
			conn, res, err := websocket.Dial(t.Context(), f.url+r.path, opt)
			if err == nil {
				if conn.Subprotocol() != socketProtocol {
					t.Errorf("%s: the server chose %q", r.pattern, conn.Subprotocol())
				}
				conn.CloseNow()
				return 101
			}
			return res.StatusCode
		}
		req := f.request(r.method, r.path, "{}")
		req.Header.Set(keyHeader, key)
		if key == "" {
			req.Header.Del(keyHeader)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		}
		res, _ := f.send(req)
		return res.StatusCode
	}
	routes := f.routes()
	if len(routes) < 80 || !slices.ContainsFunc(routes, func(r sample) bool { return strings.HasPrefix(r.path, "/ws/") }) {
		t.Fatalf("only %d routes", len(routes))
	}
	for _, r := range append(routes, sample{"no such route", "GET", "/api/no-such-route"}) {
		for name, with := range map[string][2]string{
			"no key": {cookie.Value, ""}, "no cookie": {"", f.key}, "key of another session": {cookie.Value, other},
			"forged cookie": {"forged", f.key}, "forged key": {cookie.Value, "forged"}, "the cookie as key": {cookie.Value, cookie.Value}, "the key as cookie": {f.key, f.key},
			"two unknown": {"forged", ""},
		} {
			if got := send(r, with[0], with[1]); got != 401 {
				t.Errorf("%s with %s = %d, want 401", r.pattern, name, got)
			}
		}
	}
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("actions ran: %q", got)
	}
	for _, r := range routes { // the last one signs out
		if got := send(r, cookie.Value, f.key); got == 401 || got == 403 {
			t.Errorf("%s with both = %d", r.pattern, got)
		}
	}
	// Neither place stands in for the other: a page sets no header for a socket, and a request has no protocols.
	f = newLoggedInServer(t)
	req := f.request("GET", "/api/me", "")
	req.Header.Del(keyHeader)
	req.Header.Set("Sec-WebSocket-Protocol", keyProtocol+f.key)
	if res, _ := f.send(req); res.StatusCode != 401 {
		t.Errorf("the key as a protocol of a request = %d", res.StatusCode)
	}
}

func TestEveryRouteRefusesMembersByDefault(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage","blog":"view"}`)
	f.machine.actions = nil
	routes := f.routes()
	if len(routes) < 40 {
		t.Fatalf("only %d routes", len(routes))
	}
	for _, r := range routes { // they are about the project bank, or about none
		if slices.Contains(openToMembers, r.pattern) {
			continue
		}
		lan.expect(403, r.method, r.path, "{}")
	}
	// Limits open two routes more, and nothing about the projects of others.
	minh, _ := f.newDeveloper("minh", 2)
	f.machine.actions = nil
	for _, r := range routes {
		if !slices.Contains(openToMembers, r.pattern) && !slices.Contains([]string{"POST /api/projects", "POST /api/sites", "POST /api/detect"}, r.pattern) {
			minh.expect(403, r.method, r.path, "{}")
		}
	}
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("refused requests did %q", got)
	}
	// The other way around: the owner gets through everywhere, so none of the above failed for another reason.
	for _, r := range routes {
		if strings.HasPrefix(r.path, "/ws/") {
			continue
		}
		if res, body := f.send(f.request(r.method, r.path, "{}")); slices.Contains([]int{401, 403, 404, 405}, res.StatusCode) {
			t.Errorf("the owner at %s = %d %s", r.pattern, res.StatusCode, body)
		}
	}
}

func TestRouteWithoutARuleRefusesEverybody(t *testing.T) {
	f := newLoggedInServer(t)
	rt := f.server.newRouter()
	rt.handle("GET /api/forgotten", nil, text("secret"))
	r := httptest.NewRequest("GET", "/api/forgotten", nil)
	r.AddCookie(f.cookie())
	r.Header.Set(keyHeader, f.key)
	w := httptest.NewRecorder()
	rt.mux.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("the owner at a route without a rule = %d %s", w.Code, w.Body)
	}
}

func TestMemberOnTheirProjects(t *testing.T) {
	useShell(t)
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage","blog":"view"}`)
	f.machine.actions = nil

	list := lan.expect(200, "GET", "/api/projects", "") + lan.expect(200, "GET", "/api/domains", "") + lan.expect(200, "GET", "/api/me", "")
	for _, secret := range []string{"bank", "77"} {
		if strings.Contains(list, secret) {
			t.Errorf("a member sees %q in %s", secret, list)
		}
	}
	for _, own := range []string{`"name":"shop"`, `"name":"blog"`, "shop.example.com", `"isOwner":false`} {
		if !strings.Contains(list, own) {
			t.Errorf("%s is missing in %s", own, list)
		}
	}
	lan.expect(200, "POST", "/api/projects/shop/state", `{"verb":"restart"}`)
	lan.expect(403, "PUT", "/api/projects/shop/domains/a.example.com", `{"port":80}`)
	lan.expect(403, "DELETE", "/api/projects/shop/domains/shop.example.com", "")
	want := []string{"restart shop\n"}
	if got := f.machine.recorded(); !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	for _, r := range [][3]string{
		{"POST", "/api/projects/blog/state", `{"verb":"stop"}`}, {"PUT", "/api/projects/blog/domains/a.example.com", `{"port":80}`},
		{"PUT", "/api/projects/shop", `{"cpu":8,"memoryGB":2,"diskGB":20}`}, {"DELETE", "/api/projects/shop", `{"confirm":"shop"}`},
		{"POST", "/api/projects/%73hop%2F..%2Fbank/state", `{"verb":"stop"}`}, {"POST", "/api/projects/missing/state", `{"verb":"stop"}`},
	} {
		lan.expect(403, r[0], r[1], r[2])
	}
	for _, path := range []string{"/ws/live", "/ws/terminal", "/ws/terminal?project=shop", "/ws/projects/bank/terminal", "/ws/projects/blog/terminal?project=shop"} {
		if _, res, err := lan.dial(path, f.url); err == nil || res == nil || res.StatusCode != 403 {
			t.Errorf("a member at %s: %v, want a 403", path, err)
		}
	}
	lan.openShell("shop")
	var events []struct{ Message, Person string }
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/events", "")), &events); err != nil {
		t.Fatal(err)
	}
	if e := events[0]; e.Message != "Opened terminal in instance shop" || e.Person != "lan" {
		t.Errorf("the event is %+v", e)
	}
}

// openShell opens a terminal in a project and waits until it runs.
func (f *fixture) openShell(project string) *websocket.Conn {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 10*time.Second)
	defer cancel()
	conn := f.mustDial("/ws/projects/" + project + "/terminal")
	write(f.t, ctx, conn, message{Type: "size", Cols: 80, Rows: 24})
	if _, out, err := conn.Read(ctx); err != nil || !strings.Contains(string(out), "shell of "+project) {
		f.t.Fatalf("no shell: %q, %v", out, err)
	}
	return conn
}

func TestLosingARightEndsTheTerminal(t *testing.T) {
	useShell(t)
	for name, change := range map[string]func(f *fixture, id string){
		"less rights":    func(f *fixture, id string) { f.expect(200, "PUT", "/api/people/"+id+"/rights", `{"shop":"view"}`) },
		"disabled":       func(f *fixture, id string) { f.expect(200, "PUT", "/api/people/"+id+"/state", `{"disabled":true}`) },
		"password reset": func(f *fixture, id string) { f.expect(200, "POST", "/api/people/"+id+"/password", "") },
		"signed out":     func(f *fixture, id string) { f.expect(200, "POST", "/api/people/"+id+"/sign-out", "") },
		"removed":        func(f *fixture, id string) { f.expect(200, "DELETE", "/api/people/"+id, "") },
		"device deleted": func(f *fixture, _ string) { f.expect(200, "DELETE", "/api/devices/lan-pc", "") },
		"project deleted": func(f *fixture, _ string) {
			f.expect(200, "DELETE", "/api/projects/shop", `{"confirm":"shop"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLoggedInServer(t)
			lan, id := f.newMember("lan", `{"shop":"manage"}`)
			minh, _ := f.newMember("minh", `{"blog":"manage"}`)
			theirs, other := lan.openShell("shop"), minh.openShell("blog")
			change(f, id)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if _, err := readAll(ctx, theirs); ctx.Err() != nil {
				t.Errorf("the terminal is still open: %v", err)
			}
			if _, res, err := lan.dial("/ws/projects/shop/terminal", f.url); err == nil || res == nil || (res.StatusCode != 401 && res.StatusCode != 403) {
				t.Errorf("a new terminal: %v", err)
			}
			write(t, ctx, other, message{Type: "data", Data: "still here\n"})
			if _, _, err := other.Read(ctx); err != nil {
				t.Errorf("the terminal of somebody else ended: %v", err)
			}
			f.expect(200, "GET", "/api/snapshot", "")
		})
	}
}

func TestDisabledPersonIsOut(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newMember("lan", `{"shop":"manage"}`)
	f.expect(200, "PUT", "/api/people/"+id+"/state", `{"disabled":true}`)
	for _, path := range []string{"/", "/api/projects", tunnel.AddressesPath} {
		lan.expect(403, "GET", path, "")
	}
	lan.expect(403, "POST", "/api/login", memberLogin("lan", memberPassword))
	f.expect(400, "PUT", "/api/people/"+id+"/state", `{}`)
	f.expect(200, "PUT", "/api/people/"+id+"/state", `{"disabled":false}`)
	lan.expect(401, "GET", "/api/projects", "") // the old session does not come back
	lan.expect(200, "POST", "/api/login", memberLogin("lan", memberPassword))
	lan.expect(200, "GET", "/api/projects", "")
}

func TestPortsForTheOwnerOnly(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newMember("lan", `{"shop":"manage"}`)
	f.network.callers["10.213.77.8:1"] = tunnel.Caller{Device: "ipad", Person: accounts.Owner}
	f.network.callers["10.213.77.9:1"] = tunnel.Caller{Device: "lan-pc", Person: id}
	status := func(h http.Handler, device, path string) int {
		r := httptest.NewRequest("GET", path, nil)
		r.Host, r.RemoteAddr = tunnel.LocalPool, device
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for device, want := range map[string][4]int{
		"10.213.77.2:1": {401, 200, 200, 200},
		"10.213.77.8:1": {401, 200, 401, 200}, // where nobody is signed in. What the tools use has its own key, and no sessions
		"10.213.77.9:1": {403, 403, 403, 403},
	} {
		got := [4]int{status(f.sites.PoolUI, device, "/"), status(f.sites.PoolUI, device, "/js/main.mjs"), status(f.sites.PoolUI, device, "/api/overview"), status(f.sites.PoolAPI, device, "/v1/messages")}
		if got != want {
			t.Errorf("%s = %v, want %v", device, got, want)
		}
	}
	if _, res, err := lan.dial(host.Path, ""); err == nil || res == nil || res.StatusCode != 404 {
		t.Errorf("a member reached the agent's endpoint: %v", err)
	}
}

// A key file opens the account of its own person only, and a stolen cookie is worth nothing on another device.
func TestDeviceAndPersonBelongTogether(t *testing.T) {
	f := newLoggedInServer(t)
	_, lanID := f.newMember("lan", `{"shop":"manage"}`)
	minh, id := f.newMember("minh", `{}`)
	f.expect(200, "POST", "/api/devices", fmt.Sprintf(`{"name":"minh-phone","person":%q}`, id))
	phone := f.as(tunnel.Caller{Device: "minh-phone", Person: id})

	for name, body := range map[string]string{
		"the owner":     memberLogin(accounts.Owner, password),
		"without name":  loginBody(password),
		"somebody else": memberLogin("minh", memberPassword),
		"nobody":        memberLogin("nobody", memberPassword),
	} {
		if got := f.as(tunnel.Caller{Device: "lan-pc", Person: lanID}).expect(401, "POST", "/api/login", body); !strings.Contains(got, "Wrong name or password") {
			t.Errorf("%s: %s", name, got)
		}
	}
	f.expect(401, "POST", "/api/login", memberLogin("lan", memberPassword))

	at := f.request("GET", "/", "").URL
	for who, stolen := range map[string]*fixture{"owner": f, "minh": minh} {
		phone.client.Jar, _ = cookiejar.New(nil)
		phone.client.Jar.SetCookies(at, []*http.Cookie{stolen.cookie()})
		phone.key = stolen.key
		if got := phone.expect(401, "GET", "/api/me", ""); strings.Contains(got, "name") {
			t.Errorf("the session of %s: %s", who, got)
		}
	}
	if got := f.expect(200, "GET", "/api/login", "") + phone.expect(200, "GET", "/api/login", ""); got != "{\"asksName\":false,\"door\":\"\"}\n{\"asksName\":true,\"door\":\"\"}\n" {
		t.Errorf("sign-in pages: %s", got)
	}
}

func TestTemporaryPassword(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newMember("lan", `{"shop":"manage"}`)
	var reset struct{ Password string }
	if err := json.Unmarshal([]byte(f.expect(200, "POST", "/api/people/"+id+"/password", "")), &reset); err != nil {
		t.Fatal(err)
	}
	lan.expect(401, "POST", "/api/login", memberLogin("lan", memberPassword))
	lan.expect(200, "POST", "/api/login", memberLogin("lan", reset.Password))
	for _, r := range lan.routes() {
		if r.path == "/api/me" || r.path == "/api/me/password" || r.path == "/api/logout" {
			continue
		}
		lan.expect(403, r.method, strings.Replace(r.path, "bank", "shop", 1), "{}")
	}
	change := func(status int, current, next string) {
		t.Helper()
		lan.expect(status, "PUT", "/api/me/password", fmt.Sprintf(`{"current":%q,"password":%q}`, current, next))
	}
	change(400, "wrong", memberPassword)
	change(400, reset.Password, "short")
	change(400, reset.Password, reset.Password)
	change(200, reset.Password, memberPassword)
	lan.expect(200, "GET", "/api/projects", "")
	if got := f.expect(200, "GET", "/api/events", "") + f.expect(200, "GET", "/api/people", ""); strings.Contains(got, reset.Password) || strings.Contains(got, "argon2") {
		t.Errorf("an answer contains a password: %s", got)
	}
}

func TestPasswordChangeEndsOtherSessions(t *testing.T) {
	f := newLoggedInServer(t)
	ipad := f.as(tunnel.Caller{Device: "ipad", Person: accounts.Owner})
	ipad.expect(200, "POST", "/api/login", loginBody(password))
	old, oldKey := f.cookie(), f.key
	f.expect(200, "PUT", "/api/me/password", fmt.Sprintf(`{"current":%q,"password":"another long password"}`, password))
	if f.key == oldKey {
		t.Error("the new session has the key of the old one")
	}
	f.expect(200, "GET", "/api/snapshot", "") // this browser has a new session
	ipad.expect(401, "GET", "/api/snapshot", "")
	ipad.expect(401, "POST", "/api/login", loginBody(password))
	ipad.expect(200, "POST", "/api/login", loginBody("another long password"))
	fresh := f.as(tunnel.Caller{Device: "mac", Person: accounts.Owner})
	fresh.key = oldKey
	req := fresh.request("GET", "/api/snapshot", "")
	req.AddCookie(old)
	if res, _ := fresh.send(req); res.StatusCode != 401 {
		t.Errorf("the old cookie = %d, want 401", res.StatusCode)
	}
}

// The password was right when it was checked, and changed before the session began.
func TestSessionFromAnOldPassword(t *testing.T) {
	f := newLoggedInServer(t)
	p, _ := f.server.Accounts.Find(accounts.Owner)
	if err := f.server.Accounts.SignOut(accounts.Owner); err != nil {
		t.Fatal(err)
	}
	var token string
	token, f.key = f.server.sessions.create(p, origin{device: "mac"})
	f.client.Jar = nil
	req := f.request("GET", "/api/snapshot", "")
	req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
	if res, _ := f.send(req); res.StatusCode != 401 {
		t.Errorf("status = %d, want 401", res.StatusCode)
	}
}

// Another program on this computer can lead the browser to its own port of localhost, and set a cookie there that comes first.
func TestSecondCookieDoesNotLockOut(t *testing.T) {
	s := newSessions(t.Context())
	token, key := s.create(accounts.Person{ID: accounts.Owner}, origin{device: "mac"})
	other, _ := s.create(accounts.Person{ID: accounts.Owner}, origin{device: "mac"})
	for cookies, want := range map[string]bool{
		"forged; " + cookieName + "=" + token:   true,
		other + "; " + cookieName + "=" + token: true,
		"forged; " + cookieName + "=" + other:   false, // the key belongs to another session
		"forged":                                false,
	} {
		r := httptest.NewRequest("GET", "/api/snapshot", nil)
		r.Header.Set("Cookie", cookieName+"="+cookies)
		r.Header.Set(keyHeader, key)
		if _, ok := s.find(r); ok != want {
			t.Errorf("%s: %v, want %v", cookies, ok, want)
		}
	}
}

func TestOwnerCannotBeLockedOut(t *testing.T) {
	f := newLoggedInServer(t)
	for _, r := range [][3]string{
		{"DELETE", "", ""}, {"PUT", "/state", `{"disabled":true}`}, {"PUT", "/rights", `{}`}, {"POST", "/password", ""},
	} {
		f.expect(400, r[0], "/api/people/owner"+r[1], r[2])
	}
	// Guesses from the device of a member lock that device, and not the owner.
	lan, _ := f.newMember("lan", `{}`)
	for range maxFailures {
		lan.expect(401, "POST", "/api/login", memberLogin(accounts.Owner, "wrong"))
	}
	lan.expect(429, "POST", "/api/login", memberLogin("lan", memberPassword))
	f.expect(200, "POST", "/api/login", loginBody(password))
	// Neither does a single stolen key of the owner.
	ipad := f.as(tunnel.Caller{Device: "ipad", Person: accounts.Owner})
	for range maxFailures {
		ipad.expect(401, "POST", "/api/login", loginBody("wrong"))
	}
	ipad.expect(429, "POST", "/api/login", loginBody(password))
	f.expect(200, "POST", "/api/login", loginBody(password))
	f.expect(200, "POST", "/api/people/owner/sign-out", "")
	f.expect(401, "GET", "/api/snapshot", "")
	f.expect(200, "POST", "/api/login", loginBody(password))
}

func TestLimiter(t *testing.T) {
	l, now := limiter{most: 3}, time.Now()
	for i, want := range []bool{false, false, true} {
		if l.wait("a", now) != 0 || l.count("a", now) != want {
			t.Errorf("failure %d", i+1)
		}
	}
	if l.wait("a", now) != lockTime || l.wait("b", now) != 0 || l.wait("a", now.Add(lockTime)) != 0 {
		t.Error("the lock is not for lockTime, or not for one key")
	}
	if l.count("a", now.Add(lockTime)) || l.wait("a", now.Add(lockTime)) != 0 {
		t.Error("old failures still count after the lock")
	}
}

// Somebody who keeps many right passwords waiting must not make everybody else wait.
func TestOnePasswordCheckPerDevice(t *testing.T) {
	s := newSessions(t.Context())
	lan, owner := tunnel.Caller{Device: "lan-pc", Person: "m-1"}, tunnel.Caller{Device: "mac", Person: accounts.Owner}
	right := func() (accounts.Person, error) { return accounts.Person{}, nil }
	checking, goOn, ended := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		_, _, err := s.attempt(lan, func() (accounts.Person, error) { close(checking); <-goOn; return right() })
		ended <- err
	}()
	<-checking
	if _, _, err := s.attempt(lan, right); !errors.Is(err, errChecking) || signInFailure(err).(failure).status != 429 {
		t.Errorf("a second check from the same device: %v", err)
	}
	if _, _, err := s.attempt(owner, right); err != nil { // would hang if it waited for the first
		t.Errorf("another device: %v", err)
	}
	close(goOn)
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if _, _, err := s.attempt(lan, right); err != nil {
		t.Errorf("after the first check: %v", err)
	}
}

func TestSignInsAreLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSessions(t.Context())
		signIn := func(device string) error {
			_, justLocked, err := s.attempt(tunnel.Caller{Device: device, Person: "m-1"}, func() (accounts.Person, error) { return accounts.Person{}, nil })
			if justLocked {
				t.Error("this is not about wrong passwords")
			}
			return err
		}
		for range maxSignIns {
			if err := signIn("pc"); err != nil {
				t.Fatal(err)
			}
		}
		if err := signIn("pc"); err == nil || err.Error() != "Too many sign-ins. Try again in 60 seconds." {
			t.Errorf("one more: %v", err)
		}
		if err := signIn("phone"); err != nil {
			t.Errorf("another device: %v", err)
		}
		time.Sleep(lockTime)
		if err := signIn("pc"); err != nil {
			t.Errorf("a minute later: %v", err)
		}
	})
}

func TestOldestSessionsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := newSessions(ctx)
		create := func(person, device string) [2]string {
			token, key := s.create(accounts.Person{ID: person}, origin{device: device})
			return [2]string{token, key}
		}
		isLive := func(session [2]string) bool {
			r := httptest.NewRequest("GET", "/", nil)
			r.AddCookie(&http.Cookie{Name: cookieName, Value: session[0]})
			r.Header.Set(keyHeader, session[1])
			_, ok := s.find(r)
			return ok
		}
		others := create(accounts.Owner, "mac")
		var tokens [][2]string
		for range maxSessions + 2 {
			time.Sleep(time.Second)
			tokens = append(tokens, create("m-1", "pc"))
		}
		for i, token := range tokens {
			if want := i >= 2; isLive(token) != want {
				t.Errorf("session %d is live = %v, want %v", i, !want, want)
			}
		}
		if !isLive(others) {
			t.Error("the session of somebody else has ended")
		}
		cancel()
		synctest.Wait()
	})
}

func TestRightsAreForExistingProjects(t *testing.T) {
	f := newLoggedInServer(t)
	_, id := f.newMember("lan", `{"shop":"manage"}`)
	f.expect(400, "PUT", "/api/people/"+id+"/rights", `{"missing":"view"}`)
	f.expect(400, "PUT", "/api/people/"+id+"/rights", `{"shop":"root"}`)
	f.expect(400, "PUT", "/api/people/m-none/rights", `{}`)
	if p, _ := f.server.Accounts.Find(id); p.Rights["shop"] != accounts.Manage || len(p.Rights) != 1 {
		t.Errorf("rights %v", p.Rights)
	}
	// Left from a project that was deleted outside of the dashboard.
	if err := f.server.Accounts.SetRights(id, map[string]accounts.Right{"new": accounts.Manage}); err != nil {
		t.Fatal(err)
	}
	f.expect(200, "POST", "/api/projects", `{"name":"new","image":"debian/13"}`)
	if p, _ := f.server.Accounts.Find(id); len(p.Rights) != 0 {
		t.Errorf("a new project starts with rights: %v", p.Rights)
	}
}

func TestRemovingAPersonRemovesTheirDevices(t *testing.T) {
	f := newLoggedInServer(t)
	_, id := f.newMember("lan", `{}`)
	f.expect(200, "DELETE", "/api/people/"+id, "")
	if got := f.expect(200, "GET", "/api/devices", "") + f.expect(200, "GET", "/api/people", ""); strings.Contains(got, "lan") {
		t.Errorf("left behind: %s", got)
	}
}

// A response that never ends, such as live output, is cut off as well.
func TestLongAnswerEndsWithTheRight(t *testing.T) {
	f := newLoggedInServer(t)
	started, ended := make(chan struct{}), make(chan struct{})
	h := f.server.whileAllowed(f.server.ownersDevice, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		io.WriteString(w, "over")
	}))
	go func() {
		defer close(ended)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}()
	<-started
	ipad := f.as(tunnel.Caller{Device: "ipad", Person: accounts.Owner})
	ipad.expect(200, "POST", "/api/login", loginBody(password))
	f.network.devices[0].Current = false
	ipad.expect(200, "DELETE", "/api/devices/mac", "")
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("still answering a deleted device")
	}
}
