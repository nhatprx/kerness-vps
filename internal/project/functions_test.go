package project

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/unixtest"
)

// withTemplate has the machine that those with functions are copied from, so that nothing is downloaded.
func withTemplate(fake *fakeIncus) string {
	recipe := sha256.Sum256([]byte(buildImage + functionMachines.recipe + time.Now().UTC().Format("2006-01")))
	name := functionTemplatePrefix + hex.EncodeToString(recipe[:6])
	fake.instances[name] = map[string]any{"name": name, "status": "Stopped", "config": map[string]string{}}
	return name
}

func TestMachineForFunctions(t *testing.T) {
	unixtest.Needs(t, "the program true")
	m, fake := newManager(t)
	m.program = "true"
	template := withTemplate(fake)
	const person = "m-abcdefghijklmnopqrstuvwxyz"
	limits := Limits{1, 1, 5}
	if isNew, err := m.EnsureFunctions(t.Context(), person, limits, io.Discard); err != nil || !isNew {
		t.Fatalf("%v, %v", isNew, err)
	}
	var sent struct {
		Name    string
		Config  map[string]string
		Source  map[string]any
		Devices map[string]map[string]string
	}
	at := slices.Index(fake.requests, "POST /1.0/instances")
	if at < 0 || json.Unmarshal(fake.bodies[at], &sent) != nil {
		t.Fatalf("%q", fake.requests)
	}
	// It has the walls of a project, without being one.
	if sent.Name != functionsPrefix+person || len(sent.Name) > 63 || validName.MatchString(sent.Name) || !isHidden(sent.Name) || sent.Source["source"] != template {
		t.Errorf("%s from %v", sent.Name, sent.Source)
	}
	c := sent.Config
	if c[imageKey] != "" || c[functionsKey] != person || c["security.idmap.isolated"] != "true" || c[guestAPIKey] != "false" || c["limits.memory"] != "1GiB" || c["limits.processes"] != "2048" || c["security.privileged"] != "" {
		t.Errorf("config %v", c)
	}
	if sent.Devices["eth0"]["network"] != bridge(sent.Name) || sent.Devices["root"]["size"] != "5GiB" {
		t.Errorf("devices %v", sent.Devices)
	}

	// Now it is there, and off.
	fake.instances[sent.Name] = map[string]any{"name": sent.Name, "status": "Stopped", "config": sent.Config, "devices": sent.Devices}
	fake.requests = nil
	if isNew, err := m.EnsureFunctions(t.Context(), person, limits, io.Discard); err != nil || isNew || len(fake.requests) != 1 || !strings.HasSuffix(fake.requests[0], "/state") {
		t.Errorf("%v, %v, %q", isNew, err, fake.requests)
	}
	fake.instances[sent.Name]["status"] = "Running"
	fake.requests = nil
	if _, err := m.EnsureFunctions(t.Context(), person, limits, io.Discard); err != nil || len(fake.requests) != 0 {
		t.Errorf("%v, %q", err, fake.requests)
	}
	if _, err := m.EnsureFunctions(t.Context(), person, Limits{2, 2, 6}, io.Discard); err != nil || len(fake.requests) != 1 || !strings.Contains(string(fake.body), `"limits.cpu":"2"`) {
		t.Errorf("%v, %q %s", err, fake.requests, fake.body)
	}

	if list, err := m.List(t.Context()); err != nil || len(list.Projects) != 1 {
		t.Errorf("%+v, %v; want only the project", list.Projects, err)
	}
	if list, err := m.Snapshots(t.Context()); err != nil || len(list) != 1 {
		t.Errorf("snapshots of %+v, %v", list, err)
	}
	if people, err := m.PeopleWithFunctions(t.Context()); err != nil || !slices.Equal(people, []string{person}) {
		t.Errorf("%q, %v", people, err)
	}
	if err := m.Start(t.Context(), sent.Name); !errors.Is(err, ErrMissing) {
		t.Errorf("as if it was a project: %v", err)
	}
	w, _ := m.Look(t.Context()) // this Incus cannot list its networks, which come after what is asked here
	if !slices.Contains(w.Others, sent.Name) || !slices.Equal(w.Functions, []string{sent.Name}) || slices.Contains(w.Running, sent.Name) || slices.Contains(w.Foreign, sent.Name) {
		t.Errorf("%+v", w)
	}
	fake.requests = nil
	if err := m.DeleteFunctions(t.Context(), person); err != nil || !slices.Contains(fake.requests, "DELETE /1.0/instances/"+sent.Name) || !slices.Contains(fake.requests, "DELETE /1.0/networks/"+bridge(sent.Name)) {
		t.Errorf("%v, %q", err, fake.requests)
	}
}

func TestMachineForFunctionsIsRefused(t *testing.T) {
	m, fake := newManager(t)
	for _, person := range []string{"", "../shop", "A", "a/b", strings.Repeat("a", 40)} {
		_, err := m.EnsureFunctions(t.Context(), person, Limits{1, 1, 5}, io.Discard)
		if err == nil || m.DeleteFunctions(t.Context(), person) == nil || m.SetFunctionDoors(t.Context(), person, nil) == nil || m.RunInFunctions(t.Context(), person, nil, io.Discard, io.Discard, "true") == nil {
			t.Errorf("%q is a person", person)
		}
	}
	name := functionsPrefix + "owner"
	fake.instances[name] = map[string]any{"name": name, "status": "Running", "config": map[string]string{"limits.cpu": "1", "limits.memory": "1GiB"},
		"devices": map[string]any{"root": map[string]string{"size": "9GiB"}}, "state": map[string]any{"disk": map[string]any{"root": map[string]any{"usage": 8 << 30}}}}
	for _, l := range []Limits{{1, 1, 5}, {-1, 1, 9}, {1, 1, 4}} {
		if _, err := m.EnsureFunctions(t.Context(), "owner", l, io.Discard); !errors.As(err, new(InputError)) {
			t.Errorf("%+v: %v", l, err)
		}
	}
	if len(fake.requests) > 0 {
		t.Errorf("did %q", fake.requests)
	}
}

func TestDoorsOfFunctions(t *testing.T) {
	m, fake := newManager(t)
	name := functionsPrefix + "owner"
	fake.instances[name] = map[string]any{"name": name, "status": "Running", "config": map[string]string{}, "devices": map[string]any{
		"root": map[string]string{"type": "disk"}, "web-old": map[string]string{"type": "proxy"}, "view-old": map[string]string{"type": "proxy"},
	}}
	if err := m.SetFunctionDoors(t.Context(), "owner", []Door{{"hook", 20001, true, false}, {"bot", 20002, false, true}, {"quiet", 20003, false, false}}); err != nil {
		t.Fatal(err)
	}
	var sent settings
	if err := json.Unmarshal(fake.body, &sent); err != nil {
		t.Fatal(err)
	}
	open, seen := sent.Devices["web-hook"], sent.Devices["view-bot"]
	if len(sent.Devices) != 3 || open["listen"] != "unix:"+WebSocket("hook", FunctionPort) || open["connect"] != "tcp:127.0.0.1:20001" || open["gid"] != "990" || open["mode"] != "0660" ||
		seen["listen"] != "unix:"+ViewSocket("bot", FunctionPort) || seen["connect"] != "tcp:127.0.0.1:20002" || seen["mode"] != "0600" {
		t.Errorf("%v", sent.Devices)
	}
	for _, d := range []Door{{"../x", 20001, true, false}, {"hook", 0, true, false}, {"hook", 70000, true, false}} {
		if m.SetFunctionDoors(t.Context(), "owner", []Door{d}) == nil {
			t.Errorf("%+v is allowed", d)
		}
	}
}

// Limits of a person are ceilings. What the VPS does not have must not keep their functions from running.
func TestFunctionLimitsOfTheVPS(t *testing.T) {
	most := Capacity{CPU: 4, MemoryGB: 8, DiskGB: 100}
	for from, want := range map[Limits]Limits{{}: {4, 8, 100}, {1, 1, 5}: {1, 1, 5}, {99, 99, 999}: {4, 8, 100}, {-1, 2, 5}: {-1, 2, 5}} {
		if got := from.within(most); got != want {
			t.Errorf("%+v = %+v, want %+v", from, got, want)
		}
	}
}
