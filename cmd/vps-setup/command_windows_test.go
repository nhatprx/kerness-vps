package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"

	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
)

// usualPath has what a real one has, such as something that Windows replaces, and a % that means nothing.
const usualPath = `%SystemRoot%\system32;C:\VPS-control-test\100%;;"C:\VPS-control-test\a b";`

func setPath(t *testing.T, h hive, path string, kind uint32) {
	t.Helper()
	putPath(t, h, utf16.Encode([]rune(path)), kind)
}

func putPath(t *testing.T, h hive, path []uint16, kind uint32) {
	t.Helper()
	key, _, err := registry.CreateKey(h.key, h.path+environmentKey, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	if err := writePath(key, path, kind); err != nil {
		t.Fatal(err)
	}
}

// rawPath is the value as it is in the registry. The kind is 0 when there is none.
func rawPath(t *testing.T, h hive) (raw []byte, kind uint32) {
	t.Helper()
	key, err := h.open(environmentKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	raw = make([]byte, 100_000)
	size, kind, err := key.GetValue(pathValue, raw)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return raw[:size], kind
}

func pathNow(t *testing.T, h hive) string {
	t.Helper()
	raw, _ := rawPath(t, h)
	var path []uint16
	for i := 0; i+1 < len(raw); i += 2 {
		path = append(path, uint16(raw[i])|uint16(raw[i+1])<<8)
	}
	return strings.TrimSuffix(string(utf16.Decode(path)), "\x00")
}

func (w *world) addsCommand() {
	w.t.Helper()
	if err := w.addCommand(); err != nil {
		w.t.Fatal(err)
	}
}

func TestTheCommandComesIntoThePATH(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after string // # is our folder
		kind          uint32
	}{
		"usual":             {usualPath, usualPath + "#;", registry.EXPAND_SZ},
		"no semicolon":      {`C:\a;%SystemRoot%`, `C:\a;%SystemRoot%;#`, registry.EXPAND_SZ},
		"two semicolons":    {`C:\a;;`, `C:\a;;#;`, registry.EXPAND_SZ},
		"another kind":      {`C:\a;%b%`, `C:\a;%b%;#`, registry.SZ},
		"empty":             {"", "#", registry.EXPAND_SZ},
		"other characters":  {`C:\Tiếng Việt;D:\😀`, `C:\Tiếng Việt;D:\😀;#`, registry.EXPAND_SZ},
		"a similar folder":  {`#2;C:\x\#`, `#2;C:\x\#;#`, registry.EXPAND_SZ},
		"there already":     {`C:\a;#;C:\b`, `C:\a;#;C:\b`, registry.EXPAND_SZ},
		"there by hand":     {`"#\" ;C:\b`, `"#\" ;C:\b`, registry.EXPAND_SZ},
		"there with a name": {`C:\b;%VPS_TEST_FOLDER%\BIN`, `C:\b;%VPS_TEST_FOLDER%\BIN`, registry.EXPAND_SZ},
		"there in capitals": {`C:\b;^`, `C:\b;^`, registry.EXPAND_SZ},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			t.Setenv("VPS_TEST_FOLDER", w.programDir())
			fill := strings.NewReplacer("#", w.commandDir(), "^", strings.ToUpper(w.commandDir()))
			setPath(t, w.pc.machine, fill.Replace(tc.before), tc.kind)
			before, _ := rawPath(t, w.pc.machine)
			told := 0
			w.pc.tellPrograms = func() { told++ }
			for range 2 {
				w.addsCommand()
			}
			now, kind := rawPath(t, w.pc.machine)
			if got, want := pathNow(t, w.pc.machine), fill.Replace(tc.after); got != want || kind != tc.kind {
				t.Errorf("kind %d\n%s, want\n%s", kind, got, want)
			}
			wasThere := tc.before == tc.after
			if want := map[bool]int{true: 0, false: 1}[wasThere]; told != want {
				t.Errorf("told the programs %d times", told)
			}
			if raw, _ := os.ReadFile(w.commandPath()); string(raw) != commandFile || w.typed() != commandName {
				t.Errorf("installed %q", raw)
			}
			w.save()
			if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || exists(w.commandDir()) || w.typed() != npx {
				t.Errorf("%d, %v\n%s", code, err, shown)
			}
			after, kind := rawPath(t, w.pc.machine)
			switch {
			case wasThere && strings.Contains(strings.ToLower(pathNow(t, w.pc.machine)), "bin"), tc.before == "" && kind != 0:
				t.Errorf("our folder is still in it: %q", pathNow(t, w.pc.machine))
			case !wasThere && tc.before != "" && (string(after) != string(before) || kind != tc.kind):
				t.Errorf("before %q\nwith   %q\nafter  %q", before, now, after)
			}
		})
	}
}

// What others have in there does not change, also when it is no text at all.
func TestTheRestOfThePATHStays(t *testing.T) {
	w := newWorld(t)
	odd := []uint16{'C', ':', 0xd800, ';', 0xdfff, 'x'}
	putPath(t, w.pc.machine, odd, registry.EXPAND_SZ)
	before, _ := rawPath(t, w.pc.machine)
	w.addsCommand()
	now, _ := rawPath(t, w.pc.machine)
	if len(now) != len(before)+2*(1+len(w.commandDir())) || string(now[:2*len(odd)]) != string(before[:2*len(odd)]) {
		t.Errorf("%q\n%q", before, now)
	}
	if err := w.changePath(false); err != nil {
		t.Fatal(err)
	}
	if after, _ := rawPath(t, w.pc.machine); string(after) != string(before) {
		t.Errorf("%q\n%q", before, after)
	}
}

func TestAPATHThatCannotBeChanged(t *testing.T) {
	full := strings.Repeat(`C:\a;`, longestPath/5)
	for name, tc := range map[string]struct {
		raw  []uint16
		kind uint32
		says string
	}{
		"full":           {utf16.Encode([]rune(full)), registry.EXPAND_SZ, "8191"},
		"another kind":   {[]uint16{'C'}, registry.BINARY, "damaged"},
		"ends too early": {[]uint16{'C', 0, 'D'}, registry.SZ, "damaged"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			putPath(t, w.pc.machine, tc.raw, tc.kind)
			before, _ := rawPath(t, w.pc.machine)
			err := w.addCommand()
			wantError(t, err, tc.says)
			wantError(t, err, w.commandPath()) // which works all the same
			w.save()
			if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || exists(w.commandPath()) {
				t.Errorf("%d, %v\n%s", code, err, shown)
			}
			if after, kind := rawPath(t, w.pc.machine); string(after) != string(before) || kind != tc.kind {
				t.Errorf("changed it: %d %q", kind, after)
			}
		})
	}
	// Longer than one look takes, and still fine.
	w := newWorld(t)
	setPath(t, w.pc.machine, full[:7000], registry.EXPAND_SZ)
	w.addsCommand()
	if got := pathNow(t, w.pc.machine); got != full[:7000]+w.commandDir()+";" {
		t.Errorf("%d characters", len(got))
	}
}

// Somebody can have another program with this name. It stays, and he hears about it when it is found first.
func TestAnotherProgramWithThisName(t *testing.T) {
	w := newWorld(t)
	folder := filepath.Join(t.TempDir(), "npm")
	t.Setenv("VPS_TEST_FOLDER", folder)
	other := filepath.Join(folder, "vps.cmd")
	w.put(other)
	setPath(t, w.pc.machine, `C:\VPS-control-test;"%VPS_TEST_FOLDER%\";`+w.commandDir(), registry.EXPAND_SZ)
	wantError(t, w.addCommand(), other)
	if raw, _ := os.ReadFile(other); string(raw) != "x" || !exists(w.commandPath()) {
		t.Errorf("the other one is now %q", raw)
	}
	for name, path := range map[string]string{"after ours": w.commandDir() + ";" + folder, "not a whole path": `npm;.;` + w.commandDir()} {
		setPath(t, w.pc.machine, path, registry.EXPAND_SZ)
		if err := w.addCommand(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// startVPS is vps.exe while it waits for the end of vps-setup.exe.
func (w *world) startVPS() {
	w.t.Helper()
	write(w.t, w.commandPath(), string(programOf(w.t, v1)))
	runs := exec.Command(w.commandPath(), "stay")
	if err := runs.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = runs.Process.Kill(); _ = runs.Wait() })
}

func TestACommandThatRuns(t *testing.T) {
	w := newWorld(t)
	w.startVPS()
	w.addsCommand()
	if raw, _ := os.ReadFile(w.commandPath()); string(raw) != commandFile {
		t.Error("it is still the old one")
	}
	w.startVPS() // this time it is the one that removes everything
	w.save()
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || exists(w.commandDir()) || pathNow(t, w.pc.machine) != usualPath {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	if code, err, shown := w.uninstall("--check"); code != exitDone || err != nil || !strings.Contains(shown, "at the next restart") {
		t.Errorf("a look afterwards: %d, %v\n%s", code, err, shown)
	}
}

func TestFilesNextToTheCommandStay(t *testing.T) {
	w := newWorld(t)
	w.addsCommand()
	mine := filepath.Join(w.commandDir(), "mine.exe")
	w.put(mine)
	w.save()
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || !exists(mine) || exists(w.commandPath()) || !strings.Contains(shown, hasStrange) {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

// auto is what Hyper-V does with the machine of the VPS when Windows starts.
func (u *updateTest) auto() string {
	u.t.Helper()
	raw, err := os.ReadFile(u.file("windows"))
	if err != nil {
		u.t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(raw), `"Auto":"`)
	auto, _, _ := strings.Cut(after, `"`)
	return auto
}

func (u *updateTest) hasCommand(content, path string) {
	u.t.Helper()
	if raw, _ := os.ReadFile(u.commandPath()); string(raw) != content {
		u.t.Errorf("the command is %.40q, want %q", raw, content)
	}
	if got := pathNow(u.t, u.pc.machine); got != path {
		u.t.Errorf("the PATH is\n%s, want\n%s", got, path)
	}
}

// Version 1.0.0 had no command, and its VPS started with Windows.
func TestAnUpdateBringsTheCommand(t *testing.T) {
	updated := func(t *testing.T, role string, before func(*updateTest)) *updateTest {
		u := newUpdateTest(t, role)
		if before != nil {
			before(u)
		}
		if err := u.runUpdate(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		return u
	}
	ours := func(u *updateTest) string { return usualPath + u.commandDir() + ";" }

	u := updated(t, "works", nil)
	u.has(v2, hostupdate.Done, "")
	u.hasCommand("vps.exe of "+v2, ours(u))
	if u.auto() != staysOff {
		t.Errorf("the VPS starts with Windows: %s", u.auto())
	}

	// The owner has decided since.
	if err := u.setAutostart(t.Context(), vps{ID: "1"}, true); err != nil {
		t.Fatal(err)
	}
	release.Version = v2
	u.publish(v3)
	u.save()
	if err := os.Remove(filepath.Join(u.updateDir(), "tried")); err != nil {
		t.Fatal(err)
	}
	if err := u.runUpdate(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	u.has(v3, hostupdate.Done, "")
	u.hasCommand("vps.exe of "+v3, ours(u))
	if u.auto() != startsWithWindows {
		t.Errorf("the update has changed what the owner decided: %s", u.auto())
	}

	// None of this is a reason to go back to the old programs.
	u = updated(t, "no command", func(u *updateTest) { _ = os.Remove(u.file("windows")) })
	u.has(v2, hostupdate.Done, "")
	u.hasCommand("", usualPath)

	// And an update that fails brings nothing of it.
	u = updated(t, "the agent does not run", nil)
	u.has(v1, hostupdate.Undone, "does not run")
	u.hasCommand("", usualPath)
	if u.auto() != startsWithWindows {
		t.Errorf("an update that failed has changed it: %s", u.auto())
	}
}

// The new version is cut off after it has added the command. The old one puts back what was there, also when that was nothing.
func TestACutOffUpdateTakesTheCommandBack(t *testing.T) {
	for _, had := range []bool{false, true} {
		t.Run(fmt.Sprintf("there before %v", had), func(t *testing.T) {
			u := newUpdateTest(t, "hangs in the last steps")
			content, path := "", usualPath
			if had {
				content, path = "vps.exe of "+v1, usualPath+u.commandDir()+";"
				write(t, u.commandPath(), content)
			}
			program := filepath.Join(u.programDir(), setupFile)
			cmd := exec.Command(program, "service", lookNow)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			u.waitFor("the last steps", u.hangs)
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			time.Sleep(200 * time.Millisecond) // Windows ends the others a moment later
			u.hasCommand("vps.exe of "+v2, usualPath+u.commandDir()+";")
			u.Role = "works"
			u.save()
			if out, err := exec.Command(program, "service").CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			u.has(v1, hostupdate.Undone, "The update was interrupted")
			u.hasCommand(content, path)
		})
	}
}

func TestSettleAutostart(t *testing.T) {
	quick(t)
	w := newWorld(t)
	w.machine("V", usualName)
	w.machine("V", "web")
	for i := range w.state.Machines {
		w.state.Machines[i].Auto = startsWithWindows
	}
	setValue(t, w.pc.machine, appsKey, "DisplayName", product)
	w.save()
	if err := os.MkdirAll(w.agentDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	w.put(filepath.Join(w.agentDir(), agentKey))
	isKnown(t, hostkey.Store{Folder: w.dir, Agent: w.agentDir()})
	if err := os.MkdirAll(w.agentFolder("web"), 0o700); err != nil {
		t.Fatal(err)
	}
	isKnown(t, w.store("web"))
	var said []string
	last := func() { said = nil; w.lastSteps(context.Background(), func(text string) { said = append(said, text) }) }
	autos := func() string { m := w.saved().Machines; return m[0].Auto + " " + m[1].Auto }
	last()
	if autos() != "Nothing Start" || len(said) != 1 || said[0] != autostartIsOff { // the other one was never ours to change
		t.Errorf("%s, said %q", autos(), said)
	}
	code, err, shown := w.run("autostart on")
	if code != exitDone || err != nil || autos() != "Start Start" {
		t.Errorf("%d, %v, %s\n%s", code, err, autos(), shown)
	}
	last()
	if autos() != "Start Start" || len(said) > 0 {
		t.Errorf("it changed what the owner decided: %s, said %q", autos(), said)
	}
	if _, _, shown := w.run("autostart"); !strings.Contains(strings.Join(strings.Fields(shown), " "), "vps on web on") {
		t.Error(shown)
	}

	// Hyper-V does not answer. The next update tries again.
	w.state = w.saved()
	w.state.Fails = "machines"
	w.save()
	if err := w.pc.machine.deleteValue(appsKey, autostartDecided); err != nil {
		t.Fatal(err)
	}
	if last(); len(said) != 1 || !strings.HasPrefix(said[0], noAutostart) {
		t.Errorf("said %q", said)
	}
	w.state.Fails = ""
	w.save()
	if last(); autos() != "Nothing Start" {
		t.Error(autos())
	}
}
