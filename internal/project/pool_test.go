package project

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

type sentInstance struct {
	Config  map[string]string
	Devices map[string]map[string]string
}

func (f *fakeIncus) sent(t *testing.T) (s sentInstance) {
	t.Helper()
	if err := json.Unmarshal(f.body, &s); err != nil {
		t.Fatalf("%v: %s", err, f.body)
	}
	return s
}

func TestSetPool(t *testing.T) {
	m, fake := newManager(t)
	if err := m.SetStorage(t.Context(), "shop", true); err != nil {
		t.Fatal(err)
	}
	fake.instances["shop"]["devices"] = fake.sent(t).Devices
	if err := m.SetPool(t.Context(), "shop", true); err != nil {
		t.Fatal(err)
	}
	// It must lead to the socket that asks for a key, never to the page of Agent Pool.
	want := map[string]string{"type": "proxy", "bind": "instance", "listen": "tcp:0.0.0.0:3466", "connect": "unix:/run/vps-control-pool/share.sock",
		// Not as root, or a link in the place of the socket would lead the project to Incus.
		"security.uid": "65534", "security.gid": "65534"}
	devices := fake.sent(t).Devices
	if !maps.Equal(devices["pool"], want) || len(devices) != 3 || devices["storage"] == nil {
		t.Errorf("devices %v", devices)
	}
	fake.instances["shop"]["devices"], fake.requests = devices, nil
	if list, err := m.List(t.Context()); err != nil || !list.Projects[0].Pool || !list.Projects[0].Storage {
		t.Errorf("%+v, %v", list, err)
	}
	if err := m.SetPool(t.Context(), "shop", true); err != nil || len(fake.requests) != 0 {
		t.Errorf("no change, but did %q, %v", fake.requests, err)
	}
	if err := m.SetPorts(t.Context(), "shop", []int{80}); err != nil || fake.sent(t).Devices["pool"] == nil {
		t.Errorf("a domain took Agent Pool away: %v, %s", err, fake.body)
	}
	if err := m.SetPool(t.Context(), "shop", false); err != nil || fake.sent(t).Devices["pool"] != nil || fake.sent(t).Devices["storage"] == nil {
		t.Errorf("%v, %s", err, fake.body)
	}
}

func TestPoolNeedsItsPort(t *testing.T) {
	m, fake := newManager(t)
	fake.fail, fake.reason = "PUT /1.0/instances/shop", "Failed to listen on 0.0.0.0:3466: listen tcp 0.0.0.0:3466: bind: address already in use"
	var input InputError
	if err := m.SetPool(t.Context(), "shop", true); !errors.As(err, &input) || !strings.Contains(err.Error(), "3466") || !strings.Contains(err.Error(), "Agent Pool") {
		t.Errorf("port taken: %v", err)
	}
	if err := m.SetStorage(t.Context(), "shop", true); !errors.As(err, &input) || !strings.Contains(err.Error(), "3900") || !strings.Contains(err.Error(), "Storage") {
		t.Errorf("port of Storage taken: %v", err)
	}
	fake.reason = "Something else"
	if err := m.SetPool(t.Context(), "shop", true); err == nil || errors.As(err, &input) {
		t.Errorf("another failure: %v", err)
	}
	if m.IsBusy() {
		t.Error("The project stays busy")
	}
}

// Another project may have members, and the first one's access is not theirs.
func TestAccessToThePoolIsNotCopied(t *testing.T) {
	m, fake, _ := withSnapshots(t, "snapshot-auto-1\t1000\t")
	fake.instances["shop/snapshots/auto-1"]["devices"] = map[string]any{"root": map[string]string{}, "eth0": map[string]string{}, "pool": map[string]string{"type": "proxy"}}
	fake.fail = "POST /1.0/instances" // so that body is the one of the new project
	_ = m.CopySnapshot(t.Context(), "shop", "auto-1", "new")
	at := slices.Index(fake.requests, "POST /1.0/instances")
	if at < 0 || fake.bodies[at] == nil {
		t.Fatalf("Did %q", fake.requests)
	}
	fake.body = fake.bodies[at]
	if d := fake.sent(t).Devices["pool"]; d["type"] != "none" {
		t.Errorf("the copy got %v", d)
	}
}

func TestACopyOutsideKnowsAboutThePool(t *testing.T) {
	for _, on := range []bool{true, false} {
		m, fake := newManager(t)
		if on {
			fake.instances["shop"]["devices"] = map[string]any{"root": map[string]string{"size": "20GiB"}, "pool": map[string]string{"type": "proxy"}}
		}
		fake.anySnapshot = true
		var got Saved
		if err := m.Read(t.Context(), "shop", func(_ context.Context, s Saved, _ string) error { got = s; return nil }); err != nil {
			t.Fatal(err)
		}
		if got.Pool != on || got.Storage {
			t.Errorf("with Agent Pool %v: %+v", on, got)
		}
	}
	var old Saved
	if err := json.Unmarshal([]byte(`{"image":"debian/13","storage":true}`), &old); err != nil || old.Pool {
		t.Errorf("a copy from before: %+v, %v", old, err)
	}
}

func TestProjectsHaveNoGuestAPI(t *testing.T) {
	m, fake := newManager(t)
	if err := m.Create(t.Context(), "new", "debian/13", Limits{1, 1, 10}); err != nil {
		t.Fatal(err)
	}
	fake.body = fake.bodies[slices.Index(fake.requests, "POST /1.0/instances")]
	if got := fake.sent(t).Config[guestAPIKey]; got != "false" {
		t.Errorf("a new project has %q", got)
	}

	fake.requests, fake.bodies = nil, nil
	fake.instances["done"] = map[string]any{"name": "done", "config": map[string]string{imageKey: "debian/13", guestAPIKey: "false"}}
	fake.instances["shop"]["devices"].(map[string]any)["storage"] = map[string]string{"type": "proxy", "connect": "unix:" + StorageSocket}
	if err := m.CloseGuestAPI(t.Context()); err != nil || !slices.Equal(fake.requests, []string{"PUT /1.0/instances/shop"}) {
		t.Fatalf("Did %q, %v", fake.requests, err)
	}
	sent := fake.sent(t)
	if sent.Config[guestAPIKey] != "false" || sent.Config["limits.cpu"] != "2" || sent.Devices["root"]["size"] != "20GiB" {
		t.Errorf("the project became %+v", sent)
	}

	storage := map[string]string{"type": "proxy", "connect": "unix:" + StorageSocket, "security.uid": "65534", "security.gid": "65534"}
	if !maps.Equal(sent.Devices["storage"], storage) {
		t.Errorf("the way to Storage became %v", sent.Devices["storage"])
	}
	// A project that only lacks the second protection gets it too. After that there is nothing left to do.
	fake.instances["shop"]["config"].(map[string]string)[guestAPIKey] = "false"
	fake.requests = nil
	if err := m.CloseGuestAPI(t.Context()); err != nil || len(fake.requests) != 1 || !maps.Equal(fake.sent(t).Devices["storage"], storage) {
		t.Errorf("Did %q, %v", fake.requests, err)
	}
	fake.instances["shop"]["devices"], fake.requests = sent.Devices, nil
	if err := m.CloseGuestAPI(t.Context()); err != nil || len(fake.requests) != 0 {
		t.Errorf("again: did %q, %v", fake.requests, err)
	}

	delete(sent.Devices["storage"], "security.uid")
	fake.fail = "PUT /1.0/instances/shop"
	if err := m.CloseGuestAPI(t.Context()); err == nil || !strings.Contains(err.Error(), "shop") {
		t.Errorf("a failure says %v", err)
	}
	end, _ := m.begin("shop", job{label: "Testing"})
	defer end()
	if err := m.CloseGuestAPI(t.Context()); err != nil {
		t.Errorf("a busy project: %v", err)
	}
}

// Incus takes the settings from the snapshot too, and one from before has the guest API on.
func TestAnOldSnapshotDoesNotBringTheGuestAPIBack(t *testing.T) {
	m, fake, _ := withSnapshots(t, "snapshot-auto-1\t1000\t", "snapshot-auto-2\t1000\t")
	fake.instances["shop"]["status"] = "Stopped"
	if err := m.RestoreSnapshot(t.Context(), "shop", "auto-1"); err != nil {
		t.Fatal(err)
	}
	if got := fake.sent(t).Config[guestAPIKey]; got != "false" {
		t.Errorf("the project has %q, after %q", got, fake.requests)
	}
}
