package project

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestOneBuildAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New("", nil)
		none := func() { t.Error("waits although nothing runs") }
		first, err := m.Turn(t.Context(), "", none)
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, name := range []string{"second", "third"} {
			go func() {
				waited := false
				done, err := m.Turn(t.Context(), name, func() { waited = true })
				if err != nil || !waited {
					t.Errorf("%s: %v, waited %v", name, err, waited)
					return
				}
				order = append(order, name)
				done()
			}()
			synctest.Wait()
		}
		gone, cancel := context.WithCancel(t.Context())
		go func() {
			if _, err := m.Turn(gone, "", func() {}); !errors.Is(err, context.Canceled) {
				t.Errorf("one that nobody waits for any more: %v", err)
			}
		}()
		synctest.Wait()
		cancel()
		if len(order) > 0 {
			t.Error("two builds at once")
		}
		first()
		synctest.Wait()
		if !slices.Equal(order, []string{"second", "third"}) {
			t.Errorf("order %q", order)
		}
		last, err := m.Turn(t.Context(), "", none)
		if err != nil {
			t.Fatal(err)
		}
		last()
	})
}

func TestBuildsOfAppsAreContained(t *testing.T) {
	m, fake := newManager(t)
	fake.fail = "POST /1.0/instances"
	source := object{"type": "copy"}
	if err := m.throwaway(t.Context(), appBuilds, source, map[string]string{"source": cachePrefix + "shop"}, nil); err == nil {
		t.Error("nothing failed")
	}
	var sent struct {
		Name    string
		Config  map[string]string
		Devices map[string]map[string]string
	}
	if err := json.Unmarshal(fake.bodies[0], &sent); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sent.Name, appBuildPrefix) || !isHidden(sent.Name) || validName.MatchString(sent.Name) {
		t.Errorf("the name is %s", sent.Name)
	}
	if sent.Config["security.privileged"] != "" || sent.Config["security.idmap.isolated"] != "true" || sent.Config["limits.memory"] != "4GiB" || sent.Config["limits.cpu.priority"] != "1" || sent.Config[guestAPIKey] != "false" {
		t.Errorf("config %v", sent.Config)
	}
	if len(sent.Devices) != 3 || sent.Devices["eth0"]["network"] != bridge(buildNetwork) || sent.Devices["cache"]["source"] != cachePrefix+"shop" {
		t.Errorf("devices %v", sent.Devices)
	}
}

func TestCacheOfBuilds(t *testing.T) {
	m, fake := newManager(t)
	if err := m.ensureCache(t.Context(), "shop", 20); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Name   string
		Config map[string]string
	}
	if err := json.Unmarshal(fake.body, &sent); err != nil || sent.Name != cachePrefix+"shop" || sent.Config["size"] != "20GiB" {
		t.Errorf("%s, %v", fake.body, err)
	}
	fake.volumes = []string{cachePrefix + "shop", cachePrefix + "gone", "his"}
	fake.instances[appBuildPrefix+"old"] = map[string]any{"name": appBuildPrefix + "old"}
	fake.instances[buildPrefix+"site"] = map[string]any{"name": buildPrefix + "site"}
	fake.requests = nil
	if err := m.ensureCache(t.Context(), "shop", 20); err != nil || len(fake.requests) > 0 {
		t.Errorf("made again: %q, %v", fake.requests, err)
	}
	if err := m.CleanAppBuilds(t.Context(), func(name string) bool { return name == "shop" }); err != nil {
		t.Error(err)
	}
	did := slices.DeleteFunc(fake.requests, func(r string) bool { return !strings.HasPrefix(r, "DELETE") || strings.Contains(r, "networks") })
	if want := []string{"DELETE /1.0/instances/" + appBuildPrefix + "old", "DELETE " + volumePath("gone")}; !slices.Equal(did, want) {
		t.Errorf("deleted %q, want %q", did, want)
	}
	if err := m.ForgetCache(t.Context(), "blog"); err != nil {
		t.Errorf("one that is not there: %v", err)
	}
}

func TestBuildsLeaveDiskForProjects(t *testing.T) {
	for free, want := range map[uint64][2]int{4: {}, 5: {2, 2}, 16: {5, 10}, 31: {10, 20}, 500: {10, 20}} {
		machine, cache, err := buildDisks(free*gib + gib/2)
		if got := [2]int{machine, cache}; got != want || (err != nil) != (want == [2]int{}) {
			t.Errorf("%d GB are free: %v, %v; want %v", free, got, err, want)
		}
		if err == nil && machine+cache >= int(free) {
			t.Errorf("%d GB are free, and a build can take all of it", free)
		}
	}
	m, fake := newManager(t)
	fake.volumes = []string{cachePrefix + "shop"}
	if err := m.ensureCache(t.Context(), "shop", 6); err != nil || !slices.Equal(fake.requests, []string{"PATCH " + volumePath("shop")}) || !strings.Contains(string(fake.body), `"8GiB"`) {
		t.Errorf("%v: %q with %s", err, fake.requests, fake.body)
	}
	fake.requests, fake.fail = nil, "PATCH "+volumePath("shop") // it holds more than that
	if err := m.ensureCache(t.Context(), "shop", 6); err != nil || !slices.Equal(fake.requests, []string{"PATCH " + volumePath("shop"), "DELETE " + volumePath("shop"), "POST " + volumes}) {
		t.Errorf("%v: %q", err, fake.requests)
	}
}
