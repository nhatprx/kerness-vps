package domains

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/cloudflare"
	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/project"
)

// all has a domain of every kind.
func all(t *testing.T) *fixture {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	f.set("blog.example.net", "blog", 80)
	f.setTo(Domain{Name: "site.example.com", Site: "docs"})
	f.setTo(Domain{Name: "files.example.com", Storage: true})
	f.setTo(Domain{Name: "agents.example.com", Pool: true})
	return f
}

var allNames = []string{"agents.example.com", "blog.example.net", "files.example.com", "shop.example.com", "site.example.com"}

// isWhole checks that everything leads here, and that nothing is left of what was before.
func (f *fixture) isWhole(when string) {
	f.t.Helper()
	if !slices.Equal(f.names(), allNames) || len(f.rules()) != len(allNames)+1 || !f.isConnected() || len(f.cloud.Records()) != len(foreign)+len(allNames) ||
		!slices.Equal(f.projects.open["shop"], []int{3000}) || !slices.Equal(f.projects.open["blog"], []int{80}) || f.settings.Repair || f.settings.Old != nil {
		f.t.Errorf("%s: records %v, rules %v, connector %q, ports %v, repair %v, old %v", when, f.records(), f.rules(), f.connector.token, f.projects.open, f.settings.Repair, f.settings.Old)
	}
}

func (f *fixture) repairNow() {
	f.t.Helper()
	if err := f.Repair(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
	f.check(f.t.Context())
}

func (f *fixture) deleteRecord(name string) {
	f.t.Helper()
	for _, r := range f.cloud.Records() {
		if r.Name == name {
			if err := f.connection.client.Delete(f.t.Context(), r.Zone, r.ID); err != nil {
				f.t.Fatal(err)
			}
		}
	}
}

func TestRepairBringsBackWhatIsMissing(t *testing.T) {
	f := all(t)
	f.deleteRecord("files.example.com")
	f.projects.open["shop"], f.connector.token = nil, ""
	f.repairNow()
	f.isWhole("a record")
	if !slices.Equal(f.events, []string{"Repaired the domains"}) || len(f.alerts) != 0 {
		t.Errorf("events %q, alerts %q", f.events, f.alerts)
	}
	writes := f.cloud.Total()
	f.repairNow()
	if calls := f.cloud.Total() - writes; calls > 12 { // the tunnel, three for cloudflared, the domains, one for each record, and the check at the end
		t.Errorf("%d requests, although nothing was missing", calls)
	}
	f.isWhole("again")
}

func TestRepairMakesADeletedTunnelAgain(t *testing.T) {
	f := all(t)
	before, token := f.tunnel().ID, f.connector.token
	f.cloud.DeleteTunnels()
	f.connected = false
	for range toleratedFailures {
		f.check(t.Context())
	}
	if s := f.State(); s.Error == nil || !strings.Contains(*s.Error, "Press Repair") || len(f.alerts) != 1 {
		t.Errorf("state %+v, alerts %q", s, f.alerts)
	}
	f.repairNow()
	f.isWhole("the tunnel")
	if f.tunnel().ID == before || f.connector.token == token {
		t.Error("the old tunnel is still in use")
	}
	f.cloud.SetTunnels("healthy")
	f.check(t.Context())
	if s := f.State(); s.Error != nil || !s.Connected {
		t.Errorf("state %+v", s)
	}

	// Without domains, there is nothing to make it for.
	for _, d := range f.State().Domains {
		if err := f.Remove(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	f.cloud.DeleteTunnels()
	f.repairNow()
	if f.settings.Tunnel != "" || f.settings.Repair || len(f.cloud.Tunnels()) != 2 {
		t.Errorf("settings %+v, %d tunnels", f.settings, len(f.cloud.Tunnels()))
	}
	f.set("shop.example.com", "shop", 3000)
	if !slices.Equal(f.names(), []string{"shop.example.com"}) {
		t.Errorf("records %v", f.names())
	}
}

// Whatever fails, and also when nobody knows whether it was done, the next try finishes the work. The dashboard starts
// again in between, so only what is on the disk counts.
func TestRepairIsCutOffAnywhere(t *testing.T) {
	for name, fault := range map[string]cloudflaretest.Fault{"not done": {Status: 502}, "the answer is lost": {Lost: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for call := 1; ; call++ {
				f := all(t)
				f.cloud.DeleteTunnels()
				f.deleteRecord("site.example.com")
				if err := f.Repair(t.Context()); err != nil {
					t.Fatal(err)
				}
				before := f.cloud.Total()
				f.cloud.FailCall(call, fault)
				f.check(t.Context())
				if f.cloud.Total()-before < call { // it was done before that
					if call < 15 {
						t.Errorf("only %d requests", call)
					}
					f.isWhole("nothing failed")
					return
				}
				f.open()
				f.check(t.Context())
				f.isWhole(fmt.Sprint("request ", call))
			}
		})
	}
}

func TestRepairWhenTheDiskFails(t *testing.T) {
	for save := 1; save <= 3; save++ { // that it is wanted, the new tunnel, and that it is done
		f := all(t)
		f.cloud.DeleteTunnels()
		if err := f.Repair(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.store.failAt = save
		f.check(t.Context())
		if f.store.failAt > 0 {
			t.Fatalf("only %d saved", save-1)
		}
		if save == 1 { // nobody knows of it after a start, so the owner has to be told
			if len(f.alerts) != 1 {
				t.Errorf("alerts %q", f.alerts)
			}
			f.repairNow()
		} else {
			f.open()
			f.check(t.Context())
		}
		f.isWhole(fmt.Sprint("saving ", save))
	}
}

func TestRepairLeavesForeignRecordsAlone(t *testing.T) {
	f := all(t)
	f.deleteRecord("shop.example.com")
	f.deleteRecord("site.example.com")
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "A", Name: "shop.example.com", Content: "192.0.2.9"})
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z1", Type: "CNAME", Name: "site.example.com", Content: "t9.cfargotunnel.com", Comment: cloudflare.Mark})
	f.deleteRecord("agents.example.com")
	before := f.records()
	f.repairNow()
	after := f.records()
	if !reflect.DeepEqual(after[:len(before)], before) || !slices.Equal(f.names(), []string{"agents.example.com", "blog.example.net", "files.example.com"}) {
		t.Errorf("records %+v", after)
	}
	if len(f.alerts) != 2 || !strings.Contains(f.alerts[0], "shop.example.com") || !strings.Contains(f.alerts[1], "site.example.com leads to another VPS") || f.settings.Repair {
		t.Errorf("alerts %q", f.alerts)
	}

	// The owner takes the second one back.
	if err := f.Set(t.Context(), Domain{Name: "site.example.com", Site: "docs"}, true); err != nil || !slices.Contains(f.names(), "site.example.com") {
		t.Errorf("%v, %v", f.names(), err)
	}
}

func TestRepairWithoutTheDomain(t *testing.T) {
	f := all(t)
	delete(f.projects.open, "shop")
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z1", Name: "example.com", Status: "active", Account: "a1"}, cloudflaretest.Zone{ID: "z2", Name: "example.net", Status: "active", Account: "a2"})
	f.repairNow()
	if f.settings.Repair || len(f.alerts) != 1 || !strings.Contains(f.alerts[0], "blog.example.net does not work") || !strings.Contains(fmt.Sprint(f.events), "the instance shop, which is not here") {
		t.Errorf("alerts %q, events %q", f.alerts, f.events)
	}
}

// A backup has the settings, but neither the token of cloudflared nor the connection to Cloudflare.
func TestDomainsComeBackAfterARestore(t *testing.T) {
	old := all(t)
	f := setup(t)
	f.connection.err = cloudflare.ErrNotConnected
	delete(f.projects.open, "blog")
	f.store.raw = old.store.raw
	if err := errors.Join(f.Reload(), f.Reconnect(t.Context(), "")); err != nil {
		t.Fatal(err)
	}
	f.check(t.Context())
	f.projects.open["blog"] = nil // comes back later than the settings
	if err := errors.Join(f.Reconnect(t.Context(), "blog"), f.Reconnect(t.Context(), "nothing")); err != nil {
		t.Fatal(err)
	}
	if s := f.State(); len(s.Domains) != len(allNames) || s.Connected || s.Error != nil || len(f.alerts)+len(f.events) != 0 || !slices.Equal(f.projects.open["blog"], []int{80}) {
		t.Errorf("before connecting: state %+v, alerts %q, events %q, ports %v", s, f.alerts, f.events, f.projects.open)
	}
	if err := f.Repair(t.Context()); err != cloudflare.ErrNotConnected {
		t.Errorf("Repair without a connection: %v", err)
	}
	f.connection.err = nil
	f.repairNow()
	f.isWhole("after connecting")
}

func TestAFailedRepairIsReportedOnceAndTriedAgain(t *testing.T) {
	f := all(t)
	right := f.connection.client.Token
	f.deleteRecord("shop.example.com")
	f.cloud.SetTunnels("healthy")
	f.check(t.Context())
	f.connection.client.Token = f.cloud.Token("zone.read dns.read argotunnel.write")
	f.repairNow()
	for range 3 {
		f.checked = time.Time{}
		f.check(t.Context())
	}
	if s := f.State(); s.Error == nil || !strings.Contains(*s.Error, cloudflare.DNSRight) || len(f.alerts) != 1 || len(f.events) != 0 {
		t.Errorf("state %+v, alerts %q, events %q", s, f.alerts, f.events)
	}
	f.connection.client.Token = right
	f.checked = time.Time{}
	f.check(t.Context())
	if f.State().Error == nil {
		t.Error("tried again at once")
	}
	f.repairAt = time.Time{}
	f.check(t.Context())
	f.isWhole("later")
	if f.State().Error != nil || !slices.Equal(f.events, []string{"Repaired the domains", "Domains work again"}) {
		t.Errorf("state %+v, events %q", f.State(), f.events)
	}
}

// Nobody waits at the button for a repair that is under way, and Run hears of the wish by itself.
func TestRepairGoesOnInTheBackground(t *testing.T) {
	f := all(t)
	f.deleteRecord("shop.example.com")
	f.busy.Lock()
	if err := f.Repair(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.busy.Unlock()
	f.connected, f.checked = true, time.Now() // so that only the wish makes it look
	repaired := make(chan struct{})
	f.notice = func(message string, _ bool) {
		if message == "Repaired the domains" {
			close(repaired)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); f.Run(ctx) }()
	select {
	case <-repaired:
	case <-time.After(10 * time.Second):
		t.Error("nothing happened")
	}
	stop()
	<-ended
	f.isWhole("by Run")
}

// The page has no button for a repair while there are no domains.
func TestTheFirstDomainAfterTheTunnelWasDeleted(t *testing.T) {
	f := setup(t)
	d := Domain{Name: "shop.example.com", Project: "shop", Port: 3000}
	f.setTo(d)
	if err := f.Remove(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	f.cloud.DeleteTunnels()
	f.setTo(d)
	if !slices.Equal(f.names(), []string{"shop.example.com"}) || !f.isConnected() {
		t.Errorf("records %v", f.names())
	}
}

func TestAnotherAccountAfterTheLastDomain(t *testing.T) {
	f := setup(t)
	d := Domain{Name: "shop.example.com", Project: "shop", Port: 3000}
	f.setTo(d)
	f.cloud.Fail("/zones", cloudflaretest.Fault{Status: 502})
	if err := f.Remove(t.Context(), d); err == nil {
		t.Error("no word about the failure")
	}
	other := cloudflare.Client{API: f.cloud.URL, Token: "a token of somebody else"}
	if err := f.Accepts(t.Context(), other, nil); err == nil || !strings.Contains(err.Error(), "shop.example.com") {
		t.Errorf("a record is still in the old account: %v", err)
	}
	f.check(t.Context())
	if err := f.Accepts(t.Context(), other, nil); err != nil {
		t.Errorf("nothing is left there: %v", err)
	}
	f.connection.client = other
	f.repairNow()
	for range 2 * toleratedFailures {
		f.check(t.Context())
	}
	if len(f.alerts) != 0 || f.settings.Repair {
		t.Errorf("alerts %q", f.alerts)
	}
}

func TestAFirstTunnelIsFoundAgain(t *testing.T) {
	f := setup(t)
	f.cloud.Fail("/accounts/a1/cfd_tunnel", cloudflaretest.Fault{Lost: true})
	d := Domain{Name: "shop.example.com", Project: "shop", Port: 3000}
	if err := f.Set(t.Context(), d, false); err == nil {
		t.Error("no word about the failure")
	}
	f.open()
	f.setTo(d)
	if !slices.Equal(f.names(), []string{"shop.example.com"}) || len(f.cloud.Tunnels()) != 1 {
		t.Errorf("records %v, tunnels %v", f.names(), f.cloud.Tunnels())
	}
}

func TestAnotherAccount(t *testing.T) {
	f := setup(t)
	zones := func(accounts ...string) (list []cloudflare.Zone) {
		for _, account := range accounts {
			z := cloudflare.Zone{Name: account + ".example"}
			z.Account.ID = account
			list = append(list, z)
		}
		return list
	}
	if err := f.Accepts(t.Context(), f.connection.client, zones("a9")); err != nil {
		t.Errorf("without domains: %v", err)
	}
	f.set("shop.example.com", "shop", 3000)
	other := cloudflare.Client{API: f.cloud.URL, Token: "a token of somebody else"}
	if err := f.Accepts(t.Context(), other, zones("a9", "a1")); err != nil {
		t.Errorf("the same account: %v", err)
	}
	if err := f.Accepts(t.Context(), f.connection.client, zones("a9")); err != nil { // no domain, but the tunnel is there
		t.Errorf("the same account without domains: %v", err)
	}
	if err := f.Accepts(t.Context(), other, zones("a9")); err == nil || !strings.Contains(err.Error(), "shop.example.com") {
		t.Errorf("another account: %v", err)
	}
	f.cloud.SetDown(true)
	if err := f.Accepts(t.Context(), other, zones("a9")); err == nil || errors.As(err, new(project.InputError)) {
		t.Errorf("Cloudflare is away: %v", err)
	}
	f.cloud.SetDown(false)

	// When the last domain is gone, the next one may be in another account.
	if err := f.Remove(t.Context(), Domain{Name: "shop.example.com", Project: "shop"}); err != nil {
		t.Fatal(err)
	}
	f.set("shop.example.org", "shop", 3000)
	f.check(t.Context())
	tunnels := f.cloud.Tunnels()
	if len(tunnels) != 2 || tunnels[0].DeletedAt == nil || tunnels[1].Account != "a2" || f.tunnel().ID != f.settings.Tunnel || !f.isConnected() || f.settings.Old != nil || len(f.alerts)+len(f.events) != 0 {
		t.Errorf("tunnels %+v, settings %+v, alerts %q, events %q", tunnels, f.settings, f.alerts, f.events)
	}
}

// Then only the owner can delete the old tunnel.
func TestAnotherAccountWithoutTheOldOne(t *testing.T) {
	f := setup(t)
	d := Domain{Name: "shop.example.com", Project: "shop", Port: 3000}
	f.setTo(d)
	if err := f.Remove(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	old := f.cloud
	f.cloud = cloudflaretest.New(t)
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z3", Name: "example.org", Status: "active", Account: "a2"})
	f.connection.client = cloudflare.Client{API: f.cloud.URL, Token: f.cloud.Token(allRights)}
	f.set("shop.example.org", "shop", 3000)
	for range 3 {
		f.check(t.Context())
	}
	if len(f.events) != 1 || !strings.Contains(f.events[0], old.Tunnels()[0].Name) || f.settings.Old != nil || !slices.Equal(f.names(), []string{"shop.example.org"}) {
		t.Errorf("events %q, settings %+v", f.events, f.settings)
	}
}

func TestDisconnectNamesWhatStays(t *testing.T) {
	for call := 1; ; call++ {
		f := all(t)
		before := f.cloud.Total()
		f.cloud.FailCall(call, cloudflaretest.Fault{Status: 502})
		left, err := f.Disconnect(t.Context())
		if err != nil || f.connector.token != "" || len(f.State().Domains) != 0 || f.settings.Tunnel != "" || len(f.projects.open["shop"]) != 0 {
			t.Fatalf("request %d: %v, %+v", call, err, f.settings)
		}
		said := strings.Join(left, ". ")
		for _, name := range allNames {
			isThere := slices.ContainsFunc(f.cloud.Records(), func(r cloudflaretest.Record) bool { return r.Name == name })
			if isThere != strings.Contains(said, name) {
				t.Errorf("request %d: %s is there: %v, but said %q", call, name, isThere, left)
			}
		}
		tunnel := f.cloud.Tunnels()[0]
		if isThere := tunnel.DeletedAt == nil; isThere != strings.Contains(said, tunnel.Name) {
			t.Errorf("request %d: the tunnel is there: %v, but said %q", call, isThere, left)
		}
		if f.cloud.Total()-before < call {
			if left != nil || !reflect.DeepEqual(f.records(), foreign) {
				t.Errorf("nothing failed, but %q, %+v", left, f.records())
			}
			return
		}
	}
}

func TestDisconnectAlwaysEnds(t *testing.T) {
	for name, breaks := range map[string]func(f *fixture){
		"Cloudflare is away":   func(f *fixture) { f.cloud.SetDown(true) },
		"the connection ended": func(f *fixture) { f.connection.err = cloudflare.ErrEnded },
		"no rights":            func(f *fixture) { f.connection.client.Token = "wrong" },
	} {
		f := all(t)
		breaks(f)
		left, err := f.Disconnect(t.Context())
		if err != nil || len(left) != 2 || !strings.Contains(left[0], strings.Join(allNames, ", ")) || !strings.Contains(left[1], f.cloud.Tunnels()[0].Name) ||
			len(f.State().Domains) != 0 || f.connector.token != "" {
			t.Errorf("%s: %q, %v", name, left, err)
		}
	}

	// cloudflared cannot be stopped, and one project is busy. Both are no reason to keep the rest.
	f := all(t)
	f.connector.stopErr, f.projects.err = errors.New("systemd is busy"), errors.New("busy")
	left, err := f.Disconnect(t.Context())
	if err != nil || len(left) != 1 || !strings.Contains(left[0], unit) || !reflect.DeepEqual(f.records(), foreign) {
		t.Errorf("%q, %v, %+v", left, err, f.records())
	}
	// The ports need no Cloudflare, so they are closed later.
	f.projects.err, f.connection.err = nil, cloudflare.ErrNotConnected
	f.open()
	f.check(t.Context())
	if len(f.projects.open["shop"])+len(f.projects.open["blog"]) != 0 || f.settings.Leaving != nil {
		t.Errorf("ports %v, leaving %v", f.projects.open, f.settings.Leaving)
	}

	// Nothing is taken away when nobody could say so after the next start.
	f = all(t)
	f.store.err = errors.New("disk full")
	if _, err := f.Disconnect(t.Context()); err == nil || len(f.State().Domains) != len(allNames) || !slices.Equal(f.names(), allNames) {
		t.Errorf("%v, %v", err, f.names())
	}
}

// Such as one that is only in a newer state than the backup that was restored.
func TestDisconnectAlsoFindsForgottenRecords(t *testing.T) {
	f := all(t)
	f.settings.Domains = f.settings.Domains[:1]
	if left, err := f.Disconnect(t.Context()); err != nil || left != nil || !reflect.DeepEqual(f.records(), foreign) {
		t.Errorf("%q, %v, %+v", left, err, f.records())
	}
}

func TestDisconnectWithoutATunnel(t *testing.T) {
	f := all(t)
	f.cloud.DeleteTunnels() // by the owner at Cloudflare
	if err := f.Remove(t.Context(), Domain{Name: "blog.example.net", Project: "blog"}); err == nil || !strings.Contains(err.Error(), "deleted at Cloudflare") {
		t.Errorf("with other domains that do not work: %v", err)
	}
	if left, err := f.Disconnect(t.Context()); err != nil || left != nil || !reflect.DeepEqual(f.records(), foreign) {
		t.Errorf("%q, %v, %+v", left, err, f.records())
	}
}
