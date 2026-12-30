package domains

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func (f *fixture) setBase(base, vps, dev string, takeOver bool) error {
	return f.SetBase(f.t.Context(), base, map[string]string{OwnerDoor: vps, DevDoor: dev}, takeOver)
}

func (f *fixture) doorNames() []string { return []string{f.DoorName(OwnerDoor), f.DoorName(DevDoor)} }

func TestBaseFromStartToEnd(t *testing.T) {
	f := setup(t)
	if err := f.setBase("example.com", "home", "", false); err != nil {
		t.Fatal(err)
	}
	if got := f.rules()[:2]; f.Base() != "example.com" || got[0] != (rule{"home.example.com", "unix:/run/vps-control-door/owner.sock"}) || got[1] != (rule{"dev.example.com", "unix:/run/vps-control-door/dev.sock"}) {
		t.Errorf("%q leads to %v", f.Base(), got)
	}
	// Nobody else may use the name, and no other kind of name can get to the socket.
	if err := f.Set(t.Context(), Domain{Name: "dev.example.com", Project: "shop", Port: 80}, true); err == nil {
		t.Error("a project took the name of a door")
	}
	if err := errors.Join(f.SetDoor(t.Context(), DevDoor, false, false), f.setBase("example.com", "dev", "home", false)); err != nil {
		t.Fatal(err)
	}
	if got := f.doorNames(); !slices.Equal(got, []string{"dev.example.com", ""}) || !slices.Equal(f.names(), got[:1]) {
		t.Errorf("after an exchange, with one of them off: %v, %v", got, f.names())
	}
	if err := f.SetDoor(t.Context(), DevDoor, true, false); err != nil || f.DoorName(DevDoor) != "home.example.com" {
		t.Errorf("on again: %v, %v", f.doorNames(), err)
	}
	f.open()
	if f.Base() != "example.com" || f.DoorName(OwnerDoor) != "dev.example.com" {
		t.Errorf("after a restart: %q, %v", f.Base(), f.doorNames())
	}
	f.set("shop.example.com", "shop", 80)
	if err := f.RemoveBase(t.Context()); err != nil || f.Base() != "" || !slices.Equal(f.names(), []string{"shop.example.com"}) {
		t.Errorf("without a base: %q, %v, %v", f.Base(), f.names(), err)
	}
	if err := f.setBase("example.com", "home", "dev", false); err != nil {
		t.Fatal(err)
	}
	if left, err := f.Disconnect(t.Context()); err != nil || len(left) > 0 || f.Base() != "" || f.doorNames()[1] != "" || len(f.records()) != len(foreign) {
		t.Errorf("disconnected: %v, %v, %q, %+v", left, err, f.Base(), f.records())
	}
}

// Whatever is refused changes nothing, here and at Cloudflare.
func TestBaseThatIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ base, vps, dev, says string }{
		"not there":            {"unknown.com", "home", "dev", "It has: example.com, example.net, example.org, waiting.com"},
		"below a domain":       {"home.example.com", "home", "dev", "does not have home.example.com"},
		"not active":           {"waiting.com", "home", "dev", "not active"},
		"no domain":            {"example", "home", "dev", "not valid"},
		"twice the same":       {"example.com", "dev", "", "must be different"},
		"two parts":            {"example.com", "a.b", "dev", "first part"},
		"used by somebody":     {"example.com", "home", "www", "www.example.com is already used"},
		"used by Auto-update":  {"example.com", "", "dev", "vps.example.com is already used"},
		"used by another VPS":  {"example.com", "home", "other", "other.example.com was set up by VPS Control on another VPS"},
		"used here by project": {"example.com", "home", "shop", "already used here"},
	} {
		f := setup(t)
		f.set("shop.example.com", "shop", 80)
		before := f.records()
		if err := f.setBase(c.base, c.vps, c.dev, false); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		if f.Base() != "" || len(f.State().Domains) != 1 || !slices.Equal(f.records(), before) {
			t.Errorf("%s changed something: %q, %+v, %+v", name, f.Base(), f.State(), f.records())
		}
	}
	f := setup(t)
	if err := f.setBase("example.com", "home", "other", true); err != nil || f.DoorName(DevDoor) != "other.example.com" {
		t.Errorf("taking over: %v", err)
	}
	if err := f.setBase("example.net", "home", "dev", false); err == nil || !strings.Contains(err.Error(), "Remove it first") {
		t.Errorf("another main domain: %v", err)
	}
}

func TestBaseThatFailsHalfway(t *testing.T) {
	f := setup(t)
	f.connector.err = errors.New("no cloudflared")
	if err := f.setBase("example.com", "home", "dev", false); err == nil {
		t.Fatal("no error")
	}
	f.connector.err = nil
	f.check(t.Context())
	if f.Base() != "" || len(f.State().Domains) != 0 || !slices.Equal(f.records(), foreign) {
		t.Errorf("left behind: %q, %+v, %+v", f.Base(), f.State(), f.records())
	}
}

// A version from before the doors keeps only what it knows. The name then leads nowhere, and may not become a door again
// without the owner.
func TestDoorAfterAnOlderVersion(t *testing.T) {
	f := setup(t)
	if err := f.setBase("example.com", "home", "dev", false); err != nil {
		t.Fatal(err)
	}
	var old struct {
		Account, Tunnel, Name string
		Domains               []struct {
			Name, Project, Site string
			Port                int
		}
	}
	if err := json.Unmarshal(f.store.raw, &old); err != nil {
		t.Fatal(err)
	}
	f.store.raw, _ = json.Marshal(old)
	f.open()
	if f.Base() != "" || len(f.State().Domains) != 0 {
		t.Errorf("%q, %+v", f.Base(), f.State())
	}
	f.check(t.Context())
	if got := f.names(); len(got) != 0 {
		t.Errorf("still at Cloudflare: %v", got)
	}
	if err := f.setBase("example.com", "home", "dev", false); err != nil {
		t.Errorf("once more: %v", err)
	}
}
