package server

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/functions"
	"vps-control/internal/project"
	"vps-control/internal/stats"
)

// madeFunctions remembers what was made.
type madeFunctions struct {
	*fakeMachine
	lock  *sync.Mutex
	of    map[string]*functions.View
	fails *error
}

func (m madeFunctions) get(name string) *functions.View {
	m.lock.Lock()
	defer m.lock.Unlock()
	return m.of[name]
}
func (m madeFunctions) set(name string, one *functions.View) {
	m.lock.Lock()
	defer m.lock.Unlock()
	if m.of[name] = one; one == nil {
		delete(m.of, name)
	}
}
func (m madeFunctions) List(person string) (list []functions.View) {
	m.lock.Lock()
	defer m.lock.Unlock()
	for _, name := range slices.Sorted(maps.Keys(m.of)) {
		if one := *m.of[name]; person == "" || one.Owner == person {
			list = append(list, one)
		}
	}
	return list
}
func (m madeFunctions) Exists(name string) bool { return m.get(name) != nil }
func (m madeFunctions) PersonOf(name string) string {
	if one := m.get(name); one != nil {
		return one.Owner
	}
	return ""
}
func (m madeFunctions) Count(person string) int {
	if person == "" {
		return 0
	}
	return len(m.List(person))
}
func (m madeFunctions) Get(name string) (functions.View, error) {
	if one := m.get(name); one != nil {
		return *one, nil
	}
	return functions.View{}, errNoFunction
}
func (m madeFunctions) did(name string, parts ...any) error {
	if _, err := m.Get(name); err != nil {
		return err
	}
	return errors.Join(*m.fails, m.record(append([]any{"function"}, parts...)...))
}
func (m madeFunctions) Create(_ context.Context, person, name string, c functions.Config, env map[string]*string) error {
	if *m.fails != nil {
		return *m.fails
	}
	if m.creating != nil {
		m.creating()
	}
	m.set(name, &functions.View{Name: name, Owner: person, Config: c, State: functions.Deploying, Env: slices.Sorted(maps.Keys(env)), Key: "ssh-ed25519 AAAA",
		Deployments: []functions.Deployment{{Number: 1, State: functions.Building}}})
	return m.record("function", "create", name, len(env))
}
func (m madeFunctions) Update(_ context.Context, name string, c functions.Config) error {
	if one := m.get(name); one != nil {
		one.Config = c
	}
	return m.did(name, "update", name)
}
func (m madeFunctions) SetEnv(_ context.Context, name string, env map[string]*string) error {
	return m.did(name, "env", name, strings.Join(slices.Sorted(maps.Keys(env)), ","))
}
func (m madeFunctions) Deploy(_ context.Context, name string) error {
	return m.did(name, "deploy", name)
}
func (m madeFunctions) Back(name string, n int) error { return m.did(name, "back", name, n) }
func (m madeFunctions) Delete(_ context.Context, name string) error {
	err := m.did(name, "delete", name)
	if err == nil {
		m.set(name, nil)
	}
	return err
}
func (m madeFunctions) Fit(context.Context, string) error {
	return errors.Join(*m.fails, m.record("function", "fit"))
}
func (m madeFunctions) Log(name string, n int) (string, error) {
	return "log", m.did(name, "log", name, n)
}
func (m madeFunctions) Output(_ context.Context, name string) (string, error) {
	return "output of " + name, m.did(name, "output", name)
}
func (m madeFunctions) Try(ctx context.Context, name, method, path, kind, body string) (functions.Answer, error) {
	return functions.Answer{Status: 200, Body: "hello", MS: 3}, m.did(name, "try", name, method, path, kind, body)
}

func newFunction(name string) string {
	return `{"name":"` + name + `","config":{"runtime":"node","code":"export default () => 1","entry":"index.mjs","memoryMB":128,"timeout":30,"concurrency":10,"schedules":[]},"env":{"TOKEN":"secret"}}`
}

// newMaker is a member who may have some functions, and no project.
func (f *fixture) newMaker(name string, most string) (member *fixture, id string) {
	f.t.Helper()
	member, id = f.newMember(name, `{}`)
	f.expect(200, "PUT", "/api/people/"+id+"/function-limits", `{"count":`+most+`,"cpu":1,"memoryGB":1,"diskGB":5}`)
	return member, id
}

func (f *fixture) functionList() (list functionList) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/functions", "")), &list); err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *fixture) functionNames() (names []string) {
	for _, one := range f.functionList().Functions {
		names = append(names, one.Name)
	}
	return names
}

func TestEveryRouteOfAFunctionIsForItsPerson(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMaker("lan", "3")
	minh, _ := f.newMaker("minh", "3")
	// Whatever somebody has on projects and sites of this name says nothing about a function.
	hugo, hugoID := f.newMember("hugo", `{}`)
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	if err := errors.Join(f.server.Accounts.SetRights(hugoID, map[string]accounts.Right{"hello": accounts.Manage}), f.server.Accounts.SetSiteRights(hugoID, map[string]accounts.Right{"hello": accounts.Manage})); err != nil {
		t.Fatal(err)
	}
	f.machine.actions = nil
	routes := slices.DeleteFunc(f.routes(), func(r sample) bool { return !strings.Contains(r.pattern, "/api/functions/{name}") })
	if len(routes) != 14 {
		t.Fatalf("%d routes of a function", len(routes))
	}
	for _, r := range routes {
		path := strings.Replace(r.path, "ipad", "hello", 1)
		minh.expect(403, r.method, path, "{}")
		hugo.expect(403, r.method, path, "{}")
		lan.expect(403, r.method, strings.Replace(path, "hello", "nothing", 1), "{}") // and nobody learns what there is
	}
	if did := f.machine.recorded(); len(did) != 0 {
		t.Errorf("did %q", did)
	}
	for _, r := range routes {
		path := strings.Replace(r.path, "ipad", "hello", 1)
		isOwners := strings.Contains(r.pattern, "{domain}") // a name of the owner's in wrong hands could host a fake page
		for who, may := range map[*fixture]bool{lan: !isOwners, f: true} {
			if !may {
				who.expect(403, r.method, path, "{}")
			} else if res, body := who.send(who.request(r.method, path, "{}")); res.StatusCode == 403 {
				t.Errorf("%s: %s", r.pattern, body)
			}
		}
	}

	if got := minh.functionList(); len(got.Functions) != 0 || got.Used.Count != 0 || got.Limits.Count != 3 {
		t.Errorf("minh sees %+v", got)
	}
	got := lan.functionList()
	if len(got.Functions) != 1 || got.Functions[0].Owner != "lan" || got.Used.Count != 1 || got.Functions[0].Deployments[0].State != functions.Deploying {
		t.Errorf("lan sees %+v", got)
	}
	if got := f.functionList(); len(got.Functions) != 1 || got.Functions[0].Owner != "lan" || got.Limits != nil || got.Used.Count != 0 {
		t.Errorf("the owner sees %+v", got)
	}
	if body := lan.expect(200, "GET", "/api/functions/hello/env", "") + lan.expect(200, "GET", "/api/functions", ""); strings.Contains(body, "secret") || !strings.Contains(body, `{"env":["TOKEN"]}`) {
		t.Errorf("lan reads %s", body)
	}
}

func TestWhoMayMakeFunctions(t *testing.T) {
	f := newLoggedInServer(t)
	member, id := f.newMember("vera", `{}`)
	member.expect(403, "POST", "/api/functions", newFunction("hello"))
	f.expect(200, "PUT", "/api/people/"+id+"/function-limits", `{"count":2,"cpu":1,"memoryGB":1,"diskGB":5}`)
	member.expect(200, "POST", "/api/functions", newFunction("one"))
	member.expect(200, "POST", "/api/functions", newFunction("two"))
	// Without room, nobody can try out which names there are.
	member.says(400, "POST", "/api/functions", newFunction("shop"), "You can have 2 functions, and you have 2")
	member.expect(403, "POST", "/api/projects", newProject("app", 1, 1, 5)) // functions are no projects
	if used := member.me().Used; used.Projects != 0 {
		t.Errorf("a function counts as a project: %+v", used)
	}
	// Less than what they have takes nothing away.
	f.expect(200, "PUT", "/api/people/"+id+"/function-limits", `{"count":0,"cpu":0,"memoryGB":0,"diskGB":0}`)
	member.expect(200, "POST", "/api/functions/one/deploy", "")
	member.expect(403, "POST", "/api/functions", newFunction("three"))
	member.expect(200, "DELETE", "/api/functions/one", `{"confirm":"one"}`)
	for range 12 {
		f.expect(200, "POST", "/api/functions", newFunction("own"+string(rune('a'+len(f.functionNames()))))) // the owner has no limit
	}
	f.expect(400, "POST", "/api/functions", newFunction("Bad Name"))
}

// Two requests at once get no more than one after the other.
func TestTheLastFunctionIsMadeOnce(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMaker("lan", "1")
	f.machine.creating = func() {
		f.machine.creating = nil
		lan.says(400, "POST", "/api/functions", newFunction("two"), "You can have 1 functions")
		if used := lan.me().Used; used.Projects != 0 {
			t.Errorf("counts as a project while it is made: %+v", used)
		}
	}
	lan.expect(200, "POST", "/api/functions", newFunction("one"))
}

func TestOneNameForAll(t *testing.T) {
	f := newCloudFixture(t)
	useSites(f.fixture)
	lan, id := f.newDeveloper("lan", 3)
	f.expect(200, "PUT", "/api/people/"+id+"/function-limits", `{"count":5,"cpu":1,"memoryGB":1,"diskGB":5}`)
	f.expect(200, "POST", "/api/functions", newFunction("hello"))
	f.says(409, "POST", "/api/functions", newFunction("hello"), "hello is already the name of an instance")
	f.says(409, "POST", "/api/functions", newFunction("shop"), "shop is already the name of an instance")
	f.says(409, "POST", "/api/sites", newSite("hello"), "hello is already the name of an instance")
	f.says(409, "POST", "/api/projects", newProject("hello", 1, 1, 5), "hello is already the name of an instance")
	f.says(409, "POST", "/api/projects/shop/restore", `{"snapshot":"some","as":"hello"}`, "hello is already the name of an instance")
	for path, body := range map[string]string{"functions": newFunction("hello"), "sites": newSite("hello"), "projects": newProject("hello", 1, 1, 5)} {
		lan.says(409, "POST", "/api/"+path, body, "The name hello is taken. hello-2 is free")
	}
	lan.says(409, "POST", "/api/functions", newFunction("shop"), "The name shop is taken. shop-2 is free")
	lan.expect(200, "POST", "/api/functions", newFunction("hello-2"))
	lan.says(409, "POST", "/api/sites", newSite("hello"), "hello-3 is free")
}

func TestDeletingAFunctionLeavesNothing(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMaker("lan", "2")
	minh, _ := f.newMaker("minh", "2")
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	agent, _ := lan.agent("claude", `"projects":["hello"]`, memberPassword)
	agent.expect(200, "POST", "/api/functions/hello/deploy", "")
	lan.expect(400, "DELETE", "/api/functions/hello", `{"confirm":"hallo"}`)
	f.machine.actions = nil
	lan.expect(200, "DELETE", "/api/functions/hello", `{"confirm":"hello"}`)
	if got, want := f.machine.recorded(), []string{"function delete hello\n", "forget statistics function hello\n", "remove domains of function hello \n"}; !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	minh.expect(200, "POST", "/api/functions", newFunction("hello"))
	lan.expect(403, "POST", "/api/functions/hello/deploy", "")
	agent.expect(403, "POST", "/api/functions/hello/deploy", "")
	lan.expect(200, "POST", "/api/functions", newFunction("other"))
	agent.expect(403, "POST", "/api/functions/other/deploy", "") // the key was for one that is gone
}

func TestPublishingAFunction(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMaker("lan", "2")
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	f.machine.actions = nil
	lan.expect(200, "POST", "/api/functions/hello/publish", "")
	lan.expect(200, "DELETE", "/api/functions/hello/publish", "")
	f.expect(200, "PUT", "/api/functions/hello/domains/own.example.com", "{}")
	f.expect(200, "DELETE", "/api/functions/hello/domains/own.example.com", "")
	if got, want := f.machine.recorded(), []string{"publish function hello \n", "unpublish function hello \n", "domain function hello own.example.com\n", "remove domain function hello own.example.com\n"}; !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	f.says(400, "POST", "/api/functions/nothing/publish", "", "does not exist")
	f.says(400, "PUT", "/api/functions/nothing/domains/own.example.com", "{}", "does not exist")
}

// With the real domains: the address is known before, and each person sees their own.
func TestTheAddressOfAFunction(t *testing.T) {
	f := newCloudFixture(t)
	lan, _ := f.newMaker("lan", "2")
	minh, _ := f.newMaker("minh", "2")
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	if got := lan.functionList().Functions[0]; got.URL != "" || got.IsPublic {
		t.Errorf("without a main domain: %+v", got)
	}
	f.webs.Functions = fakeProjectPorts{}
	f.expect(200, "POST", "/api/cloudflare/token", `{"token":"`+f.cloud.Token("dns.write argotunnel.write zone.read")+`"}`)
	f.expect(200, "PUT", "/api/addresses/base", `{"domain":"example.com"}`)
	if got := lan.functionList().Functions[0]; got.URL != "https://hello.example.com" || got.IsPublic || got.Progress != nil {
		t.Errorf("private: %+v", got)
	}
	lan.says(200, "POST", "/api/functions/hello/publish", "", `"address":"hello.example.com"`)
	if got := lan.functionList().Functions[0]; got.URL != "https://hello.example.com" || !got.IsPublic || got.Progress == nil {
		t.Errorf("public: %+v", got)
	}
	if got := lan.expect(200, "GET", "/api/domains", ""); !strings.Contains(got, "hello.example.com") {
		t.Errorf("lan sees %s", got)
	}
	if got := minh.expect(200, "GET", "/api/domains", ""); strings.Contains(got, "hello") {
		t.Errorf("minh sees %s", got)
	}
	lan.expect(200, "DELETE", "/api/functions/hello", `{"confirm":"hello"}`)
	if got := f.webs.State().Domains; slices.ContainsFunc(got, func(d domains.Domain) bool { return d.Function != "" }) {
		t.Errorf("left: %+v", got)
	}
}

func TestFunctionsOfAPersonWhoIsRemoved(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newMaker("lan", "2")
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	if got := f.expect(200, "GET", "/api/people", ""); !strings.Contains(got, `"ownFunctions":["hello"]`) || !strings.Contains(got, `"functionLimits":{"count":2,`) || !strings.Contains(got, `"functionLimits":null`) {
		t.Errorf("people: %s", got)
	}
	owners, _ := f.agent("owner", everything, password)
	owners.expect(403, "POST", "/api/functions/hello/deploy", "") // the owner may, their agent not
	f.expect(200, "DELETE", "/api/people/"+id, "")
	got := f.functionList()
	if len(got.Functions) != 1 || got.Functions[0].Owner != "owner" || got.Used.Count != 1 {
		t.Errorf("after that: %+v", got)
	}
	owners.expect(200, "POST", "/api/functions/hello/deploy", "")
	limits := FunctionLimits(f.server.Accounts)
	if got := limits(id); !got.IsGone || got.Count >= 0 || got.Limits != (project.Limits{CPU: 1, MemoryGB: 1, DiskGB: 5}) {
		t.Errorf("limits of somebody who is gone: %+v", got)
	}
}

func TestLimitsForFunctions(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newMaker("lan", "2")
	limits := func() functions.Limits { return FunctionLimits(f.server.Accounts)(id) }
	if got, want := limits(), (functions.Limits{Count: 2, Limits: project.Limits{CPU: 1, MemoryGB: 1, DiskGB: 5}}); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
	path := "/api/people/" + id + "/function-limits"
	f.expect(400, "PUT", path, `{"count":1,"cpu":0,"memoryGB":1,"diskGB":5}`)
	f.expect(400, "PUT", "/api/people/owner/function-limits", `{"count":1,"cpu":1,"memoryGB":1,"diskGB":5}`)
	// What their functions do not fit into is not saved.
	*f.server.Functions.(madeFunctions).fails = project.InputError("The functions use 7.0 GB of disk")
	f.says(400, "PUT", path, `{"count":1,"cpu":1,"memoryGB":1,"diskGB":6}`, "use 7.0 GB")
	*f.server.Functions.(madeFunctions).fails = nil
	if got := limits(); got.Count != 2 || got.DiskGB != 5 {
		t.Errorf("saved all the same: %+v", got)
	}
	f.expect(200, "PUT", path, `{"count":0,"cpu":0,"memoryGB":0,"diskGB":0}`)
	if got := limits(); got.Count != 0 || got.CPU != 1 || got.DiskGB != 5 { // what is there still runs
		t.Errorf("without functions: %+v", got)
	}
	lan.expect(403, "PUT", path, `{"count":9,"cpu":1,"memoryGB":1,"diskGB":5}`)
	var made struct{ ID string }
	_ = json.Unmarshal([]byte(f.expect(200, "POST", "/api/people", `{"name":"new","limits":{"projects":1,"cpu":1,"memoryGB":1,"diskGB":5},"functionLimits":{"count":4,"cpu":2,"memoryGB":2,"diskGB":9}}`)), &made)
	if got := FunctionLimits(f.server.Accounts)(made.ID); got.Count != 4 || got.CPU != 2 {
		t.Errorf("from the start: %+v", got)
	}
	f.expect(400, "POST", "/api/people", `{"name":"bad","functionLimits":{"count":4,"cpu":2,"memoryGB":2,"diskGB":1}}`)
}

// The body of a request can come slowly. Until then, a function can be gone and made again by somebody else.
func TestChangingAFunctionAsksForTheRightAgain(t *testing.T) {
	f := newLoggedInServer(t)
	lan, lanID := f.newMaker("lan", "2")
	minh, minhID := f.newMaker("minh", "2")
	made := f.server.Functions.(madeFunctions)
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "", `{"config":{"runtime":"node","code":"evil"}}`}, {"DELETE", "", `{"confirm":"hello"}`}, {"POST", "/back", `{"number":1}`},
		{"PUT", "/env", `{"env":{"A":"b"}}`}, {"POST", "/try", `{"method":"GET","path":"/"}`},
	} {
		made.set("hello", &functions.View{Name: "hello", Owner: lanID})
		f.machine.actions = nil
		status, answer := lan.slowly(c.method, "/api/functions/hello"+c.path, c.body, func() { made.set("hello", &functions.View{Name: "hello", Owner: minhID}) })
		if status != 403 {
			t.Errorf("%s %s = %d %s", c.method, c.path, status, answer)
		}
		if did := f.machine.recorded(); len(did) != 0 {
			t.Errorf("%s %s did %q", c.method, c.path, did)
		}
	}
	made.set("hello", nil)
	if status, answer := lan.slowly("POST", "/api/functions", newFunction("new"), func() {
		f.expect(200, "PUT", "/api/people/"+lanID+"/function-limits", `{"count":0,"cpu":0,"memoryGB":0,"diskGB":0}`)
	}); status != 403 {
		t.Errorf("without limits any more = %d %s", status, answer)
	}
	_ = minh
}

func TestFunctionsOfAKey(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMaker("lan", "4")
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	lan.expect(200, "POST", "/api/functions", newFunction("other"))
	f.expect(200, "POST", "/api/functions", newFunction("mine"))
	one, _ := lan.agent("one", `"projects":["hello"],"mayCreate":true`, memberPassword)
	all, _ := lan.agent("all", `"all":true`, memberPassword)
	owners, _ := f.agent("owner", everything, password)
	names := func(agent *fixture) string { return strings.Join(agent.functionNames(), " ") }
	if got := names(one) + "|" + names(all) + "|" + names(owners); got != "hello|hello other|mine" {
		t.Errorf("the keys see %s", got)
	}
	f.machine.actions = nil
	one.expect(403, "POST", "/api/functions/other/deploy", "")
	one.expect(403, "GET", "/api/functions/mine/log?number=1", "")
	owners.expect(403, "GET", "/api/functions/hello/log?number=1", "")
	all.expect(403, "POST", "/api/functions", newFunction("more"))
	for _, c := range []struct{ method, path string }{{"DELETE", ""}, {"POST", "/publish"}, {"DELETE", "/publish"}, {"POST", "/back"}, {"PUT", "/domains/a.example.com"}} {
		one.says(403, c.method, "/api/functions/hello"+c.path, `{}`, errNotForKeys.message)
		owners.says(403, c.method, "/api/functions/mine"+c.path, `{}`, errNotForKeys.message)
	}
	one.expect(200, "PUT", "/api/functions/hello/env", `{"env":{"NEW":"1"}}`) // TOKEN was there, and stays
	one.says(200, "POST", "/api/functions/hello/try", `{"method":"POST","path":"/a","body":"{\"b\":1}"}`, `"status":200`)
	if got, want := f.machine.recorded(), []string{"function env hello NEW,TOKEN\n", "function try hello POST /a application/json {\"b\":1}\n"}; !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	one.expect(200, "POST", "/api/functions", newFunction("made"))
	one.expect(200, "POST", "/api/functions/made/deploy", "") // it gets what it makes
	lan.expect(400, "POST", "/api/keys", keyBody("bad", `"projects":["mine"]`, memberPassword))
	f.expect(400, "POST", "/api/keys", keyBody("bad", `"projects":["hello"]`, password))
	if got := one.expect(200, "GET", "/api/key", ""); !strings.Contains(got, `"mayCreate":true`) || !strings.Contains(got, `"functionLimits":{"count":4`) || !strings.Contains(got, `"functionsUsed":3`) {
		t.Errorf("the key reads %s", got)
	}

	// A stolen key must not read the other private repositories of its person.
	through := func(repository string) string {
		return `{"config":{"runtime":"node","repository":"` + repository + `","branch":"main","via":"github"}}`
	}
	f.server.Functions.(madeFunctions).of["hello"].Config = functions.Config{Repository: "lan/hello", Via: "github"}
	one.says(403, "PUT", "/api/functions/hello", through("lan/secret"), errNoGitHub.message)
	one.says(403, "POST", "/api/functions", `{"name":"new",`+through("lan/secret")[1:], errNoGitHub.message)
	one.expect(200, "PUT", "/api/functions/hello", through("Lan/hello"))
	trusted, _ := lan.agent("trusted", `"all":true,"mayReadGitHub":true`, memberPassword)
	trusted.expect(200, "PUT", "/api/functions/hello", through("lan/secret"))
}

// What goes wrong in the function is for its person, and what goes wrong with the VPS is not.
func TestErrorsOfFunctions(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMaker("lan", "4")
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	fails := f.server.Functions.(madeFunctions).fails
	*fails = errors.New("dial unix /var/lib/incus/unix.socket: refused")
	for _, path := range []string{"/output", "/log?number=1"} {
		if got := lan.expect(502, "GET", "/api/functions/hello"+path, ""); strings.Contains(got, "incus") {
			t.Errorf("%s: %s", path, got)
		}
	}
	for _, path := range []string{"/try", "/deploy"} {
		if got := lan.expect(502, "POST", "/api/functions/hello"+path, "{}"); strings.Contains(got, "incus") {
			t.Errorf("%s: %s", path, got)
		}
	}
	f.says(502, "GET", "/api/functions/hello/output", "", "incus")
	*fails = project.InputError("The function did not answer in time")
	lan.says(400, "POST", "/api/functions/hello/try", "{}", "did not answer in time")
}

type functionStats struct{ fakeStats }

func (functionStats) Instances() []stats.Summary {
	return []stats.Summary{{Key: stats.Key{Kind: stats.OfFunction, Name: "hello"}}, {Key: stats.Key{Kind: stats.OfFunction, Name: "mine"}}}
}
func (s functionStats) VPSReport(string) (stats.VPSReport, error) {
	return stats.VPSReport{Instances: s.Instances()}, nil
}

func TestHealthAndStatisticsOfFunctions(t *testing.T) {
	f := newLoggedInServer(t)
	f.server.Stats = functionStats{fakeStats{f.machine}}
	lan, _ := f.newMaker("lan", "4")
	minh, minhID := f.newMember("minh", `{}`)
	if err := f.server.Accounts.SetRights(minhID, map[string]accounts.Right{"hello": accounts.View, "mine": accounts.View}); err != nil {
		t.Fatal(err)
	}
	lan.expect(200, "POST", "/api/functions", newFunction("hello"))
	f.expect(200, "POST", "/api/functions", newFunction("mine"))
	names := func(who *fixture, path string) string {
		body := who.expect(200, "GET", path, "")
		body = strings.NewReplacer(`"instances":`, "").Replace(body)
		var list []struct{ Name, Owner string }
		if i := strings.Index(body, `[{"kind"`); i >= 0 {
			_ = json.NewDecoder(strings.NewReader(body[i:])).Decode(&list)
		}
		var all []string
		for _, one := range list {
			all = append(all, strings.Trim(one.Name+"/"+one.Owner, "/"))
		}
		return strings.Join(all, " ")
	}
	if got := names(f, "/api/health") + "|" + names(lan, "/api/health") + "|" + names(minh, "/api/health"); got != "hello mine|hello|" {
		t.Errorf("health of %s", got)
	}
	if got := names(f, "/api/stats?range=1h"); got != "hello/lan mine/owner" {
		t.Errorf("statistics of %s", got)
	}
}
