package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/agentkeys"
	"vps-control/internal/apps"
	"vps-control/internal/domains"
	"vps-control/internal/project"
	"vps-control/internal/sites"
)

// openToKeys is written down a second time on purpose: whatever is added to agentRoutes has to be added here too, by
// somebody who has thought about what a stolen key could do with it.
var openToKeys = []string{
	"GET /api/key", "GET /api/projects", "POST /api/projects", "POST /api/detect", "POST /api/projects/{project}/state",
	"GET /api/projects/{project}/app", "PUT /api/projects/{project}/app", "PUT /api/projects/{project}/app/variables",
	"POST /api/projects/{project}/app/deploy", "GET /api/projects/{project}/app/log", "GET /api/projects/{project}/app/output",
	"PUT /api/projects/{project}/app/databases/{database}", "GET /api/projects/{project}/stats",
	"GET /api/sites", "POST /api/sites", "PUT /api/sites/{name}", "POST /api/sites/{name}/deploy", "GET /api/sites/{name}/log",
	// None of them publishes, deletes, or goes back to another version.
	"GET /api/functions", "POST /api/functions", "PUT /api/functions/{name}", "POST /api/functions/{name}/deploy", "GET /api/functions/{name}/env", "PUT /api/functions/{name}/env",
	"POST /api/functions/{name}/try", "GET /api/functions/{name}/log", "GET /api/functions/{name}/output", "GET /api/functions/{name}/stats",
}

type agentKey struct {
	Key  string
	Made agentkeys.Key
}

func keyBody(name, what, password string) string {
	return fmt.Sprintf(`{"name":%q,"days":30,"password":%q,%s}`, name, password, what)
}

func readKey(t *testing.T, answer string) agentKey {
	t.Helper()
	var k agentKey
	if err := json.Unmarshal([]byte(answer), &k); err != nil || !strings.HasPrefix(k.Key, agentkeys.Prefix) {
		t.Fatalf("no key in %s", answer)
	}
	return k
}

// agent makes a key and returns its user, who has the device of the person but no session.
func (f *fixture) agent(name, what, password string) (*fixture, agentKey) {
	f.t.Helper()
	k := readKey(f.t, f.expect(200, "POST", "/api/keys", keyBody(name, what, password)))
	other := *f
	other.key = ""
	other.client = &http.Client{Transport: withKey{f.client.Transport, k.Key}}
	return &other, k
}

type withKey struct {
	http.RoundTripper
	key string
}

func (t withKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.key)
	return t.RoundTripper.RoundTrip(r)
}

const everything = `"all":true,"mayCreate":true`

func TestWhatKeysCanDo(t *testing.T) {
	var open []string
	for _, r := range agentRoutes {
		open = append(open, r.pattern)
	}
	if want := slices.Sorted(slices.Values(openToKeys)); !slices.Equal(slices.Sorted(slices.Values(open)), want) {
		t.Fatalf("open to keys: %q\nwant %q", open, want)
	}
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"bank":"manage"}`)
	owners, _ := f.agent("of the owner", everything, password)
	lans, _ := lan.agent("of lan", `"all":true`, memberPassword)
	isThere := f.server.routes().routes
	for _, pattern := range openToKeys {
		if isThere[pattern] == nil {
			t.Errorf("%s does not exist", pattern)
		}
	}
	f.machine.actions = nil
	for _, r := range f.routes() {
		isOpen := slices.Contains(openToKeys, r.pattern)
		for who, agent := range map[string]*fixture{"the owner": owners, "lan": lans} {
			// The same path with an encoded letter must be no way around.
			for _, path := range []string{r.path, fmt.Sprintf("/%%%x%s", r.path[1], r.path[2:])} {
				res, body := agent.send(agent.request(r.method, path, "{}"))
				if !isOpen && (res.StatusCode != 403 || !strings.Contains(body, errNotForKeys.message)) {
					t.Errorf("a key of %s at %s = %d %s", who, r.pattern, res.StatusCode, body)
				}
				isLans := !strings.Contains(r.pattern, "/api/functions") && r.pattern != "POST /api/projects" && r.pattern != "POST /api/detect" && !strings.Contains(r.pattern, " /api/sites/") && r.pattern != "POST /api/sites"
				if isOpen && (isLans || who == "the owner") && (res.StatusCode == 401 || res.StatusCode == 403) {
					t.Errorf("a key of %s at %s = %d %s", who, r.pattern, res.StatusCode, body)
				}
			}
		}
		f.server.agents = agentGate{} // this is not about how often
	}
	for _, did := range f.machine.recorded() {
		if !slices.ContainsFunc([]string{"deploy app bank", "save app bank", "variables of app bank", "forget app \n", "deploy ipad", "update site ipad", "detect ", "function create ipad"}, func(may string) bool { return strings.HasPrefix(did, may) }) {
			t.Errorf("a key did %q", did)
		}
	}
	// What does not exist looks the same as what is not open.
	owners.says(403, "GET", "/api/no-such-route", "", errNotForKeys.message)
	owners.expect(403, "POST", "/ws/live", "")
}

func TestAKeyIsNoSession(t *testing.T) {
	f := newLoggedInServer(t)
	agent, k := f.agent("claude", everything, password)
	agent.expect(200, "GET", "/api/key", "")
	send := func(header string, withSession bool) int {
		r := f.request("GET", "/api/projects", "")
		r.Header.Set("Authorization", header)
		if !withSession {
			r.Header.Del(keyHeader)
		}
		res, _ := f.send(r)
		return res.StatusCode
	}
	for header, want := range map[string]int{
		"Bearer " + k.Key: 200, "bearer  " + k.Key: 200, "Bearer " + k.Key + "x": 401, "Bearer": 401, "Bearer " + k.Made.ID: 401,
	} {
		for _, withSession := range []bool{true, false} { // a wrong key does not fall back to the cookie
			if got := send(header, withSession); got != want {
				t.Errorf("%q = %d, want %d", header, got, want)
			}
		}
	}
	// The key is no half of a session, and a session no key.
	r := f.request("GET", "/api/projects", "")
	r.Header.Set(keyHeader, k.Key)
	if res, _ := f.send(r); res.StatusCode != 401 {
		t.Errorf("the key in place of that of the page = %d", res.StatusCode)
	}
	if got := send("Bearer "+f.key, true); got != 401 {
		t.Errorf("the key of the page as a key of an agent = %d", got)
	}
	// Another site cannot use a key by means of a browser that has none.
	r = agent.request("POST", "/api/projects/shop/app/deploy", "")
	r.Header.Set("Origin", "https://evil.example")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if res, _ := agent.send(r); res.StatusCode != 403 {
		t.Errorf("from another site = %d", res.StatusCode)
	}
}

func TestAKeyReachesItsProjectsOnly(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newDeveloper("lan", 3)
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	lan.expect(200, "POST", "/api/projects", newProject("other", 1, 1, 5))
	names := func(agent *fixture) string {
		var names []string
		list := agent.projectList()
		for _, p := range list.Projects {
			if p.CanPublish {
				t.Error("a key can publish")
			}
			names = append(names, p.Name)
		}
		if list.Capacity.CPU != 0 {
			t.Error("a key sees how large the VPS is")
		}
		return strings.Join(names, " ")
	}
	one, _ := lan.agent("one", `"projects":["app"],"mayCreate":true`, memberPassword)
	all, _ := lan.agent("all", `"all":true`, memberPassword)
	owners, _ := f.agent("owner", everything, password)
	if got := names(one) + "|" + names(all) + "|" + names(owners); got != "app|app other|bank blog shop" {
		t.Errorf("the keys see %s", got)
	}
	path := "/api/projects/%s/app"
	one.expect(200, "GET", fmt.Sprintf(path, "app"), "")
	one.expect(403, "GET", fmt.Sprintf(path, "other"), "")
	one.expect(403, "GET", fmt.Sprintf(path, "bank"), "")
	all.expect(200, "GET", fmt.Sprintf(path, "other"), "")
	owners.expect(200, "GET", fmt.Sprintf(path, "bank"), "")
	owners.expect(403, "GET", fmt.Sprintf(path, "app"), "") // the owner may, their agent not

	all.expect(403, "POST", "/api/projects", newProject("more", 1, 1, 5))
	one.expect(200, "POST", "/api/projects", newProject("made", 1, 1, 5))
	one.expect(200, "GET", fmt.Sprintf(path, "made"), "") // it gets what it makes
	one.says(400, "POST", "/api/projects", newProject("four", 1, 1, 5), "You can have 3 instances")
	lan.expect(200, "DELETE", "/api/projects/made", `{"confirm":"made"}`)
	lan.expect(200, "POST", "/api/projects", newProject("made", 1, 1, 5))
	one.expect(403, "GET", fmt.Sprintf(path, "made"), "") // another one of the same name

	for _, what := range []string{`"projects":["bank"]`, `"projects":["nothing"]`, `"projects":[]`} {
		lan.expect(400, "POST", "/api/keys", keyBody("new", what, memberPassword))
	}
	f.expect(400, "POST", "/api/keys", keyBody("new", `"projects":["app"]`, password))
	minh, _ := f.newMember("minh", `{"shop":"manage","blog":"view"}`)
	minh.expect(400, "POST", "/api/keys", keyBody("new", everything, memberPassword)) // cannot make projects
	minh.expect(400, "POST", "/api/keys", keyBody("new", `"projects":["blog"]`, memberPassword))
	minhs, _ := minh.agent("shop", `"all":true`, memberPassword)
	minhs.expect(200, "GET", fmt.Sprintf(path, "shop"), "")
	minhs.expect(403, "GET", fmt.Sprintf(path, "blog"), "") // to look is not enough for an app
}

// Whoever has a key could otherwise build a private repository next to a Dockerfile of theirs, and read it in the log.
func TestPrivateRepositoriesOfAPerson(t *testing.T) {
	f := newLoggedInServer(t)
	view := apps.View{Config: apps.Config{Repository: "lan/shop", Via: "github"}}
	f.server.Apps = &deployments{fakeApps{f.machine}, &view, new(int), apps.Ready}
	plain, _ := f.agent("plain", everything, password)
	trusted, _ := f.agent("trusted", everything+`,"mayReadGitHub":true`, password)
	app := func(repository, extra string) string {
		return fmt.Sprintf(`{"repository":%q,"branch":"main","folder":".","kind":"auto","port":3000,"via":"github","extra":[%s]}`, repository, extra)
	}
	site := `{"name":"new","repository":"lan/secret","branch":"main","output":".","via":"github"}`
	plain.says(403, "PUT", "/api/projects/shop/app", app("lan/secret", ""), errNoGitHub.message)
	plain.says(403, "PUT", "/api/projects/shop/app", app("lan/shop", `{"repository":"lan/secret","branch":"main","folder":"x","via":"github"}`), errNoGitHub.message)
	plain.says(403, "POST", "/api/sites", site, errNoGitHub.message)
	plain.says(403, "PUT", "/api/sites/docs", site, errNoGitHub.message)
	plain.expect(200, "PUT", "/api/projects/shop/app", app("Lan/shop", "")) // was chosen by the person
	trusted.expect(200, "PUT", "/api/projects/shop/app", app("lan/secret", ""))
	trusted.expect(200, "POST", "/api/sites", site)
}

func TestWhatAKeyLooksInto(t *testing.T) {
	f := newLoggedInServer(t)
	view := apps.View{Config: apps.Config{Repository: "lan/shop", Via: "github"}}
	f.server.Apps = &deployments{fakeApps{f.machine}, &view, new(int), apps.Ready}
	plain, _ := f.agent("plain", `"projects":["shop"]`, password)
	trusted, _ := f.agent("trusted", `"projects":["bank"],"mayReadGitHub":true`, password)
	f.machine.actions = nil
	const through = `{"repository":"lan/%s","branch":"main","via":"github"%s}`
	look := func(repository, more string) string { return fmt.Sprintf(through, repository, more) }
	plain.says(403, "POST", "/api/detect", look("secret", ""), errNoGitHub.message)
	plain.says(403, "POST", "/api/detect", look("secret", `,"project":"shop"`), errNoGitHub.message)
	plain.says(403, "POST", "/api/detect", look("shop", `,"project":"bank"`), errNotForKeys.message)
	plain.says(403, "POST", "/api/detect", `{"repository":"lan/shop","branch":"main","private":true,"project":"bank"}`, errNotForKeys.message)
	if did := f.machine.recorded(); len(did) != 0 {
		t.Errorf("did %q", did)
	}
	plain.expect(200, "POST", "/api/detect", look("shop", `,"project":"shop"`)) // was chosen by the person
	plain.expect(200, "POST", "/api/detect", `{"repository":"lan/open","branch":"main"}`)
	trusted.expect(200, "POST", "/api/detect", look("secret", ""))
}

func TestSitesOfAKey(t *testing.T) {
	f := newLoggedInServer(t)
	f.server.StaticSites = twoSites{fakeSites{f.machine}}
	lan, id := f.newDeveloper("lan", 3)
	if err := f.server.Accounts.GiveSite(id, "pages"); err != nil {
		t.Fatal(err)
	}
	names := func(agent *fixture) string {
		var list []siteView
		if err := json.Unmarshal([]byte(agent.expect(200, "GET", "/api/sites", "")), &list); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, one := range list {
			if one.CanPublish {
				t.Error("a key can publish")
			}
			names = append(names, one.Name)
		}
		return strings.Join(names, " ")
	}
	lans, _ := lan.agent("one", `"projects":["pages"],"mayCreate":true`, memberPassword)
	other, _ := lan.agent("new", `"mayCreate":true`, memberPassword)
	owners, _ := f.agent("owner", everything, password)
	if got := names(lans) + "|" + names(other) + "|" + names(owners); got != "pages||docs" {
		t.Errorf("the keys see %s", got)
	}
	body := `{"repository":"a/b","branch":"main","output":"."}`
	f.machine.actions = nil
	lans.expect(200, "PUT", "/api/sites/pages", body) // without the variable that it has, which stays
	other.expect(403, "PUT", "/api/sites/pages", body)
	owners.expect(403, "PUT", "/api/sites/pages", body)
	lans.expect(403, "POST", "/api/sites/docs/deploy", "")
	owners.expect(200, "POST", "/api/sites/docs/deploy", "")
	lans.expect(403, "PUT", "/api/sites/pages/public", "")
	if got, want := f.machine.recorded(), []string{"update site pages 1\n", "deploy docs\n"}; !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	other.expect(200, "POST", "/api/sites", `{"name":"made","repository":"a/b","branch":"main","output":"."}`)
	other.expect(200, "POST", "/api/sites/made/deploy", "")
}

// twoSites have a variable each.
type twoSites struct{ fakeSites }

func (twoSites) List() []sites.View {
	return []sites.View{{Config: sites.Config{Name: "docs"}, Env: []string{"A"}}, {Config: sites.Config{Name: "pages"}, Env: []string{"A"}}}
}
func (f twoSites) Update(_ context.Context, c sites.Config, env map[string]*string) error {
	return f.record("update site", c.Name, len(env))
}

func TestWhatAKeyDoes(t *testing.T) {
	f := newLoggedInServer(t)
	agent, _ := f.agent("claude", everything, password)
	f.machine.actions = nil
	agent.expect(200, "PUT", "/api/projects/shop/app", `{"repository":"a/b","branch":"main","private":false,"folder":".","kind":"auto","port":3000,"follow":true,"env":{"NEW":"1"}}`)
	agent.expect(200, "PUT", "/api/projects/shop/app/variables", `{"env":{"TOKEN":"secret"}}`)
	agent.expect(200, "PUT", "/api/projects/shop/app/databases/redis", "")
	agent.expect(200, "POST", "/api/projects/shop/state", `{"verb":"restart"}`)
	agent.expect(400, "POST", "/api/projects/shop/state", `{"verb":"stop"}`)
	want := []string{"save app shop a/b 2\n", "variables of app shop 1\n", "database shop redis\n", "restart shop\n"} // API_KEY was there, and stays
	if got := f.machine.recorded(); !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	// Errors about the VPS are for the owner, not for their agent.
	bad := `{"repository":"a/b","branch":"secret","folder":".","kind":"auto","port":3000}`
	f.says(502, "PUT", "/api/projects/shop/app", bad, "/var/lib/incus")
	if got := agent.expect(502, "PUT", "/api/projects/shop/app", bad); strings.Contains(got, "incus") {
		t.Errorf("an agent reads %s", got)
	}
	r := agent.request("GET", "/api/projects/shop/app/output", "")
	r.Header.Set("Accept", "text/plain")
	if res, body := agent.send(r); body != "output of shop" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("as text: %q %v", body, res.Header)
	}
	var events []struct{ Message, Person string }
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/events?person=owner", "")), &events); err != nil {
		t.Fatal(err)
	}
	for _, message := range []string{"Key claude: Change the app of instance shop", "Key claude: Set variables of the app of instance shop", "Key claude: Add a database to instance shop", "Key claude: Restart instance shop"} {
		if !slices.ContainsFunc(events, func(e struct{ Message, Person string }) bool { return e.Message == message }) {
			t.Errorf("no event %q in %v", message, events)
		}
	}
	if raw := fmt.Sprint(events); strings.Contains(raw, "secret\"") || strings.Contains(raw, agentkeys.Prefix) {
		t.Errorf("a secret in the events: %s", raw)
	}
}

func TestMakingAndTakingBackKeys(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage"}`)
	lan.expect(400, "POST", "/api/keys", keyBody("claude", `"all":true`, "wrong password"))
	agent, k := lan.agent("claude", `"all":true`, memberPassword)
	if list := lan.expect(200, "GET", "/api/keys", ""); !strings.Contains(list, k.Made.ID) || strings.Contains(list, k.Key) || strings.Contains(list, "hash") {
		t.Errorf("the list: %s", list)
	}
	if list := f.expect(200, "GET", "/api/keys", ""); list != "[]\n" {
		t.Errorf("the owner has %s", list)
	}
	f.expect(400, "DELETE", "/api/keys/"+k.Made.ID, "") // of somebody else
	agent.expect(200, "GET", "/api/key", "")
	lan.expect(200, "DELETE", "/api/keys/"+k.Made.ID, "")
	agent.expect(401, "GET", "/api/key", "")
	f.expect(400, "GET", "/api/key", "") // for keys only
	if !f.hasEvent("Made the key claude for an agent") || !f.hasEvent("Deleted the key claude for an agent") {
		t.Error("no events about the key")
	}
}

func TestKeysEndWithTheirPerson(t *testing.T) {
	for name, change := range map[string]func(f, lan *fixture, id string){
		"disabled": func(f, _ *fixture, id string) {
			f.expect(200, "PUT", "/api/people/"+id+"/state", `{"disabled":true}`)
			f.expect(200, "PUT", "/api/people/"+id+"/state", `{"disabled":false}`) // it does not come back
		},
		"removed":        func(f, _ *fixture, id string) { f.expect(200, "DELETE", "/api/people/"+id, "") },
		"password reset": func(f, _ *fixture, id string) { f.expect(200, "POST", "/api/people/"+id+"/password", "") },
		"signed out":     func(f, _ *fixture, id string) { f.expect(200, "POST", "/api/people/"+id+"/sign-out", "") },
		"new password": func(_, lan *fixture, _ string) {
			lan.expect(200, "PUT", "/api/me/password", fmt.Sprintf(`{"current":%q,"password":"another long password"}`, memberPassword))
		},
		"right taken": func(f, _ *fixture, id string) { f.expect(200, "PUT", "/api/people/"+id+"/rights", `{}`) },
		"deleted": func(_, lan *fixture, _ string) {
			lan.expect(200, "DELETE", "/api/keys/"+lan.server.AgentKeys.Of(lan.visitorID())[0].ID, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLoggedInServer(t)
			lan, id := f.newMember("lan", `{"shop":"manage"}`)
			_, k := lan.agent("claude", `"all":true`, memberPassword)
			_, owners := f.agent("mine", `"all":true`, password)
			// Requests that are being answered end too.
			rt := f.server.newRouter()
			begun, ended := make(chan struct{}, 2), make(chan string, 2)
			rt.handle("GET /api/projects/{project}/app", manager, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				begun <- struct{}{}
				select {
				case <-r.Context().Done():
					ended <- visitor(r).Name
				case <-t.Context().Done():
				}
			}))
			ask := func(key, from string) {
				r := httptest.NewRequest("GET", "/api/projects/shop/app", nil).WithContext(t.Context())
				r.RemoteAddr = from
				r.Header.Set("Authorization", "Bearer "+key)
				rt.mux.ServeHTTP(httptest.NewRecorder(), r)
			}
			f.network.mu.Lock()
			f.network.callers["10.213.77.9:1"] = f.network.callerOf("lan-pc")
			f.network.mu.Unlock()
			go ask(k.Key, "10.213.77.9:1")
			go ask(owners.Key, "10.213.77.2:1")
			<-begun
			<-begun
			change(f, lan, id)
			select {
			case who := <-ended:
				if who != "lan" {
					t.Errorf("the request of %s ended", who)
				}
			case <-time.After(10 * time.Second):
				t.Error("the request goes on")
			}
			select {
			case who := <-ended:
				t.Errorf("the request of %s ended too", who)
			default:
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/api/projects/shop/app", nil)
			r.RemoteAddr = "10.213.77.9:1"
			r.Header.Set("Authorization", "Bearer "+k.Key)
			if rt.mux.ServeHTTP(w, r); w.Code != 401 && w.Code != 403 {
				t.Errorf("the key still works: %d", w.Code)
			}
		})
	}
}

func (f *fixture) visitorID() string {
	f.t.Helper()
	for _, p := range f.server.Accounts.People() {
		if p.Name == "lan" {
			return p.ID
		}
	}
	return ""
}

// callerOf needs the lock.
func (n *fakeNetwork) callerOf(device string) (found struct {
	Device string
	Person string
	Agent  bool
}) {
	for _, d := range n.devices {
		if d.Name == device {
			found.Device, found.Person = d.Name, d.Person
		}
	}
	return found
}

func TestARequestEndsWithItsKey(t *testing.T) {
	f := newHandler(t)
	key := agentkeys.Key{ID: "k-1", Until: time.Now().Add(50 * time.Millisecond).UnixMilli()}
	r := httptest.NewRequest("GET", "/", nil)
	r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, session{agent: &key}))
	f.server.asAgent(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
			t.Error("the request goes on")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
}

// A key works on the devices of its person only, and at their door.
func TestWhereAKeyWorks(t *testing.T) {
	f := newDoorFixture(t)
	lan, _, _ := f.newDeveloper("lan", stranger)
	lans := readKey(t, lan.expect(200, "POST", "/api/keys", keyBody("claude", `"mayCreate":false,"all":true`, memberPassword)))
	owners := readKey(t, f.do(200, "POST", "/api/keys", keyBody("claude", everything, password)))
	ask := func(b *browser, key, path string) *httptest.ResponseRecorder {
		r, w := b.request("GET", path, ""), httptest.NewRecorder()
		r.Header.Del(keyHeader)
		r.Header.Set("Authorization", "Bearer "+key)
		b.door.ServeHTTP(w, r)
		return w
	}
	dev, own, away := f.at(domains.DevDoor, "192.0.2.50"), f.at(domains.OwnerDoor, homeAddress), f.at(domains.OwnerDoor, stranger)
	for _, tc := range []struct {
		name string
		at   *browser
		key  string
		want int
	}{
		{"a developer at dev", dev, lans.Key, 200}, {"a developer at the door of the owner", own, lans.Key, 401}, {"the owner at dev", dev, owners.Key, 401},
		{"the owner at their door", own, owners.Key, 200}, {"the owner from an address that is not allowed", away, owners.Key, 403},
	} {
		if w := ask(tc.at, tc.key, "/api/key"); w.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", tc.name, w.Code, w.Body, tc.want)
		}
	}
	if w := ask(dev, lans.Key, "/api/projects"); w.Header().Get("Cloudflare-CDN-Cache-Control") != "no-store" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cloudflare may keep the answer: %v", w.Header())
	}
	// The key of a member on the device of the owner.
	r := f.request("GET", "/api/key", "")
	r.Header.Set("Authorization", "Bearer "+lans.Key)
	if res, _ := f.send(r); res.StatusCode != 401 {
		t.Errorf("on the device of somebody else = %d", res.StatusCode)
	}

	// Strangers get a few words without a route in them, and no guide.
	hint := dev.expect(200, "GET", "/agents.md", "")
	if strings.Contains(hint, "/api/") || !strings.Contains(hint, "https://"+devName+"/agents.md") {
		t.Errorf("a stranger reads %s", hint)
	}
	if got := dev.expect(200, "GET", "/llms.txt", ""); strings.Contains(got, "/api/") {
		t.Errorf("a stranger reads %s", got)
	}
	dev.expect(401, "GET", "/kerness-deploy.sh", "")
	away.expect(403, "GET", "/agents.md", "")
	if w := ask(dev, "krn_WRONG", "/agents.md"); w.Code != 401 {
		t.Errorf("the guide with a wrong key = %d", w.Code)
	}
	if w := ask(dev, lans.Key, "/agents.md"); w.Code != 200 || !strings.Contains(w.Body.String(), "KERNESS_URL=https://"+devName) || strings.Contains(w.Body.String(), lans.Key) {
		t.Errorf("the guide: %d %s", w.Code, w.Body)
	}

	// Without the second step, the door is closed for the key as well.
	f.do(200, "DELETE", "/api/people/"+f.idOf("lan")+"/second-step", "")
	if w := ask(dev, lans.Key, "/api/key"); w.Code != 401 {
		t.Errorf("without a second step = %d", w.Code)
	}
}

func (f *doorFixture) idOf(name string) string {
	for _, p := range f.server.Accounts.People() {
		if p.Name == name {
			return p.ID
		}
	}
	return ""
}

func TestTooManyRequestsLockNobodyOut(t *testing.T) {
	f := newLoggedInServer(t)
	good, _ := f.agent("good", `"all":true`, password)
	busy, _ := f.agent("busy", `"all":true`, password)
	wrong := *good
	wrong.client = &http.Client{Transport: withKey{f.client.Transport, "krn_WRONG"}}
	for range maxWrongKeys {
		wrong.expect(401, "GET", "/api/key", "")
	}
	wrong.expect(429, "GET", "/api/key", "")
	wrong.expect(429, "GET", "/agents.md", "")
	good.expect(200, "GET", "/api/key", "")
	f.expect(200, "GET", "/api/me", "")
	f.expect(200, "POST", "/api/login", loginBody(password))
	for range maxOfKey {
		busy.expect(200, "GET", "/api/key", "")
	}
	busy.expect(429, "GET", "/api/key", "")
	good.expect(200, "GET", "/api/key", "")
}

var (
	callInGuide    = regexp.MustCompile("(?m)^kerness (GET|POST|PUT|DELETE) (\\S+)(?: (.+))?$")
	patternInGuide = regexp.MustCompile("`(GET|POST|PUT|DELETE) (/[^`]*)`")
)

// Every call in the guide exists, is open to keys and accepts what the guide sends, and every open route has an example.
func TestTheGuideIsRight(t *testing.T) {
	f := newLoggedInServer(t)
	agent, k := f.agent("claude", everything, password)
	f.machine.moreProjects = []string{"my-app"}
	guide := agent.expect(200, "GET", "/agents.md", "")
	if strings.Contains(guide, k.Key) || strings.Contains(guide, "{{") || strings.Contains(guide, "<no value>") || !strings.Contains(guide, "can read its variables") || !strings.Contains(guide, `"claude"`) {
		t.Errorf("the guide: %s", guide)
	}
	mux, tried := f.server.routes().mux, map[string]bool{}
	for _, call := range callInGuide.FindAllStringSubmatch(guide, -1) {
		method, path, body := call[1], strings.Trim(call[2], "'"), strings.Trim(call[3], "'\"")
		if strings.HasPrefix(body, "@") {
			body = `{"env":{"A":"b"}}`
		}
		path = strings.Replace(path, "/api/sites/my-site", "/api/sites/docs", 1)
		if strings.HasSuffix(path, "/databases/postgres") {
			path = strings.Replace(path, "postgres", "redis", 1) // the only one that the test knows
		}
		if method == "POST" && path == "/api/projects" {
			body = strings.Replace(body, "my-app", "my-new-app", 1)
		}
		_, pattern := mux.Handler(httptest.NewRequest(method, path, nil))
		if !slices.Contains(openToKeys, pattern) {
			t.Errorf("%s %s in the guide is not open to keys, but %q", method, path, pattern)
		}
		tried[pattern] = true
		agent.expect(200, method, path, body)
	}
	for _, pattern := range openToKeys {
		if !tried[pattern] {
			t.Errorf("the guide has no example of %s", pattern)
		}
		if !strings.Contains(guide, "| `"+pattern+"` |") {
			t.Errorf("the guide does not list %s", pattern)
		}
	}
	for _, m := range patternInGuide.FindAllStringSubmatch(guide, -1) {
		if !slices.Contains(openToKeys, m[1]+" "+m[2]) {
			t.Errorf("the guide names %s %s", m[1], m[2])
		}
	}
	// A person can read it too, with the session of the page.
	if got := f.expect(200, "GET", "/agents.md", ""); strings.Contains(got, "Your key") {
		t.Errorf("a person reads about a key: %s", got)
	}
	lan, _ := f.newDeveloper("lan", 2)
	lans, _ := lan.agent("new", `"mayCreate":true`, memberPassword)
	if got := lans.expect(200, "GET", "/agents.md", ""); !strings.Contains(got, "Instances: none yet") || !strings.Contains(got, "2 instances, 4 CPU cores") {
		t.Errorf("a developer reads %s", got)
	}
}

// deployments are those of an app that gets one step further with each look.
type deployments struct {
	fakeApps
	view  *apps.View
	looks *int
	ends  apps.State
}

func (d deployments) Get(string) apps.View {
	v := *d.view
	v.Deployments = slices.Clone(v.Deployments)
	if len(v.Deployments) > 0 && v.Deployments[0].State == apps.Building {
		if *d.looks++; *d.looks > 2 {
			d.view.Deployments[0].State = d.ends
		}
	}
	return v
}
func (d deployments) add() {
	*d.looks = 0
	n := len(d.view.Deployments) + 1
	d.view.Deployments = append([]apps.Deployment{{Number: n, Version: n, State: apps.Building, Message: `Fix {"state":"ready"} "in }`, Error: ""}}, d.view.Deployments...)
}
func (d deployments) Save(_ context.Context, _ string, c apps.Config, _ map[string]*string) error {
	d.view.Config = c
	if c.Private {
		d.view.Key = "ssh-ed25519 AAAA test"
		return nil
	}
	d.add()
	return nil
}
func (d deployments) Deploy(context.Context, string) error { d.add(); return nil }
func (d deployments) Log(_ string, n int) (string, error) {
	return strings.Repeat("a \"line\" of the log\n", 1+*d.looks), nil
}

// runningProjects says that all of them run.
type runningProjects struct{ fakeProjects }

func (f runningProjects) List(ctx context.Context) (project.List, error) {
	list, err := f.fakeProjects.List(ctx)
	for i := range list.Projects {
		list.Projects[i].State = "running"
	}
	return list, err
}

func TestTheScript(t *testing.T) {
	for _, program := range []string{"sh", "git", "curl", "awk"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Skipf("needs %s", program)
		}
	}
	f := newHandler(t)
	srv := httptest.NewServer(f.handler)
	defer srv.Close()
	f.url, f.client = strings.Replace(srv.URL, "127.0.0.1", "localhost", 1), srv.Client()
	f.network.host = strings.TrimPrefix(f.url, "http://")
	key, secret, err := f.server.AgentKeys.Make(agentkeys.Key{Name: "script", Person: accounts.Owner, All: true, MayCreate: true}, 7)
	if err != nil {
		t.Fatal(err)
	}
	app := deployments{fakeApps{f.machine}, &apps.View{}, new(int), apps.Ready}
	f.server.Apps, f.server.Projects = &app, runningProjects{fakeProjects{f.machine}}

	folder := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", folder}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("remote", "add", "origin", "git@github.com:Someone/web.git")
	run := func(want int, args ...string) string {
		t.Helper()
		c := exec.Command("sh", append([]string{"-s", "--"}, args...)...)
		c.Dir, c.Stdin = folder, strings.NewReader(deployScript)
		c.Env = append(c.Environ(), "KERNESS_URL="+f.url, "KERNESS_KEY="+secret, "KERNESS_PAUSE=0.1")
		out, err := c.CombinedOutput()
		if c.ProcessState == nil || c.ProcessState.ExitCode() != want {
			t.Errorf("%v: %v, want %d\n%s", args, err, want, out)
		}
		if strings.Contains(string(out), secret) {
			t.Errorf("the key is in the output: %s", out)
		}
		return string(out)
	}
	f.machine.actions = nil
	out := run(0, "my-app", "--port", "8080")
	if !strings.Contains(out, "Making the instance my-app") || !strings.Contains(out, "Deployment 1 of my-app runs") || strings.Count(out, `a "line" of the log`) != 1+*app.looks {
		t.Errorf("the first time: %s", out)
	}
	if c := app.view.Config; c.Repository != "Someone/web" || c.Branch != "main" || c.Port != 8080 || !c.Follow || c.Private {
		t.Errorf("connected %+v", c)
	}
	if got := f.machine.recorded(); got[len(got)-1] != "create my-app ubuntu/26.04 {1 2 10}\n" {
		t.Errorf("did %q", got)
	}
	app.ends = apps.Failed
	if out := run(1, "my-app"); !strings.Contains(out, "Deployment 2 of my-app failed") || strings.Contains(out, "Making") {
		t.Errorf("a deployment that fails: %s", out)
	}
	git("remote", "set-url", "origin", "https://token@github.com/someone/else/")
	if out := run(1, "my-app"); !strings.Contains(out, "runs Someone/web") {
		t.Errorf("another repository: %s", out)
	}
	*app.view = apps.View{}
	if out := run(3, "my-app", "--private"); !strings.Contains(out, "https://github.com/someone/else/settings/keys/new") || !strings.Contains(out, "ssh-ed25519 AAAA test") {
		t.Errorf("a private repository: %s", out)
	}
	if out := run(0, "api", "GET", "/api/key"); !strings.Contains(out, `"name":"script"`) {
		t.Errorf("one call: %s", out)
	}
	if out := run(1, "api", "DELETE", "/api/projects/shop", `{"confirm":"shop"}`); !strings.Contains(out, "This key may not do this") || !strings.Contains(out, "403") {
		t.Errorf("a call that is refused: %s", out)
	}
	run(2)
	run(2, "my-app", "--nothing", "x")
	run(2, "my-app", "--branch", `a","private":true,"x":"`)
	run(2, "Bad Name")
	for _, address := range []string{"http://example.com", "http://localhost:x@example.com", "https://dev.example.com@evil.example", "http://10.213.77.1.example.com", ""} {
		c := exec.Command("sh", "-s", "--", "api", "GET", "/")
		c.Stdin, c.Env = strings.NewReader(deployScript), append(c.Environ(), "KERNESS_URL="+address, "KERNESS_KEY="+secret)
		if out, _ := c.CombinedOutput(); c.ProcessState.ExitCode() != 2 {
			t.Errorf("sends the key to %q: %s", address, out)
		}
	}
	git("remote", "set-url", "origin", "https://gitlab.com/someone/web")
	run(2, "my-app")
	if _, err := f.server.AgentKeys.Remove(accounts.Owner, key.ID); err != nil {
		t.Fatal(err)
	}
	git("remote", "set-url", "origin", "https://github.com/someone/web")
	if out := run(1, "my-app"); !strings.Contains(out, "This key does not work") {
		t.Errorf("without a key: %s", out)
	}
}
