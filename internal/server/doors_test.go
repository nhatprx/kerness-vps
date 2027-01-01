package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vps-control/internal/accounts"
	"vps-control/internal/browsers"
	"vps-control/internal/domains"
	"vps-control/internal/host"
)

const (
	homeAddress = "203.0.113.7" // of the network of the VPS
	stranger    = "198.51.100.9"
	ownerName   = "vps.example.com"
	devName     = "dev.example.com"
)

// doorFixture has a main domain, an owner with a second step, and an allowed address.
type doorFixture struct {
	*cloudFixture
	secret   string // of the owner
	recovery []string
	approved string // the token of a browser that the owner has approved
}

func newDoorFixture(t *testing.T) *doorFixture {
	t.Helper()
	f := &doorFixture{cloudFixture: newCloudFixture(t)}
	f.do(200, "POST", "/api/cloudflare/token", fmt.Sprintf(`{"token":%q}`, f.cloud.Token("zone.read dns.write argotunnel.write")))
	f.do(200, "PUT", "/api/addresses/base", `{"domain":" Example.com ","vps":"vps","dev":"dev"}`)
	f.turnOn()
	f.do(200, "POST", "/api/addresses/allowed", `{"name":"Home","here":true}`)
	return f
}

// turnOn gives the owner a second step, on a connected device.
func (f *doorFixture) turnOn() {
	f.t.Helper()
	f.secret = secretIn(f.t, f.expect(200, "POST", "/api/second-step/begin", loginBody(password)))
	f.recovery = recoveryIn(f.t, f.expect(200, "POST", "/api/second-step/confirm", codeBody("", codeOf(f.t, f.secret, -1))))
}

func secretIn(t *testing.T, answer string) string {
	t.Helper()
	var got struct{ Secret, URI string }
	if err := json.Unmarshal([]byte(answer), &got); err != nil || got.Secret == "" || !strings.Contains(got.URI, got.Secret) {
		t.Fatalf("no secret in %s", answer)
	}
	return got.Secret
}

func recoveryIn(t *testing.T, answer string) []string {
	t.Helper()
	var got struct{ Recovery []string }
	if err := json.Unmarshal([]byte(answer), &got); err != nil || len(got.Recovery) != 10 {
		t.Fatalf("no recovery codes in %s", answer)
	}
	return got.Recovery
}

// codeOf does what an app does. Each code works once, so the tests use the one of the step before, of now and of the next.
func codeOf(t *testing.T, secret string, step int64) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha1.New, raw)
	_ = binary.Write(mac, binary.BigEndian, time.Now().Unix()/30+step)
	sum := mac.Sum(nil)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[sum[19]&15:])&0x7fffffff%1_000_000)
}

func codeBody(ticket, code string) string {
	if ticket == "" {
		return fmt.Sprintf(`{"code":%q}`, code)
	}
	return fmt.Sprintf(`{"ticket":%q,"code":%q}`, ticket, code)
}

// browser is somebody on the internet, at one of the doors.
type browser struct {
	f       *doorFixture
	door    http.Handler
	host    string
	address []string // what the header says
	cookies []*http.Cookie
	key     string
	token   string // of the browser itself
}

func (f *doorFixture) at(door, address string) *browser {
	b := &browser{f: f, door: f.sites.OwnerDoor, host: ownerName, address: []string{address}}
	if door == domains.DevDoor {
		b.door, b.host = f.sites.DevDoor, devName
		return b
	}
	if f.approved == "" {
		f.approved, _ = f.approve("Safari on Mac")
	}
	b.token = f.approved
	return b
}

func (b *browser) request(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, "http://"+b.host+path, strings.NewReader(body))
	r.RemoteAddr = "@"
	for _, value := range b.address {
		r.Header.Add(visitorHeader, value)
	}
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	if b.token != "" {
		r.AddCookie(&http.Cookie{Name: browserCookie, Value: b.token})
	}
	r.Header.Set(keyHeader, b.key)
	if strings.HasPrefix(path, "/ws/") {
		r.Header.Set("Sec-WebSocket-Protocol", socketProtocol+", "+keyProtocol+b.key)
	}
	return r
}

func (b *browser) send(method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	b.door.ServeHTTP(w, b.request(method, path, body))
	b.f.said = append(b.f.said, w.Body.String())
	return w
}

func (b *browser) expect(status int, method, path, body string) string {
	b.f.t.Helper()
	w := b.send(method, path, body)
	if w.Code != status {
		b.f.t.Errorf("%s%s from %v: %s %s = %d %s, want %d", b.host, path, b.address, method, body, w.Code, w.Body, status)
	}
	return w.Body.String()
}

// password gives the ticket for the second step.
func (b *browser) password(next, name, password string) string {
	b.f.t.Helper()
	var got struct{ Next, Ticket, Key string }
	answer := b.expect(200, "POST", "/api/login", memberLogin(name, password))
	if err := json.Unmarshal([]byte(answer), &got); err != nil || got.Next != next || got.Ticket == "" || got.Key != "" {
		b.f.t.Fatalf("the password alone: %s", answer)
	}
	return got.Ticket
}

func (b *browser) code(ticket, code string) string {
	b.f.t.Helper()
	w := b.send("POST", "/api/login/code", codeBody(ticket, code))
	if w.Code != 200 {
		b.f.t.Fatalf("the code: %d %s", w.Code, w.Body)
	}
	b.cookies, b.key = w.Result().Cookies(), keyIn(b.f.t, w.Body.String())
	return w.Body.String()
}

func (f *doorFixture) ownerAtDoor(step int64) *browser {
	f.t.Helper()
	b := f.at(domains.OwnerDoor, homeAddress)
	b.code(b.password("code", "", password), codeOf(f.t, f.secret, step))
	return b
}

// newDeveloper has signed in at the door for the first time.
func (f *doorFixture) newDeveloper(name, address string) (b *browser, id, secret string) {
	f.t.Helper()
	var made struct{ ID, Password string }
	if err := json.Unmarshal([]byte(f.do(200, "POST", "/api/people", fmt.Sprintf(`{"name":%q,"limits":{"projects":0}}`, name))), &made); err != nil {
		f.t.Fatal(err)
	}
	b = f.at(domains.DevDoor, address)
	ticket := b.password("setup", name, made.Password)
	b.expect(401, "POST", "/api/login/code", codeBody(ticket, "123456")) // before the app has the secret
	secret = secretIn(f.t, b.expect(200, "POST", "/api/login/setup", fmt.Sprintf(`{"ticket":%q}`, ticket)))
	if again := secretIn(f.t, b.expect(200, "POST", "/api/login/setup", fmt.Sprintf(`{"ticket":%q}`, ticket))); again != secret {
		f.t.Error("the same ticket gives another secret")
	}
	recoveryIn(f.t, b.code(ticket, codeOf(f.t, secret, -1)))
	b.expect(403, "GET", "/api/projects", "") // until they have a password of their own
	w := b.send("PUT", "/api/me/password", fmt.Sprintf(`{"current":%q,"password":%q}`, made.Password, memberPassword))
	b.cookies, b.key = w.Result().Cookies(), keyIn(f.t, w.Body.String())
	return b, made.ID, secret
}

func TestOwnerDoorFromStartToEnd(t *testing.T) {
	f := newDoorFixture(t)
	b := f.at(domains.OwnerDoor, homeAddress)
	page := b.send("GET", "/", "")
	h := page.Header()
	if page.Code != 200 || page.Body.String() != "the page" || h.Get("Strict-Transport-Security") != "max-age=31536000" || !strings.Contains(h.Get("Content-Security-Policy"), "frame-src 'none'") ||
		h.Get("Cache-Control") != "no-store" || h.Get("Cloudflare-CDN-Cache-Control") != "no-store" || h.Get("X-Frame-Options") != "DENY" {
		t.Errorf("the page: %d %s %v", page.Code, page.Body, h)
	}
	r, w := b.request("GET", "/?x=1", ""), httptest.NewRecorder()
	r.Header.Set("X-Forwarded-Proto", "http")
	if b.door.ServeHTTP(w, r); w.Code != 307 || w.Header().Get("Location") != "https://"+b.host+"/?x=1" {
		t.Errorf("without HTTPS: %d %v", w.Code, w.Header())
	}
	if got := b.expect(200, "GET", "/api/login", ""); got != `{"asksName":false,"door":"owner"}`+"\n" {
		t.Errorf("the form: %s", got)
	}
	b.expect(401, "GET", "/api/me", "")
	ticket := b.password("code", "", password)
	b.expect(401, "GET", "/api/me", "")
	b.expect(401, "POST", "/api/login/setup", fmt.Sprintf(`{"ticket":%q}`, ticket)) // there is one
	b.expect(401, "POST", "/api/login/code", codeBody(ticket, "000000"))
	b.code(ticket, codeOf(t, f.secret, 0))
	if c := b.cookies[0]; len(b.cookies) != 1 || c.Name != "__Host-vps_session" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("the cookie: %+v", c)
	}
	if got := b.expect(200, "GET", "/api/me", ""); !strings.Contains(got, `"door":"owner"`) || !strings.Contains(got, `"secondStep":true`) || !strings.Contains(got, `"isOwner":true`) {
		t.Errorf("me: %s", got)
	}
	b.expect(200, "GET", "/api/events", "")
	for _, path := range []string{"/addresses", "/version", "/cloudflare"} {
		b.expect(404, "GET", path, "")
	}
	b.expect(400, "POST", "/api/pool/open", "")
	b.expect(400, "POST", "/api/sites/blog/open", "")

	var state struct {
		Base, Here  string
		SecondStep  bool
		Zones       []string
		Doors       []doorView
		Allowed     []allowedView
		IsNew       bool
		NotThereYet string
	}
	read := func(raw string) {
		t.Helper()
		state.Doors, state.Allowed = nil, nil
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			t.Fatal(err)
		}
	}
	read(b.expect(200, "GET", "/api/addresses", ""))
	if state.Base != "example.com" || state.Here != homeAddress || !state.SecondStep || state.Zones[0] != "example.com" || state.Doors[0].Name != ownerName || state.Doors[1].State != "connecting" ||
		len(state.Allowed) != 1 || !state.Allowed[0].IsHere || !state.Allowed[0].IsCurrent || state.Allowed[0].Range != homeAddress || state.Allowed[0].LastUsed == nil {
		t.Errorf("addresses: %+v", state)
	}
	if err := f.store.SetFirstRun(true); err != nil {
		t.Fatal(err)
	}
	read(f.do(200, "GET", "/api/addresses", ""))
	if !state.IsNew || state.Allowed[0].IsCurrent {
		t.Errorf("on a device: %+v", state)
	}
	f.do(200, "POST", "/api/addresses/seen", "")
	if read(f.do(200, "GET", "/api/addresses", "")); state.IsNew {
		t.Error("the first run comes again")
	}

	other := *b
	other.code(other.password("code", "owner", password), codeOf(t, f.secret, 1))
	other.expect(200, "POST", "/api/logout", "")
	other.expect(401, "GET", "/api/me", "")
	b.expect(200, "GET", "/api/me", "") // only the one of that browser has ended
	b.expect(200, "DELETE", "/api/second-step", fmt.Sprintf(`{"password":%q,"code":%q}`, password, f.recovery[0]))
	b.expect(403, "GET", "/", "")
	f.do(200, "GET", "/api/me", "")
	f.said = append(f.said, f.expect(200, "GET", "/api/events", ""))
	for _, text := range f.said {
		if strings.Contains(text, f.secret) || strings.Contains(text, f.recovery[1]) || strings.Contains(text, strings.ReplaceAll(f.recovery[1], "-", "")) {
			t.Errorf("a secret got out: %s", text)
		}
	}
}

// Whoever is not allowed gets the same bare answer for everything, and costs no work on a password.
func TestStrangersReachNothingAtTheOwnersDoor(t *testing.T) {
	f := newDoorFixture(t)
	signedIn := f.ownerAtDoor(0)
	check := func(what string, b *browser) {
		t.Helper()
		for _, r := range [][3]string{{"GET", "/", ""}, {"GET", "/index.html", ""}, {"GET", "/assets/x.js", ""}, {"GET", "/api/login", ""}, {"POST", "/api/login", loginBody(password)},
			{"POST", "/api/login/code", `{}`}, {"GET", "/api/me", ""}, {"GET", "/ws/terminal", ""}, {"GET", "/no-such-page", ""}, {"OPTIONS", "/", ""}} {
			w := b.send(r[0], r[1], r[2])
			if w.Code != 403 || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") != "" {
				t.Errorf("%s: %s %s = %d %q %v", what, r[0], r[1], w.Code, w.Body, w.Header())
			}
		}
	}
	for what, address := range map[string][]string{
		"a stranger": {stranger}, "no address": nil, "an empty one": {""}, "no address at all": {"localhost"}, "two of them": {homeAddress, homeAddress}, "a list": {homeAddress + ", " + stranger},
		"the allowed one second": {stranger, homeAddress}, "with a port": {homeAddress + ":80"}, "a neighbour": {"203.0.113.8"}, "with a zone": {"fe80::1%eth0"},
	} {
		b := *signedIn // even with the cookie and the key of the owner
		b.address = address
		check(what, &b)
	}
	b := *signedIn
	b.address = []string{"::ffff:" + homeAddress} // the same address in another form
	b.expect(200, "GET", "/api/me", "")
	for _, name := range []string{devName, "localhost:8787", "vps.test", ownerName + ":443", ownerName + ".", "shop.example.com", ""} {
		b := *signedIn
		b.host = "x"
		r := b.request("GET", "/", "")
		r.Host = name
		w := httptest.NewRecorder()
		if b.door.ServeHTTP(w, r); w.Code != 403 {
			t.Errorf("Host %q = %d", name, w.Code)
		}
	}
	spoofed := *signedIn
	spoofed.address = nil
	r := spoofed.request("GET", "/", "")
	for _, name := range []string{"X-Forwarded-For", "X-Real-IP", "Forwarded", "True-Client-IP", "Cf-Connecting-Ipv6", "CF_Connecting_IP"} {
		r.Header.Set(name, homeAddress)
	}
	w := httptest.NewRecorder()
	if spoofed.door.ServeHTTP(w, r); w.Code != 403 {
		t.Errorf("other headers were believed: %d", w.Code)
	}
	// The header means nothing in the tunnel.
	device := f.request("GET", "/api/login", "")
	device.Header.Set(visitorHeader, homeAddress)
	if _, body := f.send(device); !strings.Contains(body, `"door":""`) {
		t.Errorf("a device became a door: %s", body)
	}

	// The door is closed for the allowed address too, in each of these cases.
	f.do(200, "PUT", "/api/addresses/doors/owner", `{"isOn":false}`)
	check("switched off", signedIn)
	f.do(200, "PUT", "/api/addresses/doors/owner", `{"isOn":true}`)
	signedIn.expect(200, "GET", "/", "")
	signedIn.expect(401, "GET", "/api/me", "") // the session did not wait for that
	if err := f.server.SecondSteps.Remove(accounts.Owner); err != nil {
		t.Fatal(err)
	}
	check("without a second step", signedIn)
}

// A session is worth something only where it began.
func TestSessionsDoNotCross(t *testing.T) {
	f := newDoorFixture(t)
	owner := f.ownerAtDoor(0)
	dev, _, _ := f.newDeveloper("lan", stranger)
	tunnelCookie := f.cookie()
	named := func(name string, c *http.Cookie) *http.Cookie { return &http.Cookie{Name: name, Value: c.Value} }
	owner.expect(200, "GET", "/api/me", "")
	dev.expect(200, "GET", "/api/me", "")
	for what, c := range map[string]struct {
		from *http.Cookie
		key  string
		to   *browser
	}{
		"owner's door to the other": {owner.cookies[0], owner.key, f.at(domains.DevDoor, homeAddress)},
		"other door to the owner's": {dev.cookies[0], dev.key, f.at(domains.OwnerDoor, homeAddress)},
		"tunnel to the owner's":     {tunnelCookie, f.key, f.at(domains.OwnerDoor, homeAddress)},
		"tunnel to the other":       {tunnelCookie, f.key, f.at(domains.DevDoor, homeAddress)},
	} {
		c.to.key, c.to.cookies = c.key, []*http.Cookie{named(cookieName, c.from), named(doorCookie, c.from)}
		if w := c.to.send("GET", "/api/me", ""); w.Code != 401 {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	for what, from := range map[string]*browser{"owner's door": owner, "other door": dev} {
		r := f.request("GET", "/api/me", "")
		r.Header.Set(keyHeader, from.key)
		r.AddCookie(named(cookieName, from.cookies[0]))
		r.AddCookie(named(doorCookie, from.cookies[0]))
		if res, body := f.send(r); res.StatusCode != 401 {
			t.Errorf("%s to the tunnel: %d %s", what, res.StatusCode, body)
		}
	}
	// Nor does another address that is allowed as well.
	f.do(200, "POST", "/api/addresses/allowed", `{"name":"Work","range":"`+stranger+`"}`)
	owner.address = []string{stranger}
	owner.expect(401, "GET", "/api/me", "")
	// The page of Agent Pool looks for a session on the same device, which a door is not.
	if _, ok := f.server.sessions.newestOn(""); ok {
		t.Error("a session of a door counts as one of a device")
	}
	r := httptest.NewRequest("GET", "/", nil)
	r = r.WithContext(context.WithValue(r.Context(), visitKey{}, visit{door: domains.OwnerDoor, address: netip.MustParseAddr(homeAddress)}))
	if _, err := f.server.caller(r); err == nil {
		t.Error("a visitor counts as a device")
	}
	dev.expect(403, "GET", "/api/people", "")
	// A page of a project is on the same site, but another origin.
	r = dev.request("POST", "/api/logout", "")
	r.Header.Set("Origin", "https://shop.example.com")
	w := httptest.NewRecorder()
	if dev.door.ServeHTTP(w, r); w.Code != 403 {
		t.Errorf("a request from a page of a project = %d", w.Code)
	}
}

func TestOwnerCannotSignInAtTheOtherDoor(t *testing.T) {
	f := newDoorFixture(t)
	_, id, _ := f.newDeveloper("lan", stranger)
	b := f.at(domains.DevDoor, homeAddress)
	want := b.expect(401, "POST", "/api/login", memberLogin("lan", "wrong"))
	for _, name := range []string{"owner", " Owner", "nobody", ""} {
		if got := b.expect(401, "POST", "/api/login", memberLogin(name, password)); got != want {
			t.Errorf("%q gets another answer: %s", name, got)
		}
		time.Sleep(time.Millisecond)
	}
	// Also a session that should never have been.
	owner, _ := f.server.Accounts.Find(accounts.Owner)
	member, _ := f.server.Accounts.Find(id)
	for _, c := range []struct {
		p    accounts.Person
		door string
	}{{owner, domains.DevDoor}, {member, domains.OwnerDoor}} {
		b := f.at(c.door, homeAddress)
		v := visit{door: c.door, address: netip.MustParseAddr(homeAddress), browser: browsers.Hash(b.token)}
		from, err := f.server.enter(v, b.host)
		if err != nil {
			t.Fatal(err)
		}
		token, key := f.server.sessions.create(c.p, from)
		b.cookies, b.key = []*http.Cookie{{Name: doorCookie, Value: token}}, key
		b.expect(401, "GET", "/api/me", "")
	}
}

func TestUnknownNamesTakeAsLong(t *testing.T) {
	f := newDoorFixture(t)
	f.newDeveloper("lan", stranger)
	took := func(name string) time.Duration {
		best := time.Hour
		for range 3 {
			began := time.Now()
			if _, err := f.server.Accounts.VerifyMember(name, "wrong"); err == nil {
				t.Fatal("signed in")
			}
			best = min(best, time.Since(began))
		}
		return best
	}
	known, unknown, owner := took("lan"), took("nobody"), took("owner")
	if unknown < known/3 || owner < known/3 {
		t.Errorf("a name that exists takes %v, another one %v, the owner %v", known, unknown, owner)
	}
}

func TestTicketsAndCodesWorkOnce(t *testing.T) {
	f := newDoorFixture(t)
	b, id, secret := f.newDeveloper("lan", stranger)
	other := f.at(domains.DevDoor, "198.51.100.10")
	ticket := other.password("code", "lan", memberPassword)
	code := codeOf(t, secret, 0)
	// From elsewhere it is worth nothing, also with the right code.
	for _, b := range []*browser{f.at(domains.DevDoor, stranger), f.at(domains.OwnerDoor, homeAddress)} {
		if got := b.expect(401, "POST", "/api/login/code", codeBody(ticket, code)); !strings.Contains(got, `"restart":true`) {
			t.Errorf("a stolen ticket: %s", got)
		}
	}
	other.code(ticket, code)
	other.expect(401, "POST", "/api/login/code", codeBody(ticket, codeOf(t, secret, 1)))
	again := other.password("code", "lan", memberPassword)
	other.expect(401, "POST", "/api/login/code", codeBody(again, code))
	other.expect(401, "POST", "/api/login/code", codeBody("", code))
	// A new password, or being signed out everywhere, ends the ticket as well.
	f.do(200, "POST", "/api/people/"+id+"/sign-out", "")
	if got := other.expect(401, "POST", "/api/login/code", codeBody(again, codeOf(t, secret, 1))); !strings.Contains(got, `"restart":true`) {
		t.Errorf("an old ticket: %s", got)
	}
	b.expect(401, "GET", "/api/me", "")

	ticket = other.password("code", "lan", memberPassword)
	for i := range maxTicketTries {
		if got := other.expect(401, "POST", "/api/login/code", codeBody(ticket, "000000")); strings.Contains(got, "restart") != (i == maxTicketTries-1) {
			t.Errorf("wrong code %d: %s", i+1, got)
		}
	}
	other.expect(401, "POST", "/api/login/code", codeBody(ticket, codeOf(t, secret, 1)))
	ticket = other.password("code", "lan", memberPassword)
	for range maxWrongCodes - maxTicketTries - 1 { // one was wrong further up
		other.send("POST", "/api/login/code", codeBody(ticket, "000000"))
	}
	ticket = f.at(domains.DevDoor, "198.51.100.11").password("code", "lan", memberPassword)
	if got := f.at(domains.DevDoor, "198.51.100.11").expect(429, "POST", "/api/login/code", codeBody(ticket, codeOf(t, secret, 1))); !strings.Contains(got, "60 minutes") {
		t.Errorf("after too many wrong codes: %s", got)
	}
	if got := f.do(200, "GET", "/api/events", ""); !strings.Contains(got, "typed 10 wrong codes at dev.example.com") {
		t.Errorf("the owner hears nothing of it: %s", got)
	}

	// The owner can start it over. A setup that somebody else has finished meanwhile does not count.
	f.do(200, "DELETE", "/api/people/"+id+"/second-step", "")
	first, second := other.password("setup", "lan", memberPassword), other.password("setup", "lan", memberPassword)
	secrets := []string{}
	for _, ticket := range []string{first, second} {
		secrets = append(secrets, secretIn(t, other.expect(200, "POST", "/api/login/setup", fmt.Sprintf(`{"ticket":%q}`, ticket))))
	}
	other.code(first, codeOf(t, secrets[0], 0))
	other.expect(401, "POST", "/api/login/code", codeBody(second, codeOf(t, secrets[1], 0)))
}

func TestTicketsEnd(t *testing.T) {
	var list tickets
	v := visit{door: domains.DevDoor, address: netip.MustParseAddr("2001:db8:1:2::1")}
	first := list.add(ticket{visit: v, person: accounts.Person{ID: "m-1"}})
	if _, ok := list.find(first, visit{door: v.door, address: netip.MustParseAddr("2001:db8:1:2:3:4:5:6")}, nil); !ok {
		t.Error("another address of the same home")
	}
	if _, ok := list.find(first, visit{door: v.door, address: netip.MustParseAddr("2001:db8:1:3::1")}, nil); ok {
		t.Error("another home")
	}
	list.open[first].until = time.Now()
	if _, ok := list.find(first, v, nil); ok {
		t.Error("it lives too long")
	}
	for range maxTickets * 3 {
		list.add(ticket{visit: v, person: accounts.Person{ID: "m-1"}})
	}
	if len(list.open) != maxTickets {
		t.Errorf("%d tickets of one person", len(list.open))
	}
}

// Failures at a door lock that door, and nothing else.
func TestDoorsHaveTriesOfTheirOwn(t *testing.T) {
	f := newDoorFixture(t)
	f.newDeveloper("lan", stranger)
	guess := func(address, name string, want int) {
		t.Helper()
		f.at(domains.DevDoor, address).expect(want, "POST", "/api/login", memberLogin(name, "wrong"))
	}
	for i := range maxFailures { // from one home, for different names
		guess(fmt.Sprintf("2001:db8:1:2::%d", i+1), fmt.Sprint("name", i), 401)
	}
	guess("2001:db8:1:2:9::", "lan", 429)
	guess("2001:db8:1:3::", "lan", 401)
	for i := range maxFailuresOfPerson - 1 { // for one name, from everywhere
		guess(fmt.Sprintf("192.0.2.%d", i+1), "lan", 401)
	}
	guess("192.0.2.200", "lan", 429)
	for i := range maxFailuresOfPerson {
		guess(fmt.Sprintf("192.0.2.%d", i+101), "owner", 401)
	}
	guess("192.0.2.201", "owner", 429) // the same as for a member, so it tells nothing
	owner := f.at(domains.OwnerDoor, homeAddress)
	owner.password("code", "", password)
	for range maxFailures {
		owner.expect(401, "POST", "/api/login", loginBody("wrong"))
	}
	owner.expect(429, "POST", "/api/login", loginBody(password))
	f.expect(200, "POST", "/api/login", loginBody(password))
	if n := strings.Count(f.do(200, "GET", "/api/events", ""), "Locked sign-in"); n != 2 { // one per door
		t.Errorf("%d events about locks", n)
	}
}

// Many who sign in at a door must not make the owner wait on a device.
func TestCrowdAtADoor(t *testing.T) {
	d, release, ended := newDoor(), make(chan struct{}), make(chan error)
	checking := make(chan struct{}, maxWaiting)
	for i := range maxWaiting {
		go func() {
			_, _, err := d.attempt(t.Context(), fmt.Sprint(i), fmt.Sprint(i), func() (accounts.Person, error) { checking <- struct{}{}; <-release; return accounts.Person{}, nil })
			ended <- err
		}()
	}
	<-checking
	for len(d.waiting) < maxWaiting {
		time.Sleep(time.Millisecond)
	}
	if len(checking) != 0 {
		t.Error("two passwords of a door are checked at the same time")
	}
	if _, _, err := d.attempt(t.Context(), "x", "x", nil); err != errCrowded {
		t.Errorf("one more: %v", err)
	}
	close(release)
	for range maxWaiting {
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}
}

func TestLimiterForgets(t *testing.T) {
	l, now := limiter{most: 3}, time.Now()
	for i := range maxKeys + 100 {
		l.count(fmt.Sprint(i), now.Add(time.Duration(i)))
	}
	if _, isNewest := l.keys[fmt.Sprint(maxKeys+99)]; len(l.keys) != maxKeys || !isNewest {
		t.Errorf("%d keys", len(l.keys))
	}
	if l.count("later", now.Add(2*lockTime)); len(l.keys) != 1 {
		t.Errorf("%d keys after their time", len(l.keys))
	}
}

// What is open ends at once when the reason why it was allowed ends.
func TestOpenSocketsEnd(t *testing.T) {
	for name, end := range map[string]func(f *doorFixture, id string){
		"the address": func(f *doorFixture, _ string) {
			f.do(200, "DELETE", "/api/addresses/allowed/"+f.server.Allowed.Entries()[0].ID, "")
		},
		"the browser": func(f *doorFixture, _ string) {
			f.do(200, "DELETE", "/api/browsers/"+f.server.Browsers.Approved()[0].ID, "")
		},
		"the owner's second step": func(f *doorFixture, _ string) {
			f.do(200, "DELETE", "/api/second-step", fmt.Sprintf(`{"password":%q,"code":%q}`, password, f.recovery[0]))
		},
		"a new password from the host": func(f *doorFixture, _ string) {
			admin := newAdministrator(f.t, f.fixture)
			if err := errors.Join(admin.order(host.OrderKey, admin.line), admin.order(host.OrderPassword, passwordHash())); err != nil {
				f.t.Error(err)
			}
			if f.server.SecondSteps.IsOn(accounts.Owner) {
				f.t.Error("the second step is still on")
			}
			if len(f.server.Browsers.Approved()) != 0 {
				f.t.Error("browsers are still approved")
			}
		},
		"the door":   func(f *doorFixture, _ string) { f.do(200, "PUT", "/api/addresses/doors/owner", `{"isOn":false}`) },
		"the domain": func(f *doorFixture, _ string) { f.do(200, "DELETE", "/api/addresses/base", "") },
		"another name": func(f *doorFixture, _ string) {
			f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com","vps":"home"}`)
		},
		"Cloudflare": func(f *doorFixture, _ string) {
			f.do(200, "POST", "/api/cloudflare/disconnect", `{"removeDomains":true}`)
		},
		"the member's second step": func(f *doorFixture, id string) { f.do(200, "DELETE", "/api/people/"+id+"/second-step", "") },
		"the member":               func(f *doorFixture, id string) { f.do(200, "PUT", "/api/people/"+id+"/state", `{"disabled":true}`) },
		"the other door":           func(f *doorFixture, _ string) { f.do(200, "PUT", "/api/addresses/doors/dev", `{"isOn":false}`) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDoorFixture(t)
			b, id, _ := f.newDeveloper("lan", stranger)
			f.do(200, "PUT", "/api/people/"+id+"/rights", `{"shop":"manage"}`)
			path := "/ws/projects/shop/terminal"
			if !strings.Contains(name, "member") && name != "the other door" {
				b, path = f.ownerAtDoor(0), "/ws/live"
			}
			srv := httptest.NewServer(b.door)
			defer srv.Close()
			dial := func() (*websocket.Conn, *http.Response, error) {
				r := b.request("GET", path, "")
				r.Header.Set("Origin", "https://"+b.host)
				return websocket.Dial(t.Context(), srv.URL+path, &websocket.DialOptions{Host: b.host, HTTPHeader: r.Header, Subprotocols: []string{socketProtocol, keyProtocol + b.key}})
			}
			conn, _, err := dial()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				for {
					if _, _, err := conn.Read(t.Context()); err != nil {
						return
					}
				}
			}()
			select {
			case <-ended:
				t.Fatal("it ended by itself")
			case <-time.After(50 * time.Millisecond):
			}
			end(f, id)
			select {
			case <-ended:
			case <-time.After(5 * time.Second):
				t.Error("still open")
			}
			if again, _, err := dial(); err == nil {
				again.CloseNow()
				t.Error("it opens again")
			}
		})
	}
}

// What a developer can do at the door is what they can do on a device, and nothing more.
func TestDeveloperAtTheDoor(t *testing.T) {
	f := newDoorFixture(t)
	b, id, _ := f.newDeveloper("lan", stranger)
	for _, r := range f.routes() {
		if slices.Contains(openToMembers, r.pattern) {
			continue
		}
		if w := b.send(r.method, r.path, "{}"); w.Code != 403 {
			t.Errorf("%s at the door = %d %s", r.pattern, w.Code, w.Body)
		}
	}
	f.do(200, "PUT", "/api/people/"+id+"/limits", `{"projects":2,"cpu":2,"memoryGB":2,"diskGB":10}`)
	f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com","vps":"vps","dev":"home"}`)
	b.expect(403, "GET", "/api/me", "") // the name is another one now
	b.host = "home.example.com"
	f.do(200, "PUT", "/api/addresses/doors/dev", `{"isOn":false}`)
	f.says(409, "POST", "/api/projects", newProject("home", 1, 1, 5), "home.example.com is already used here") // also while it is off
	f.machine.moreProjects = append(f.machine.moreProjects, "home")                                            // it was there before
	f.says(409, "PUT", "/api/projects/home/public/80", "", "home.example.com is already used here")
	f.do(200, "PUT", "/api/addresses/doors/dev", `{"isOn":true}`)
	b.expect(401, "GET", "/api/me", "")
	if got := f.names(); !slices.Equal(got, []string{"home.example.com", "vps.example.com"}) {
		t.Errorf("records: %v", got)
	}
	f.do(200, "DELETE", "/api/addresses/base", "")
	if got := f.names(); len(got) != 0 {
		t.Errorf("still on the internet without a main domain: %v", got)
	}
}
