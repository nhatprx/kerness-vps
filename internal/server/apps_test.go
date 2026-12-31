package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/apps"
	"vps-control/internal/deploykey"
	"vps-control/internal/detect"
	"vps-control/internal/domains"
	"vps-control/internal/project"
)

type fakeApps struct{ *fakeMachine }

func (f fakeApps) Exists(name string) bool { return name == "former" }
func (f fakeApps) Get(name string) apps.View {
	return apps.View{Config: apps.Config{Repository: "someone/" + name}, Env: []string{"API_KEY"}}
}
func (f fakeApps) Save(_ context.Context, name string, c apps.Config, env map[string]*string) error {
	switch c.Branch {
	case "secret":
		return errors.New("Could not reach Incus: /var/lib/incus")
	case "denied":
		return fmt.Errorf("someone/web: %w", deploykey.ErrDenied)
	}
	did := []any{name, c.Repository, len(env)}
	for _, s := range c.Extra {
		did = append(did, s.Repository, s.Branch, s.Private, s.Folder)
	}
	return f.record(append([]any{"save app"}, did...)...)
}
func (f fakeApps) SetEnv(_ context.Context, name string, env map[string]string) error {
	return f.record("variables of app", name, len(env))
}
func (f fakeApps) Deploy(_ context.Context, name string) error { return f.record("deploy app", name) }
func (f fakeApps) GoTo(_ context.Context, name string, version int) error {
	return f.record("app to", name, version)
}
func (f fakeApps) Disconnect(_ context.Context, name string) error { return f.record("no app", name) }
func (f fakeApps) Forget(name string) error                        { return f.record("forget app", name) }
func (f fakeApps) Log(name string, _ int) (string, error)          { return "log of " + name, nil }
func (f fakeApps) Output(_ context.Context, name string) (string, error) {
	return "output of " + name, nil
}
func (f fakeApps) AddDatabase(_ context.Context, name, kind string) error {
	if kind != "redis" {
		return project.InputError("There is no such kind of database")
	}
	return f.record("database", name, kind)
}
func (f fakeApps) DropDatabase(_ context.Context, name, kind string) error {
	return f.record("drop", name, kind)
}

func (f fakeApps) Detect(_ context.Context, person, name string, s apps.Source) (detect.Answer, error) {
	if s.Branch == "secret" {
		return detect.Answer{}, errors.New("no room in /var/lib/vps-control")
	}
	return detect.Answer{Kind: "railpack", Technology: name + s.Folder, Variables: []string{}}, f.record("detect", s.Repository, s.Private)
}

// appRequests are all routes about the app of a project, with something that each accepts.
func appRequests(name string) [][3]string {
	path := "/api/projects/" + name + "/app"
	return [][3]string{
		{"GET", path, ""}, {"PUT", path, `{"repository":"a/b","branch":"main","private":false,"folder":".","kind":"auto","port":3000,"follow":true,"env":{"A":null}}`},
		{"PUT", path + "/variables", `{"env":{"A":"b"}}`}, {"POST", path + "/deploy", ""}, {"POST", path + "/version", `{"version":3}`}, {"GET", path + "/log?deployment=1", ""}, {"GET", path + "/output", ""},
		{"PUT", path + "/databases/redis", ""}, {"DELETE", path + "/databases/redis", `{"confirm":"redis"}`}, {"DELETE", path, `{"confirm":"` + name + `"}`},
	}
}

// ofApp are those that change something.
func ofApp(did []string) (list []string) {
	for _, one := range did {
		if strings.Contains(one, "app") || strings.Contains(one, "database") || strings.Contains(one, "drop") {
			list = append(list, strings.TrimSpace(one))
		}
	}
	return list
}

func TestAppIsForWhoeverManagesTheProject(t *testing.T) {
	f := newLoggedInServer(t)
	patterns := 0
	for _, r := range f.routes() {
		if strings.HasPrefix(r.path, "/api/projects/bank/app") {
			patterns++
		}
	}
	if patterns != len(appRequests("shop")) {
		t.Fatalf("%d routes about apps, and %d are tried here", patterns, len(appRequests("shop")))
	}
	lan, id := f.newMember("lan", `{"shop":"manage","blog":"view"}`)
	minh, _ := f.newDeveloper("minh", 2)
	minh.expect(200, "POST", "/api/projects", newProject("own", 1, 1, 10))
	f.machine.actions = nil

	try := func(who *fixture, name string, status int) {
		t.Helper()
		for _, r := range appRequests(name) {
			who.expect(status, r[0], r[1], r[2])
		}
	}
	try(lan, "blog", 403) // seeing a project is not enough: the log and the names of variables tell about the inside
	try(lan, "bank", 403)
	try(lan, "own", 403)
	try(minh, "shop", 403)
	try(minh, "missing", 403)
	try(lan, "%73hop%2F..%2Fbank", 403)
	if got := ofApp(f.machine.recorded()); len(got) != 0 {
		t.Fatalf("refused requests did %q", got)
	}
	try(lan, "shop", 200)
	try(minh, "own", 200)
	try(f, "bank", 200)
	want := []string{"save app shop a/b 1", "variables of app shop 1", "deploy app shop", "app to shop 3", "database shop redis", "drop shop redis", "no app shop"}
	if got := ofApp(f.machine.recorded())[:len(want)]; !slices.Equal(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}

	// Nothing goes without its name typed.
	f.machine.actions = nil
	lan.expect(400, "DELETE", "/api/projects/shop/app", `{}`)
	lan.expect(400, "DELETE", "/api/projects/shop/app/databases/redis", `{"confirm":"shop"}`)
	lan.expect(400, "PUT", "/api/projects/shop/app/databases/oracle", "")
	f.expect(200, "PUT", "/api/people/"+id+"/rights", `{"shop":"view"}`)
	try(lan, "shop", 403) // at once
	if got := ofApp(f.machine.recorded()); len(got) != 0 {
		t.Errorf("did %q", got)
	}
}

func TestErrorsOfAppsTellMembersNothingAboutTheVPS(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage"}`)
	f.says(502, "PUT", "/api/projects/shop/app", `{"branch":"secret"}`, "/var/lib/incus")
	if got := lan.expect(502, "PUT", "/api/projects/shop/app", `{"branch":"secret"}`); strings.Contains(got, "incus") || !strings.Contains(got, "Tell the owner") {
		t.Error(got)
	}
	lan.says(502, "PUT", "/api/projects/shop/app", `{"branch":"denied"}`, "someone/web: GitHub does not let the VPS read this repository yet")
	events := f.expect(200, "GET", "/api/events", "")
	if !strings.Contains(events, "/var/lib/incus") {
		t.Error("the owner does not see why")
	}
}

func TestDetect(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage"}`)
	minh, _ := f.newDeveloper("minh", 1)
	f.machine.actions = nil
	lan.expect(403, "POST", "/api/detect", `{"repository":"a/b","branch":"main"}`) // makes no projects
	minh.expect(403, "POST", "/api/detect", `{"repository":"a/b","branch":"main","private":true,"project":"shop"}`)
	if got := f.machine.recorded(); len(got) != 0 {
		t.Errorf("did %q", got)
	}
	if got := minh.expect(200, "POST", "/api/detect", `{"repository":"a/b","branch":"main"}`); !strings.Contains(got, `{"kind":"railpack","technology":".","version":"","buildCommand":"","startCommand":"","output":"","port":0,"variables":[]}`) {
		t.Error(got)
	}
	f.expect(200, "POST", "/api/detect", `{"repository":"a/b","branch":"main","folder":"web","private":true,"project":"shop"}`)
	if got := minh.expect(502, "POST", "/api/detect", `{"repository":"a/b","branch":"secret"}`); strings.Contains(got, "/var/lib") {
		t.Error(got)
	}
	if events := f.expect(200, "GET", "/api/events", ""); !strings.Contains(events, "no room in /var/lib/vps-control") {
		t.Error("the owner does not see why")
	}
}

// Pages from before there could be several repositories do not send any others.
func TestAppWithSeveralRepositories(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(200, "PUT", "/api/projects/shop/app", `{"repository":"a/b","extra":[{"repository":"a/web","branch":"dev","private":true,"folder":"web"}]}`)
	f.expect(200, "PUT", "/api/projects/shop/app", `{"repository":"a/b","extra":null}`)
	f.expect(200, "PUT", "/api/projects/shop/app", `{"repository":"a/b"}`)
	f.expect(400, "PUT", "/api/projects/shop/app", `{"repository":"a/b","extra":[{"repository":"a/web","key":"x"}]}`)
	if got := ofApp(f.machine.recorded()); !slices.Equal(got, []string{"save app shop a/b 0 a/web dev true web", "save app shop a/b 0", "save app shop a/b 0"}) {
		t.Errorf("did %q", got)
	}
}

// A project gets nothing of a former one with the same name, least of all its secrets or its repository.
func TestAppGoesWithItsProject(t *testing.T) {
	f := newLoggedInServer(t)
	minh, _ := f.newDeveloper("minh", 3)
	minh.expect(200, "POST", "/api/projects", newProject("own", 1, 1, 10))
	minh.expect(200, "DELETE", "/api/projects/own", `{"confirm":"own"}`)
	f.expect(200, "POST", "/api/projects", newProject("former", 1, 1, 10))
	did := ofApp(f.machine.recorded())
	if !slices.Equal(did, []string{"forget app own", "forget app own", "forget app former"}) {
		t.Errorf("did %q", did)
	}
	minh.says(409, "POST", "/api/projects", newProject("former", 1, 1, 10), "former-2")
	if strings.Index(strings.Join(f.machine.recorded(), ""), "delete own") > strings.LastIndex(strings.Join(f.machine.recorded(), ""), "forget app own") {
		t.Error("the app was forgotten before the project was gone")
	}
	// Whoever asks for the name of a project that is there takes nothing from it.
	before := len(ofApp(f.machine.recorded()))
	_, _ = f.send(f.request("POST", "/api/projects", newProject("shop", 1, 1, 10)))
	_, _ = minh.send(minh.request("POST", "/api/projects", newProject("shop", 1, 1, 10)))
	if did := ofApp(f.machine.recorded())[before:]; len(did) != 0 {
		t.Errorf("a living project lost its app: %q", did)
	}
}

// Two changes at once could give the app of one project to another person.
func TestAppWaitsForOtherChangesOfItsProject(t *testing.T) {
	f := newLoggedInServer(t)
	release, _ := f.server.changes.begin("shop", change{})
	f.expect(409, "PUT", "/api/projects/shop/app", `{}`)
	release()
	f.expect(200, "PUT", "/api/projects/shop/app", `{}`)
	var view struct{ Env []string }
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/projects/shop/app", "")), &view); err != nil || len(view.Env) != 1 {
		t.Errorf("%+v, %v", view, err)
	}
	if res, _ := f.send(f.request("GET", "/api/projects/shop/app", "")); res.Header.Get("Cache-Control") != "no-store" || res.StatusCode != http.StatusOK {
		t.Error("the answer may be kept")
	}
}

// The same rules hold for a developer who comes through the internet.
func TestAppAtTheDoor(t *testing.T) {
	f := newDoorFixture(t)
	f.server.Apps = fakeApps{f.machine}
	b, id, _ := f.newDeveloper("lan", stranger)
	f.do(200, "PUT", "/api/people/"+id+"/limits", `{"projects":2,"cpu":2,"memoryGB":2,"diskGB":10}`)
	b.expect(200, "POST", "/api/projects", newProject("own", 1, 1, 5))
	f.machine.actions = nil
	for _, r := range appRequests("bank") {
		b.expect(403, r[0], r[1], r[2])
	}
	if got := ofApp(f.machine.recorded()); len(got) != 0 {
		t.Fatalf("refused requests did %q", got)
	}
	for _, r := range appRequests("own") {
		b.expect(200, r[0], r[1], r[2])
	}
	nobody := f.at(domains.DevDoor, stranger)
	for _, r := range appRequests("own") {
		nobody.expect(401, r[0], r[1], r[2])
	}
	f.do(200, "PUT", "/api/people/"+id+"/state", `{"disabled":true}`)
	for _, r := range appRequests("own") {
		if w := b.send(r[0], r[1], r[2]); w.Code != 401 && w.Code != 403 {
			t.Errorf("%s %s of somebody who is disabled = %d", r[0], r[1], w.Code)
		}
	}
}
