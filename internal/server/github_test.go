package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"vps-control/internal/apps"
	"vps-control/internal/domains"
	"vps-control/internal/github"
	"vps-control/internal/github/githubtest"
	"vps-control/internal/sites"
)

// noGitHub is a VPS without an App. Nothing answers at the other end.
func noGitHub(t *testing.T) *github.Connection {
	return github.Open(t.TempDir(), github.Endpoints{API: "http://127.0.0.1:1", Web: "http://127.0.0.1:1"}, func() bool { return false }, func(string, bool) {})
}

// atHub gives the dashboard an App, which the owner has made on a computer with vps-connect.
func (f *fixture) atHub() *githubtest.Hub {
	f.t.Helper()
	h := githubtest.New(f.t)
	h.Repos = []githubtest.Repo{
		{ID: 1, Name: "olivia/secret", Private: true, Installed: true, Branches: []string{"main"}},
		{ID: 2, Name: "lan/shop", Private: true, Installed: true, Branches: []string{"main"}},
	}
	f.server.GitHub = github.Open(f.t.TempDir(), github.Endpoints{API: h.API(), Web: h.URL}, func() bool { return false }, func(string, bool) {})
	var start github.Start
	f.read(&start, f.expect(200, "POST", "/api/github/app", `{"organization":""}`))
	f.expect(200, "POST", "/api/github/finish", address(h.Create(start.URL, start.Manifest)))
	return h
}

func (f *fixture) read(into any, text string) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(text), into); err != nil {
		f.t.Fatal(err)
	}
}

// connectAs goes the way of a person whose name at GitHub is user.
func (f *fixture) connectAs(h *githubtest.Hub, user string) string {
	f.t.Helper()
	var start struct{ URL string }
	f.read(&start, f.expect(200, "POST", "/api/github/sign-in", ""))
	return h.Authorize(start.URL, user)
}

func TestGitHubOfEachPerson(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(400, "POST", "/api/github/sign-in", "") // no App
	h := f.atHub()
	lan, id := f.newMember("lan", `{"shop":"manage"}`)
	minh, _ := f.newMember("minh", `{}`)

	back := lan.connectAs(h, "lan")
	minh.expect(400, "POST", "/api/github/finish", address(back)) // sent to somebody else
	f.expect(400, "POST", "/api/github/finish", address(back))
	said := lan.expect(200, "POST", "/api/github/finish", address(back))
	if !strings.Contains(said, `"login":"lan"`) || !strings.Contains(said, `"app":null`) {
		t.Errorf("the answer is %s", said)
	}
	f.expect(200, "POST", "/api/github/finish", address(f.connectAs(h, "olivia")))
	list := lan.expect(200, "GET", "/api/github/repositories?search=&page=1&refresh=1", "")
	if !strings.Contains(list, "lan/shop") || strings.Contains(list, "olivia") {
		t.Errorf("lan sees %s", list)
	}
	if got := lan.expect(400, "GET", "/api/github/branches?repository=olivia/secret", ""); strings.Contains(got, "main") {
		t.Errorf("lan sees %s", got)
	}
	branches := lan.expect(200, "GET", "/api/github/branches?repository=lan/shop", "")
	minh.expect(400, "GET", "/api/github/repositories", "")
	owners := f.expect(200, "GET", "/api/github", "")
	if !strings.Contains(owners, `"people":2`) || !strings.Contains(branches, `"names":["main"]`) {
		t.Errorf("%s, %s", owners, branches)
	}
	lan.expect(403, "DELETE", "/api/github/app", "")

	events := f.expect(200, "GET", "/api/events", "")
	if !strings.Contains(events, "Connected the GitHub account lan") || !strings.Contains(events, "Made the GitHub App") {
		t.Errorf("the events are %s", events)
	}
	for _, secret := range h.Secrets() {
		if strings.Contains(said+list+branches+owners+events, secret) {
			t.Errorf("an answer has %s", secret)
		}
	}
	f.expect(200, "DELETE", "/api/people/"+id, "")
	if n := h.People(); n != 1 {
		t.Errorf("%d tokens work after lan is gone", n)
	}
	f.expect(200, "DELETE", "/api/github", "")
	if got := f.expect(200, "DELETE", "/api/github/app", ""); !strings.Contains(got, "/settings/apps/kerness-test/advanced") {
		t.Errorf("the answer is %s", got)
	}
}

// What a person saves is read with their own account, so the parts that read have to learn who it is.
func TestAppsAndSitesLearnWhoChooses(t *testing.T) {
	f := newLoggedInServer(t)
	h := f.atHub()
	lan, _ := f.newMember("lan", `{"shop":"manage"}`)
	f.expect(200, "POST", "/api/github/finish", address(f.connectAs(h, "olivia")))
	chosen := map[string]error{}
	choose := func(ctx context.Context, repository string) error {
		_, err := f.server.GitHub.Choose(ctx, repository, nil, true)
		chosen[repository] = err
		return err
	}
	f.server.Apps = choosingApps{f.server.Apps, choose}
	f.server.StaticSites = choosingSites{f.server.StaticSites, choose}
	app := `{"repository":"olivia/secret","branch":"main","via":"github"}`
	f.expect(200, "PUT", "/api/projects/shop/app", app)
	if err, ok := chosen["olivia/secret"]; !ok || err != nil {
		t.Errorf("the owner: %v", err)
	}
	if got := lan.expect(400, "PUT", "/api/projects/shop/app", app); !strings.Contains(got, "Connect your GitHub account") {
		t.Errorf("without an account: %s", got)
	}
	lan.expect(200, "POST", "/api/github/finish", address(lan.connectAs(h, "lan")))
	lan.expect(400, "PUT", "/api/projects/shop/app", app)
	f.expect(200, "PUT", "/api/sites/blog", `{"repository":"olivia/secret","branch":"main","via":"github"}`)
	f.expect(400, "PUT", "/api/sites/blog", `{"repository":"lan/shop","branch":"main","via":"github"}`)
	f.expect(400, "PUT", "/api/projects/shop/app", `{"repository":"olivia/secret","branch":"main","via":"github","grants":{}}`)
}

type choosingApps struct {
	Apps
	choose func(ctx context.Context, repository string) error
}

func (a choosingApps) Save(ctx context.Context, _ string, c apps.Config, _ map[string]*string) error {
	return a.choose(ctx, c.Repository)
}

type choosingSites struct {
	StaticSites
	choose func(ctx context.Context, repository string) error
}

func (s choosingSites) Update(ctx context.Context, c sites.Config, _ map[string]*string) error {
	return s.choose(ctx, c.Repository)
}

func TestReturnFromGitHub(t *testing.T) {
	f := newServer(t)
	f.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, body := f.send(f.request("GET", "/github?code=a%26b&state=s&installation_id=7&x=<script>", ""))
	want := "/#github/return?" + url.Values{"code": {"a&b"}, "state": {"s"}}.Encode()
	if got := res.Header.Get("Location"); res.StatusCode != 303 || got != want || body != "" {
		t.Errorf("%d to %s, %q", res.StatusCode, got, body)
	}
	if policy := res.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "form-action 'self' https://github.com") {
		t.Error(policy)
	}
}

func TestReturnFromGitHubAtTheDoors(t *testing.T) {
	f := newDoorFixture(t)
	owner, dev, other := f.at(domains.OwnerDoor, homeAddress), f.at(domains.DevDoor, stranger), f.at(domains.OwnerDoor, stranger)
	const sent = "form-action 'self' https://github.com"
	if w := owner.send("GET", "/github?code=a&state=b", ""); w.Code != 303 || !strings.Contains(w.Header().Get("Content-Security-Policy"), sent) {
		t.Errorf("the owner: %d", w.Code)
	}
	if w := dev.send("GET", "/github?code=a&state=b", ""); w.Code != 303 || w.Header().Get("Location") != "/#github/return?code=a&state=b" || strings.Contains(w.Header().Get("Content-Security-Policy"), sent) {
		t.Errorf("a developer: %d to %s", w.Code, w.Header().Get("Location"))
	}
	if w := other.send("GET", "/github?code=a&state=b", ""); w.Code != 403 || w.Header().Get("Location") != "" {
		t.Errorf("a stranger: %d", w.Code)
	}
	if got, want := f.server.gitHubAddresses(), []string{github.Local, "https://" + ownerName + "/github", "https://" + devName + "/github"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%q", got)
	}
}
