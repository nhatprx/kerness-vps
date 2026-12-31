package domains

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCheckName(t *testing.T) {
	f := setup(t)
	f.here = []string{"docs"}
	why := func(name string) string {
		t.Helper()
		note, err := f.LookUpName(t.Context(), name)
		if err == nil {
			return note
		}
		if !errors.As(err, new(TakenError)) {
			t.Errorf("%s: %v", name, err)
		}
		return err.Error()
	}
	// Without a main domain, only what is here counts, and the names that no address can have later.
	for name, want := range map[string]string{"docs": "docs is already the name of an instance. Choose another name", "login": "The name login is reserved. Choose another name", "theirs": "", "app": ""} {
		if got := why(name); got != want {
			t.Errorf("without a main domain, %s: %q", name, got)
		}
	}
	f.useBase(base)
	f.set("typed.example.com", "blog", 80)
	if err := f.keepBase(base, map[string]string{DevDoor: "team"}); err != nil { // a door that is off
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"theirs": "theirs.example.com is already used for something else at Cloudflare", "other": "other.example.com was set up by Kerness on another VPS",
		"typed": "typed.example.com is already used here", "team": "team.example.com is already used here", "app": "",
	} {
		if got := why(name); !strings.HasPrefix(got, want) || want == "" && got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
	// It does not say why Cloudflare did not answer, because everybody who may make a project reads it.
	f.cloud.SetDown(true)
	if got := why("app"); !strings.HasPrefix(got, "Cloudflare could not be asked whether app.example.com is free") {
		t.Errorf("without Cloudflare: %q", got)
	}
	if got := why("docs"); !strings.HasPrefix(got, "docs is already") {
		t.Errorf("without Cloudflare: %q", got)
	}
	f.cloud.SetDown(false)

	// A project that was lost and is made again gets its address back.
	f.projects.open["lost"] = nil
	f.publishes(Domain{Project: "lost", Port: 80}, "lost")
	if got := why("lost"); got != "" {
		t.Errorf("its own address: %q", got)
	}
}

// old are the settings of version 1.3.0, with a site and two projects that wanted the same name.
func old(t *testing.T) *fixture {
	f := setup(t)
	f.set("a.example.com", "shop", 1) // makes the tunnel
	f.deleteRecord("a.example.com")
	var s settings
	if err := json.Unmarshal(f.store.raw, &s); err != nil {
		t.Fatal(err)
	}
	s.Base, s.Fresh = base, nil
	s.Domains = []Domain{{Name: "shop.example.com", Site: "shop", Automatic: Main}, {Name: "shop-2.example.com", Project: "shop", Port: 80, Automatic: Main},
		{Name: "shop-8080-2.example.com", Project: "shop", Port: 8080, Automatic: OfAPort}}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	f.store.raw, f.here = raw, []string{"shop", "shop"}
	f.open()
	f.repairNow()
	return f
}

func TestAddressesOfBeforeStay(t *testing.T) {
	f := old(t)
	want := []string{"shop-2.example.com", "shop-8080-2.example.com", "shop.example.com"}
	if got := f.names(); !slices.Equal(got, want) {
		t.Fatalf("after a repair: %v", got)
	}
	if len(f.State().Progress) != 0 {
		t.Errorf("what works already is new: %+v", f.State().Progress)
	}
	f.publishes(shop(80), "shop-2")
	f.publishes(shop(9000), "shop-9000")

	// The app moves to another port, also over a restart.
	if err := f.Unpublish(t.Context(), shop(80)); err != nil {
		t.Fatal(err)
	}
	f.open()
	if err := f.CheckName(t.Context(), "shop-2"); !errors.As(err, new(TakenError)) {
		t.Errorf("somebody else can have it meanwhile: %v", err)
	}
	if name, _ := f.AddressOf(shop(0)); name != "shop-2.example.com" {
		t.Errorf("shown as %s", name)
	}
	f.publishes(shop(81), "shop-2")

	f.useBase("example.net")
	if err := f.MoveAutomatic(t.Context(), "example.net"); err != nil {
		t.Fatal(err)
	}
	if got := f.names(); !slices.Equal(got, []string{"shop-2.example.net", "shop-8080-2.example.net", "shop-9000.example.net", "shop.example.net"}) {
		t.Errorf("under another main domain: %v", got)
	}

	// A new project of this name has nothing to do with the one before.
	if err := f.RemoveAll(t.Context(), Domain{Site: "shop"}); err != nil {
		t.Fatal(err)
	}
	if err := f.RemoveAll(t.Context(), Domain{Project: "shop"}); err != nil {
		t.Fatal(err)
	}
	f.publishes(shop(80), "shop")
}

func TestADoorDoesNotTakeTheNameOfAnInstance(t *testing.T) {
	f := setup(t)
	f.here = []string{"team"}
	err := f.SetBase(t.Context(), "example.net", map[string]string{DevDoor: "team"}, false)
	if !errors.As(err, new(TakenError)) || f.Base() != "" {
		t.Errorf("base %q, %v", f.Base(), err)
	}
	if err := f.SetBase(t.Context(), "example.net", nil, false); err != nil {
		t.Error(err)
	}
}
