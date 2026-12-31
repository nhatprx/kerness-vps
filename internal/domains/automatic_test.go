package domains

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/cloudflare/cloudflaretest"
)

const base = "example.com"

func (f *fixture) publishes(d Domain, want string) {
	f.t.Helper()
	f.useBase(base)
	if got, err := f.Publish(f.t.Context(), base, d); err != nil || got != want+"."+base {
		f.t.Errorf("%+v got %s, %v; want %s", d, got, err, want)
	}
}

// isRefused also makes sure that nothing has changed.
func (f *fixture) isRefused(d Domain, why string) {
	f.t.Helper()
	f.useBase(base)
	before := f.State().Domains
	name, err := f.Publish(f.t.Context(), base, d)
	if !errors.As(err, new(TakenError)) || !strings.HasPrefix(err.Error(), why) || name != "" {
		f.t.Errorf("%+v got %q, %v; want %s", d, name, err, why)
	}
	if !slices.Equal(f.State().Domains, before) {
		f.t.Errorf("%+v is here all the same", f.State().Domains)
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
	f.here = []string{"shop", "shop"} // a project and a site, which older versions allowed
	f.publishes(shop(3000), "shop")
	f.publishes(shop(3000), "shop") // again
	f.publishes(shop(8080), "shop-8080")
	if got := f.projects.open["shop"]; !slices.Equal(got, []int{3000, 8080}) {
		t.Errorf("ports %v", got)
	}
	f.isRefused(Domain{Site: "shop"}, "shop.example.com is already used here for something else")
	if err := f.Unpublish(t.Context(), shop(3000)); err != nil {
		t.Fatal(err)
	}
	if name, isPublic := f.AddressOf(shop(0)); name != "shop.example.com" || !isPublic {
		t.Errorf("with other ports only: %s, %v", name, isPublic)
	}
	f.publishes(shop(4000), "shop")
	if err := f.Unpublish(t.Context(), shop(3000)); !errors.Is(err, ErrNotPublished) {
		t.Errorf("a port that is not public: %v", err)
	}
	if err := f.RemoveAll(t.Context(), Domain{Project: "shop"}); err != nil {
		t.Fatal(err)
	}
	f.publishes(Domain{Site: "shop"}, "shop")
	if got := f.names(); !slices.Equal(got, []string{"shop.example.com"}) {
		t.Errorf("left %v", got)
	}
}

// The project shop with its port 8080, and a project called shop-8080. Whoever comes later is refused.
func TestAPortAndAProjectWantTheSameName(t *testing.T) {
	other := Domain{Project: "shop-8080", Port: 80}
	f := setup(t)
	f.here = []string{"shop"}
	f.publishes(shop(80), "shop")
	f.publishes(shop(8080), "shop-8080")
	if err := f.CheckName(t.Context(), "shop-8080"); err == nil || !strings.HasPrefix(err.Error(), "shop-8080.example.com is already used here") {
		t.Errorf("a new project: %v", err)
	}

	f = setup(t)
	f.here = []string{"shop", "shop-8080"}
	f.projects.open["shop-8080"] = nil
	f.publishes(shop(80), "shop")
	f.isRefused(shop(8080), "shop-8080 is already the name of an instance") // also while that is not public
	f.publishes(other, "shop-8080")
	f.isRefused(shop(8080), "shop-8080 is already the name of an instance")
	f.publishes(shop(8081), "shop-8081")
}

func TestNamesThatAreNeverGiven(t *testing.T) {
	f := setup(t)
	before := f.records()
	give := func(name string) Domain { f.projects.open[name] = nil; return Domain{Project: name, Port: 80} }
	f.isRefused(give("login"), "The name login is reserved")
	f.isRefused(give("xn--pypal-4ve"), "The name xn--pypal-4ve is reserved") // letters of another alphabet
	f.isRefused(give("other"), "other.example.com was set up by Kerness on another VPS")
	f.isRefused(give("theirs"), "theirs.example.com is already used for something else at Cloudflare")
	f.set("blog.example.com", "shop", 1)
	f.isRefused(give("blog"), "blog.example.com is already used here") // was typed by the owner
	if got := f.records(); !slices.Equal(got[:len(before)], before) {
		t.Errorf("a foreign record has changed: %+v", got)
	}
	for _, port := range []int{0, 65536} {
		if _, err := f.Publish(t.Context(), base, shop(port)); !errors.Is(err, ErrBadPort) {
			t.Errorf("port %d: %v", port, err)
		}
	}
}

func TestPublicPortsAreCounted(t *testing.T) {
	f := setup(t)
	f.useBase(base)
	for port := 1; port <= mostNames; port++ {
		if _, err := f.Publish(t.Context(), base, shop(port)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Publish(t.Context(), base, shop(99)); !errors.Is(err, ErrManyNames) {
		t.Errorf("one more: %v", err)
	}
}

func TestAFailedPublicationLeavesNothing(t *testing.T) {
	f := setup(t)
	f.useBase(base)
	f.connector.err = errors.New("does not start")
	if _, err := f.Publish(t.Context(), base, shop(80)); err == nil {
		t.Error("no error")
	}
	if len(f.State().Domains) != 0 || len(f.projects.open["shop"]) != 0 || len(f.records()) != len(foreign) {
		t.Errorf("left %+v, ports %v", f.State().Domains, f.projects.open)
	}
}

func TestTheMainDomainChanges(t *testing.T) {
	f := setup(t)
	f.set("typed.example.com", "blog", 80)
	f.publishes(shop(80), "shop")
	f.publishes(shop(8080), "shop-8080")
	f.publishes(Domain{Site: "docs"}, "docs")
	f.cloud.AddRecord(cloudflaretest.Record{Zone: "z2", Type: "A", Name: "docs.example.net", Content: "192.0.2.1"})
	f.useBase("example.net")
	if err := f.MoveAutomatic(t.Context(), "example.net"); err == nil || !strings.Contains(err.Error(), "docs.example.com keeps its address: docs.example.net is already used") {
		t.Fatal(err)
	}
	if got := f.names(); !slices.Equal(got, []string{"docs.example.com", "shop-8080.example.net", "shop.example.net", "typed.example.com"}) {
		t.Errorf("moved to %v", got)
	}
	// In another account they cannot go together with the others, so they stay where they are.
	f.useBase("example.org")
	if err := f.MoveAutomatic(t.Context(), "example.org"); err == nil || !strings.Contains(err.Error(), "shop.example.net keeps") {
		t.Errorf("to another account: %v", err)
	}
	if got := f.names(); len(got) != 4 {
		t.Errorf("left %v", got)
	}
	f.useBase("")
	if _, err := f.Publish(t.Context(), "example.org", shop(80)); !errors.Is(err, ErrNoBase) {
		t.Errorf("published under a main domain that is gone: %v", err)
	}
	if err := f.MoveAutomatic(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if got := f.names(); !slices.Equal(got, []string{"typed.example.com"}) {
		t.Errorf("without a main domain: %v", got)
	}
}
