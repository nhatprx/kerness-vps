package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/accounts"
	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/domains"
	"vps-control/internal/sites"
)

type listedSites struct{ fakeSites }

func (listedSites) Exists(name string) bool { return name == "notes" || name == "docs" }

func (listedSites) List() []sites.View {
	return []sites.View{{Config: sites.Config{Name: "docs"}}, {Config: sites.Config{Name: "notes"}}}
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
	lan.says(200, "PUT", "/api/projects/app/public/3000", "", `{"address":"app.example.com","wanted":"app.example.com"}`)
	lan.says(200, "PUT", "/api/projects/app/public/8080", "", `"address":"app-8080.example.com"`)
	if p := lan.project("app"); !p.IsPublic || !slices.Equal(p.PublicPorts, []publicPort{{3000, "app.example.com"}, {8080, "app-8080.example.com"}}) {
		t.Errorf("published: %+v", p)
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

func TestASiteIsPublicAtOnce(t *testing.T) {
	f := newPublishFixture(t)
	site := func(name string) string { return fmt.Sprintf(`{"name":%q,"repository":"a/b","env":{}}`, name) }
	type answer struct {
		OK                       bool
		Address, Wanted, Problem string
	}
	create := func(name string) (a answer) {
		if err := json.Unmarshal([]byte(f.do(200, "POST", "/api/sites", site(name))), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if got := create("docs"); got != (answer{true, "docs.example.com", "docs.example.com", ""}) {
		t.Errorf("made %+v", got)
	}
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "notes.example.com", Content: "192.0.2.1"})
	if got := create("notes"); got.Address != "notes-2.example.com" || got.Wanted != "notes.example.com" {
		t.Errorf("made %+v", got)
	}
	var list []siteView
	if err := json.Unmarshal([]byte(f.do(200, "GET", "/api/sites", "")), &list); err != nil || list[1].Address != "notes-2.example.com" || !list[0].IsPublic || list[0].Name != "docs" {
		t.Errorf("sites %+v, %v", list, err)
	}
	f.do(200, "DELETE", "/api/sites/docs/public", "")
	f.do(200, "PUT", "/api/sites/docs/public", "")
	f.do(200, "DELETE", "/api/sites/docs", `{"confirm":"docs"}`)
	if got := f.names(); !slices.Equal(got, []string{"notes-2.example.com", "notes.example.com"}) {
		t.Errorf("records %v", got)
	}
	f.cloud.SetDown(true)
	if got := create("docs"); !got.OK || got.Problem == "" || got.Address != "" {
		t.Errorf("without Cloudflare: %+v", got)
	}
	f.cloud.SetDown(false)
	f.machine.incusFails = errors.New("Incus is away") // which must not keep anything on the internet
	if f.do(200, "DELETE", "/api/addresses/base", ""); len(f.webs.State().Domains) != 0 {
		t.Errorf("without a main domain: %+v", f.webs.State().Domains)
	}
}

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
