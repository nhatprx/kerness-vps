package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/accounts"
	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/domains"
	"vps-control/internal/sites"
)

type listedSites struct{ fakeSites }

func (listedSites) Exists(string) bool { return true }

func (listedSites) List() []sites.View {
	return []sites.View{{Config: sites.Config{Name: "blog"}}, {Config: sites.Config{Name: "docs"}}}
}

func newPublishFixture(t *testing.T) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	f.do(200, "POST", "/api/cloudflare/token", `{"token":"`+f.cloud.Token("dns.write argotunnel.write zone.read")+`"}`)
	f.server.StaticSites = listedSites{fakeSites{f.machine}}
	f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com"}`)
	for _, door := range domains.DoorKinds { // so that the tests see only their own records
		f.do(200, "PUT", "/api/addresses/doors/"+door, `{"isOn":false}`)
	}
	return f
}

func (f *cloudFixture) names() (names []string) {
	for _, r := range f.cloud.Records() {
		names = append(names, r.Name)
	}
	slices.Sort(names)
	return names
}

func TestPublishAProject(t *testing.T) {
	f := newPublishFixture(t)
	lan, id := f.newDeveloper("lan", 2)
	minh, _ := f.newMember("minh", `{"shop":"manage"}`)
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	if p := lan.project("app"); p.Address != "app.example.com" || p.IsPublic || !p.CanPublish || len(f.names()) != 0 {
		t.Errorf("a new project: %+v, %v", p, f.names())
	}
	lan.says(200, "PUT", "/api/projects/app/public/3000", "", `{"address":"app.example.com"}`)
	lan.says(200, "PUT", "/api/projects/app/public/8080", "", `"address":"app-8080.example.com"`)
	isNew := &domains.Progress{State: domains.Creating}
	if p := lan.project("app"); !p.IsPublic || !reflect.DeepEqual(p.PublicPorts, []publicPort{{3000, "app.example.com", isNew}, {8080, "app-8080.example.com", isNew}}) {
		t.Errorf("published: %+v", p)
	}
	if got := lan.expect(200, "GET", "/api/domains", ""); strings.Count(got, `"progress":{"state":"creating"}`) != 2 {
		t.Errorf("domains: %s", got)
	}
	for _, port := range []string{"0", "65536", "-1", "http"} {
		lan.expect(400, "PUT", "/api/projects/app/public/"+port, "")
	}
	// Own domains stay with the owner, and so do the projects of others. Nothing has changed for a member without limits.
	lan.expect(403, "PUT", "/api/projects/app/domains/shop.example.com", `{"port":3000}`)
	lan.expect(403, "PUT", "/api/projects/shop/public/3000", "")
	minh.expect(403, "PUT", "/api/projects/shop/public/3000", "")
	if minh.project("shop").CanPublish {
		t.Error("a member without limits can publish")
	}
	f.do(200, "PUT", "/api/people/"+id+"/rights", `{"shop":"manage"}`)
	lan.expect(200, "PUT", "/api/projects/shop/public/80", "")
	lan.expect(200, "DELETE", "/api/projects/shop/public/80", "")
	lan.expect(400, "DELETE", "/api/projects/shop/public/80", "")

	// The record also goes when Cloudflare cannot be reached at that moment: the VPS goes on trying.
	f.cloud.SetDown(true)
	lan.expect(200, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
	if len(f.webs.State().Domains) != 0 || len(f.names()) != 2 {
		t.Errorf("here %+v, there %v", f.webs.State().Domains, f.names())
	}
	f.cloud.SetDown(false)
	if err := f.webs.RemoveAll(t.Context(), domains.Domain{Project: "none"}); err != nil {
		t.Fatal(err)
	}
	f.do(200, "PUT", "/api/projects/bank/public/80", "")
	f.do(200, "DELETE", "/api/projects/bank/public/80", "")
	if got := f.names(); len(got) != 0 {
		t.Errorf("records left: %v", got)
	}
}

func TestMembersDoNotLearnAboutCloudflare(t *testing.T) {
	f := newPublishFixture(t)
	lan, _ := f.newDeveloper("lan", 1)
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z9", Name: "secret.org", Status: "active", Account: "a9"})
	if got := lan.expect(502, "PUT", "/api/projects/app/public/3000", ""); !strings.Contains(got, "Tell the owner") || strings.Contains(got, "example.com") {
		t.Errorf("answer: %s", got)
	}
	f.do(200, "DELETE", "/api/addresses/base", "")
	lan.says(400, "PUT", "/api/projects/app/public/3000", "", "no main domain")
	if p := lan.project("app"); p.Address != "" || p.IsPublic {
		t.Errorf("without a main domain: %+v", p)
	}
}

func newSite(name string) string { return fmt.Sprintf(`{"name":%q,"repository":"a/b","env":{}}`, name) }

// In 1.3.0, a new site was public at once, and those that are public stay so.
func TestASiteIsPrivateUntilItIsPublished(t *testing.T) {
	f := newPublishFixture(t)
	f.server.StaticSites = fakeSites{f.machine}
	f.says(200, "POST", "/api/sites", newSite("docs"), `{"ok":true,"note":""}`)
	if got := f.names(); len(got) != 0 {
		t.Errorf("public at once: %v", got)
	}
	f.server.StaticSites = listedSites{fakeSites{f.machine}}
	f.says(200, "PUT", "/api/sites/docs/public", "", `{"address":"docs.example.com"}`)
	var list []siteView
	if err := json.Unmarshal([]byte(f.do(200, "GET", "/api/sites", "")), &list); err != nil || len(list) != 2 ||
		list[0].Address != "blog.example.com" || list[0].IsPublic || list[0].Progress != nil || !list[1].IsPublic || list[1].Progress == nil || list[1].Progress.State != domains.Creating {
		t.Errorf("sites %+v, %v", list, err)
	}
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "blog.example.com", Content: "192.0.2.1"})
	f.says(409, "PUT", "/api/sites/blog/public", "", "blog.example.com is already used for something else at Cloudflare")
	f.do(200, "DELETE", "/api/sites/docs/public", "")
	f.do(200, "PUT", "/api/sites/docs/public", "")
	f.do(200, "DELETE", "/api/sites/docs", `{"confirm":"docs"}`)
	if got := f.names(); !slices.Equal(got, []string{"blog.example.com"}) {
		t.Errorf("records %v", got)
	}
	f.do(200, "PUT", "/api/sites/docs/public", "")
	f.machine.incusFails = errors.New("Incus is away") // which must not keep anything on the internet
	if f.do(200, "DELETE", "/api/addresses/base", ""); len(f.webs.State().Domains) != 0 {
		t.Errorf("without a main domain: %+v", f.webs.State().Domains)
	}
}

func TestANameIsForOneThingOnly(t *testing.T) {
	f := newPublishFixture(t)
	f.server.StaticSites = sitesHere{fakeSites{f.machine}}
	lan, _ := f.newDeveloper("lan", 4)
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "secret.example.com", Content: "192.0.2.1"})
	f.do(200, "PUT", "/api/projects/bank/public/80", "")
	f.do(200, "PUT", "/api/projects/bank/public/81", "")
	// The owner hears what it is, and a developer only that it is taken.
	for name, why := range map[string]string{"shop": "shop is already the name of an instance", "blog": "blog is already the name of an instance", "secret": "already used for something else at Cloudflare", "bank-81": "bank-81.example.com is already used here"} {
		f.says(409, "POST", "/api/projects", newProject(name, 1, 1, 5), why)
		f.says(409, "POST", "/api/sites", newSite(name), why)
		f.says(409, "POST", "/api/projects/bank/restore", `{"copy":"c1","as":"`+name+`"}`, why)
		lan.says(409, "POST", "/api/projects", newProject(name, 1, 1, 5), `{"error":"The name `+name+` is taken. `+name+`-2 is free"}`)
	}
	lan.says(409, "POST", "/api/projects", newProject("mail", 1, 1, 5), "The name mail is reserved")
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	lan.expect(200, "PUT", "/api/projects/app/public/80", "")
	f.do(200, "POST", "/api/projects", newProject("app-81", 1, 1, 5))
	lan.says(409, "PUT", "/api/projects/app/public/81", "", `{"error":"This address is reserved or taken, so it cannot be published there. Tell the owner of the VPS"}`)
	f.says(409, "PUT", "/api/projects/app/public/81", "", "app-81 is already the name of an instance")

	f.cloud.SetDown(true)
	f.says(200, "POST", "/api/projects", newProject("offline", 1, 1, 5), "Cloudflare could not be asked whether offline.example.com is free")
	lan.says(200, "POST", "/api/projects", newProject("alone", 1, 1, 5), "Cloudflare could not be asked whether alone.example.com is free")
}

// A project and a site that are made at the same moment do not see each other in the lists.
func TestANameThatIsJustBeingMade(t *testing.T) {
	f := newLoggedInServer(t)
	f.machine.creating = func() { f.says(409, "POST", "/api/sites", newSite("new"), "This name is taken") }
	f.expect(200, "POST", "/api/projects", newProject("new", 1, 1, 5))
	f.machine.creating = nil
	f.expect(200, "POST", "/api/sites", newSite("new2"))
}

// sitesHere has blog, and says so.
type sitesHere struct{ fakeSites }

func (sitesHere) Exists(name string) bool { return name == "blog" }
func (sitesHere) List() []sites.View      { return []sites.View{{Config: sites.Config{Name: "blog"}}} }

// The first thing that a new VPS gets is its address, and Incus may still be starting.
func TestTheBaseNeedsNoIncus(t *testing.T) {
	f := newPublishFixture(t)
	f.do(200, "DELETE", "/api/addresses/base", "")
	f.machine.incusFails = errors.New("Incus does not answer")
	f.do(200, "PUT", "/api/addresses/base", `{"domain":"example.com"}`)
}

func TestLimitsForNobodyKnownYet(t *testing.T) {
	f := newLoggedInServer(t)
	lan, _ := f.newMember("lan", `{"shop":"manage"}`)
	if got := lan.me(); *got.Limits != (accounts.Limits{}) || *got.Used != (accounts.Limits{}) {
		t.Errorf("a member from before: %+v", got)
	}
}
