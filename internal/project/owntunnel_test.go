package project

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/unixtest"
)

// newTunnelManager has a program that writes down which steps it was asked for, and ends as the file code says.
func newTunnelManager(t *testing.T) (m *Manager, fake *fakeIncus, steps func() string, ends func(code string)) {
	t.Helper()
	unixtest.Needs(t, "a shell")
	m, fake = newManager(t)
	dir := t.TempDir()
	m.program = filepath.Join(dir, "incus")
	script := "#!/bin/sh\nfor last; do :; done\nshift 18\necho \"$*\" >>" + dir + "/steps\nexit $(cat " + dir + "/code)\n"
	if err := os.WriteFile(m.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ends = func(code string) {
		if err := os.WriteFile(dir+"/code", []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ends("0")
	return m, fake, func() string {
		raw, _ := os.ReadFile(dir + "/steps")
		_ = os.Remove(dir + "/steps")
		return string(raw)
	}, ends
}

// sentDevices are those of the last change, which the project has from now on.
func (f *fakeIncus) sentDevices(t *testing.T) map[string]map[string]string {
	t.Helper()
	var sent struct{ Devices map[string]map[string]string }
	if err := json.Unmarshal(f.body, &sent); err != nil {
		t.Fatal(err)
	}
	f.instances["shop"]["devices"] = sent.Devices
	return sent.Devices
}

func names(devices map[string]map[string]string) string {
	return strings.Join(slices.Sorted(maps.Keys(devices)), " ")
}

func TestOwnTunnel(t *testing.T) {
	m, fake, steps, ends := newTunnelManager(t)
	tunnel := OwnTunnel{ID: "t-1", Program: "/usr/lib/cloudflared", Key: "/data/tunnel-t-1", Ports: []int{3000}}
	if err := m.SetOwnTunnel(t.Context(), "shop", tunnel); err != nil {
		t.Fatal(err)
	}
	got := fake.sentDevices(t)
	if key := got[tunnelKeyDevice]; names(got) != "own-tunnel-key own-tunnel-program root" || key["source"] != tunnel.Key || key["readonly"] != "true" || key["required"] != "false" || got[tunnelProgramDevice]["readonly"] != "true" {
		t.Errorf("devices %v", got)
	}
	if got := steps(); got != "prepare\non t-1\n" {
		t.Errorf("steps %q", got)
	}
	if m.TunnelAddress(3000) != "http://127.0.0.1:3000" {
		t.Error(m.TunnelAddress(3000))
	}
	fake.requests = nil
	if err := m.SetOwnTunnel(t.Context(), "shop", tunnel); err != nil || len(fake.requests) != 0 {
		t.Errorf("no change, but did %q, %v", fake.requests, err)
	}
	if keys, err := m.OwnTunnels(t.Context()); err != nil || len(keys) != 1 || keys["shop"] != "tunnel-t-1" {
		t.Errorf("tunnels %v, %v", keys, err)
	}
	// It goes also when nothing works in the project.
	ends("1")
	if err := m.DropOwnTunnel(t.Context(), "shop"); err != nil || names(fake.sentDevices(t)) != "root" {
		t.Errorf("%v, %s", err, fake.body)
	}

	ends("95")
	fake.requests = nil
	if err := m.SetOwnTunnel(t.Context(), "shop", tunnel); !errors.Is(err, errNoSystemd) || len(fake.requests) != 0 {
		t.Errorf("without systemd: %v, %q", err, fake.requests)
	}
	fake.instances["shop"]["status"] = "Stopped"
	if err := m.SetOwnTunnel(t.Context(), "shop", tunnel); !errors.Is(err, ErrStopped) {
		t.Errorf("while it is off: %v", err)
	}
	if err := m.SetOwnTunnel(t.Context(), "someone-elses", tunnel); !errors.Is(err, ErrMissing) {
		t.Errorf("one that is not ours: %v", err)
	}
}

// A port can have names of the owner, of its developer, or both. Two devices with the same socket would not start.
func TestCountedPorts(t *testing.T) {
	m, fake, _, _ := newTunnelManager(t)
	m.Count = func(name string, port int) string { return "/run/count/" + name + ".sock" }
	if m.TunnelAddress(3000) != "unix:/var/lib/vps-control-tunnel/3000.sock" {
		t.Error(m.TunnelAddress(3000))
	}
	do := func(err error, want string) map[string]map[string]string {
		t.Helper()
		got := fake.sentDevices(t)
		if err != nil || names(got) != want {
			t.Fatalf("%v, devices %s, want %s", err, names(got), want)
		}
		return got
	}
	tunnel := OwnTunnel{ID: "t-1", Program: "/p", Key: "/k", Ports: []int{3000, 80}}
	got := do(m.SetOwnTunnel(t.Context(), "shop", tunnel), "count-3000 count-80 own-tunnel-key own-tunnel-program ownweb-3000 ownweb-80 root")
	if c, w := got["count-3000"], got["ownweb-3000"]; c["connect"] != "unix:/run/count/shop.sock" || c["bind"] != "instance" || c["security.gid"] != "990" || c["security.uid"] != nobody || w["listen"] != "unix:"+WebSocket("shop", 3000) {
		t.Errorf("devices %v", got)
	}
	do(m.SetPorts(t.Context(), "shop", []int{3000}), "count-3000 count-80 own-tunnel-key own-tunnel-program ownweb-80 root web-3000")
	do(m.SetPorts(t.Context(), "shop", nil), "count-3000 count-80 own-tunnel-key own-tunnel-program ownweb-3000 ownweb-80 root")
	do(m.SetPorts(t.Context(), "shop", []int{3000, 81}), "count-3000 count-80 own-tunnel-key own-tunnel-program ownweb-80 root web-3000 web-81")
	do(m.DropOwnTunnel(t.Context(), "shop"), "root web-3000 web-81")
}
