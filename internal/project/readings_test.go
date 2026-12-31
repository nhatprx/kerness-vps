package project

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReadings(t *testing.T) {
	cgroups = t.TempDir()
	defer func() { cgroups = "/sys/fs/cgroup" }()
	folder := filepath.Join(cgroups, "lxc.payload.shop")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"memory.stat":   "anon 100\ninactive_file 300\nactive_file 100\nslab_reclaimable 50\n",
		"memory.events": "low 0\noom 2\noom_kill 1\n",
	} {
		if err := os.WriteFile(filepath.Join(folder, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m, fake := newManager(t)
	shop := fake.instances["shop"]
	shop["last_used_at"] = "2026-12-31T14:12:32Z"
	shop["devices"] = map[string]any{"root": map[string]string{"size": "20GiB"}, "web-3000": map[string]string{}, "ownweb-80": map[string]string{}, "view-80": map[string]string{}}
	shop["state"] = map[string]any{"cpu": map[string]any{"usage": 5e9}, "memory": map[string]any{"usage": 1000}, "disk": map[string]any{"root": map[string]any{"usage": 7}},
		"network": map[string]any{"eth0": map[string]any{"counters": map[string]any{"bytes_received": 11, "bytes_sent": 12}}}}
	fake.instances["off"] = map[string]any{"name": "off", "status": "Stopped", "config": map[string]string{imageKey: "debian/13"}, "last_used_at": "2026-12-31T14:12:32Z",
		"state": map[string]any{"disk": map[string]any{"root": map[string]any{"usage": 9}}}}
	// What a build uses is that of the VPS, and of no project.
	for _, name := range []string{appBuildPrefix + "1a2b3c4d", appTemplatePrefix + "1a2b3c4d"} {
		fake.instances[name] = map[string]any{"name": name, "status": "Running", "config": map[string]string{"security.nesting": "true"}}
	}
	list, err := m.Readings(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	disk := uint64(7)
	for _, got := range list {
		if got.Name == "off" {
			if got.State != "stopped" || got.StartedAt != 0 || got.Disk == nil || *got.Disk != 9 {
				t.Errorf("%+v", got)
			}
			continue
		}
		got.CreatedAt = 0
		want := Reading{Name: "shop", State: "running", StartedAt: time.Date(2026, 12, 31, 14, 12, 32, 0, time.UTC).UnixMilli(), Limits: Limits{2, 3, 20}, CPU: 5 * time.Second,
			Memory: 550, Disk: &disk, RX: 11, TX: 12, Kills: 1, OverLimit: 2, Ports: []int{80, 3000}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
	if used, total, err := m.Pool(t.Context()); err != nil || used != 10<<30 || total != 100<<30 {
		t.Errorf("%d of %d, %v", used, total, err)
	}
}

func TestContainersOfAProject(t *testing.T) {
	got := parseInner(`{"Names":"web","Image":"nginx","State":"running","Status":"Up 2 hours"}
{"Names":"job","Image":"busy\u001b[31mbox","State":"exited","Status":"Exited (1)"}
{"Name":"web","CPUPerc":"1.50%","MemUsage":"10.5MiB / 1GiB"}
{"Name":"job","CPUPerc":"NaN%","MemUsage":"--"}
{"Name":"nobody","CPUPerc":"1%","MemUsage":"1B / 1GiB"}
not json
`)
	want := []Inner{{Name: "web", Image: "nginx", State: "running", Status: "Up 2 hours", CPU: 1.5, Memory: 11010048}, {Name: "job", Image: "busy[31mbox", State: "exited", Status: "Exited (1)"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	// Whoever is in the project can answer anything.
	var many strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&many, `{"Names":"%d%s"}`+"\n", i, strings.Repeat("x", 500))
	}
	if got := parseInner(many.String()); len(got) != mostInner || len([]rune(got[0].Name)) != 120 {
		t.Errorf("%d containers", len(got))
	}
	for _, bad := range []string{"", "x", "1", "-1MiB", "1e9GiB", "99999999999999999GiB", "1XB"} {
		if got := parseSize(bad); got != 0 {
			t.Errorf("%s is %d", bad, got)
		}
	}
}
