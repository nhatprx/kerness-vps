package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"vps-control/internal/browsers"
	"vps-control/internal/domains"
	"vps-control/internal/store"
)

// approve makes a browser that the owner has approved.
func (f *doorFixture) approve(kind string) (token, id string) {
	f.t.Helper()
	_, r, token := f.server.Browsers.Ask("", kind, homeAddress, "of the test", "")
	one, err := f.server.Browsers.Approve(r.ID, r.Code, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return token, one.ID
}

// unknown is at the allowed address with a browser that nobody has seen.
func (f *doorFixture) unknown() *browser {
	b := f.at(domains.OwnerDoor, homeAddress)
	b.token = ""
	return b
}

// ask does what the script of the page does. The browser keeps a cookie that it gets.
func (b *browser) ask(body string) (state, code string) {
	b.f.t.Helper()
	w := b.send("POST", askPath, body)
	var got struct{ State, Code string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil {
		b.f.t.Fatalf("asked: %d %s", w.Code, w.Body)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name != browserCookie || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge < 300*24*3600 {
			b.f.t.Errorf("the cookie: %+v", c)
		}
		b.token = c.Value
	}
	return got.State, got.Code
}

type browserState struct {
	Approved []browserView
	Waiting  []requestView
}

func stateIn(t *testing.T, raw string) (state browserState) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func approval(code, name string) string { return fmt.Sprintf(`{"code":%q,"name":%q}`, code, name) }

// expectNothing tries the ways into the dashboard. Nothing of it may answer, whatever else the browser has.
func (b *browser) expectNothing(what string) {
	t := b.f.t
	t.Helper()
	for _, path := range []string{"/index.html", "/assets/x.js", "/theme.js", "/icon.svg", "/no-such-page", "/agents.md", "/llms.txt", "/kerness-deploy.sh", "/addresses", "/version", "//", "/./", "/%2e/index.html"} {
		if w := b.send("GET", path, ""); w.Code == 200 || strings.Contains(w.Body.String(), "the page") || strings.Contains(w.Body.String(), "Kerness") {
			t.Errorf("%s: GET %s = %d %s", what, path, w.Code, w.Body)
		}
	}
	for _, r := range [][3]string{{"GET", "/api/login", ""}, {"POST", "/api/login", loginBody(password)}, {"POST", "/api/login/setup", `{}`}, {"POST", "/api/login/code", `{}`},
		{"POST", "/api/logout", ""}, {"GET", "/api/no-such-route", ""}, {"OPTIONS", "/", ""}, {"POST", "/", ""}} {
		b.expect(401, r[0], r[1], r[2])
	}
	for _, r := range b.f.routes() {
		if w := b.send(r.method, r.path, "{}"); w.Code != 401 || !strings.Contains(w.Body.String(), "not approved") || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %s = %d %s", what, r.pattern, w.Code, w.Body)
		}
	}
	w := b.send("GET", "/", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "not approved yet") || strings.Contains(w.Body.String(), "the page") || strings.Contains(w.Body.String(), "Kerness") ||
		len(w.Result().Cookies()) != 0 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") != waitingPolicy {
		t.Errorf("%s: GET / = %d %.80s %v", what, w.Code, w.Body, w.Header())
	}
}

func TestUnknownBrowserReachesNothing(t *testing.T) {
	f := newDoorFixture(t)
	signedIn := f.ownerAtDoor(0)
	f.unknown().expectNothing("a new browser")

	stolen := *signedIn // with the cookie and the key of the session
	stolen.token = ""
	stolen.expectNothing("the session alone")
	stolen.token = "made-up"
	stolen.expectNothing("a token that somebody made up")
	stolen.token = f.server.Browsers.Approved()[0].Hash
	stolen.expectNothing("the hash as it is in the store")
	if state, code := stolen.ask(`{"ask":true}`); state != "waiting" || code == "" {
		t.Errorf("it asks: %s %s", state, code)
	}
	stolen.expectNothing("one that waits")
	if f.server.Browsers.Waiting()[0].Kind != "Unknown browser" {
		t.Errorf("waiting: %+v", f.server.Browsers.Waiting())
	}
	// Another approved browser cannot use the session either, nor a ticket that this one got.
	other := *signedIn
	other.token, _ = f.approve("Chrome on Windows")
	other.expect(401, "GET", "/api/me", "")
	ticket := signedIn.password("code", "", password)
	if got := other.expect(401, "POST", "/api/login/code", codeBody(ticket, codeOf(t, f.secret, 1))); !strings.Contains(got, `"restart":true`) {
		t.Errorf("a ticket of another browser: %s", got)
	}
	signedIn.expect(200, "GET", "/api/me", "")

	// At another address it is as for everybody there: not a word, also not about browsers.
	outside := f.unknown()
	outside.address = []string{stranger}
	for _, r := range [][2]string{{"GET", "/"}, {"POST", askPath}, {"GET", "/api/me"}} {
		if w := outside.send(r[0], r[1], `{"ask":true}`); w.Code != 403 || w.Body.Len() != 0 || len(w.Result().Cookies()) != 0 {
			t.Errorf("outside: %s %s = %d %s", r[0], r[1], w.Code, w.Body)
		}
	}
	if len(f.server.Browsers.Waiting()) != 1 {
		t.Error("somebody outside waits")
	}
	// The other door knows nothing of this.
	dev := f.at(domains.DevDoor, stranger)
	dev.expect(200, "GET", "/", "")
	dev.expect(200, "GET", "/api/login", "")
	dev.expect(401, "POST", askPath, `{"ask":true}`)
	if w := dev.send("GET", "/", ""); len(w.Result().Cookies()) != 0 || w.Body.String() != "the page" {
		t.Errorf("the other door: %s", w.Body)
	}
}

func TestUnknownBrowserOpensNoSocket(t *testing.T) {
	f := newDoorFixture(t)
	b := f.ownerAtDoor(0)
	b.token = ""
	srv := httptest.NewServer(b.door)
	defer srv.Close()
	for _, path := range []string{"/ws/live", "/ws/terminal", "/ws/projects/shop/terminal"} {
		r := b.request("GET", path, "")
		r.Header.Set("Origin", "https://"+b.host)
		conn, res, err := websocket.Dial(t.Context(), srv.URL+path, &websocket.DialOptions{Host: b.host, HTTPHeader: r.Header, Subprotocols: []string{socketProtocol, keyProtocol + b.key}})
		if err == nil {
			conn.CloseNow()
			t.Errorf("%s opened", path)
		} else if res == nil || res.StatusCode != 401 {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestApprovingABrowser(t *testing.T) {
	f := newDoorFixture(t)
	b := f.unknown()
	if state, code := b.ask(`{}`); state != "ended" || code != "" || b.token != "" || len(f.server.Browsers.Waiting()) != 0 {
		t.Errorf("only looking: %s %s", state, code)
	}
	state, code := b.ask(`{"ask":true}`)
	token := b.token
	if state != "waiting" || len(code) != 7 || token == "" {
		t.Fatalf("asked: %s %s", state, code)
	}
	if state, again := b.ask(`{"ask":true}`); state != "waiting" || again != code || b.token != token {
		t.Errorf("asked again: %s %s", state, again)
	}
	// Who has read the code over a shoulder can do nothing with it, also when the owner approves it.
	copied := f.unknown()
	copied.token = code
	if state, _ := copied.ask(`{}`); state != "ended" {
		t.Errorf("the copied code: %s", state)
	}
	// Nor can the browser itself.
	waiting := f.server.Browsers.Waiting()[0]
	path := "/api/browsers/requests/" + waiting.ID
	for _, one := range []*browser{b, copied} {
		one.expect(401, "POST", path, approval(code, ""))
	}
	page := f.do(200, "GET", "/api/browsers", "")
	got := stateIn(t, page)
	if len(got.Waiting) != 1 || got.Waiting[0].Code != code || got.Waiting[0].Address != homeAddress || got.Waiting[0].Until <= got.Waiting[0].At {
		t.Errorf("the owner sees %+v", got)
	}
	for _, wrong := range []string{"", "AAA-AA0"} {
		f.says(400, "POST", path, approval(wrong, ""), "does not fit")
	}
	b.expectNothing("a wrong code was approved")
	f.do(200, "POST", path, approval(code, "My laptop"))
	f.says(400, "POST", path, approval(code, ""), "has ended")
	copied.expectNothing("the copied code after the approval")
	if state, _ := b.ask(`{}`); state != "approved" {
		t.Errorf("after the approval: %s", state)
	}
	w := b.send("GET", "/", "")
	if w.Body.String() != "the page" || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].Value != token {
		t.Errorf("the page: %s %v", w.Body, w.Result().Cookies())
	}
	b.expect(401, "GET", "/api/me", "") // it still has to sign in
	b.code(b.password("code", "", password), codeOf(t, f.secret, 0))

	// A browser that is signed in can approve others, and end one.
	second := f.unknown()
	_, code = second.ask(`{"ask":true}`)
	got = stateIn(t, b.expect(200, "GET", "/api/browsers", ""))
	if len(got.Approved) != 2 || !got.Approved[1].IsCurrent || got.Approved[0].IsCurrent || got.Approved[1].Name != "My laptop" || got.Approved[1].LastAddress != homeAddress {
		t.Errorf("the list: %+v", got.Approved)
	}
	b.expect(200, "POST", "/api/browsers/requests/"+got.Waiting[0].ID, approval(code, ""))
	second.expect(200, "GET", "/api/login", "")
	b.expect(200, "DELETE", "/api/browsers/"+got.Approved[1].ID, "")
	b.expectNothing("removed")
	if state, _ := b.ask(`{}`); state != "ended" {
		t.Errorf("after the removal: %s", state)
	}
	second.expect(200, "GET", "/api/login", "")
	f.says(400, "DELETE", "/api/browsers/"+got.Approved[1].ID, "", "not in the list")

	third := f.unknown()
	third.ask(`{"ask":true}`)
	f.do(200, "DELETE", "/api/browsers/requests/"+f.server.Browsers.Waiting()[0].ID, "")
	if state, _ := third.ask(`{"ask":true}`); state != "refused" {
		t.Errorf("after the refusal: %s", state)
	}
	events := f.do(200, "GET", "/api/events", "")
	for _, text := range []string{"Approved the browser My laptop", "Removed the browser My laptop", "Refused Unknown browser at " + homeAddress, "asks to open " + ownerName} {
		if !strings.Contains(events, text) {
			t.Errorf("no event %q", text)
		}
	}
	if strings.Count(events, "asks to open") != 1 {
		t.Error("each request is in the history")
	}
	for _, text := range append(f.said, events, page) {
		if strings.Contains(text, token) || strings.Contains(text, browsers.Hash(token)) {
			t.Errorf("a token got out: %s", text)
		}
	}
}

// After an update no browser is approved yet, and the way through WireGuard is as before.
func TestBrowsersAreForTheOwnersDoorOnly(t *testing.T) {
	f := newDoorFixture(t)
	f.do(200, "GET", "/api/me", "")
	if got := stateIn(t, f.do(200, "GET", "/api/browsers", "")); len(got.Approved) != 0 || got.Waiting == nil {
		t.Errorf("at the start: %+v", got)
	}
	dev, _, _ := f.newDeveloper("lan", stranger)
	dev.expect(200, "GET", "/api/me", "")
	dev.expect(403, "GET", "/api/browsers", "")
	// Requests cannot fill anything, and say so.
	states := map[string]int{}
	for range 50 {
		state, _ := f.unknown().ask(`{"ask":true}`)
		states[state]++
	}
	if states["waiting"] != 4 || states["full"] != 46 {
		t.Errorf("%v", states)
	}
	// Another website can neither ask for a browser nor look.
	r := f.unknown().request("POST", askPath, `{"ask":true}`)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	if f.sites.OwnerDoor.ServeHTTP(w, r); w.Code != 403 {
		t.Errorf("from another website: %d", w.Code)
	}
}

// A program has no cookie. Its key works at the allowed address as before, and opens nothing for a browser.
func TestKeysNeedNoApprovedBrowser(t *testing.T) {
	f := newDoorFixture(t)
	_, made := f.agent("claude", everything, password)
	send := func(b *browser, secret, method, path string) *httptest.ResponseRecorder {
		r := b.request(method, path, "")
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		b.door.ServeHTTP(w, r)
		return w
	}
	b := f.unknown()
	for path, want := range map[string]int{"/api/key": 200, "/api/projects": 200, "/agents.md": 200, "/kerness-deploy.sh": 200, "/api/people": 403, "/api/browsers": 403, "/api/login": 403, "/ws/live": 404, "/": 404, "/index.html": 404} {
		if w := send(b, made.Key, "GET", path); w.Code != want {
			t.Errorf("GET %s with the key = %d %s, want %d", path, w.Code, w.Body, want)
		}
	}
	signedIn := f.ownerAtDoor(0)
	signedIn.token = ""
	for _, path := range []string{"/api/me", "/api/key", "/api/login", "/agents.md"} { // with the cookie of a session
		if w := send(signedIn, "wrong", "GET", path); w.Code != 401 {
			t.Errorf("GET %s with a wrong key = %d %s", path, w.Code, w.Body)
		}
	}
	b.address = []string{stranger}
	if w := send(b, made.Key, "GET", "/api/key"); w.Code != 403 || w.Body.Len() != 0 {
		t.Errorf("at another address: %d %s", w.Code, w.Body)
	}
}

// The password of the owner from the host is for somebody who begins anew. One that the owner changes is not.
func TestANewPasswordKeepsTheBrowser(t *testing.T) {
	f := newDoorFixture(t)
	b := f.ownerAtDoor(0)
	w := b.send("PUT", "/api/me/password", fmt.Sprintf(`{"current":%q,"password":"another good password"}`, password))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.cookies, b.key = w.Result().Cookies(), keyIn(t, w.Body.String())
	b.expect(200, "GET", "/api/me", "")
	if again, err := browsers.New(f.store); err != nil || len(again.Approved()) != 1 {
		t.Errorf("after a restart: %v %v", again.Approved(), err)
	}
	events, err := f.store.FindEvents(store.EventFilter{Kind: store.Auth})
	if err != nil || len(events) == 0 {
		t.Fatal(err)
	}
}

// Somebody's instance can get the old name of a door, and then browsers send it the cookies that they have for it.
func TestAnotherNameEndsWhatBrowsersHave(t *testing.T) {
	for name, move := range map[string]func(f *doorFixture){
		"renamed": func(f *doorFixture) {
			f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com","vps":"home"}`)
		},
		"renamed while it is off": func(f *doorFixture) {
			f.do(200, "PUT", "/api/addresses/doors/owner", `{"isOn":false}`)
			f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com","vps":"home"}`)
			f.do(200, "PUT", "/api/addresses/doors/owner", `{"isOn":true}`)
		},
		"removed": func(f *doorFixture) {
			f.do(200, "DELETE", "/api/addresses/base", "")
			f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com","vps":"home"}`)
		},
		"disconnected": func(f *doorFixture) {
			f.do(200, "POST", "/api/cloudflare/disconnect", `{"removeDomains":true}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoorFixture(t)
			b := f.ownerAtDoor(0)
			b.expect(200, "GET", "/api/me", "")
			f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com","vps":"vps"}`)
			b.expect(200, "GET", "/api/me", "") // the same name
			move(f)
			b.host = "home.example.com"
			if w := b.send("GET", "/api/me", ""); w.Code == 200 {
				t.Error("the session goes on")
			}
			if left := f.server.Browsers.Approved(); len(left) != 0 {
				t.Errorf("still approved: %+v", left)
			}
		})
	}
}

func TestReserveAPlace(t *testing.T) {
	f := newDoorFixture(t)
	for {
		if state, _ := f.unknown().ask(`{"ask":true}`); state == "full" {
			break
		}
	}
	b := f.unknown()
	b.expect(401, "POST", "/api/browsers/place", "")
	var got struct{ Word string }
	if err := json.Unmarshal([]byte(f.do(200, "POST", "/api/browsers/place", "")), &got); err != nil || got.Word == "" {
		t.Fatalf("%+v %v", got, err)
	}
	if state, _ := b.ask(`{"ask":true,"word":"` + got.Word + `"}`); state != "waiting" {
		t.Errorf("with the word: %s", state)
	}
	b.expectNothing("with a reserved place")
}
