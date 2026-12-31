package project

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// wholeIncus is an Incus with things of ours and of somebody else.
type wholeIncus struct {
	instances map[string]map[string]any
	others    map[string]any // networks, the ACL and the pool, by their paths
	did       []string
}

func (f *wholeIncus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(kind string, metadata any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"type": kind, "operation": "/1.0/operations/1", "metadata": metadata})
	}
	name, isInstance := strings.CutPrefix(r.URL.Path, "/1.0/instances/")
	name, isState := strings.CutSuffix(name, "/state")
	_, isOther := f.others[r.URL.Path]
	switch {
	case strings.HasPrefix(r.URL.Path, "/1.0/operations/"):
		reply("sync", map[string]any{"status_code": 200})
	case r.URL.Path == "/1.0/instances":
		var list []any
		for _, i := range f.instances {
			list = append(list, i)
		}
		reply("sync", list)
	case r.URL.Path == "/1.0/networks":
		var list []any
		for path, n := range f.others {
			if strings.HasPrefix(path, "/1.0/networks/") {
				list = append(list, n)
			}
		}
		reply("sync", list)
	case isInstance && f.instances[name] == nil || !isInstance && !isOther:
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error_code": 404, "error": "Not Found"})
	case r.Method == http.MethodGet && isInstance:
		reply("sync", f.instances[name])
	case r.Method == http.MethodGet:
		reply("sync", f.others[r.URL.Path])
	case isState:
		var sent struct{ Action string }
		_ = json.NewDecoder(r.Body).Decode(&sent)
		f.did = append(f.did, sent.Action+" "+name)
		f.instances[name]["status"] = map[string]string{"start": "Running", "stop": "Stopped"}[sent.Action]
		reply("async", nil)
	case r.Method == http.MethodDelete:
		f.did = append(f.did, "delete "+strings.TrimPrefix(r.URL.Path, "/1.0/"))
		delete(f.instances, name)
		delete(f.others, r.URL.Path)
		reply("async", nil)
	}
}

func newWhole(t *testing.T) (*Manager, *wholeIncus) {
	dir, err := os.MkdirTemp("", "incus")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	made := func(name, status string, config map[string]string) map[string]any {
		return map[string]any{"name": name, "status": status, "config": config}
	}
	ours := map[string]string{imageKey: "debian/13"}
	network := func(name, of string) map[string]any {
		return map[string]any{"name": name, "managed": true, "config": map[string]string{"security.acls": of}}
	}
	fake := &wholeIncus{instances: map[string]map[string]any{
		"shop": made("shop", "Running", ours), "blog": made("blog", "Stopped", ours),
		"half":                 made("half", "Stopped", map[string]string{imageKey: "debian/13", unfinishedKey: "true"}),
		templatePrefix + "abc": made(templatePrefix+"abc", "Stopped", map[string]string{}), "his": made("his", "Running", map[string]string{}),
	}, others: map[string]any{
		"/1.0/networks/" + bridge("shop"): network(bridge("shop"), acl), "/1.0/networks/incusbr0": network("incusbr0", ""), "/1.0/networks/vc-his": network("vc-his", ""),
		"/1.0/network-acls/" + acl: map[string]any{}, "/1.0/storage-pools/" + pool: map[string]any{"used_by": []string{"/1.0/instances/shop", "/1.0/instances/blog/snapshots/a", "/1.0/images/123", volumePath("shop")}},
		volumePath("shop"): map[string]any{},
	}}
	srv := &http.Server{Handler: fake}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	return New(filepath.Join(dir, "s"), nil), fake
}

func TestStopAndStartAll(t *testing.T) {
	m, fake := newWhole(t)
	w, err := m.Look(t.Context())
	if err != nil || !slices.Equal(w.Projects, []string{"blog", "half", "shop"}) || !slices.Equal(w.Running, []string{"shop"}) || !slices.Equal(w.Foreign, []string{"his"}) || !slices.Equal(w.Caches, []string{"shop"}) || len(w.PoolUsers) > 0 || len(w.Networks) != 1 {
		t.Fatalf("%+v, %v", w, err)
	}
	for range 2 { // the second time there is nothing to do
		if err := m.StartAll(t.Context(), []string{"shop", "gone", "blog"}); err != nil {
			t.Error(err)
		}
	}
	if err := m.ShutDown(t.Context(), w.Running); err != nil {
		t.Error(err)
	}
	fake.instances[templatePrefix+"abc"]["status"] = "Running" // a build that nobody waits for any more
	if err := m.StopRest(t.Context()); err != nil {
		t.Error(err)
	}
	if want := []string{"start blog", "stop shop", "stop blog", "stop " + templatePrefix + "abc"}; !slices.Equal(fake.did, want) {
		t.Errorf("%q, want %q", fake.did, want)
	}
}

// What somebody has made in this Incus himself stays, and so does our disk when he uses it.
func TestRemoveAllLeavesOthersAlone(t *testing.T) {
	for _, isUsed := range []bool{false, true} {
		m, fake := newWhole(t)
		if isUsed {
			fake.others["/1.0/storage-pools/"+pool] = map[string]any{"used_by": []string{"/1.0/instances/shop", "/1.0/instances/his"}}
		}
		if err := m.RemoveAll(t.Context(), func(string) {}); err != nil {
			t.Fatal(err)
		}
		if len(fake.instances) != 1 || fake.instances["his"] == nil || fake.instances["his"]["status"] != "Running" {
			t.Errorf("instances: %v", fake.instances)
		}
		if _, hasPool := fake.others["/1.0/storage-pools/"+pool]; hasPool != isUsed || fake.others["/1.0/networks/incusbr0"] == nil || fake.others["/1.0/networks/vc-his"] == nil {
			t.Errorf("used by him %v: %v", isUsed, fake.others)
		}
		if fake.others[volumePath("shop")] != nil && !isUsed {
			t.Error("the cache of builds stays")
		}
		if w, err := m.Look(t.Context()); err != nil || !w.IsEmpty() && !isUsed || isUsed && !slices.Contains(w.PoolUsers, "instances/his") {
			t.Errorf("%+v, %v", w, err)
		}
	}
}
