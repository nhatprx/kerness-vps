package project

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/unixtest"
)

// fakeIncus answers like the daemon does and remembers what it was asked. Real behaviour is tested on a VPS.
type fakeIncus struct {
	mu        sync.Mutex
	requests  []string
	body      []byte   // of the last change
	bodies    [][]byte // of all of them
	instances map[string]map[string]any
	networks  map[string]bool // the ones that exist already
	volumes   []string
	fail      string // the request, as "METHOD path", that ends in a failed operation
	reason    string // why, or "" for a missing image
	// anySnapshot is true when every snapshot that somebody asks for exists.
	anySnapshot bool
}

func (f *fakeIncus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	request := r.Method + " " + r.URL.Path
	reply := func(kind string, metadata any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"type": kind, "operation": "/1.0/operations/" + kind, "metadata": metadata})
	}
	notFound := func() {
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error_code": 404, "error": "Not Found"})
	}
	name := strings.TrimPrefix(r.URL.Path, "/1.0/instances/")
	switch {
	case strings.HasPrefix(r.URL.Path, "/1.0/operations/"):
		if strings.Contains(r.URL.Path, "failing") {
			reply("sync", map[string]any{"status_code": 400, "err": cmp.Or(f.reason, "no such image")})
		} else {
			reply("sync", map[string]any{"status_code": 200})
		}
		return
	case r.URL.Path == volumes && r.Method == "GET":
		reply("sync", slices.Collect(func(yield func(map[string]any) bool) {
			for _, name := range f.volumes {
				if !yield(map[string]any{"name": name}) {
					return
				}
			}
		}))
		return
	case strings.HasPrefix(r.URL.Path, volumes+"/") && !slices.Contains(f.volumes, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, volumes+"/"), "/state")):
		notFound()
		return
	case strings.HasPrefix(r.URL.Path, "/1.0/storage-pools/") && r.Method == "GET":
		reply("sync", map[string]any{"driver": "zfs", "config": map[string]string{"size": "20GiB"}, "usage": map[string]any{"used": 2 << 30}, "space": map[string]any{"used": 10 << 30, "total": 100 << 30}})
		return
	case request == "GET /1.0/instances":
		reply("sync", slices.Collect(func(yield func(map[string]any) bool) {
			for _, i := range f.instances {
				if !yield(i) {
					return
				}
			}
		}))
		return
	case r.Method == "GET":
		if i, ok := f.instances[name]; ok {
			reply("sync", i)
		} else if f.anySnapshot && strings.Contains(name, "/snapshots/") {
			reply("sync", map[string]any{})
		} else {
			notFound()
		}
		return
	}
	f.requests = append(f.requests, request)
	f.body, _ = io.ReadAll(r.Body)
	f.bodies = append(f.bodies, f.body)
	var sent struct{ Name string }
	_ = json.Unmarshal(f.body, &sent)
	switch {
	case request == f.fail:
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "async", "operation": "/1.0/operations/failing"})
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/1.0/instances/") && f.instances[name] == nil:
		notFound()
	case request == "POST /1.0/networks" && f.networks[sent.Name]:
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error_code": 409, "error": "The network already exists"})
	default:
		if r.Method == "DELETE" {
			delete(f.networks, strings.TrimPrefix(r.URL.Path, "/1.0/networks/"))
		}
		reply("async", nil)
	}
}

func newManager(t *testing.T) (*Manager, *fakeIncus) {
	t.Helper()
	dir, err := os.MkdirTemp("", "incus") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeIncus{instances: map[string]map[string]any{
		"shop": {"name": "shop", "status": "Running", "config": map[string]string{imageKey: "debian/13", "limits.cpu": "2", "limits.memory": "3GiB"},
			"devices": map[string]any{"root": map[string]string{"size": "20GiB"}},
			"state": map[string]any{"cpu": map[string]any{"usage": 1}, "disk": map[string]any{"root": map[string]any{"usage": 8 << 30}},
				"network": map[string]any{"eth0": map[string]any{"addresses": []any{map[string]string{"family": "inet", "address": "10.1.2.3", "scope": "global"}}}}}},
		"someone-elses": {"name": "someone-elses", "status": "Running", "config": map[string]string{}},
	}}
	srv := &http.Server{Handler: fake}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	m := New(socket, func() uint64 { return 16<<30 - 300<<20 })
	m.webGroup = func() (string, error) { return "990", nil }
	return m, fake
}

func TestList(t *testing.T) {
	m, _ := newManager(t)
	m.MemoryNow = func() uint64 { return 3<<30 - 100<<20 }
	list, err := m.List(t.Context())
	if err != nil || len(list.Projects) != 1 {
		t.Fatalf("%+v, %v; want only our own project", list, err)
	}
	p := list.Projects[0]
	if p.Name != "shop" || p.Limits != (Limits{2, 3, 20}) || p.Image != "Debian 13" || p.IP == nil || *p.IP != "10.1.2.3" || p.Usage == nil {
		t.Errorf("project %+v", p)
	}
	if list.Capacity.MemoryGB != 16 || list.Capacity.MemoryNowGB != 2.9 || list.Capacity.DiskGB != 100 || list.Capacity.DiskFreeGB != 90 {
		t.Errorf("capacity %+v", list.Capacity)
	}
}

func TestCreate(t *testing.T) {
	m, fake := newManager(t)
	ok := Limits{1, 1, 10}
	for _, tc := range []struct {
		name, image string
		limits      Limits
	}{
		{"Shop", "debian/13", ok}, {"1a", "debian/13", ok}, {"a-", "debian/13", ok}, {"../a", "debian/13", ok}, {strings.Repeat("a", 31), "debian/13", ok},
		{"new", "evil/1", ok}, {"new", "debian/13", Limits{0, 1, 10}}, {"new", "debian/13", Limits{1, 17, 10}}, {"new", "debian/13", Limits{1, 1, 101}},
		{"shop", "debian/13", ok}, {"someone-elses", "debian/13", ok},
	} {
		var input InputError
		if err := m.Create(t.Context(), tc.name, tc.image, tc.limits); !errors.As(err, &input) {
			t.Errorf("Create(%+v) = %v, want an InputError", tc, err)
		}
	}
	if len(fake.requests) != 0 {
		t.Fatalf("refused requests still did %q", fake.requests)
	}
	if err := m.Create(t.Context(), "new", "debian/13", ok); err != nil {
		t.Error(err)
	}
	network := "/1.0/networks/" + bridge("new")
	if len(bridge("new")) > 15 {
		t.Errorf("Linux does not allow the interface name %q", bridge("new"))
	}
	fake.requests, fake.fail = nil, "POST /1.0/instances"
	if err := m.Create(t.Context(), "new", "debian/13", ok); err == nil || !strings.Contains(err.Error(), "no such image") {
		t.Errorf("failed creation: %v", err)
	}
	if !slices.Contains(fake.requests, "DELETE "+network) {
		t.Errorf("the network was left behind: %q", fake.requests)
	}
}

func TestCreateAfterPowerCut(t *testing.T) {
	m, fake := newManager(t)
	fake.networks = map[string]bool{bridge("new"): true, bridge("shop"): true}
	if err := m.Create(t.Context(), "new", "debian/13", Limits{1, 1, 10}); err != nil {
		t.Errorf("the network that was left behind is in the way: %v", err)
	}
	if err := m.Create(t.Context(), "shop", "debian/13", Limits{1, 1, 10}); !errors.Is(err, errTaken) || !fake.networks[bridge("shop")] {
		t.Errorf("%v, networks %v", err, fake.networks)
	}
}

func TestOnlyOwnProjectsAreTouched(t *testing.T) {
	m, fake := newManager(t)
	ctx := t.Context()
	for _, name := range []string{"someone-elses", "missing", "../networks/x", ""} {
		_, shell := m.Shell(ctx, name)
		for i, err := range []error{m.Configure(ctx, name, Limits{1, 1, 10}), m.Start(ctx, name), m.Stop(ctx, name), m.Restart(ctx, name), m.Delete(ctx, name), m.SetPorts(ctx, name, []int{80}), m.SetStorage(ctx, name, true), m.SetPool(ctx, name, true), shell} {
			if !errors.Is(err, ErrMissing) {
				t.Errorf("action %d on %q = %v", i, name, err)
			}
		}
	}
	if len(fake.requests) != 0 {
		t.Errorf("did %q", fake.requests)
	}
}

func TestDiskCannotShrinkBelowUse(t *testing.T) {
	m, fake := newManager(t)
	if err := m.Configure(t.Context(), "shop", Limits{1, 1, 7}); err == nil || len(fake.requests) != 0 {
		t.Errorf("err = %v, requests %q", err, fake.requests)
	}
	if err := m.Configure(t.Context(), "shop", Limits{1, 1, 9}); err != nil {
		t.Error(err)
	}
}

func TestOneActionAtATime(t *testing.T) {
	m, _ := newManager(t)
	end, err := m.begin("shop", job{label: "Testing"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(t.Context(), "shop"); !errors.Is(err, ErrBusy) {
		t.Errorf("a second action: %v", err)
	}
	if list, err := m.List(t.Context()); err != nil || list.Projects[0].Busy == nil {
		t.Errorf("the list does not show the action: %+v, %v", list, err)
	}
	end()
	if err := m.Stop(t.Context(), "shop"); err != nil {
		t.Error(err)
	}
}

func TestCPUPercent(t *testing.T) {
	m := New("", nil)
	start := time.Now()
	for _, tc := range []struct {
		after time.Duration
		used  int64
		want  float64
	}{
		{0, 5e9, 0},                 // nothing to compare with
		{4 * time.Second, 9e9, 50},  // 4 s of CPU in 4 s, on 2 cores
		{5 * time.Second, 99e9, 50}, // too soon after the last reading
		{8 * time.Second, 1e9, 0},   // restarted: the counter began again
	} {
		if got := m.cpuPercent("shop", tc.used, 2, start.Add(tc.after)); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("after %v: %v, want %v", tc.after, got, tc.want)
		}
	}
}

func TestMissingIncus(t *testing.T) {
	unixtest.Needs(t, "a system that tells a missing socket from one that nobody listens to")
	m := New(filepath.Join(t.TempDir(), "none"), nil)
	if _, err := m.List(t.Context()); err == nil || !strings.Contains(err.Error(), "Incus is not installed") {
		t.Errorf("err = %v", err)
	}
}

func TestBuildIsContained(t *testing.T) {
	m, fake := newManager(t)
	template := "vps-control-website-build-template-" + strings.Repeat("0", 12)
	if validName.MatchString(template) || validName.MatchString(buildPrefix+"00000000") {
		t.Error("a project can have the name of a build")
	}
	fake.instances[buildPrefix+"old"] = map[string]any{"name": buildPrefix + "old"}
	if err := m.CleanBuilds(t.Context()); err != nil || !slices.Contains(fake.requests, "DELETE /1.0/instances/"+buildPrefix+"old") || slices.Contains(fake.requests, "DELETE /1.0/instances/shop") {
		t.Errorf("cleaned %q, %v", fake.requests, err)
	}

	fake.requests, fake.bodies, fake.fail = nil, nil, "POST /1.0/instances"
	if err := m.throwaway(t.Context(), websites, object{"type": "copy"}, nil, nil); err == nil || !strings.Contains(err.Error(), "no such image") {
		t.Errorf("err = %v", err)
	}
	if last := fake.requests[len(fake.requests)-1]; !strings.HasPrefix(last, "DELETE ") {
		t.Errorf("a failed build is not deleted: %q", fake.requests)
	}
	var sent struct{ Config map[string]string }
	if err := json.Unmarshal(fake.bodies[0], &sent); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"security.nesting": "true", "security.idmap.isolated": "true", guestAPIKey: "false", "limits.processes": "2048"} {
		if sent.Config[key] != want {
			t.Errorf("%s is %q, want %q", key, sent.Config[key], want)
		}
	}
	if sent.Config["security.privileged"] != "" || sent.Config["limits.memory"] == "" {
		t.Errorf("config %v", sent.Config)
	}
}

func TestWhyABuildHasNoNetwork(t *testing.T) {
	const name, other = buildPrefix + "00000000", buildPrefix + "11111111"
	line := func(container, program string) string {
		return fmt.Sprintf("audit: type=1400 audit(1.2:3): apparmor=\"DENIED\" operation=\"mount\" profile=\"incus-%s_</var/lib/incus>\" comm=%q\n", container, program)
	}
	m := &Manager{}
	for _, tc := range []struct {
		code                     int
		kernel, err, log, hidden string
	}{
		{noInternet, "", "has an address", "", "AppArmor"},
		{noAddress, "", "got no network address", "", "AppArmor"},
		{noAddress, line(other, "elsewhere"), "got no network address", "", "elsewhere"},
		{noAddress, line(other, "elsewhere") + line(name, "(networkd)"), "AppArmor", "(networkd)", "elsewhere"},
		{1, line(name, "(networkd)"), "exit status 1", "", "networkd"},
	} {
		m.kernelLog = func(context.Context) ([]byte, error) { return []byte(tc.kernel), nil }
		var log strings.Builder
		err := m.whyNoNetwork(t.Context(), name, &log, exec.Command("sh", "-c", fmt.Sprint("exit ", tc.code)).Run())
		if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.Contains(log.String(), tc.log) || strings.Contains(log.String(), tc.hidden) {
			t.Errorf("%d: %v\n%s", tc.code, err, log.String())
		}
	}
}

func TestSetPorts(t *testing.T) {
	m, fake := newManager(t)
	shop := fake.instances["shop"]
	devices := func() map[string]map[string]string {
		var sent struct {
			Config  map[string]string
			Devices map[string]map[string]string
		}
		if err := json.Unmarshal(fake.body, &sent); err != nil || sent.Config[imageKey] == "" || sent.Devices["root"]["size"] != "20GiB" {
			t.Fatalf("the rest of the project was lost: %s", fake.body)
		}
		return sent.Devices
	}
	if err := m.SetPorts(t.Context(), "shop", []int{80, 3000}); err != nil {
		t.Fatal(err)
	}
	got := devices()
	if d := got["web-3000"]; len(got) != 3 || d["listen"] != "unix:/var/lib/vps-control-web/shop.3000.sock" || d["connect"] != "tcp:127.0.0.1:3000" || d["mode"] != "0660" || d["gid"] != "990" {
		t.Errorf("devices %v", got)
	}
	shop["devices"], fake.requests = got, nil
	if err := m.SetPorts(t.Context(), "shop", []int{80, 3000}); err != nil || len(fake.requests) != 0 {
		t.Errorf("no change, but did %q, %v", fake.requests, err)
	}
	if err := m.SetPorts(t.Context(), "shop", nil); err != nil || len(devices()) != 1 {
		t.Errorf("%v, %s", err, fake.body)
	}
	// Linux allows 107 characters for the path of a socket.
	if path := WebSocket(strings.Repeat("a", 30), 65535); len(path) > 107 {
		t.Errorf("%s is too long", path)
	}
}

func TestOpenView(t *testing.T) {
	m, fake := newManager(t)
	shop := fake.instances["shop"]
	devices := func() map[string]map[string]string {
		var sent struct{ Devices map[string]map[string]string }
		if err := json.Unmarshal(fake.body, &sent); err != nil {
			t.Fatal(err)
		}
		shop["devices"] = sent.Devices
		return sent.Devices
	}
	if err := m.OpenView(t.Context(), "shop", 3000); err != nil {
		t.Fatal(err)
	}
	// cloudflared is in the group of the folder, and must not open it.
	got := devices()
	if d := got["view-3000"]; len(got) != 2 || d["listen"] != "unix:/var/lib/vps-control-web/shop.3000.view.sock" || d["connect"] != "tcp:127.0.0.1:3000" || d["mode"] != "0600" || d["gid"] != "0" || d["uid"] != strconv.Itoa(os.Getuid()) {
		t.Errorf("devices %v", got)
	}
	fake.requests = nil
	if err := m.OpenView(t.Context(), "shop", 3000); err != nil || slices.ContainsFunc(fake.requests, func(r string) bool { return !strings.HasPrefix(r, "GET ") }) {
		t.Errorf("no change, but did %q, %v", fake.requests, err)
	}
	// Domains and views leave each other alone.
	if err := m.SetPorts(t.Context(), "shop", []int{3000}); err != nil || len(devices()) != 3 {
		t.Errorf("%v, %s", err, fake.body)
	}
	if err := m.SetPorts(t.Context(), "shop", nil); err != nil || devices()["view-3000"] == nil {
		t.Errorf("%v, %s", err, fake.body)
	}
	for port := range maxViews + 5 {
		if err := m.OpenView(t.Context(), "shop", 4000+port); err != nil || len(devices()) > maxViews+1 {
			t.Fatalf("%v, %s", err, fake.body)
		}
	}
	for name, port := range map[string]int{"someone-elses": 3000, "shop": 0} {
		if m.OpenView(t.Context(), name, port) == nil {
			t.Errorf("opened %d of %s", port, name)
		}
	}
	shop["status"] = "Stopped"
	if err := m.OpenView(t.Context(), "shop", 3000); !errors.Is(err, ErrStopped) {
		t.Errorf("a stopped one: %v", err)
	}
	if path := ViewSocket(strings.Repeat("a", 30), 65535); len(path) > 107 {
		t.Errorf("%s is too long", path)
	}
}

func TestSetStorage(t *testing.T) {
	m, fake := newManager(t)
	if err := m.SetStorage(t.Context(), "shop", true); err != nil {
		t.Fatal(err)
	}
	var sent struct{ Devices map[string]map[string]string }
	if err := json.Unmarshal(fake.body, &sent); err != nil {
		t.Fatal(err)
	}
	// It must lead to the S3 socket and nothing else on the VPS.
	if d := sent.Devices["storage"]; len(sent.Devices) != 2 || d["bind"] != "instance" || d["connect"] != "unix:"+StorageSocket || d["listen"] != "tcp:0.0.0.0:3900" || d["security.uid"] != "65534" || d["security.gid"] != "65534" {
		t.Errorf("devices %v", sent.Devices)
	}
	fake.instances["shop"]["devices"] = sent.Devices
	if list, err := m.List(t.Context()); err != nil || !list.Projects[0].Storage {
		t.Errorf("%+v, %v", list, err)
	}
	if err := m.SetPorts(t.Context(), "shop", []int{80}); err != nil || !strings.Contains(string(fake.body), StorageSocket) {
		t.Errorf("a domain took storage away: %v, %s", err, fake.body)
	}
	if err := m.SetStorage(t.Context(), "shop", false); err != nil || strings.Contains(string(fake.body), StorageSocket) {
		t.Errorf("%v, %s", err, fake.body)
	}
}
