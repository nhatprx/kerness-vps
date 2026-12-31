package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/accounts"
	"vps-control/internal/sites"
)

// madeSites remembers what was made. There is a site old already, with a project of the same name.
type madeSites struct {
	fakeSites
	names *[]string
	sizes map[string]int

	fails *error
}

func useSites(f *fixture) madeSites {
	m := madeSites{fakeSites{f.machine}, &[]string{"old"}, map[string]int{}, new(error)}
	f.machine.moreProjects = append(f.machine.moreProjects, "old")
	f.server.StaticSites = m
	return m
}

func (m madeSites) Exists(name string) bool { return slices.Contains(*m.names, name) }
func (m madeSites) List() (list []sites.View) {
	for _, name := range *m.names {
		list = append(list, sites.View{Config: sites.Config{Name: name, Repository: "secret/code", Command: "make it"}, Env: []string{"API_KEY"}, Key: "ssh-ed25519 AAAA", Error: "GitHub refused secret/code",
			Deployments: []sites.Deployment{{Number: 1, State: sites.Failed, Commit: "abc123", Message: "Hide it", Error: "secret/code is broken"}}, DiskGB: max(1, m.sizes[name])})
	}
	return list
}
func (m madeSites) Create(ctx context.Context, c sites.Config, env map[string]*string) error {
	if *m.fails != nil {
		return *m.fails
	}
	*m.names = append(*m.names, c.Name)
	return m.fakeSites.Create(ctx, c, env)
}
func (m madeSites) Delete(ctx context.Context, name string) error {
	*m.names = slices.DeleteFunc(*m.names, func(one string) bool { return one == name })
	return m.fakeSites.Delete(ctx, name)
}

func newSite(name string) string {
	return `{"name":"` + name + `","repository":"a/b","branch":"main","output":".","env":{}}`
}

func (f *fixture) siteList() (list []siteView) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/sites", "")), &list); err != nil {
		f.t.Fatal(err)
	}
	return list
}

func TestADeveloperAndTheirSite(t *testing.T) {
	f := newLoggedInServer(t)
	useSites(f)
	lan, id := f.newDeveloper("lan", 3)
	minh, _ := f.newDeveloper("minh", 3)
	viewer, viewerID := f.newMember("vera", `{}`)
	helper, helperID := f.newMember("hugo", `{}`)
	lan.expect(200, "POST", "/api/sites", newSite("app"))
	if got, want := *lan.me().Used, (accounts.Limits{Projects: 1, DiskGB: 1}); got != want {
		t.Errorf("used %+v, want %+v", got, want)
	}
	f.expect(200, "PUT", "/api/people/"+viewerID+"/site-rights", `{"app":"view"}`)
	f.expect(200, "PUT", "/api/people/"+helperID+"/site-rights", `{"app":"manage"}`)
	f.says(400, "PUT", "/api/people/"+helperID+"/site-rights", `{"later":"manage"}`, "no site named later")

	// The routes of a site, and who else than the owner of the VPS may use them.
	own := map[string]string{
		"PUT /api/sites/{name}": "manage", "DELETE /api/sites/{name}": "own", "POST /api/sites/{name}/deploy": "manage", "POST /api/sites/{name}/live": "manage",
		"GET /api/sites/{name}/log": "manage", "GET /api/sites/{name}/stats": "view", "PUT /api/sites/{name}/public": "own", "DELETE /api/sites/{name}/public": "own",
	}
	count := 0
	for _, r := range f.routes() {
		if !strings.Contains(r.pattern, "/api/sites/{name}") {
			continue
		}
		path := strings.Replace(r.path, "ipad", "app", 1)
		minh.expect(403, r.method, path, "{}")
		right := own[r.pattern]
		for who, may := range map[*fixture]bool{lan: right != "", helper: right == "manage" || right == "view", viewer: right == "view"} {
			if !may {
				who.expect(403, r.method, path, "{}")
			} else if res, body := who.send(who.request(r.method, path, "{}")); res.StatusCode == 403 {
				t.Errorf("%s: %s", r.pattern, body)
			}
		}
		count++
	}
	if count != 11 {
		t.Errorf("%d routes of a site", count)
	}

	if got := lan.siteList(); len(got) != 1 || got[0].Owner != "lan" || !got[0].CanManage || !got[0].CanPublish || got[0].Repository == "" {
		t.Errorf("lan sees %+v", got)
	}
	if got := helper.siteList(); len(got) != 1 || got[0].Owner != "" || !got[0].CanManage || got[0].CanPublish || got[0].Key == "" {
		t.Errorf("hugo sees %+v", got)
	}
	if got := viewer.expect(200, "GET", "/api/sites", ""); strings.Contains(got, "secret") || strings.Contains(got, "API_KEY") || strings.Contains(got, "AAAA") || strings.Contains(got, "abc123") || strings.Contains(got, "Hide") || strings.Contains(got, "make it") ||
		!strings.Contains(got, `"name":"app"`) || !strings.Contains(got, `"canManage":false`) {
		t.Errorf("vera sees %s", got)
	}
	if got := minh.siteList(); len(got) != 0 {
		t.Errorf("minh sees %+v", got)
	}
	if got := f.siteList(); len(got) != 2 || got[0].Owner != "owner" || got[1].Owner != "lan" {
		t.Errorf("the owner sees %+v", got)
	}

	// The owner can take nothing of it away by accident, and with the person the site becomes the owner's.
	f.expect(400, "PUT", "/api/people/"+id+"/site-rights", `{"app":"view"}`)
	f.expect(200, "PUT", "/api/people/"+id+"/site-rights", `{}`)
	f.expect(200, "DELETE", "/api/people/"+id, "")
	if got := f.siteList()[1]; got.Owner != "owner" {
		t.Errorf("the site belongs to %q", got.Owner)
	}
	helper.expect(200, "POST", "/api/sites/app/deploy", "") // and others keep what they may
}

func TestDeletingTheirSite(t *testing.T) {
	f := newLoggedInServer(t)
	useSites(f)
	lan, id := f.newDeveloper("lan", 1)
	lan.expect(200, "POST", "/api/sites", newSite("app"))
	lan.expect(400, "DELETE", "/api/sites/app", `{"confirm":"application"}`)
	lan.expect(200, "DELETE", "/api/sites/app", `{"confirm":"app"}`)
	if p, _ := f.server.Accounts.Find(id); len(p.OwnSites)+len(p.SiteRights) != 0 || lan.me().Used.Projects != 0 {
		t.Errorf("left: %+v", p)
	}
	// The next one of that name belongs to somebody else, and so does one that a former right was for.
	if err := f.server.Accounts.SetSiteRights(id, map[string]accounts.Right{"app": accounts.Manage}); err != nil {
		t.Fatal(err)
	}
	f.expect(200, "POST", "/api/sites", newSite("app"))
	lan.expect(403, "POST", "/api/sites/app/deploy", "")
	lan.expect(403, "DELETE", "/api/sites/app", `{"confirm":"app"}`)
}

func TestSitesWithinTheLimits(t *testing.T) {
	f := newLoggedInServer(t)
	made := useSites(f)
	lan, id := f.newDeveloper("lan", 2) // and 40 GB
	f.setLimits(id, 2, 1, 1, 10)
	lan.says(403, "PUT", "/api/sites/old", newSite("old"), "permission")
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 8))
	lan.expect(200, "POST", "/api/sites", newSite("web")) // needs no CPU and RAM
	lan.says(400, "POST", "/api/sites", newSite("third"), "2 projects and sites together, and you have 2")
	lan.says(400, "POST", "/api/projects", newProject("third", 1, 1, 5), "you have 2")

	// The site gets what the project leaves, and always what it has already.
	room := func() int64 {
		t.Helper()
		n, err := f.server.roomForSite(t.Context(), "web")
		if err != nil {
			t.Fatal(err)
		}
		return n >> 30
	}
	if got := room(); got != 2 {
		t.Errorf("room for %d GB", got)
	}
	made.sizes["web"] = 2
	lan.says(400, "PUT", "/api/projects/app", `{"cpu":1,"memoryGB":1,"diskGB":9}`, "8 are free")
	f.setLimits(id, 1, 1, 1, 1)
	if got := room(); got != 2 {
		t.Errorf("with lower limits: room for %d GB", got)
	}
	if n, err := f.server.roomForSite(t.Context(), "old"); n >= 0 || err != nil {
		t.Errorf("a site of the owner has a limit: %d, %v", n, err)
	}
	f.machine.incusFails = errors.New("Incus is away")
	if _, err := f.server.roomForSite(t.Context(), "web"); err == nil {
		t.Error("room although nobody knows what the projects have")
	}
	f.machine.incusFails = nil

	minh, minhID := f.newDeveloper("minh", 2)
	f.setLimits(minhID, 2, 2, 2, 0)
	minh.says(400, "POST", "/api/sites", newSite("one"), "GB of disk")
}

// Projects and sites are in one list, so a new one gets no name that is there. Old pairs go on.
func TestOneNameForProjectsAndSites(t *testing.T) {
	f := newCloudFixture(t)
	useSites(f.fixture)
	lan, _ := f.newDeveloper("lan", 3)
	f.expect(200, "POST", "/api/sites", newSite("web"))
	f.says(409, "POST", "/api/sites", newSite("shop"), "shop is already the name of an instance")
	f.says(409, "POST", "/api/projects", newProject("web", 1, 1, 5), "web is already the name of an instance")
	f.says(409, "POST", "/api/projects/shop/restore", `{"snapshot":"some","as":"web"}`, "web is already the name of an instance")
	lan.says(409, "POST", "/api/sites", newSite("shop"), "The name shop is taken. shop-2 is free")
	lan.says(409, "POST", "/api/projects", newProject("web", 1, 1, 5), "The name web is taken. web-2 is free")
	f.expect(200, "POST", "/api/sites/old/deploy", "")
	f.expect(200, "PUT", "/api/projects/old", `{"cpu":1,"memoryGB":1,"diskGB":5}`)
	// A right on one of them is none on the other.
	hugo, id := f.newMember("hugo", `{"old":"manage"}`)
	hugo.expect(403, "POST", "/api/sites/old/deploy", "")
	hugo.expect(200, "POST", "/api/projects/old/state", `{"verb":"stop"}`)
	f.expect(200, "PUT", "/api/people/"+id+"/rights", `{}`)
	f.expect(200, "PUT", "/api/people/"+id+"/site-rights", `{"old":"manage"}`)
	hugo.expect(200, "POST", "/api/sites/old/deploy", "")
	hugo.expect(403, "POST", "/api/projects/old/state", `{"verb":"stop"}`)
	// A long name does not get into the events.
	lan.expect(400, "POST", "/api/sites", newSite(strings.Repeat("x", 5000)))
	lan.expect(400, "POST", "/api/projects", newProject(strings.Repeat("x", 5000), 1, 1, 5))
	if strings.Contains(f.expect(200, "GET", "/api/events", ""), "xxxx") {
		t.Error("the events have it")
	}
}

func TestADeveloperLearnsNothingAboutTheVPSFromASite(t *testing.T) {
	f := newLoggedInServer(t)
	made := useSites(f)
	lan, _ := f.newDeveloper("lan", 3)
	*made.fails = errors.New("mkdir /var/lib/vps-control/sites: no space left")
	lan.says(502, "POST", "/api/sites", newSite("web"), "Tell the owner")
	f.says(200, "GET", "/api/events", "", "no space left")
	if *made.fails = nil; len(lan.siteList()) != 0 || lan.me().Used.Projects != 0 {
		t.Error("something is left of a site that was not made")
	}
	lan.expect(200, "POST", "/api/sites", newSite("web"))
}

func TestANewPersonGetsTheUsualLimits(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(200, "POST", "/api/people", `{"name":"new"}`)
	f.expect(200, "POST", "/api/people", `{"name":"other","limits":{"projects":5,"cpu":9,"memoryGB":8,"diskGB":7}}`)
	f.expect(400, "POST", "/api/people", `{"name":"bad","limits":{"projects":-5}}`)
	got := map[string]accounts.Limits{}
	for _, p := range f.server.Accounts.People() {
		got[p.Name] = p.Limits
	}
	if got["new"] != (accounts.Limits{Projects: 2, CPU: 2, MemoryGB: 4, DiskGB: 40}) || got["other"] != (accounts.Limits{Projects: 5, CPU: 9, MemoryGB: 8, DiskGB: 7}) || len(got) != 3 {
		t.Errorf("limits %+v", got)
	}
}
