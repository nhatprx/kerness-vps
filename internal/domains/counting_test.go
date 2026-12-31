package domains

import (
	"slices"
	"testing"

	"vps-control/internal/project"
	"vps-control/internal/traffic"
)

func TestVisitorsComeThroughTheCounter(t *testing.T) {
	if want := "/var/lib/vps-control-web/shop.3000.sock"; project.WebSocket("shop", 3000) != want || traffic.Behind+"/shop.3000.sock" != want {
		t.Fatal("the proxy looks somewhere else than Incus answers")
	}
	f := setup(t)
	const direct, counted = "unix:/var/lib/vps-control-web/shop.3000.sock", "unix:/run/vps-control-traffic/shop.3000.sock"
	works, isRunning := true, true
	count := func() {
		f.counting.answers = func(string) bool { return works }
		f.counting.exists = func(string) bool { return isRunning }
	}
	goal := func() string { return f.rules()[0].Service }
	// It was published with an older version.
	f.set("shop.example.com", "shop", 3000)
	f.setTo(Domain{Name: "docs.example.com", Site: "docs"})
	f.cloud.SetTunnels("healthy")
	f.check(t.Context())
	if goal() != direct {
		t.Fatal(goal())
	}
	f.open()
	count()
	f.check(t.Context())
	if goal() != counted || f.rules()[1].Service != "unix:/var/lib/vps-control-web/sites/docs.sock" {
		t.Errorf("after the update: %v", f.rules())
	}
	if s := f.State(); !s.Connected || s.Error != nil || len(f.alerts)+len(f.events) > 0 {
		t.Errorf("%+v %q %q", s, f.alerts, f.events)
	}
	// Nothing is asked of Cloudflare as long as all is well, also by the next start.
	f.open()
	count()
	before := f.store.raw
	f.check(t.Context())
	if goal() != counted || !slices.Equal(f.store.raw, before) {
		t.Error("it switches twice")
	}

	if got := f.Way("shop", 80); got != traffic.Socket("shop", 80) {
		t.Errorf("own domains go to %s", got)
	}

	works = false
	for i := range proxyFailures {
		if goal() != counted {
			t.Errorf("one restart of the proxy moves the visitors, after %d", i)
		}
		f.check(t.Context())
	}
	if goal() != direct || len(f.alerts) != 1 {
		t.Errorf("without the proxy, visitors go to %s, and the owner hears %q", goal(), f.alerts)
	}
	if got := f.Way("shop", 80); got != project.WebSocket("shop", 80) {
		t.Errorf("without the proxy, own domains go to %s", got)
	}
	f.set("two.example.com", "shop", 3000) // does not wait for it
	works = true
	for range proxySuccesses {
		if goal() != direct {
			t.Error("it goes back too early")
		}
		f.check(t.Context())
	}
	if goal() != counted || len(f.events) != 1 {
		t.Errorf("%s %q", goal(), f.events)
	}

	// A project that is off has no socket behind the proxy. That is no reason to go around it.
	isRunning = false
	for range proxyFailures {
		f.check(t.Context())
	}
	if goal() != counted {
		t.Error("a project that is off ends the counting")
	}
	if _, err := f.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	isRunning = true
	f.set("new.example.com", "shop", 3000)
	if goal() != counted {
		t.Errorf("a new tunnel leads to %s", goal())
	}
}
