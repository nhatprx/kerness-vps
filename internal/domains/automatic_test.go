package domains

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/cloudflare/cloudflaretest"
)

const base = "example.com"

func (f *fixture) publishes(d Domain, want, wanted string, others ...string) {
	f.t.Helper()
	f.useBase(base)
	got, first, err := f.Publish(f.t.Context(), base, d, others)
	if err != nil || got != want+"."+base || first != wanted+"."+base {
		f.t.Errorf("%+v got %s instead of %s, %v; want %s instead of %s", d, got, first, err, want, wanted)
	}
}

// useBase sets the main domain without the doors.
func (f *fixture) useBase(name string) {
	f.t.Helper()
	if err := f.keepBase(name, nil); err != nil {
		f.t.Fatal(err)
	}
}

func shop(port int) Domain { return Domain{Project: "shop", Port: port} }

func TestAutomaticNames(t *testing.T) {
	f := setup(t)
	f.publishes(shop(3000), "shop", "shop")
	f.publishes(shop(3000), "shop", "shop") // again
	f.publishes(shop(8080), "shop-8080", "shop-8080")
	if got := f.projects.open["shop"]; !slices.Equal(got, []int{3000, 8080}) {
		t.Errorf("ports %v", got)
	}
	f.publishes(Domain{Site: "shop"}, "shop-2", "shop") // the first one has it
	f.publishes(shop(2), "shop-2-2", "shop-2")          // and a port is no second name of its project
	if err := f.Unpublish(t.Context(), shop(3000)); err != nil {
		t.Fatal(err)
	}
	if name, isPublic := AddressOf(f.State().Domains, shop(0), base, nil); name != "shop.example.com" || !isPublic {
		t.Errorf("with other ports only: %s, %v", name, isPublic)
	}
	f.publishes(shop(4000), "shop", "shop")
	if err := f.Unpublish(t.Context(), shop(3000)); !errors.Is(err, ErrNotPublished) {
		t.Errorf("a port that is not public: %v", err)
	}
	if err := f.RemoveAll(t.Context(), Domain{Project: "shop"}); err != nil {
		t.Fatal(err)
	}
	if got := f.names(); !slices.Equal(got, []string{"shop-2.example.com"}) {
		t.Errorf("left %v", got)
	}
}

// The project shop with its port 8080, and a project called shop-8080. Whoever is there first keeps the name.
func TestAPortDoesNotTakeTheNameOfAProject(t *testing.T) {
	other := Domain{Project: "shop-8080", Port: 80}
	for _, isShopFirst := range []bool{true, false} {
		f := setup(t)
		f.projects.open["shop-8080"] = nil
		f.publishes(shop(80), "shop", "shop")
		if isShopFirst {
			f.publishes(shop(8080), "shop-8080", "shop-8080", "shop") // the other one is not there yet
			f.publishes(other, "shop-8080-2", "shop-8080", "shop", "shop-8080")
			continue
		}
		f.publishes(shop(8080), "shop-8080-2", "shop-8080", "shop", "shop-8080") // also while the other one is not public
		f.publishes(other, "shop-8080", "shop-8080", "shop", "shop-8080")
	}
}

func TestNamesThatAreNeverGiven(t *testing.T) {
	f := setup(t)
	before := f.records()
	give := func(name string) Domain { f.projects.open[name] = nil; return Domain{Project: name, Port: 80} }
	f.publishes(give("login"), "login-2", "login")
	f.publishes(give("www"), "www-2", "www")
	f.publishes(give("other"), "other-2", "other")    // leads to another VPS
	f.publishes(give("theirs"), "theirs-2", "theirs") // was made by hand
	f.set("blog.example.com", "shop", 1)
	f.publishes(give("blog"), "blog-2", "blog") // was typed by the owner
	if _, _, err := f.Publish(t.Context(), base, give("xn--pypal-4ve"), nil); !errors.Is(err, ErrNoFreeName) {
		t.Errorf("letters of another alphabet: %v", err)
	}
	if got := f.records(); !slices.Equal(got[:len(before)], before) {
		t.Errorf("a foreign record has changed: %+v", got)
	}
	for _, port := range []int{0, 65536} {
		if _, _, err := f.Publish(t.Context(), base, shop(port), nil); !errors.Is(err, ErrBadPort) {
			t.Errorf("port %d: %v", port, err)
		}
	}
}

func TestPublicPortsAreCounted(t *testing.T) {
	f := setup(t)
	f.useBase(base)
	for port := 1; port <= mostNames; port++ {
		if _, _, err := f.Publish(t.Context(), base, shop(port), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.Publish(t.Context(), base, shop(99), nil); !errors.Is(err, ErrManyNames) {
		t.Errorf("one more: %v", err)
	}
}

func TestAFailedPublicationLeavesNothing(t *testing.T) {
	f := setup(t)
	f.useBase(base)
	f.connector.err = errors.New("does not start")
	if _, _, err := f.Publish(t.Context(), base, shop(80), nil); err == nil {
		t.Error("no error")
	}
	if len(f.State().Domains) != 0 || len(f.projects.open["shop"]) != 0 || len(f.records()) != len(foreign) {
		t.Errorf("left %+v, ports %v", f.State().Domains, f.projects.open)
	}
}

func TestTheMainDomainChanges(t *testing.T) {
	f := setup(t)
	f.set("typed.example.com", "blog", 80)
	f.publishes(shop(80), "shop", "shop")
	f.publishes(shop(8080), "shop-8080", "shop-8080")
	f.publishes(Domain{Site: "docs"}, "docs", "docs")
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z2", Type: "A", Name: "docs.example.net", Content: "192.0.2.1"})
	f.useBase("example.net")
	if err := f.MoveAutomatic(t.Context(), "example.net", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.names(); !slices.Equal(got, []string{"docs-2.example.net", "shop-8080.example.net", "shop.example.net", "typed.example.com"}) {
		t.Errorf("moved to %v", got)
	}
	// In another account they cannot go together with the others, so they stay where they are.
	f.useBase("example.org")
	if err := f.MoveAutomatic(t.Context(), "example.org", nil); err == nil || !strings.Contains(err.Error(), "shop.example.net keeps") {
		t.Errorf("to another account: %v", err)
	}
	if got := f.names(); len(got) != 4 {
		t.Errorf("left %v", got)
	}
	f.useBase("")
	if _, _, err := f.Publish(t.Context(), "example.org", shop(80), nil); !errors.Is(err, ErrNoBase) {
		t.Errorf("published under a main domain that is gone: %v", err)
	}
	if err := f.MoveAutomatic(t.Context(), "", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.names(); !slices.Equal(got, []string{"typed.example.com"}) {
		t.Errorf("without a main domain: %v", got)
	}
}
