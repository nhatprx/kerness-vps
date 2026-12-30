package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"vps-control/internal/tunnel"
)

// link makes a junction, for which nobody needs administrator rights.
func link(t *testing.T, path, target string) {
	t.Helper()
	system, err := windows.GetSystemDirectory()
	if err := errors.Join(err, os.RemoveAll(path), os.MkdirAll(filepath.Dir(path), 0o700), os.MkdirAll(target, 0o700)); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(filepath.Join(system, "cmd.exe"), "/c", "mklink", "/J", path, target).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func quick(t *testing.T) {
	before := tryAgainAfter
	tryAgainAfter = time.Millisecond
	t.Cleanup(func() { tryAgainAfter = before })
}

// Somebody without administrator rights puts a link into a folder that he can change, and an administrator uninstalls.
func TestLinksOfSomebodyElse(t *testing.T) {
	quick(t)
	for _, tc := range []struct {
		name  string
		file  string // behind the link
		place func(*world, person) string
		fails bool // the link is on the way. If it is where our folder would be, it is enough to delete the link
	}{
		{"AppData Roaming", `VPS Control\notes.txt`, func(_ *world, p person) string { return filepath.Dir(p.roaming) }, true},
		{"VPS Connect", "notes.txt", func(_ *world, p person) string { return p.roaming }, false},
		{"AppData Local", `VPS Control\notes.txt`, func(_ *world, p person) string { return filepath.Dir(p.cache) }, true},
		{"the cache", "notes.txt", func(_ *world, p person) string { return p.cache }, false},
		{"Temp", `vps-connect-1\notes.txt`, func(_ *world, p person) string { return p.temp }, true},
		{"a folder in Temp", "notes.txt", func(_ *world, p person) string { return filepath.Join(p.temp, "vps-connect-1") }, false},
		{"the whole profile", `AppData\Roaming\VPS Control\notes.txt`, func(_ *world, p person) string { return p.home }, true},
		{"the folder of a VPS", "notes.txt", func(w *world, _ person) string { w.machine("V", usualName); return w.drive("V", usualName) }, false},
		{"the keys", "notes.txt", func(w *world, _ person) string { return filepath.Join(w.dir, "keys-vps") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			place, target := tc.place(w, w.person(otherSID)), filepath.Join(t.TempDir(), "protected")
			link(t, place, target)
			w.put(filepath.Join(target, tc.file))
			w.save()
			code, err, shown := w.uninstall("--yes")
			if !exists(filepath.Join(target, tc.file)) {
				t.Fatal("deleted what is behind the link")
			}
			if tc.fails {
				wantError(t, err, "There is a link on the way to")
				if code != exitFailed {
					t.Errorf("%d", code)
				}
				if err := os.Remove(place); err != nil { // as it says
					t.Fatal(err)
				}
				code, err, shown = w.uninstall("--yes")
			}
			if code != exitGone || err != nil || exists(place) {
				t.Errorf("%d, %v\n%s", code, err, shown)
			}
		})
	}
}

// The folder can become another one after somebody has looked whose it is.
func TestLinkAfterTheLook(t *testing.T) {
	quick(t)
	for name, folder := range map[string]func(*world) string{
		"on another drive": func(w *world) string { return w.drive("V") },
		"of setup":         func(w *world) string { return w.dir },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			target := filepath.Join(t.TempDir(), "protected")
			var files []string
			for _, name := range []string{`web\disk.vhdx`, `keys-web\root`, "drive-web", "ubuntu.img", "computer.json"} {
				files = append(files, filepath.Join(target, name))
				w.put(filepath.Join(folder(w), name))
			}
			w.put(files...)
			w.save()
			answer, attacks := w.pc.isOurs, 0
			w.pc.isOurs = func(path string) (os.FileInfo, bool, error) {
				this, isOurs, err := answer(path)
				if path == folder(w) && attacks == 0 {
					attacks++
					if err := os.Rename(path, path+".moved"); err != nil {
						t.Error(err)
					}
					link(t, path, target)
				}
				return this, isOurs, err
			}
			root, err := w.openOurs(folder(w))
			if err == nil {
				root.Close()
			}
			wantError(t, err, "There is a link")
			code, err, _ := w.uninstall("--yes") // and all the rest, with the link in place
			if attacks != 1 || code != exitFailed || err == nil {
				t.Errorf("%d attacks, %d, %v", attacks, code, err)
			}
			for _, file := range files {
				if !exists(file) {
					t.Errorf("deleted %s behind the link", file)
				}
			}
		})
	}
}

// deny sets who may do what with a link itself.
func deny(t *testing.T, path, rights string) {
	t.Helper()
	acl, err1 := windows.SecurityDescriptorFromString(rights)
	name, err2 := windows.UTF16PtrFromString(path)
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.WRITE_DAC, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	if err := windows.SetKernelObjectSecurity(handle, windows.DACL_SECURITY_INFORMATION, acl); err != nil {
		t.Fatal(err)
	}
}

// withoutBackupRights is for administrators who run the tests in Git Bash. It turns on the rights to back up and to restore, and
// with these a program reads every folder, whatever its owner says. Windows leaves them off, also in setup.
func withoutBackupRights(t *testing.T) {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { token.Close() })
	for _, name := range []string{"SeBackupPrivilege", "SeRestorePrivilege"} {
		var id windows.LUID
		if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &id); err != nil {
			t.Fatal(err)
		}
		off := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: id}}}
		var before windows.Tokenprivileges // empty when nothing changed, also when somebody does not have this right at all
		var size uint32
		if err := windows.AdjustTokenPrivileges(token, false, &off, uint32(unsafe.Sizeof(before)), &before, &size); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := windows.AdjustTokenPrivileges(token, false, &before, 0, nil, nil); err != nil {
				t.Error(err)
			}
		})
	}
}

// A folder that does not say whose it is, is not from setup, which gives administrators all rights.
func TestFolderWithASecretOwner(t *testing.T) {
	quick(t)
	withoutBackupRights(t)
	w := newWorld(t)
	w.pc.isOurs = folders{machine: w.pc.machine}.isOurs // the real one
	target := filepath.Join(t.TempDir(), "protected")
	disk := filepath.Join(target, "web", "disk.vhdx")
	link(t, w.drive("V"), target)
	w.put(disk)
	deny(t, w.drive("V"), "D:P(D;;RC;;;OW)(D;;RC;;;WD)(A;;0x1500ff;;;WD)")
	t.Cleanup(func() { deny(t, w.drive("V"), "D:P(A;;FA;;;WD)") })
	if _, _, err := w.pc.isOurs(w.drive("V")); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("the test does not work: %v", err)
	}
	w.state.Task = true // so that there is something to remove
	w.save()
	code, err, shown := w.uninstall("--yes")
	if code != exitGone || err != nil || !exists(disk) || !strings.Contains(shown, madeByOthers) {
		t.Errorf("%d, %v, the disk is there: %v\n%s", code, err, exists(disk), shown)
	}
	// Without administrator rights that is normal, and says nothing.
	w.pc.isElevated = func() bool { return false }
	if w.isForeign(w.drive("V")) {
		t.Error("everything would look strange without administrator rights")
	}
}

func (w *world) delete(name string, more ...exchange) (int, error, string) {
	w.t.Helper()
	s, shown := talk(w.t, append([]exchange{{agree, "delete\n"}}, more...)...)
	w.screen = s
	code, err := appOn(w.installer, s).run(w.t.Context(), []string{"delete", name})
	return code, err, shown()
}

// When a deletion stops halfway, the same command finishes it.
func TestDeleteAgain(t *testing.T) {
	quick(t)
	for _, hasOther := range []bool{false, true} {
		w := newWorld(t)
		w.machine("V", usualName)
		w.state.Machines[0].Name = "my server"
		var more []exchange
		if hasOther {
			w.machine("V", "vps-test")
		} else {
			more = []exchange{{"last VPS", "1\n"}}
		}
		w.service, w.updater, w.state.HasSwitch = "running", "stopped", true
		w.put(filepath.Join(w.person(mySID).roaming, "device.conf"))
		w.save()
		works := w.pc.runOwn
		w.pc.runOwn = func(string, ...string) error { return errors.New("Try again after a restart") }
		code, err, _ := w.delete("my server")
		wantError(t, err, "Try again after a restart")
		wantError(t, err, "Run delete vps again")
		if code != exitFailed || exists(w.drive("V", usualName)) || w.service == "" {
			t.Fatalf("%d, or the test does not work", code)
		}
		if code, err, _ = w.delete("web"); code != exitFailed || !errors.As(err, new(notHere)) { // there never was one
			t.Errorf("another name: %d, %v", code, err)
		}
		w.pc.runOwn = works
		code, err, shown := w.delete("vps", more...)
		if code != exitDone || err != nil || w.service+w.updater != "" || w.saved().HasSwitch || !strings.Contains(shown, "the service vps-agent, running") {
			t.Errorf("%d, %v, service %q\n%s", code, err, w.service, shown)
		}
		if hasOther != exists(w.drive("V", "vps-test", "disk.vhdx")) {
			t.Error("the other VPS is gone")
		}
		if code, err, _ = w.delete("vps"); code != exitFailed || !errors.As(err, new(notHere)) {
			t.Errorf("a third time: %d, %v", code, err)
		}
	}
}

// Somebody has renamed the machine, and made another VPS on another drive. Both have a folder with the usual name.
func TestDeleteOneOfTwins(t *testing.T) {
	quick(t)
	for _, isReady := range []bool{true, false} { // the new one
		w := newWorld(t)
		w.machine("W", usualName)
		w.state.Machines[0].Name = "old"
		w.machine("V", usualName) // from now on, the file with the drive is about this one
		w.service, w.state.HasSwitch = "running", true
		key := w.key(plan{Name: usualName}, windowsKey)
		if isReady {
			write(t, filepath.Join(w.agentDir(), agentKey), keyOf("new"))
			write(t, filepath.Join(w.person(mySID).roaming, "device.conf"), keyOf("new"))
		} else {
			write(t, filepath.Join(w.agentDir(), agentKey), keyOf("old"))
			write(t, filepath.Join(w.person(mySID).roaming, "device.conf"), keyOf("old"))
			write(t, key, keyOf("new"))
			setValue(t, w.pc.machine, appsKey, "DisplayName", product)
			if err := w.markUnfinished(usualName); err != nil {
				t.Fatal(err)
			}
		}
		w.save()
		asked := 0
		w.pc.connectTo = func(context.Context, string) (connection, error) {
			asked++
			return connection{noDashboard{}, func() {}}, nil
		}
		list, err := w.list(t.Context())
		if err != nil || len(list) != 2 || list[0].IsMain || !list[1].IsMain {
			t.Fatalf("%+v, %v", list, err)
		}
		if !isReady { // the agent is for the old one, and must not lead there from the new one
			want, _ := tunnel.ParseClient(keyOf("new"))
			if ofVPS := w.clientsOf(list[1]); len(ofVPS) != 1 || ofVPS[0].ServerKey != want.ServerKey {
				t.Errorf("keys of the new one: %+v", ofVPS)
			}
		}
		code, err, shown := w.delete("old")
		if code != exitDone || err != nil || asked > 0 || exists(w.drive("W", usualName)) || !strings.Contains(shown, "If old had domains there, they stay") {
			t.Errorf("%d, %v, asked %d VPSs\n%s", code, err, asked, shown)
		}
		s := w.saved()
		if len(s.Machines) != 1 || s.Machines[0].Name != usualName || !s.HasSwitch || w.service == "" || !exists(w.drive("V", usualName, "disk.vhdx")) || !exists(filepath.Join(w.dir, driveFile+usualName)) ||
			!exists(filepath.Join(w.person(mySID).roaming, "device.conf")) || exists(key) == isReady || (w.unfinished() != "") == isReady {
			t.Error("a part of the new one is gone")
		}
		if code, err, shown = w.uninstall("--yes"); code != exitGone || err != nil || exists(key) {
			t.Errorf("%d, %v\n%s", code, err, shown)
		}
	}
}

// The command with the name of the folder would delete the other one, so nobody may hear that he should run it.
func TestAdviceForOneOfTwins(t *testing.T) {
	quick(t)
	w := newWorld(t)
	w.machine("W", usualName)
	w.state.Machines[0].Name = "old one"
	w.machine("V", usualName)
	w.state.Fails = "remove"
	w.save()
	code, err, _ := w.delete("old one") // its machine is still there, and has its own name
	wantError(t, err, `Run delete "old one" again`)
	if code != exitFailed || strings.Contains(err.Error(), "yourself") {
		t.Errorf("%d, %v", code, err)
	}

	w.state.Fails = ""
	w.save()
	lock, err := os.Open(w.drive("W", usualName, "disk.vhdx"))
	if err != nil {
		t.Fatal(err)
	}
	code, err, _ = w.delete("old one")
	lock.Close()
	wantError(t, err, "Delete the folder "+w.drive("W", usualName)+" yourself")
	if code != exitFailed || strings.Contains(err.Error(), "Run ") || len(w.saved().Machines) != 1 || !exists(w.drive("V", usualName, "disk.vhdx")) {
		t.Errorf("%d, %v", code, err)
	}
	// As it says. Then the other one is alone, and everything of it can go.
	if err := os.RemoveAll(w.drive("W", usualName)); err != nil {
		t.Fatal(err)
	}
	if code, err, shown := w.delete(usualName, exchange{"last VPS", "1\n"}); code != exitDone || err != nil || exists(w.drive("V", usualName)) {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

// Nothing says which of the two the files are for. Everything together still goes.
func TestTwinsWithoutADrive(t *testing.T) {
	quick(t)
	w := newWorld(t)
	w.machine("W", usualName)
	w.machine("V", usualName)
	if err := os.Remove(filepath.Join(w.dir, driveFile+usualName)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
	w.save()
	list, err := w.list(t.Context())
	if err != nil || len(list) != 2 || list[0].IsMain || list[1].IsMain || len(w.clientsOf(list[0]))+len(w.clientsOf(list[1])) > 0 {
		t.Errorf("%+v, %v", list, err)
	}
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

// The machine goes first, and then something keeps a file of it.
func TestDeleteAgainAfterALockedFile(t *testing.T) {
	quick(t)
	for _, file := range []func(*world) string{
		func(w *world) string { return w.drive("V", "web", "disk.vhdx") },
		func(w *world) string { return filepath.Join(w.dir, "keys-web", windowsKey) },
	} {
		w := newWorld(t)
		w.machine("V", usualName)
		w.machine("V", "web")
		w.put(file(w))
		w.save()
		lock, err := os.Open(file(w))
		if err != nil {
			t.Fatal(err)
		}
		code, err, shown := w.delete("web")
		lock.Close()
		wantError(t, err, "Run delete web again")
		if code != exitFailed || len(w.saved().Machines) != 1 {
			t.Errorf("%d\n%s", code, shown)
		}
		if code, err, shown = w.delete("web"); code != exitDone || err != nil || exists(file(w)) || exists(filepath.Join(w.dir, "drive-web")) {
			t.Errorf("%d, %v\n%s", code, err, shown)
		}
		if !exists(w.drive("V", usualName, "disk.vhdx")) {
			t.Error("the main VPS is gone")
		}
	}
}

// After the last VPS here, everything can go. But another one may be on a drive that is not connected.
func TestDeleteThenEverythingWithoutADrive(t *testing.T) {
	w := newWorld(t)
	w.machine("V", usualName)
	marker := filepath.Join(w.dir, "drive-vps-test")
	write(t, marker, "X")
	w.save()
	code, err, shown := w.delete("vps", exchange{"last VPS", "2\n"})
	wantError(t, err, "The programs and settings stay. The drive X:")
	if code != exitFailed || !exists(marker) || exists(w.drive("V")) {
		t.Errorf("%d\n%s", code, shown)
	}
	code, err, _ = w.delete("vps-test") // the same for what is left of that one
	wantError(t, err, "The drive X:")
	if code != exitFailed || !exists(marker) {
		t.Errorf("%d", code)
	}
}
