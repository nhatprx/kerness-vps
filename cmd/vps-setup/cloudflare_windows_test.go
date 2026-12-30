package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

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
			var u undo
			_, err = w.reach(t.Context(), list[0], u.add)
			if isCalled != tc.key || errors.Is(err, errNoKey) == tc.key || errors.Is(err, tunnel.ErrNoAnswer) != tc.noAnswer {
				t.Errorf("asked %v, %v", isCalled, err)
			}
			if u.run(); (opened == filepath.Join(folder, "vps-connect.exe")) != tc.ended {
				t.Errorf("opened %q", opened)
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

// Some keys do not work any more, and some are not what they look like.
func TestReachTriesAllKeys(t *testing.T) {
	const program = "vps-connect.exe"
	for _, tc := range []struct {
		name       string
		mine       map[string]string
		other      map[string]string // of the other person
		works      string
		want       string // the keys in the order in which they are tried
		goesOn     bool   // VPS Connect of the person who runs this had to end
		isNoAnswer bool
	}{
		{name: "the one in use is newer", mine: map[string]string{"device.conf": "revoked", "new.conf": "new", currentKey: "new.conf\n"}, works: "new", want: "new", goesOn: true},
		{name: "the one in use is revoked", mine: map[string]string{"device.conf": "revoked", "laptop.conf": "new"}, works: "new", want: "revoked new", goesOn: true},
		{name: "somebody else has planted one", other: map[string]string{"device.conf": "planted"}, mine: map[string]string{"device.conf": "good"}, works: "good", want: "good", goesOn: true},
		{name: "somebody else has planted many", mine: map[string]string{"device.conf": "revoked"}, works: "none",
			other: map[string]string{"1.conf": "p1", "2.conf": "p2", "3.conf": "p3", "4.conf": "p4", "5.conf": "p5", "6.conf": "p6", currentKey: "6.conf"}, want: "revoked p6 p1 p2 p3", goesOn: true, isNoAnswer: true},
		{name: "only somebody else has one", other: map[string]string{"device.conf": "good"}, works: "good", want: "good"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.machine("V", usualName)
			w.save()
			write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
			me, other := w.person(mySID), w.person(otherSID)
			t.Setenv("AppData", filepath.Dir(me.roaming))
			w.put(filepath.Join(me.roaming, program))
			for folder, files := range map[string]map[string]string{me.roaming: tc.mine, other.roaming: tc.other} {
				for name, text := range files {
					if name != currentKey {
						text = ownKeyOf(text, "this")
					}
					write(t, filepath.Join(folder, name), text)
				}
			}
			w.pc.people = func() ([]person, error) { return []person{other, me}, nil } // the order is not ours
			var tried []string
			w.pc.connectTo = func(_ context.Context, file string) (connection, error) {
				raw, _ := os.ReadFile(file)
				for _, name := range []string{"revoked", "new", "planted", "good", "p1", "p2", "p3", "p4", "p5", "p6"} {
					if string(raw) == ownKeyOf(name, "this") {
						if tried = append(tried, name); name == tc.works {
							return connection{noDashboard{}, func() {}}, nil
						}
					}
				}
				return connection{}, tunnel.ErrNoAnswer
			}
			wentOn := false
			w.pc.openProgram = func(string) error { wentOn = true; return nil }
			list, err := w.list(t.Context())
			if err != nil || len(list) != 1 {
				t.Fatal(list, err)
			}
			var u undo
			conn, err := w.reach(t.Context(), list[0], u.add)
			u.run()
			if got := strings.Join(tried, " "); got != tc.want || wentOn != tc.goesOn || errors.Is(err, tunnel.ErrNoAnswer) != tc.isNoAnswer || (conn.RoundTripper == nil) != tc.isNoAnswer {
				t.Errorf("tried %s, %v, VPS Connect goes on: %v", got, err, wentOn)
			}
		})
	}
}

// Everybody on the PC can read what is in Program Files, and there the copy of the key would be.
func TestTheCopyOfTheKeyIsPrivate(t *testing.T) {
	w := newWorld(t)
	w.machine("V", usualName)
	w.save()
	write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
	write(t, filepath.Join(w.person(mySID).roaming, "device.conf"), keyOf("this"))
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := user.User.Sid.String()
	deny(t, w.pc.programFiles, "D:P(A;OICI;FA;;;"+me+")(A;OICI;GRGX;;;BU)") // as the real one is
	w.pc.privateDir = func(path, more string) error {                       // the real one needs administrator rights
		if err := os.Mkdir(path, 0o700); err != nil {
			return err
		}
		deny(t, path, "D:P(A;OICI;FA;;;"+me+")"+more)
		return nil
	}
	canOthersRead := func(file string) bool {
		security, err := windows.GetNamedSecurityInfo(file, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(security.String(), ";;;BU)")
	}
	open := filepath.Join(w.pc.programFiles, "open")
	if write(t, open, "x"); !canOthersRead(open) {
		t.Fatal("the test does not work")
	}
	copied := ""
	w.pc.connectTo = func(_ context.Context, file string) (connection, error) {
		if copied = file; canOthersRead(file) || canOthersRead(filepath.Dir(file)) {
			t.Error("everybody can read the key")
		}
		return connection{}, tunnel.ErrNoAnswer
	}
	list, err := w.list(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	stops := 0
	_, err = w.reach(t.Context(), list[0], func(func()) { stops++ })
	if !errors.Is(err, tunnel.ErrNoAnswer) || copied == "" || exists(filepath.Dir(copied)) || stops != 2 {
		t.Errorf("%v, the copy at %s, %d things to put back", err, copied, stops)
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
