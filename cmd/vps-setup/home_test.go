package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	wire "vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/terminal"
)

func namesOf(list []terminal.Action) string {
	var names []string
	for _, a := range list {
		if a.Name != "Temperature of the CPU" {
			names = append(names, a.Name)
		}
	}
	return strings.Join(names, ", ")
}

func TestLook(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	main := []vps{{Name: "vps", ID: "1"}}
	for name, tc := range map[string]struct {
		seen    wire.Now
		vpss    []vps
		answers bool
		light   terminal.Light
		doing   string
		rows    string
	}{
		"runs": {seen: wire.Now{Name: "vps", State: wire.IsRunning, Answers: true}, answers: true, light: terminal.On,
			rows: "Open the dashboard, Stop, Restart, Update, New password, Start with the computer, Make another VPS, Remove"},
		"starts": {seen: wire.Now{Name: "vps", State: wire.IsRunning}, light: terminal.Busy, doing: "On, no answer yet",
			rows: "Open the dashboard, Stop, Restart, Update, New password, Start with the computer, Make another VPS, Remove"},
		// The dashboard can be that of another VPS, which this computer is connected to.
		"is off": {seen: wire.Now{Name: "vps", State: wire.IsOff, NeedsSpareKey: true}, answers: true, light: terminal.Off,
			rows: "Start, Spare key, Update, New password, Start with the computer, Make another VPS, Remove"},
		"an old agent": {vpss: main, answers: true, light: terminal.On,
			rows: "Open the dashboard, Stop, Restart, Update, New password, Start with the computer, Make another VPS, Remove"},
		"nobody knows": {vpss: main, rows: "Open the dashboard, Start, Stop, Restart, Update, New password, Start with the computer, Make another VPS, Remove"},
	} {
		s, _ := talk(t)
		a := appOn(&computerOf{seen: tc.seen, vpss: tc.vpss}, s)
		if tc.answers {
			a.dashboard = server.URL
		}
		isGone := false
		h := a.homeScreen(t.Context(), t.Context(), &isGone)
		list, err := h.Look()
		if err != nil || len(list) != 1 || list[0].Name != "vps" || list[0].Light != tc.light || list[0].Doing != tc.doing {
			t.Fatalf("%s: %+v, %v", name, list, err)
		}
		if got := namesOf(h.Actions(list[0])); got != tc.rows {
			t.Errorf("%s: %s", name, got)
		}
	}
	s, _ := talk(t)
	h := appOn(&computerOf{}, s).homeScreen(t.Context(), t.Context(), new(bool))
	if list, err := h.Look(); err != nil || len(list) != 0 {
		t.Errorf("only VPS Connect: %+v, %v", list, err)
	}
	if got := namesOf(h.Actions(terminal.VPS{})); !strings.HasPrefix(got, "Open the dashboard, Connect, Connect with a key file, ") || !strings.HasSuffix(got, "Disconnect") {
		t.Errorf("only VPS Connect: %s", got)
	}
}

func TestFigures(t *testing.T) {
	s, _ := talk(t)
	since := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	a := appOn(&computerOf{seen: wire.Now{Name: "web", State: wire.IsRunning, Answers: true, Since: since.UnixMilli(), CPU: []float64{10, 90},
		MemUsed: 3 << 30, MemTotal: 4 << 30, DiskUsed: 31 << 30, DiskTotal: 205 << 30}}, s)
	want := terminal.VPS{Name: "web", Address: "127.0.0.1:1", Light: terminal.On, Since: since, CPU: []float64{0.1, 0.9}, UsedRAM: 3, RAM: 4, UsedDisk: 31, Disk: 205}
	got := a.look(t.Context()).list[0]
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	if text := inWords(got); !strings.HasPrefix(text, "running since ") || !strings.HasSuffix(text, ", CPU 90%, 3.0 of 4 GB of memory, 31.0 of 205 GB of disk") {
		t.Error(text)
	}
}

// Every row has to be a command that exists. The two that are not here yet come from another branch.
func TestRowsAreCommands(t *testing.T) {
	s, _ := talk(t)
	a := appOn(&computerOf{}, s)
	g := glance{seen: []wire.Now{{NeedsSpareKey: true}}}
	for _, r := range append(a.rows(terminal.VPS{Name: "vps"}, g, "", true), a.rowsWithoutVPS(g)...) {
		if r.ask != nil {
			continue
		}
		if _, _, err := parse(r.command); err != nil && r.command[0] != "key" && r.command[0] != "reset-password" {
			t.Errorf("%s: %v", r.name, err)
		}
	}
}

func TestAct(t *testing.T) {
	stop := row{name: "Stop", done: "vps was shut down.", command: []string{"stop", "vps"}}
	for _, tc := range []struct {
		name    string
		r       row
		code    int
		problem error
		said    string
		err     string
		leaves  bool
	}{
		{name: "done", r: stop, said: "vps was shut down."},
		{name: "failed", r: stop, code: exitFailed, err: "That did not work"},
		{name: "went back", r: stop, code: exitUnchanged, said: "Nothing was changed."},
		{name: "stopped in the other window", r: stop, code: exitInterrupted, said: "It was stopped before its end."},
		{name: "no to the rights", r: stop, problem: errors.New("canceled by the user"), err: "canceled by the user"},
		{name: "everything is gone", r: row{command: []string{"uninstall"}}, code: exitGone, leaves: true},
		{name: "uninstall failed", r: row{command: []string{"uninstall"}}, code: exitFailed, err: "That did not work"},
	} {
		s, _ := talk(t)
		a := appOn(&computerOf{vpss: []vps{{Name: "vps", ID: "1"}}}, s)
		a.lacksRights = func() bool { return true }
		var asked []string
		a.withRights = func(args ...string) (int, error) { asked = args; return tc.code, tc.problem }
		said, err := a.act(t.Context(), tc.r)
		if said != tc.said || errors.Is(err, terminal.ErrLeave) != tc.leaves || !tc.leaves && (err != nil) != (tc.err != "") || !reflect.DeepEqual(asked, tc.r.command) {
			t.Errorf("%s: %q, %v, asked for %q", tc.name, said, err, asked)
		}
		if tc.err != "" {
			wantError(t, err, tc.err)
		}
	}

	// VPS Connect goes, and the VPS stays. Without a VPS, nothing is left to look at.
	for _, hasVPS := range []bool{true, false} {
		s, _ := talk(t, exchange{"", "\n"})
		c := &computerOf{isNew: !hasVPS}
		if hasVPS {
			c.vpss = []vps{{Name: "vps"}}
		}
		a := appOn(c, s)
		a.runConnect = func(...string) (int, error) { return exitGone, nil }
		if _, err := a.act(t.Context(), row{command: []string{"disconnect"}, isInWindow: true}); errors.Is(err, terminal.ErrLeave) == hasVPS {
			t.Errorf("a VPS here: %v, %v", hasVPS, err)
		}
	}
}

func TestGoingBackIsNoFailure(t *testing.T) {
	if code, err := failed(terminal.ErrBack); code != exitUnchanged || err != nil {
		t.Errorf("%d, %v", code, err)
	}
	s, shown := talk(t, exchange{"", ownPassword + "\n"})
	c := &computerOf{store: storeFor(t), vpss: []vps{{Name: "vps", ID: "1", State: "running"}}, cannotStop: terminal.ErrBack}
	isKnown(t, c.store)
	a := appOn(c, s)
	if code, err := a.run(t.Context(), []string{"stop"}); code != exitUnchanged || err != nil || strings.Count(shown(), "Nothing was changed.") != 1 {
		t.Errorf("%d, %v\n%s", code, err, shown())
	}
}

func TestNewVersion(t *testing.T) {
	before := release.Version
	t.Cleanup(func() { release.Version = before })
	release.Version = "1.0.1"
	for _, tc := range []struct{ newest, inVPS, text string }{
		{"1.0.2", "1.0.1", "Version 1.0.1, and 1.0.2 is out: vps update"},
		{"1.0.1", "1.0.0", "Version 1.0.1, and 1.0.1 is out: vps update"}, // the VPS has to follow
		{"1.0.1", "1.0.1", "Version 1.0.1, the newest"},
		{"1.0.1", "", "Version 1.0.1, the newest"},
		{"", "1.0.1", "Version 1.0.1"},
	} {
		if got := versionText(tc.newest, "vps", []wire.Now{{Version: tc.inVPS}}); got != tc.text {
			t.Errorf("%+v: %s", tc, got)
		}
	}
	s, _ := talk(t)
	a := appOn(&computerOf{vpss: []vps{{Name: "vps"}}}, s)
	a.newest = func(context.Context) (string, error) { return "1.0.2", nil }
	h := a.homeScreen(t.Context(), t.Context(), new(bool))
	if _, err := h.Look(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		for _, one := range h.Actions(terminal.VPS{Name: "vps"}) {
			if one.Name == "Update" && one.IsNew && one.Detail == "1.0.2 is out" {
				return
			}
		}
	}
	t.Error("nobody hears of the new version")
}

func TestFileIn(t *testing.T) {
	path := filepath.Join("my keys", "vps.conf")
	for _, typed := range []string{path, " " + path + " ", `"` + path + `"`} {
		if got := fileIn(typed); got != path {
			t.Errorf("%s: %s", typed, got)
		}
	}
}

func TestTheLastPageNamesTheNextStep(t *testing.T) {
	rows := useIt("vps", vps{IsMain: true})
	if last := rows[len(rows)-1]; last.Name != "Next step" || !strings.Contains(last.Text, "give your VPS an address") {
		t.Errorf("%+v", last)
	}
}
