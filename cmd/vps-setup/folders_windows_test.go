package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// useRealFolders works without administrator rights, because Windows then has this person own what the test makes. So here
// the folders of somebody else have the right owner, as those that he renames on a real PC.
func (w *world) useRealFolders() {
	w.held = map[string]windows.Handle{}
	own := folders{machine: w.pc.machine, held: w.held}
	w.pc.isOurs, w.pc.letGo = own.isOurs, own.letGo
	w.pc.ownDir = func(path string) error {
		return errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), own.own(path))
	}
	w.t.Cleanup(own.letGo)
}

// own is for folders of an installation.
func (w *world) own(folders ...string) {
	w.t.Helper()
	for _, folder := range folders {
		if err := w.pc.ownDir(folder); err != nil {
			w.t.Fatal(err)
		}
	}
	w.pc.letGo()
}

const (
	forEverybody = "D:P(A;OICI;FA;;;WD)"
	// forUsers is what a folder at the top of a drive has when an administrator makes it: signed in people may change it.
	forUsers = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;AU)"
)

func isPrivateNow(t *testing.T, path string) bool {
	t.Helper()
	handle, is, err := openItem(path, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(handle)
	return is.isPrivate
}

func (w *world) install() {
	setValue(w.t, w.pc.machine, appsKey, "DisplayVersion", v1)
	w.put(filepath.Join(w.programDir(), setupFile))
}

// Somebody renames a folder that belongs to administrators to "VPS Control", with files of his own in it.
func TestFolderOfSomebodyElse(t *testing.T) {
	secretOf := func(t *testing.T, folder string) string {
		raw, err := os.ReadFile(filepath.Join(folder, originFile))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	replace := func(t *testing.T, w *world, folder string) { // a real one was there, and is gone
		if err := w.pc.ownDir(folder); err != nil {
			t.Fatal(err)
		}
		w.pc.letGo()
		if err := os.Rename(folder, folder+" before"); err != nil {
			t.Fatal(err)
		}
	}
	for name, plant := range map[string]func(t *testing.T, w *world, folder string){
		"with the rights of a folder on a drive": func(t *testing.T, _ *world, folder string) { deny(t, folder, forUsers) },
		"with the rights of ours":                func(t *testing.T, _ *world, folder string) { deny(t, folder, "D:P"+private()) },
		"with a secret of his own": func(t *testing.T, _ *world, folder string) {
			write(t, filepath.Join(folder, originFile), "a guess")
		},
		"with an empty secret": func(t *testing.T, _ *world, folder string) { write(t, filepath.Join(folder, originFile), "") },
		"with a link to the secret of a real one": func(t *testing.T, w *world, folder string) {
			real := filepath.Join(filepath.Dir(folder), "real")
			if err := w.pc.ownDir(real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(real, originFile), filepath.Join(folder, originFile)); err != nil {
				t.Skip("Windows does not let this person make links to files")
			}
		},
		"after an installation, for everybody": func(t *testing.T, w *world, folder string) { w.install(); deny(t, folder, forUsers) },
		"after an installation, with the rights of ours": func(t *testing.T, w *world, folder string) {
			w.install()
			if folder != w.dir {
				w.own(w.dir)
				write(t, filepath.Join(w.dir, driveFile+usualName), "V")
			}
			deny(t, folder, "D:P"+private())
		},
		"instead of the one of an installation": func(t *testing.T, w *world, folder string) {
			w.install()
			if err := os.Rename(folder, folder+" his"); err != nil {
				t.Fatal(err)
			}
			replace(t, w, w.dir)
			if folder != w.dir {
				replace(t, w, folder)
				write(t, filepath.Join(w.dir, driveFile+usualName), "V")
			}
			if err := os.Rename(folder+" his", folder); err != nil {
				t.Fatal(err)
			}
		},
		"with a letter that he wrote": func(t *testing.T, w *world, _ string) {
			w.install()
			write(t, filepath.Join(w.dir, driveFile+usualName), "V")
			deny(t, w.dir, forUsers)
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, where := range []string{"C", "V"} {
				quick(t)
				w := newWorld(t)
				w.useRealFolders()
				folder := w.dir
				if where != "C" {
					folder = w.drive(where)
				}
				his := []string{filepath.Join(folder, setupFile), filepath.Join(folder, "computer.json"), filepath.Join(folder, "update", "previous", "files.json"), filepath.Join(folder, usualName, "disk.vhdx")}
				w.put(his...)
				plant(t, w, folder)
				before, _ := w.pc.machine.foldersNoted()
				err := w.pc.ownDir(folder)
				if wantError(t, err, "did not make the folder"); !strings.Contains(err.Error(), folder) || !strings.Contains(err.Error(), "Do not delete it") || strings.Contains(err.Error(), "rename or delete it") {
					t.Errorf("bad advice: %v", err)
				}
				if this, isOurs, err := w.pc.isOurs(folder); this == nil || isOurs || err != nil {
					t.Errorf("%s: a removal would use it: %v", where, err)
				}
				if after, _ := w.pc.machine.foldersNoted(); !slices.Equal(before, after) {
					t.Errorf("%s: wrote down %q", where, after)
				}
				w.pc.letGo()
				w.state.Machines = []fakeMachine{{ID: "his", Name: "his", Path: filepath.Join(folder, usualName, "his")}}
				w.save()
				// Only administrators can make a machine, so perhaps the owner has moved things around.
				code, err, shown := w.uninstall("--yes")
				if code != exitFailed || err == nil || !strings.Contains(err.Error(), "the virtual machine his in "+filepath.Join(folder, usualName)) || !strings.Contains(err.Error(), "Nothing was deleted") {
					t.Errorf("%s: %d, %v\n%s", where, code, err, shown)
				}
				if code, _, shown := w.uninstall("--check"); code != exitSomethingThere || !strings.Contains(shown, "Do not delete it") {
					t.Errorf("%s: %d\n%s", where, code, shown)
				}
				w.state.Machines = nil
				w.save()
				if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || !strings.Contains(shown, madeByOthers) || !strings.Contains(shown, "Do not delete it") {
					t.Errorf("%s: %d, %v\n%s", where, code, err, shown)
				}
				for _, path := range his {
					if raw, _ := os.ReadFile(path); string(raw) != "x" {
						t.Errorf("%s: changed or deleted %s", where, path)
					}
				}
			}
		})
	}
	t.Run("the secret is not in the registry", func(t *testing.T) {
		w := newWorld(t)
		w.useRealFolders()
		if err := w.prepare(); err != nil {
			t.Fatal(err)
		}
		key, err := w.pc.machine.open(originKey, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		secret := secretOf(t, w.dir)
		if names, err := key.ReadValueNames(-1); err != nil || !slices.Equal(names, []string{hashOf(secret)}) || len(secret) < 26 {
			t.Errorf("%q, %v", names, err)
		}
	})
}

// A link or a file is no folder of ours either, and stays.
func TestNoFolder(t *testing.T) {
	w := newWorld(t)
	w.useRealFolders()
	target := t.TempDir()
	link(t, w.dir, target)
	wantError(t, w.prepare(), "did not make the folder")
	if entries, err := os.ReadDir(target); len(entries) > 0 || err != nil || !exists(w.dir) {
		t.Errorf("followed the link: %v, %v", entries, err)
	}
	if _, isOurs, err := w.pc.isOurs(w.dir); isOurs || err != nil {
		t.Errorf("a link: %v", err)
	}
	if err := os.Remove(w.dir); err != nil {
		t.Fatal(err)
	}
	w.put(w.dir)
	if wantError(t, w.prepare(), "did not make the folder"); !exists(w.dir) {
		t.Error("deleted a file")
	}
}

// Everything of our own goes on working, and is private again.
func TestOwnFolder(t *testing.T) {
	w := newWorld(t)
	w.useRealFolders()
	ours := func(when, folder string) {
		t.Helper()
		if err := w.pc.ownDir(folder); err != nil {
			t.Errorf("%s: %v", when, err)
		} else if !isPrivateNow(t, folder) {
			t.Errorf("%s: others can change it", when)
		}
		w.pc.letGo()
		if _, isOurs, err := w.pc.isOurs(folder); !isOurs || err != nil {
			t.Errorf("%s: %v, %v", when, isOurs, err)
		}
	}
	ours("new", w.dir)
	ours("again", w.dir)
	file := filepath.Join(w.dir, "keys-vps", agentKey)
	w.put(file, filepath.Join(w.dir, usualName, "disk.vhdx"))
	deny(t, filepath.Join(w.dir, usualName), "D:P"+private()+"(A;OICI;GRGWGX;;;S-1-5-83-0)")
	ours("with a VPS", w.dir)
	w.put(filepath.Join(w.dir, "Copy", "disk.vhdx"))
	deny(t, w.dir, "D:P"+private()+"(A;OICI;FR;;;AU)")
	ours("somebody may read it", w.dir)

	other := w.drive("V")
	ours("on another drive", other)
	moved := w.drive("W")
	if err := errors.Join(os.MkdirAll(filepath.Dir(moved), 0o700), os.Rename(other, moved)); err != nil {
		t.Fatal(err)
	}
	ours("the drive has another letter", moved)
	if noted, err := w.pc.machine.foldersNoted(); err != nil || len(noted) != 2 || !slices.Contains(noted, moved) {
		t.Errorf("%q, %v", noted, err)
	}
	if err := os.RemoveAll(moved); err != nil {
		t.Fatal(err)
	}
	ours("somebody has deleted it", moved)
	if noted, err := w.pc.machine.foldersNoted(); err != nil || len(noted) != 2 {
		t.Errorf("%q, %v", noted, err)
	}
	empty := w.drive("V")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	deny(t, empty, forUsers)
	ours("an empty one is made anew", empty)
}

// Others had rights to our folder for a while.
func TestWhatOthersCanChange(t *testing.T) {
	for name, tc := range map[string]struct {
		file, rights string
		isRefused    bool
	}{
		"a program with rights of its own":      {setupFile, forUsers, true},
		"a plan that is not complete":           {"plan.json" + newFile, forUsers, true},
		"a script":                              {"hyperv.ps1", "D:P" + private() + "(A;;0x2;;;BU)", true},
		"without any list":                      {"hyperv.ps1", "D:NO_ACCESS_CONTROL", true},
		"in a folder":                           {`update\previous\files.json`, forUsers, true},
		"somebody may change the rights":        {setupFile, "D:P" + private() + "(A;;WD;;;AU)", true},
		"only for some programs":                {setupFile, "D:P" + private() + `(XA;;FA;;;AU;(Exists WIN://SYSAPPID))`, true},
		"somebody may read it":                  {setupFile, "D:P" + private() + "(A;;FRFX;;;AU)", false},
		"somebody may not":                      {setupFile, "D:P(D;;FW;;;AN)" + private(), false},
		"a disk that Hyper-V gave to a machine": {`vps\disk.vhdx`, "D:P" + private() + "(A;;FA;;;S-1-5-83-1-1-2-3-4)", false},
	} {
		w := newWorld(t)
		w.useRealFolders()
		if err := w.prepare(); err != nil {
			t.Fatal(err)
		}
		w.pc.letGo()
		path := filepath.Join(w.dir, tc.file)
		w.put(path)
		deny(t, path, tc.rights)
		err := w.prepare()
		if tc.isRefused != (err != nil) || tc.isRefused && !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w := newWorld(t)
	w.useRealFolders()
	if err := w.prepare(); err != nil {
		t.Fatal(err)
	}
	w.pc.letGo()
	keys := w.key(plan{Name: usualName}, "")
	link(t, keys, t.TempDir())
	wantError(t, w.prepare(), keys)

	// Rights that the whole folder got go away again, also those that files have from it.
	w = newWorld(t)
	w.useRealFolders()
	if err := w.prepare(); err != nil {
		t.Fatal(err)
	}
	w.pc.letGo()
	giveTo(t, w.dir, forUsers)
	file := filepath.Join(w.dir, "keys-vps", agentKey)
	w.put(file)
	if isPrivateNow(t, w.dir) || isPrivateNow(t, file) {
		t.Fatal("the test does not work")
	}
	if err := w.prepare(); err != nil || !isPrivateNow(t, file) {
		t.Errorf("%v", err)
	}
}

// giveTo is deny, but also for what is in the folder.
func giveTo(t *testing.T, path, rights string) {
	t.Helper()
	acl, err := windows.SecurityDescriptorFromString(rights)
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := acl.DACL()
	if err == nil {
		err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, list, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Between the look and the use, nobody puts another folder there.
func TestFolderIsHeld(t *testing.T) {
	w := newWorld(t)
	w.useRealFolders()
	for _, when := range []string{"new", "again"} {
		if err := w.prepare(); err != nil {
			t.Fatal(err)
		}
		if os.Rename(w.dir, w.dir+" before") == nil || os.Remove(w.dir) == nil {
			t.Fatalf("%s: somebody can put another folder there", when)
		}
		if err := errors.Join(w.savePlan(plan{Name: usualName}), w.prepare()); err != nil {
			t.Errorf("%s: %v", when, err)
		}
		if err := w.deleteOurs(w.planFile()); err != nil || exists(w.planFile()) {
			t.Errorf("%s: %v", when, err)
		}
		other := folders{machine: w.pc.machine, held: map[string]windows.Handle{}}
		if err := other.own(w.dir); err != nil {
			t.Errorf("%s: a second program: %v", when, err)
		}
		other.letGo()
		w.pc.letGo()
	}
}

// The secret goes with the folder, and the registry forgets it.
func TestRemovalOfTheSecret(t *testing.T) {
	quick(t)
	for _, hasStrange := range []bool{false, true} {
		w := newWorld(t)
		w.useRealFolders()
		w.install()
		if err := errors.Join(w.prepare(), os.MkdirAll(w.pc.root("V"), 0o700), w.pc.ownDir(w.drive("V")), replaceFile(w.computerFile(), []byte("{}"))); err != nil {
			t.Fatal(err)
		}
		w.pc.letGo()
		w.machine("V", usualName)
		w.save()
		strange := w.drive("V", "mine.txt")
		if hasStrange {
			w.put(strange)
		}
		code, err, shown := w.uninstall("--yes")
		if err != nil || code != exitGone || exists(w.dir) || strings.Contains(shown, originFile) != hasStrange || strings.Contains(shown, originKey) != hasStrange {
			t.Errorf("%d, %v\n%s", code, err, shown)
		}
		noted, err := w.pc.machine.foldersNoted()
		hasKey, _ := w.pc.machine.has(originKey)
		if hasStrange {
			// The folder is still ours, for the next installation.
			if !exists(strange) || err != nil || !slices.Equal(noted, []string{w.drive("V")}) || !strings.Contains(shown, notOurs) {
				t.Errorf("%q, %v\n%s", noted, err, shown)
			}
			if err := w.pc.ownDir(w.drive("V")); err != nil {
				t.Error(err)
			}
			w.pc.letGo()
		} else if exists(w.drive("V")) || hasKey {
			t.Errorf("left: %q, %v", noted, err)
		}
	}
	// What is left when the folder is deleted by hand.
	w := newWorld(t)
	w.useRealFolders()
	if err := w.prepare(); err != nil {
		t.Fatal(err)
	}
	w.pc.letGo()
	if err := os.RemoveAll(w.dir); err != nil {
		t.Fatal(err)
	}
	w.save()
	if code, _, shown := w.uninstall("--check"); code != exitSomethingThere || !strings.Contains(shown, originKey) {
		t.Errorf("%d\n%s", code, shown)
	}
	if code, err, _ := w.uninstall("--yes"); code != exitGone || err != nil {
		t.Errorf("%d, %v", code, err)
	}
	if has, err := w.pc.machine.has(originKey); has || err != nil {
		t.Errorf("%v, %v", has, err)
	}
}

// A home that is not ours stops an installation before it clears or writes something there.
func TestInstallIntoAFolderOfSomebodyElse(t *testing.T) {
	quick(t)
	noUbuntu(t)
	w, _ := newWorldToInstall(t)
	w.state.Feature = "Enabled"
	w.save()
	target := t.TempDir()
	disk := filepath.Join(target, usualName, "something")
	w.put(disk)
	link(t, w.drive("V"), target)
	code, err, _ := w.run("add", newAnswers...)
	if wantError(t, err, "did not make the folder "+w.drive("V")); code != exitFailed || !exists(disk) {
		t.Errorf("%d, the file is there: %v", code, exists(disk))
	}
	if exists(w.driveFile(plan{Name: usualName})) { // it would say that the folder is from an older version
		t.Error("wrote the letter down")
	}
	// The next try is not stopped once the folder is gone.
	if err := os.Remove(w.drive("V")); err != nil {
		t.Fatal(err)
	}
	_, err, _ = w.run("add", exchange{askedToGoOn, "1\n"})
	wantError(t, err, "download is damaged")
	if _, err := os.Lstat(w.drive("V", usualName)); errors.Is(err, fs.ErrNotExist) {
		t.Error("made no folder")
	}
}

// replaceFile writes nothing into a file that somebody else has opened or made.
func TestReplaceFileMakesANewOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	target := filepath.Join(t.TempDir(), "his")
	write(t, target, "x")
	if err := os.Link(target, path+newFile); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(path, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "x" {
		t.Errorf("wrote %q into his file", raw)
	}
}

// The power can go while a folder is made. What is left is not from somebody else.
func TestFolderThatWasHalfMade(t *testing.T) {
	for name, tc := range map[string]struct {
		files  []string
		isOurs bool
	}{
		"empty":                       {nil, true},
		"the registry has no hash":    {[]string{originFile}, true},
		"the secret was not complete": {[]string{originFile + newFile}, true},
		"with something else":         {[]string{originFile, "plan.json"}, false},
	} {
		w := newWorld(t)
		w.useRealFolders()
		if err := os.MkdirAll(w.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, file := range tc.files {
			w.put(filepath.Join(w.dir, file))
		}
		if _, isOurs, err := w.pc.isOurs(w.dir); isOurs != tc.isOurs || err != nil {
			t.Errorf("%s: a removal would say %v, %v", name, isOurs, err)
		}
		if err := w.prepare(); (err == nil) != tc.isOurs {
			t.Errorf("%s: %v", name, err)
		} else if raw, _ := os.ReadFile(filepath.Join(w.dir, originFile)); err == nil && len(raw) < 26 {
			t.Errorf("%s: the secret is still %q", name, raw)
		}
	}

	w := newWorld(t)
	w.useRealFolders()
	real := flushKey
	defer func() { flushKey = real }()
	flushes := 0
	flushKey = func(key registry.Key) error {
		flushes++
		noted, err := w.pc.machine.foldersNoted()
		if entries, _ := os.ReadDir(w.dir); len(entries) > 0 || len(noted) != 1 || err != nil {
			t.Errorf("%q in the registry, %v in the folder, %v", noted, entries, err)
		}
		return real(key)
	}
	if err := w.prepare(); err != nil || flushes != 1 {
		t.Errorf("%d, %v", flushes, err)
	}
}

// Another window waits in the middle of its work, and somebody uninstalls in Settings.
func TestRemovalWhileAnotherWindowIsOpen(t *testing.T) {
	quick(t)
	w := newWorld(t)
	w.useRealFolders()
	w.install()
	w.own(w.dir)
	w.put(w.computerFile())
	w.save()
	other := folders{machine: w.pc.machine, held: map[string]windows.Handle{}}
	if err := other.own(w.dir); err != nil {
		t.Fatal(err)
	}
	defer other.letGo()
	code, err, _ := w.uninstall("--yes")
	wantError(t, err, "another window of VPS Control is open")
	if has, _ := w.pc.machine.has(appsKey); code != exitFailed || !has || !exists(filepath.Join(w.programDir(), setupFile)) || !exists(w.computerFile()) {
		t.Errorf("%d: nobody can try again", code)
	}
	if err := errors.Join(w.prepare(), os.Remove(w.computerFile())); err != nil { // the other one goes on
		t.Errorf("the folder is not ours any more: %v", err)
	}
	w.pc.letGo()
	other.letGo()
	if code, err, _ := w.uninstall("--yes"); code != exitGone || err != nil || exists(w.dir) {
		t.Errorf("%d, %v", code, err)
	}
}

// Whoever types /add and then /uninstall is in one program.
func TestACommandLetsGo(t *testing.T) {
	quick(t)
	noUbuntu(t)
	w, _ := newWorldToInstall(t)
	w.state.Feature = "Enabled"
	w.save()
	s, _ := talk(t, newAnswers...)
	w.screen = s
	_, err := appOn(w.installer, s).do(t.Context(), []string{"add"}) // as the home screen does it
	if wantError(t, err, "download is damaged"); len(w.held) > 0 {
		t.Error("it still holds the folder")
	}
	if code, err, _ := w.uninstall("--yes"); code != exitGone || err != nil || exists(w.dir) || exists(w.drive("V")) {
		t.Errorf("%d, %v", code, err)
	}
}
