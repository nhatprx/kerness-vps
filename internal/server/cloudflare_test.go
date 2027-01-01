package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/cloudflare"
	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/domains"
	"vps-control/internal/dyndns"
	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// noCloudflare is a connection that nobody has made yet. Nothing answers at the other end.
func noCloudflare(t *testing.T) *cloudflare.Connection {
	return cloudflare.Open(t.TempDir(), cloudflare.Endpoints{API: "http://127.0.0.1:1", Login: "http://127.0.0.1:1"}, func() bool { return false }, func(string, bool) {})
}

type fakeProjectPorts struct{}

func (fakeProjectPorts) SetPorts(context.Context, string, []int) error { return nil }

type fakeConnector struct{}

func (fakeConnector) Start(context.Context, string) error { return nil }
func (fakeConnector) Stop(context.Context) error          { return nil }
func (fakeConnector) OpenDoors(context.Context) error     { return nil }

// cloudFixture is a dashboard with the real connection, domains and Auto-update IP, and a Cloudflare for tests.
type cloudFixture struct {
	*fixture
	cloud *cloudflaretest.Cloud
	dir   string
	webs  *domains.Manager
	said  []string // all answers and notices
}

func newCloudFixture(t *testing.T) *cloudFixture {
	t.Helper()
	f := &cloudFixture{fixture: newLoggedInServer(t), cloud: cloudflaretest.New(t), dir: t.TempDir()}
	notice := func(message string, ok bool) {
		f.said = append(f.said, message)
		if _, err := f.store.AddEvent(store.Action, "", message, ok); err != nil {
			t.Error(err)
		}
	}
	connection := cloudflare.Open(f.dir, cloudflare.Endpoints{API: f.cloud.URL, Login: f.cloud.URL}, func() bool { return false }, notice)
	var err1, err2 error
	f.webs, err1 = domains.New(f.store, connection, fakeProjectPorts{}, fakeConnector{}, notice)
	names, err2 := dyndns.New(f.store, connection, f.network, notice)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	f.webs.Names = func(ctx context.Context) ([]string, error) {
		return Names(f.server.Projects, f.server.StaticSites, f.server.Functions)(ctx)
	}
	f.server.Cloudflare, f.server.Domains, f.server.DynDNS = connection, f.webs, names
	return f
}

func (f *cloudFixture) do(status int, method, path, body string) string {
	f.t.Helper()
	answer := f.expect(status, method, path, body)
	f.said = append(f.said, answer)
	return answer
}

func (f *cloudFixture) state() (s cloudflare.State) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(f.do(200, "GET", "/api/cloudflare", "")), &s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

// signIn goes the way of the owner, up to the page after Cloudflare. It returns the answer in the address.
func (f *cloudFixture) signIn() string {
	f.t.Helper()
	var start struct {
		URL     string `json:"url"`
		Returns bool   `json:"returns"`
	}
	if err := json.Unmarshal([]byte(f.expect(200, "POST", "/api/cloudflare/sign-in", "")), &start); err != nil {
		f.t.Fatal(err)
	}
	if start.Returns { // the tests are not at localhost:8787
		f.t.Error("the page expects the browser to come back")
	}
	return f.cloud.Authorize(start.URL)
}

func (f *cloudFixture) hasNoSecrets() {
	f.t.Helper()
	f.do(200, "GET", "/api/events", "")
	f.do(200, "GET", "/api/domains", "")
	f.do(200, "GET", "/api/dyndns", "")
	f.state()
	for _, secret := range f.cloud.Secrets() {
		for _, text := range f.said {
			if strings.Contains(text, secret) {
				f.t.Errorf("%q has the secret %s", text, secret)
			}
		}
	}
}

func address(value string) string {
	raw, _ := json.Marshal(map[string]string{"address": value})
	return string(raw)
}

func TestCloudflareFromStartToEnd(t *testing.T) {
	f := newCloudFixture(t)
	if s := f.state(); s.Kind != "" || s.CanSignIn || len(s.Zones) != 0 || s.TokenPage == "" || s.UserTokenPage == "" {
		t.Errorf("at first: %+v", s)
	}
	f.do(400, "POST", "/api/cloudflare/sign-in", "") // no client
	f.do(400, "POST", "/api/cloudflare/repair", "")  // not connected
	f.do(400, "PUT", "/api/storage/domains/files.example.com", `{}`)
	f.do(400, "PUT", "/api/cloudflare/client", `{"id":"a b"}`)
	f.do(200, "PUT", "/api/cloudflare/client", `{"id":" `+cloudflaretest.Client+` "}`)
	if s := f.state(); !s.CanSignIn || s.OwnClient != cloudflaretest.Client {
		t.Errorf("with a client: %+v", s)
	}

	f.do(400, "POST", "/api/cloudflare/finish", address("http://localhost:8787/cloudflare?code=a&state=b"))
	f.do(400, "POST", "/api/cloudflare/finish", address(""))
	back := f.signIn()
	if got := f.do(200, "POST", "/api/cloudflare/finish", address(back)); !strings.Contains(got, `"kind":"oauth"`) || !strings.Contains(got, `"name":"example.com"`) {
		t.Errorf("connected: %s", got)
	}
	f.do(400, "POST", "/api/cloudflare/finish", address(back)) // once only
	f.do(200, "PUT", "/api/storage/domains/files.example.com", `{}`)
	f.do(200, "POST", "/api/cloudflare/repair", "")

	// Another account does not fit any more, and the old connection stays.
	other := f.cloud.Token("dns.write argotunnel.write zone.read")
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z9", Name: "example.org", Status: "active", Account: "a9"})
	f.cloud.DeleteTunnels()
	if got := f.do(400, "POST", "/api/cloudflare/token", `{"token":"`+other+`"}`); !strings.Contains(got, "files.example.com") {
		t.Errorf("another account: %s", got)
	}
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z1", Name: "example.com", Status: "active", Account: "a1"})
	if s := f.state(); s.Kind != "oauth" || s.Error != nil {
		t.Errorf("after a refusal: %+v", s)
	}
	f.do(200, "POST", "/api/cloudflare/token", `{"token":"`+other+`"}`)
	if s := f.state(); s.Kind != "token" || f.cloud.Live() != 0 {
		t.Errorf("with a token: %+v, %d live", s, f.cloud.Live())
	}
	f.do(400, "POST", "/api/cloudflare/token", `{"token":"short"}`)

	if got := f.do(409, "POST", "/api/cloudflare/disconnect", `{"removeDomains":false,"removeAddress":false}`); !strings.Contains(got, "files.example.com") {
		t.Errorf("names in use: %s", got)
	}
	if got := f.do(200, "POST", "/api/cloudflare/disconnect", `{"removeDomains":true,"removeAddress":true}`); strings.Contains(got, "files") || !strings.Contains(got, "API token still exists") {
		t.Errorf("left: %s", got)
	}
	if s := f.state(); s.Kind != "" || len(f.webs.State().Domains) != 0 || len(f.cloud.Records()) != 0 {
		t.Errorf("disconnected: %+v, %+v", s, f.cloud.Records())
	}
	f.hasNoSecrets()
	events := f.expect(200, "GET", "/api/events", "")
	for _, want := range []string{"Set the OAuth client for Cloudflare", "Connected Cloudflare", "Disconnect Cloudflare"} {
		if !strings.Contains(events, want) {
			t.Errorf("no event %q in %s", want, events)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(f.dir, cloudflare.File)); strings.Contains(string(raw), "access") || strings.Contains(string(raw), "refresh") {
		t.Errorf("the file still has %s", raw)
	}
}

// Each route only takes away names of its own kind.
func TestRemoveRoutesKeepToTheirKind(t *testing.T) {
	f := newCloudFixture(t)
	f.do(200, "POST", "/api/cloudflare/token", `{"token":"`+f.cloud.Token("dns.write argotunnel.write zone.read")+`"}`)
	f.do(200, "PUT", "/api/projects/shop/domains/project.example.com", `{"port":80}`)
	f.do(200, "PUT", "/api/sites/pages/domains/site.example.com", `{}`)
	f.do(200, "PUT", "/api/storage/domains/files.example.com", `{}`)
	if err := f.webs.Set(t.Context(), domains.Domain{Name: "agents.example.com", Pool: true}, false); err != nil {
		t.Fatal(err)
	}
	own := map[string]string{"projects/shop": "project.example.com", "sites/pages": "site.example.com", "storage": "files.example.com", "projects/blog": "", "sites/blog": ""}
	names := []string{"project.example.com", "site.example.com", "files.example.com", "agents.example.com"}
	for path, right := range own {
		for _, name := range names {
			if name != right {
				f.do(400, "DELETE", "/api/"+path+"/domains/"+name, "")
			}
		}
	}
	if got := f.webs.State().Domains; len(got) != len(names) {
		t.Errorf("only %+v are left", got)
	}
	for path, name := range own {
		if name != "" {
			f.do(200, "DELETE", "/api/"+path+"/domains/"+name, "")
		}
	}
	if got := f.webs.State().Domains; len(got) != 1 || !got[0].Pool {
		t.Errorf("%+v are left", got)
	}
}

func TestDisconnectSaysWhatIsLeft(t *testing.T) {
	f := newCloudFixture(t)
	f.do(200, "PUT", "/api/cloudflare/client", `{"id":"`+cloudflaretest.Client+`"}`)
	f.do(200, "POST", "/api/cloudflare/finish", address(f.signIn()))
	f.do(200, "PUT", "/api/storage/domains/files.example.com", `{}`)
	f.do(200, "PUT", "/api/sites/docs/domains/blog.example.com", `{}`)
	name := f.cloud.Tunnels()[0].Name
	f.cloud.SetDown(true)
	got := f.do(200, "POST", "/api/cloudflare/disconnect", `{"removeDomains":true,"removeAddress":false}`)
	for _, want := range []string{"blog.example.com, files.example.com", name, "Remove it at " + cloudflare.Permissions} {
		if !strings.Contains(got, want) {
			t.Errorf("no word about %s: %s", want, got)
		}
	}
	if s := f.state(); s.Kind != "" || len(f.webs.State().Domains) != 0 {
		t.Errorf("still connected: %+v", s)
	}
	f.hasNoSecrets()
}

// The browser comes from another website, so its strict cookie stays away.
func TestTheWayBackFromCloudflare(t *testing.T) {
	f := newServer(t)
	f.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	long := strings.Repeat("x", 2<<10)
	for query, want := range map[string]url.Values{
		"":                          {},
		"?code=a%26b%3D%23&state=s": {"code": {"a&b=#"}, "state": {"s"}},
		"?error=access_denied&error_description=<script>&state=s&scope=x&iss=https%3A%2F%2Fdash.cloudflare.com": {"error": {"access_denied"}, "state": {"s"}, "iss": {"https://dash.cloudflare.com"}},
		"?code=" + long + "&state=" + long + "x": {"code": {long}},
		"?code=a%0d%0aSet-Cookie:x=y&code=2":     {"code": {"a\r\nSet-Cookie:x=y"}},
	} {
		res, body := f.send(f.request("GET", cloudflare.ReturnPath+query, ""))
		place, answer, ok := strings.Cut(res.Header.Get("Location"), "?")
		values, err := url.ParseQuery(answer)
		if res.StatusCode != 303 || !ok || place != "/#cloudflare/return" || err != nil || values.Encode() != want.Encode() || body != "" ||
			res.Header.Get("Cache-Control") != "no-store" || len(res.Cookies()) != 0 {
			t.Errorf("%.80s = %d %.200s %q", query, res.StatusCode, res.Header.Get("Location"), body)
		}
	}
	f.expect(404, "POST", cloudflare.ReturnPath, "")
	f.network.refuse = io.EOF
	f.expect(403, "GET", cloudflare.ReturnPath+"?code=a", "")
}

func TestReturnsOnlyToLocalhost(t *testing.T) {
	f := newCloudFixture(t)
	f.do(200, "PUT", "/api/cloudflare/client", `{"id":"`+cloudflaretest.Client+`"}`)
	for host, want := range map[string]string{tunnel.LocalHost: `"returns":true`, f.network.host: `"returns":false`} {
		r := httptest.NewRequest("POST", "/api/cloudflare/sign-in", nil)
		r.Host = host
		r.AddCookie(f.cookie())
		r.Header.Set(keyHeader, f.key)
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s, want %s", host, w.Code, w.Body, want)
		}
	}
}

func TestCloudflareIsForTheOwner(t *testing.T) {
	f := newCloudFixture(t)
	lan, _ := f.newMember("lan", `{"shop":"manage"}`)
	var seen []string
	for _, r := range f.routes() {
		if strings.HasPrefix(r.path, "/api/cloudflare") {
			seen = append(seen, r.method+" "+r.path)
			lan.expect(403, r.method, r.path, "{}")
		}
	}
	if len(seen) != 7 || slices.ContainsFunc(seen, func(r string) bool { return slices.Contains(openToMembers, r) }) {
		t.Errorf("routes %v", seen)
	}
	lan.expect(403, "PUT", "/api/dyndns", `{"name":"vps.example.com"}`)
	if got := lan.expect(200, "GET", "/api/domains", ""); strings.Contains(got, "oken") || strings.Contains(got, "loudflare") {
		t.Errorf("a member learns of the connection: %s", got)
	}
}

// With the real store, as main does it. The backup is from after an earlier disconnect, so it says that there are no domains.
func TestDisconnectAfterARestore(t *testing.T) {
	f := newCloudFixture(t)
	token := `{"token":"` + f.cloud.Token("dns.write argotunnel.write zone.read") + `"}`
	everything := `{"removeDomains":true,"removeAddress":true}`
	f.do(200, "POST", "/api/cloudflare/token", token)
	f.do(200, "PUT", "/api/storage/domains/files.example.com", `{}`)
	f.do(200, "POST", "/api/cloudflare/disconnect", everything)
	backup := filepath.Join(t.TempDir(), "dashboard.db")
	if err := f.store.SaveCopy(backup); err != nil {
		t.Fatal(err)
	}
	f.do(200, "POST", "/api/cloudflare/token", token)
	f.do(200, "PUT", "/api/storage/domains/files.example.com", `{}`)
	if err := errors.Join(f.store.Import(backup), f.webs.Reload()); err != nil {
		t.Fatal(err)
	}
	f.do(200, "POST", "/api/cloudflare/disconnect", everything)
	if len(f.cloud.Records()) != 0 || slices.ContainsFunc(f.cloud.Tunnels(), func(t cloudflaretest.Tunnel) bool { return t.DeletedAt == nil }) {
		t.Errorf("left behind: %+v, %+v", f.cloud.Records(), f.cloud.Tunnels())
	}
	f.hasNoSecrets()
}
