package project

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func readyMachine(name, image, recipe string, age time.Duration) map[string]any {
	config := map[string]string{recipeKey: recipe}
	if image != "" {
		config[readyKey] = image
	}
	return map[string]any{"name": readyPrefix + name, "status": "Stopped", "created_at": time.Now().Add(-age), "config": config, "devices": map[string]any{}}
}

func TestNewProjectsAreCopies(t *testing.T) {
	m, fake := newManager(t)
	source := func() (from map[string]any) {
		t.Helper()
		fake.requests, fake.bodies = nil, nil
		if err := m.Create(t.Context(), "new", "debian/13", Limits{1, 1, 10}); err != nil {
			t.Fatal(err)
		}
		for i, request := range fake.requests {
			if request == "POST /1.0/instances" {
				var sent struct {
					Source  map[string]any
					Config  map[string]string
					Devices map[string]map[string]string
				}
				if err := json.Unmarshal(fake.bodies[i], &sent); err != nil {
					t.Fatal(err)
				}
				if sent.Config[imageKey] != "debian/13" || sent.Config[guestAPIKey] != "false" || sent.Devices["root"]["size"] != "10GiB" || sent.Devices["eth0"]["network"] != bridge("new") {
					t.Errorf("the copy is not like a project: %+v", sent)
				}
				from = sent.Source
			}
		}
		return from
	}
	add := func(i map[string]any) { fake.instances[i["name"].(string)] = i }
	add(readyMachine("ubuntu", "ubuntu/26.04", "a", 0))
	add(readyMachine("half", "", "a", 0))
	if from := source(); from["type"] != "image" {
		t.Errorf("it was made from %v", from)
	}
	add(readyMachine("old", "debian/13", "a", 40*24*time.Hour))
	add(readyMachine("newer", "debian/13", "b", time.Hour))
	if from := source(); from["type"] != "copy" || from["source"] != readyPrefix+"newer" {
		t.Errorf("it was made from %v", from)
	}

	list, err := m.List(t.Context())
	if err != nil || len(list.Projects) != 1 {
		t.Errorf("the list shows %+v, %v", list.Projects, err)
	}
	if w, _ := m.Look(t.Context()); len(w.Others) != 4 || slices.ContainsFunc(w.Foreign, func(name string) bool { return strings.HasPrefix(name, readyPrefix) }) {
		t.Errorf("a removal finds %+v", w)
	}
	if validName.MatchString(readyPrefix) {
		t.Error("a project can have the name of such a machine")
	}
}

// A copy that does not work, for example because the machine is damaged, must not keep anybody from a project.
func TestNewProjectWhenTheCopyFails(t *testing.T) {
	m, fake := newManager(t)
	fake.instances[readyPrefix+"a"] = readyMachine("a", "debian/13", "a", 0)
	fake.fail = "POST /1.0/instances"
	if err := m.Create(t.Context(), "new", "debian/13", Limits{1, 1, 10}); err == nil {
		t.Fatal("it did not fail")
	}
	var sources []string
	for i, request := range fake.requests {
		if request == "POST /1.0/instances" {
			var sent struct{ Source struct{ Type string } }
			_ = json.Unmarshal(fake.bodies[i], &sent)
			sources = append(sources, sent.Source.Type)
		}
	}
	if !slices.Equal(sources, []string{"copy", "image"}) {
		t.Errorf("it tried %q", sources)
	}
	fake.requests = nil
	if err := m.Create(t.Context(), "shop", "debian/13", Limits{1, 1, 10}); err != errTaken || len(fake.requests) != 0 {
		t.Errorf("a name that is taken: %v, %q", err, fake.requests)
	}
}

func TestKeepReady(t *testing.T) {
	m, fake := newManager(t)
	m.program = "false" // the preparation fails
	fake.instances[readyPrefix+"half"] = readyMachine("half", "", "a", time.Hour)
	fake.instances[readyPrefix+"old"] = readyMachine("old", "debian/13", "a", time.Hour)
	fake.instances[readyPrefix+"gone"] = readyMachine("gone", "debian/12", "a", time.Hour)
	err := m.KeepReady(t.Context(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Debian 13") || !strings.Contains(err.Error(), "Ubuntu 26.04") {
		t.Errorf("err = %v", err)
	}
	for name, isDeleted := range map[string]bool{"half": true, "old": false, "gone": true} {
		if slices.Contains(fake.requests, "DELETE /1.0/instances/"+readyPrefix+name) != isDeleted {
			t.Errorf("%s: deleted should be %v, %q", name, isDeleted, fake.requests)
		}
	}
	for i, request := range fake.requests {
		if request == "POST /1.0/instances" && strings.Contains(string(fake.bodies[i]), `"`+imageKey+`":"debian`) {
			t.Error("somebody would see it as a project")
		}
	}
	if slices.Contains(fake.requests, "DELETE /1.0/instances/shop") {
		t.Error("a project was deleted")
	}
}
