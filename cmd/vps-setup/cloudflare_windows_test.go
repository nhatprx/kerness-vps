package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/tunnel"
)

func TestReach(t *testing.T) {
	const learned = "home.example.com:51820\n"
	for _, tc := range []struct {
		name       string
		files      map[string]string
		noAnswer   bool
		key, ended bool // it has a key, and VPS Connect had to end
	}{
		{name: "the usual one", files: map[string]string{"device.conf": keyOf("this"), "device.conf.addresses": learned}, key: true, ended: true},
		{name: "it does not answer", files: map[string]string{"device.conf": keyOf("this"), "device.conf.addresses": learned}, noAnswer: true, key: true, ended: true},
		{name: "with the key of another one in use", files: map[string]string{"device.conf": keyOf("other"), "vps.conf": keyOf("this"), "vps.conf.addresses": learned}, key: true},
		{name: "only a key of another one", files: map[string]string{"device.conf": keyOf("other")}},
		{name: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.machine("V", usualName)
			w.save()
			write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
			folder := w.person(mySID).roaming
			t.Setenv("AppData", filepath.Dir(folder)) // where VPS Connect of this person is
			w.put(filepath.Join(folder, "vps-connect.exe"))
			for name, text := range tc.files {
				write(t, filepath.Join(folder, name), text)
			}
			before := filesIn(t, folder)
			isCalled, copied, opened := false, "", ""
			w.pc.connectTo = func(_ context.Context, file string) (connection, error) {
				isCalled, copied = true, file
				key, err1 := os.ReadFile(file)
				addresses, err2 := os.ReadFile(tunnel.AddressesFile(file))
				if err := errors.Join(err1, err2); err != nil || string(key) != keyOf("this") || string(addresses) != learned || !strings.HasPrefix(file, w.pc.programFiles) {
					t.Errorf("%s: %v", file, err)
				}
				write(t, tunnel.AddressesFile(file), "new") // as the tunnel does it
				if tc.noAnswer {
					return connection{}, tunnel.ErrNoAnswer
				}
				return connection{noDashboard{}, func() {}}, nil
			}
			w.pc.openProgram = func(path string) error { opened = path; return nil }
			list, err := w.list(t.Context())
			if err != nil || len(list) != 1 {
				t.Fatal(list, err)
			}
			_, goBack, err := w.reach(t.Context(), list[0])
			switch {
			case isCalled != tc.key, errors.Is(err, errNoKey) == tc.key, errors.Is(err, tunnel.ErrNoAnswer) != tc.noAnswer, (goBack != nil) != tc.ended:
				t.Errorf("asked %v, %v", isCalled, err)
			}
			if goBack != nil {
				if goBack(); opened != filepath.Join(folder, "vps-connect.exe") {
					t.Errorf("opened %q", opened)
				}
			}
			if after := filesIn(t, folder); strings.Join(before, "|") != strings.Join(after, "|") || isCalled && exists(copied) {
				t.Errorf("left %q", after)
			}
			if raw, _ := os.ReadFile(filepath.Join(folder, "device.conf.addresses")); tc.ended && string(raw) != learned {
				t.Errorf("changed the file of a person: %s", raw)
			}
		})
	}
}

// The firewall of Windows can make a rule for this program, wherever that is, as soon as it uses the tunnel.
func TestTheRuleForThisProgramGoes(t *testing.T) {
	w := newWorld(t)
	w.pc.self = `D:\Downloads\vps-setup-windows-amd64.exe`
	w.machine("V", usualName)
	write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
	write(t, filepath.Join(w.person(mySID).roaming, "device.conf"), keyOf("this"))
	w.save()
	w.pc.connectTo = func(context.Context, string) (connection, error) {
		s := w.saved()
		s.Rules = []string{strings.ToLower(w.pc.self)}
		w.state = s
		w.save()
		return connection{noDashboard{}, func() {}}, nil
	}
	code, err, shown := w.run("uninstall", exchange{agree, "delete\n"})
	if code != exitGone || err != nil || len(w.saved().Rules) > 0 || !strings.Contains(shown, "the rules for") && len(w.state.Rules) == 0 {
		t.Errorf("%d, %v, %q\n%s", code, err, w.saved().Rules, shown)
	}
}
