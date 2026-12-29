package domains

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/cloudflare"
	"vps-control/internal/cloudflare/cloudflaretest"
)

// restore is a backup of the dashboard that comes back.
func (f *fixture) restore(backup []byte) {
	f.t.Helper()
	f.store.raw = backup
	if err := f.Reload(); err != nil {
		f.t.Fatal(err)
	}
}

// isClean checks that nothing at all is left of the domains.
func (f *fixture) isClean(when string) {
	f.t.Helper()
	isLive := slices.ContainsFunc(f.cloud.Tunnels(), func(t cloudflaretest.Tunnel) bool { return t.DeletedAt == nil })
	if !reflect.DeepEqual(f.records(), foreign) || isLive || f.connector.token != "" || len(f.projects.open["shop"])+len(f.projects.open["blog"]) != 0 ||
		len(f.settings.Domains)+len(f.settings.Leaving)+len(f.settings.Old) != 0 {
		f.t.Errorf("%s: records %+v, tunnels %+v, connector %q, ports %v, settings %+v", when, f.records(), f.cloud.Tunnels(), f.connector.token, f.projects.open, f.settings)
	}
}

func TestRepairFinishesARemoval(t *testing.T) {
	blog := Domain{Name: "blog.example.net", Project: "blog", Port: 80}
	for name, others := range map[string][]string{"with another domain": {"shop.example.com"}, "the only domain": nil} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.setTo(blog)
			for _, other := range others {
				f.set(other, "shop", 3000)
			}
			f.connection.err = cloudflare.ErrEnded
			if err := f.Remove(t.Context(), blog); err == nil {
				t.Error("no word about the failure")
			}
			f.cloud.DeleteTunnels()
			f.connection.err = nil
			// The record cannot be deleted at first, and a start of the dashboard forgets nothing.
			f.cloud.Fail("/zones/z2/dns_records", cloudflaretest.Fault{Status: 502})
			f.repairNow()
			if len(f.settings.Leaving) != 1 || len(f.settings.Old) != 1 {
				t.Errorf("forgotten: %+v", f.settings)
			}
			f.open()
			f.check(t.Context())
			if len(f.cloud.Records()) != len(foreign)+len(others) || f.settings.Leaving != nil || f.settings.Old != nil || f.settings.Repair {
				t.Errorf("records %+v, settings %+v", f.records(), f.settings)
			}
			f.setTo(blog)
		})
	}
}

// Nobody could see or remove such a name any more.
func TestRestoreTakesOffWhatTheBackupDoesNotHave(t *testing.T) {
	before := all(t)
	backups := map[string]func(f *fixture) []byte{
		"without a tunnel": func(f *fixture) []byte {
			return []byte(`{"account":"","tunnel":"","name":"","domains":null,"leaving":null}`)
		},
		"another tunnel, which is gone": func(f *fixture) []byte {
			f.set("old.example.com", "shop", 3000)
			old := slices.Clone(f.store.raw)
			if left, err := f.Disconnect(t.Context()); left != nil || err != nil {
				t.Fatal(left, err)
			}
			return old
		},
		"a tunnel of somebody else": func(f *fixture) []byte { return before.store.raw },
	}
	for name, backup := range backups {
		for _, isEnded := range []bool{false, true} {
			f := setup(t)
			raw := backup(f)
			f.set("new.example.com", "blog", 8080)
			f.setTo(Domain{Name: "files2.example.com", Storage: true})
			if isEnded {
				f.connection.err = cloudflare.ErrEnded
			}
			f.restore(raw)
			if f.connector.token != "" || f.State().Connected || len(f.events) != 1 || !strings.Contains(f.events[0], "new.example.com, files2.example.com") {
				t.Errorf("%s: connector %q, events %q", name, f.connector.token, f.events)
			}
			f.open() // the power goes out
			if f.check(t.Context()); isEnded {
				if slices.Contains(f.projects.open["blog"], 8080) || len(f.settings.Old) == 0 {
					t.Errorf("%s: ports %v, settings %+v", name, f.projects.open, f.settings)
				}
				left, err := f.Disconnect(t.Context())
				said := strings.Join(left, ". ")
				if err != nil || !strings.Contains(said, "files2.example.com") || !strings.Contains(said, "new.example.com") || !strings.Contains(said, f.tunnel().Name) {
					t.Errorf("%s: left %q, %v", name, left, err)
				}
				continue
			}
			if f.settings.Repair || f.settings.Leaving != nil || f.settings.Old != nil ||
				slices.ContainsFunc(f.cloud.Records(), func(r cloudflaretest.Record) bool {
					return r.Name == "new.example.com" || r.Name == "files2.example.com"
				}) {
				t.Errorf("%s: records %+v, settings %+v", name, f.records(), f.settings)
			}
			if len(f.State().Domains) > 0 && (len(f.names()) != len(f.State().Domains) || !f.isConnected()) {
				t.Errorf("%s: records %+v", name, f.records())
			}
			if left, err := f.Disconnect(t.Context()); left != nil || err != nil {
				t.Errorf("%s: left %q, %v", name, left, err)
			}
			f.isClean(name)
		}
	}
}

func TestDisconnectRightAfterARestore(t *testing.T) {
	f := all(t)
	f.restore([]byte(`{}`))
	if left, err := f.Disconnect(t.Context()); left != nil || err != nil {
		t.Errorf("left %q, %v", left, err)
	}
	f.isClean("before Run looked")

	// Whatever fails, all that is still there is named.
	for call := 1; ; call++ {
		f := all(t)
		f.restore([]byte(`{}`))
		before := f.cloud.Total()
		f.cloud.FailCall(call, cloudflaretest.Fault{Status: 502})
		left, err := f.Disconnect(t.Context())
		said := strings.Join(left, ". ")
		tunnel := f.cloud.Tunnels()[0]
		if err != nil || strings.Contains(said, tunnel.Name) != (tunnel.DeletedAt == nil) {
			t.Errorf("request %d: tunnel %+v, said %q, %v", call, tunnel, left, err)
		}
		for _, name := range allNames {
			if isThere := slices.ContainsFunc(f.cloud.Records(), func(r cloudflaretest.Record) bool { return r.Name == name }); isThere != strings.Contains(said, name) {
				t.Errorf("request %d: %s is there: %v, but said %q", call, name, isThere, left)
			}
		}
		if f.cloud.Total()-before < call {
			break
		}
	}
}

// The same tunnel goes on for the names that the backup has.
func TestRestoreWithTheSameTunnel(t *testing.T) {
	f := setup(t)
	f.set("shop.example.com", "shop", 3000)
	backup := slices.Clone(f.store.raw)
	f.set("shop.example.com", "shop", 4000)
	f.set("blog.example.net", "blog", 80)
	token := f.connector.token
	f.restore(backup)
	if f.connector.token != token {
		t.Error("the tunnel was stopped for nothing")
	}
	f.check(t.Context())
	if !slices.Equal(f.names(), []string{"shop.example.com"}) || len(f.rules()) != 2 || !slices.Equal(f.projects.open["shop"], []int{3000}) || len(f.projects.open["blog"]) != 0 ||
		f.settings.Leaving != nil || len(f.alerts) != 0 {
		t.Errorf("records %+v, rules %v, ports %v, settings %+v, alerts %q", f.records(), f.rules(), f.projects.open, f.settings, f.alerts)
	}
}

// A repair makes the new tunnel with the name of the deleted one, so a backup from before finds that again.
func TestRestoreFindsTheTunnelOfNow(t *testing.T) {
	f := all(t)
	backup := slices.Clone(f.store.raw)
	f.cloud.DeleteTunnels()
	f.repairNow()
	now := f.tunnel().ID
	f.restore(backup)
	f.check(t.Context())
	f.isWhole("restored")
	if f.tunnel().ID != now {
		t.Error("made another one")
	}
}

func TestAnOldTunnelIsDeletedLater(t *testing.T) {
	f := all(t)
	f.connector.stopErr = errors.New("systemd is busy")
	f.restore([]byte(`{}`))
	if len(f.alerts) != 1 || !strings.Contains(f.alerts[0], unit) {
		t.Errorf("alerts %q", f.alerts)
	}
	f.check(t.Context())
	if f.connector.token == "" || len(f.settings.Old) != 1 {
		t.Fatalf("settings %+v", f.settings)
	}
	f.connector.stopErr = nil
	right := f.connection.client.Token
	f.connection.client.Token = f.cloud.Token("zone.read dns.write")
	for range 2 * toleratedFailures {
		f.check(t.Context())
	}
	if s := f.State(); len(f.settings.Old) != 1 || len(f.cloud.Records()) != len(foreign) || s.Error == nil || !strings.Contains(*s.Error, cloudflare.TunnelRight) || len(f.alerts) != 2 {
		t.Errorf("state %+v, settings %+v, alerts %q", s, f.settings, f.alerts)
	}
	f.connection.client.Token = right
	path := f.settings.Old[0].path()
	f.cloud.Fail(path, cloudflaretest.Fault{Lost: true}) // it is deleted, but nobody hears of it
	f.check(t.Context())
	f.isClean("later")
}
