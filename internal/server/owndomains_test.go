package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"vps-control/internal/cloudflare"
	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/owndomains"
	"vps-control/internal/project"
	"vps-control/internal/store"
)

const ownScopes = "zone.read dns.read dns.write argotunnel.read argotunnel.write"

type fakeTunnels struct{ *fakeMachine }

func (f fakeTunnels) SetOwnTunnel(_ context.Context, name string, t project.OwnTunnel) error {
	return f.record("tunnel", name, t.Ports)
}
func (f fakeTunnels) DropOwnTunnel(_ context.Context, name string) error {
	return f.record("no tunnel", name)
}
func (fakeTunnels) OwnTunnels(context.Context) (map[string]string, error) { return nil, nil }
func (fakeTunnels) TunnelAddress(port int) string                         { return fmt.Sprintf("http://127.0.0.1:%d", port) }

// newOwnFixture has two developers, lan with lan.dev and minh with minh.dev, each in an account of their own. The owner has
// example.com.
func newOwnFixture(t *testing.T) (f, lan, minh *fixture, cloud *cloudflaretest.Cloud, tokens [2]string) {
	t.Helper()
	f = newLoggedInServer(t)
	cloud = cloudflaretest.New(t)
	cloud.SetZones(cloudflaretest.Zone{ID: "z1", Name: "example.com", Status: "active", Account: "a1", AccountName: "Home"},
		cloudflaretest.Zone{ID: "z2", Name: "lan.dev", Status: "active", Account: "a2", AccountName: "Lan"},
		cloudflaretest.Zone{ID: "z3", Name: "minh.dev", Status: "active", Account: "a3", AccountName: "Minh"},
		cloudflaretest.Zone{ID: "z4", Name: "example.com", Status: "active", Account: "a2", AccountName: "Lan"})
	at := cloudflare.Endpoints{API: cloud.URL, Login: cloud.URL}
	owners := cloudflare.Open(t.TempDir(), at, func() bool { return false }, func(string, bool) {})
	if err := owners.UseToken(t.Context(), cloud.TokenFor(ownScopes, "z1"), nil); err != nil {
		t.Fatal(err)
	}
	f.server.Cloudflare = owners
	own, err := owndomains.New(owndomains.Parts{Store: f.store, Projects: fakeTunnels{f.machine}, People: f.server.Accounts, Dir: t.TempDir(), Cloud: at,
		IsPaused: func() bool { return false }, Notice: func(message string, ok bool) { f.server.Monitor.Event(store.Action, message, ok) },
		IsOwners: NamesOfOwner(owners, f.server.Domains, f.server.DynDNS)})
	if err != nil {
		t.Fatal(err)
	}
	f.server.OwnDomains = own
	lan, _ = f.newDeveloper("lan", 2)
	minh, _ = f.newDeveloper("minh", 2)
	lan.server, minh.server = f.server, f.server
	lan.expect(200, "POST", "/api/projects", newProject("app", 1, 1, 5))
	minh.expect(200, "POST", "/api/projects", newProject("web", 1, 1, 5))
	return f, lan, minh, cloud, [2]string{cloud.TokenFor(ownScopes, "z2", "z4"), cloud.TokenFor(ownScopes, "z3")}
}

func (f *fixture) mine() (s owndomains.State) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(f.expect(200, "GET", "/api/my/cloudflare", "")), &s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func tokenBody(token string) string { return fmt.Sprintf(`{"token":%q}`, token) }

func TestOwnDomainsBelongToWhoAsks(t *testing.T) {
	f, lan, minh, cloud, tokens := newOwnFixture(t)
	lan.says(400, "PUT", "/api/projects/app/own-domains/shop.lan.dev", `{"port":3000}`, "Connect Cloudflare first")
	lan.expect(400, "POST", "/api/my/cloudflare", `{"token":"no"}`)
	lan.expect(400, "POST", "/api/my/cloudflare", tokenBody("a-token-that-nobody-ever-made"))
	said := lan.expect(200, "POST", "/api/my/cloudflare", tokenBody(tokens[0])) + minh.expect(200, "POST", "/api/my/cloudflare", tokenBody(tokens[1]))
	if got := minh.mine(); len(got.Zones) != 1 || got.Zones[0].Name != "minh.dev" || !got.IsConnected {
		t.Errorf("minh sees %+v", got)
	}

	// The project of somebody else, and the domain of somebody else.
	minh.expect(403, "PUT", "/api/projects/app/own-domains/a.minh.dev", `{"port":3000}`)
	minh.expect(403, "DELETE", "/api/projects/app/own-domains/a.minh.dev", ``)
	minh.expect(403, "PUT", "/api/projects/shop/own-domains/a.minh.dev", `{"port":3000}`)
	minh.says(400, "PUT", "/api/projects/web/own-domains/a.lan.dev", `{"port":3000}`, "does not have the domain")
	// Those of the owner, also for somebody who has the domain in their own account.
	for _, name := range []string{"a.example.com", "example.com", "shop.example.com"} {
		lan.says(400, "PUT", "/api/projects/app/own-domains/"+name, `{"port":3000}`, "only its owner")
	}
	for _, name := range []string{"*.lan.dev", "a.b.lan.dev", "UPPER.lan.dev", "-a.lan.dev", "a..lan.dev", "lan", "a_b.lan.dev", "a.lan.dev.", "a%20b.lan.dev", "%0aA.lan.dev", "a.lan.dev%2f..%2f..", strings.Repeat("a", 64) + ".lan.dev"} {
		lan.expect(400, "PUT", "/api/projects/app/own-domains/"+name, `{"port":3000}`)
	}
	for _, port := range []string{"0", "-1", "65536"} {
		lan.expect(400, "PUT", "/api/projects/app/own-domains/shop.lan.dev", `{"port":`+port+`}`)
	}
	if len(cloud.Records())+len(cloud.Tunnels()) != 0 {
		t.Fatalf("refused requests made %v, %v", cloud.Records(), cloud.Tunnels())
	}

	lan.expect(200, "PUT", "/api/projects/app/own-domains/shop.lan.dev", `{"port":3000}`)
	lan.expect(200, "PUT", "/api/projects/app/own-domains/lan.dev", `{"port":3000}`)
	if got := f.machine.recorded(); !slices.Contains(got, "tunnel app [3000]\n") {
		t.Errorf("did %q", got)
	}
	if got := lan.mine().Domains; len(got) != 2 || got[0].Name != "shop.lan.dev" || got[0].Project != "app" || got[0].State != "connecting" {
		t.Errorf("lan sees %+v", got)
	}
	if got := minh.mine(); len(got.Domains) != 0 {
		t.Errorf("minh sees %+v", got)
	}
	if got := minh.expect(200, "GET", "/api/own-domains", ""); strings.TrimSpace(got) != "[]" {
		t.Errorf("minh sees %s", got)
	}
	// The owner sees that they are there, gets to no connection, and can take a name away.
	list := f.expect(200, "GET", "/api/own-domains", "")
	if !strings.Contains(list, "shop.lan.dev") {
		t.Errorf("the owner sees %s", list)
	}
	f.expect(400, "GET", "/api/my/cloudflare", "")
	f.expect(400, "PUT", "/api/projects/app/own-domains/b.lan.dev", `{"port":3000}`)
	f.expect(200, "DELETE", "/api/projects/app/own-domains/shop.lan.dev", "")

	said += list + f.expect(200, "GET", "/api/events", "") + f.expect(200, "GET", "/api/people", "") + lan.expect(200, "GET", "/api/my/cloudflare", "")
	for _, secret := range cloud.Secrets() {
		if strings.Contains(said, secret) {
			t.Errorf("a secret in %s", said)
		}
	}
	lan.says(409, "DELETE", "/api/my/cloudflare", `{}`, "lan.dev")
	lan.says(200, "DELETE", "/api/my/cloudflare", `{"removeDomains":true}`, "API token still exists")
	if got := cloud.Records(); len(got) != 0 {
		t.Errorf("left %v", got)
	}
}

func TestAProjectAndAPersonTakeTheirOwnDomainsAlong(t *testing.T) {
	f, lan, minh, cloud, tokens := newOwnFixture(t)
	lan.expect(200, "POST", "/api/my/cloudflare", tokenBody(tokens[0]))
	minh.expect(200, "POST", "/api/my/cloudflare", tokenBody(tokens[1]))
	lan.expect(200, "PUT", "/api/projects/app/own-domains/lan.dev", `{"port":3000}`)
	minh.expect(200, "PUT", "/api/projects/web/own-domains/minh.dev", `{"port":3000}`)
	lan.expect(200, "DELETE", "/api/projects/app", `{"confirm":"app"}`)
	if f.server.OwnDomains.Has("app") {
		t.Error("the next project of this name would get the domains")
	}
	for _, p := range f.server.Accounts.People() {
		if p.Name == "minh" {
			f.expect(200, "DELETE", "/api/people/"+p.ID, "")
		}
	}
	if got := f.project("web").Owner; got != "owner" || f.server.OwnDomains.Has("web") {
		t.Errorf("the project belongs to %q", got)
	}
	if slices.ContainsFunc(cloud.Records(), func(r cloudflaretest.Record) bool { return r.Name == "minh.dev" }) {
		t.Error("the record is still there")
	}
}

func TestTwoPeopleWantOneName(t *testing.T) {
	f, lan, minh, cloud, _ := newOwnFixture(t)
	// Both may use the same domain, as two people of one company.
	lan.expect(200, "POST", "/api/my/cloudflare", tokenBody(cloud.TokenFor(ownScopes, "z2")))
	minh.expect(200, "POST", "/api/my/cloudflare", tokenBody(cloud.TokenFor(ownScopes, "z2")))
	var both sync.WaitGroup
	codes := make([]int, 2)
	for i, one := range []struct {
		who     *fixture
		project string
	}{{lan, "app"}, {minh, "web"}} {
		both.Go(func() {
			res, _ := one.who.send(one.who.request("PUT", "/api/projects/"+one.project+"/own-domains/shop.lan.dev", `{"port":3000}`))
			codes[i] = res.StatusCode
		})
	}
	both.Wait()
	if slices.Sort(codes); !slices.Equal(codes, []int{200, 400}) || len(cloud.Records()) != 1 || len(f.server.OwnDomains.List()) != 1 {
		t.Errorf("answers %v, records %v, names %v", codes, cloud.Records(), f.server.OwnDomains.List())
	}
}
