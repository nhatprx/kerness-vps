package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"vps-control/internal/accounts"
	"vps-control/internal/backups"
	"vps-control/internal/project"
)

// newDeveloper is a member who may have some projects, with 4 CPU cores, 8 GB of RAM and 40 GB of disk together.
func (f *fixture) newDeveloper(name string, projects int) (member *fixture, id string) {
	f.t.Helper()
	member, id = f.newMember(name, `{}`)
	f.setLimits(id, projects, 4, 8, 40)
	return member, id
}

func (f *fixture) setLimits(id string, projects, cpu, memory, disk int) {
	f.t.Helper()
	f.expect(200, "PUT", "/api/people/"+id+"/limits", fmt.Sprintf(`{"projects":%d,"cpu":%d,"memoryGB":%d,"diskGB":%d}`, projects, cpu, memory, disk))
}

func newProject(name string, cpu, memory, disk int) string {
	return fmt.Sprintf(`{"name":%q,"image":"debian/13","limits":{"cpu":%d,"memoryGB":%d,"diskGB":%d}}`, name, cpu, memory, disk)
}

func (f *fixture) says(status int, method, path, body, part string) {
	f.t.Helper()
	if got := f.expect(status, method, path, body); !strings.Contains(got, part) {
		f.t.Errorf("%s %s %s: %s, want %q", method, path, body, got, part)
	}
}

func (f *fixture) projectList() (list projectList) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/projects", "")), &list); err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f *fixture) project(name string) projectView {
	f.t.Helper()
	for _, p := range f.projectList().Projects {
		if p.Name == name {
			return p
		}
	}
	f.t.Fatalf("no project %s", name)
	return projectView{}
}

type me struct {
	Limits, Used *accounts.Limits
	Rights       map[string]accounts.Right
}

func (f *fixture) me() (m me) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/me", "")), &m); err != nil {
		f.t.Fatal(err)
	}
	return m
}

func TestADeveloperAndTheirProject(t *testing.T) {
	useShell(t)
	f := newLoggedInServer(t)
	lan, id := f.newDeveloper("lan", 2)
	minh, _ := f.newDeveloper("minh", 2)
	lan.expect(200, "POST", "/api/projects", newProject("app", 2, 3, 10))
	if got, want := lan.me(), (accounts.Limits{Projects: 1, CPU: 2, MemoryGB: 3, DiskGB: 10}); *got.Used != want || got.Limits.CPU != 4 || got.Rights["app"] != accounts.Manage {
		t.Errorf("me: %+v", got)
	}
	if got := lan.projectList(); len(got.Projects) != 1 || got.Projects[0].Owner != "lan" || got.Capacity != (project.Capacity{}) {
		t.Errorf("lan sees %+v", got)
	}
	if f.project("app").Owner != "lan" || f.project("shop").Owner != "owner" || f.me().Limits != nil {
		t.Error("the owner does not see whose projects these are")
	}

	// All routes about it, for its developer and for another one. What is not in the list belongs to the owner of the VPS.
	own := []string{"PUT /api/projects/{project}", "POST /api/projects/{project}/state", "DELETE /api/projects/{project}",
		"PUT /api/projects/{project}/public/{port}", "DELETE /api/projects/{project}/public/{port}", "GET /ws/projects/{project}/terminal", "PUT /api/projects/{project}/files",
		"GET /api/projects/{project}/app", "PUT /api/projects/{project}/app", "PUT /api/projects/{project}/app/variables", "DELETE /api/projects/{project}/app", "POST /api/projects/{project}/app/deploy", "POST /api/projects/{project}/app/version",
		"GET /api/projects/{project}/stats", "GET /api/projects/{project}/containers",
		"GET /api/projects/{project}/app/log", "GET /api/projects/{project}/app/output", "PUT /api/projects/{project}/app/databases/{database}", "DELETE /api/projects/{project}/app/databases/{database}",
		"PUT /api/projects/{project}/own-domains/{domain}", "DELETE /api/projects/{project}/own-domains/{domain}"}
	for _, r := range f.routes() {
		if !strings.Contains(r.pattern, "{project}") {
			continue
		}
		path := strings.Replace(r.path, "bank", "app", 1)
		minh.expect(403, r.method, path, "{}")
		if !slices.Contains(own, r.pattern) {
			lan.expect(403, r.method, path, "{}")
		} else if res, body := lan.send(lan.request(r.method, path, "{}")); res.StatusCode == 403 {
			t.Errorf("%s on their own project: %s", r.pattern, body)
		}
	}
	lan.openShell("app")
	lan.expect(200, "PUT", "/api/projects/app", `{"cpu":4,"memoryGB":8,"diskGB":40}`)
	lan.expect(403, "POST", "/api/people", `{"name":"eve"}`)

	// The owner can take nothing of it away by accident, and with the person the project becomes the owner's.
	f.expect(200, "PUT", "/api/people/"+id+"/rights", `{"blog":"view"}`)
	f.expect(400, "PUT", "/api/people/"+id+"/rights", `{"app":"view"}`)
	if got := lan.me().Rights; got["app"] != accounts.Manage || got["blog"] != accounts.View {
		t.Errorf("rights %v", got)
	}
	if got := lan.project("blog"); got.Owner != "" || got.CanPublish {
		t.Errorf("a project of somebody else: %+v", got)
	}
	f.expect(200, "DELETE", "/api/people/"+id, "")
	if got := f.project("app").Owner; got != "owner" {
		t.Errorf("the project belongs to %q", got)
	}
}

func TestDeletingTheirProject(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newDeveloper("lan", 1)
	lan.expect(200, "POST", "/api/projects", newProject("app", 2, 3, 10))
	lan.expect(400, "DELETE", "/api/projects/app", `{"confirm":"application"}`)
	lan.expect(200, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
	if got := f.machine.recorded(); !slices.Equal(got[len(got)-4:], []string{"delete app\n", "forget app app\n", "forget statistics project app\n", "remove domains of { app 0 false  false}\n"}) {
		t.Errorf("did %q", got)
	}
	if p, _ := f.server.Accounts.Find(id); len(p.Own)+len(p.Rights) != 0 || lan.me().Used.Projects != 0 {
		t.Errorf("left: %+v", p)
	}
	// The next one of that name belongs to somebody else.
	f.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	lan.expect(403, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
}

// The right is there when the request begins, and the project belongs to somebody else when the rest of it comes.
func TestASlowRequestDoesNotReachALaterProject(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newDeveloper("lan", 1)
	for _, r := range [][3]string{{"DELETE", "/api/projects/app", `{"confirm":"app"}`}, {"POST", "/api/projects/app/state", `{"verb":"stop"}`}} {
		lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
		body, rest := io.Pipe()
		req, _ := http.NewRequest(r[0], f.url+r[1], body)
		req.Header.Set(keyHeader, lan.key)
		status := make(chan int, 1)
		go func() {
			res, err := lan.client.Do(req)
			if err != nil {
				status <- 0
				return
			}
			res.Body.Close()
			status <- res.StatusCode
		}()
		io.WriteString(rest, " ") // sent once the server has let the request in
		for f.server.requests.count() == 0 {
		}
		f.expect(200, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
		f.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
		f.machine.actions = nil
		io.WriteString(rest, r[2])
		rest.Close()
		if got := <-status; got == 200 {
			t.Errorf("%s = %d", r[0], got)
		}
		if got := f.machine.recorded(); len(got) != 0 {
			t.Errorf("did %q", got)
		}
		f.expect(200, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
	}
}

func (q *requests) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.open)
}

func TestLimitsOfADeveloper(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newDeveloper("lan", 2)
	for part, body := range map[string]string{
		"CPU cores": newProject("app", 5, 1, 5), "GB of RAM": newProject("app", 1, 9, 5), "GB of disk": newProject("app", 1, 1, 41),
		"Choose": newProject("app", -4, 1, 5), "4 CPU cores": newProject("app", 1<<62, 1, 5),
	} {
		lan.says(400, "POST", "/api/projects", body, part)
	}
	lan.expect(200, "POST", "/api/projects", newProject("app", 3, 1, 5))
	lan.says(400, "POST", "/api/projects", newProject("web", 2, 1, 5), "1 are free")
	lan.expect(200, "POST", "/api/projects", newProject("web", 1, 1, 5))
	lan.says(400, "POST", "/api/projects", newProject("third", 1, 1, 5), "you have 2")
	lan.says(400, "PUT", "/api/projects/web", `{"cpu":2,"memoryGB":1,"diskGB":5}`, "1 are free")
	lan.expect(200, "PUT", "/api/projects/app", `{"cpu":3,"memoryGB":7,"diskGB":35}`)

	// Lower limits than what there is already keep all of it, and refuse more.
	f.setLimits(id, 0, 1, 1, 5)
	lan.expect(403, "POST", "/api/projects", newProject("third", 1, 1, 5))
	lan.says(400, "PUT", "/api/projects/app", `{"cpu":3,"memoryGB":8,"diskGB":35}`, "0 are free")
	lan.expect(200, "PUT", "/api/projects/app", `{"cpu":3,"memoryGB":6,"diskGB":35}`)
	lan.expect(200, "POST", "/api/projects/app/state", `{"verb":"stop"}`)
	f.expect(200, "PUT", "/api/projects/app", `{"cpu":9,"memoryGB":9,"diskGB":99}`) // the owner decides alone

	f.expect(400, "PUT", "/api/people/"+id+"/limits", `{"projects":-1}`)
	f.expect(400, "PUT", "/api/people/owner/limits", `{"projects":1}`)
}

// While one project is being made or changed, what it shall have counts already.
func TestTwoRequestsAtOnceStayWithinTheLimits(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newDeveloper("lan", 3)
	const all = 12
	start, done := make(chan struct{}), make(chan int, all)
	var creating atomic.Int32
	f.machine.creating = func() {
		if creating.Add(1) == 1 { // a second one is a failure, and need not wait
			<-start
		}
	}
	for i := range all {
		go func() {
			res, err := lan.client.Do(lan.request("POST", "/api/projects", newProject(fmt.Sprintf("app%d", i), 3, 1, 5)))
			if err != nil {
				done <- 0
				return
			}
			res.Body.Close()
			done <- res.StatusCode
		}()
	}
	made := 0
	for range all - 1 { // the one that is allowed waits
		if status := <-done; status != 400 {
			t.Errorf("status %d", status)
		}
	}
	if got := lan.me().Used; got.Projects != 1 || got.CPU != 3 {
		t.Errorf("used while it is being made: %+v", got)
	}
	close(start)
	if <-done == 200 {
		made++
	}
	if made != 1 || len(lan.projectList().Projects) != 1 {
		t.Errorf("made %d, has %+v", made, lan.projectList().Projects)
	}
}

func TestADeveloperGetsNothingOfAFormerProject(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newDeveloper("lan", 3)
	minh, minhID := f.newMember("minh", `{}`)
	f.machine.saved = []backups.Item{{Kind: "project", Name: "old"}, {Kind: "folder", Name: "storage"}}
	f.machine.gone = []string{"shop"}                       // but a domain still leads there
	f.access.keys.Of["pooled"] = keyEnding                  //
	f.access.keys.In["copied"] = []string{"none", "pooled"} //
	for _, name := range []string{"bank", "old", "shop", "pooled", "copied"} {
		lan.says(409, "POST", "/api/projects", newProject(name, 1, 1, 5), "The name "+name+" is taken. "+name+"-2 is free")
	}
	if p, _ := f.server.Accounts.Find(id); len(p.Rights) != 0 || len(f.machine.recorded()) != 0 {
		t.Errorf("rights %v, did %q", p.Rights, f.machine.recorded())
	}
	// The suggestion is free in every sense, also when the name has the greatest length.
	long := strings.Repeat("a", 28)
	f.machine.moreProjects = []string{"app", "app-2", long + "bb"}
	f.machine.saved = append(f.machine.saved, backups.Item{Kind: "project", Name: "app-3"})
	lan.says(409, "POST", "/api/projects", newProject("app", 1, 1, 5), "app-4 is free")
	lan.says(409, "POST", "/api/projects", newProject(long+"bb", 1, 1, 5), long+"-2 is free")
	f.machine.moreProjects = nil
	// Somebody had a right on a project that was deleted without the dashboard.
	if err := f.server.Accounts.SetRights(minhID, map[string]accounts.Right{"app": accounts.Manage}); err != nil {
		t.Fatal(err)
	}
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	minh.expect(403, "POST", "/api/projects/app/state", `{"verb":"stop"}`)
	// Agent Pool has the accounts of the owner.
	f.machine.isPoolOn = true
	f.says(409, "PUT", "/api/projects/app/pool", `{"on":true}`, "lan")
}

func TestAProjectThatCannotBeGivenIsTheOwners(t *testing.T) {
	f := newLoggedInServer(t)
	lan, id := f.newDeveloper("lan", 1)
	f.machine.creating = func() { f.expect(200, "DELETE", "/api/people/"+id, "") }
	res, err := lan.client.Do(lan.request("POST", "/api/projects", newProject("app", 1, 1, 5)))
	if err == nil {
		res.Body.Close()
	}
	if got := f.project("app").Owner; got != "owner" {
		t.Errorf("it belongs to %q", got)
	}
	if got := f.expect(200, "GET", "/api/events", ""); !strings.Contains(got, "belongs to you") {
		t.Errorf("the owner is not told: %s", got)
	}
}
