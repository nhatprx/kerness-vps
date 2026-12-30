package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// copyOfThis puts this program into dir, under the name of the installed one.
func copyOfThis(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o700); err != nil {
		t.Fatal(err)
	}
}

func isAlive(t *testing.T, pidFile string) bool {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.ParseUint(string(raw), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	event, _ := windows.WaitForSingleObject(process, 0)
	return event == uint32(windows.WAIT_TIMEOUT)
}

func hasStarted(dir string) func() bool {
	return func() bool { _, err := os.Stat(filepath.Join(dir, "started")); return err == nil }
}

func TestStopBackgroundAndReplace(t *testing.T) {
	dir := inTemp(t)
	if err := stopBackground(); err != nil {
		t.Errorf("nothing is installed: %v", err)
	}
	program, key := filepath.Join(dir, "vps-connect.exe"), filepath.Join(dir, firstKey)
	copyOfThis(t, program)
	if err := start(program, key, filepath.Join(dir, installedLog)); err != nil {
		t.Fatal(err)
	}
	within(t, 10*time.Second, "the start", hasStarted(dir))
	if err := stopBackground(); err != nil {
		t.Fatal(err)
	}
	if isAlive(t, filepath.Join(dir, pidFile)) {
		t.Error("it still runs")
	}
	if _, _, err := place(dir, os.Args[0], firstKey, []byte("key")); err != nil {
		t.Errorf("could not replace it: %v", err)
	}
	if err := stopBackground(); err != nil {
		t.Errorf("it has ended already: %v", err)
	}
	for _, text := range []string{"", "x", "-1"} {
		if err := os.WriteFile(filepath.Join(dir, pidFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := stopBackground(); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// A new version has its try under the installed name. Meanwhile the copy in the background has another one.
func TestStopBackgroundDuringATry(t *testing.T) {
	dir := inTemp(t)
	program := programIn(dir)
	copyOfThis(t, program)
	if err := start(program, filepath.Join(dir, firstKey), filepath.Join(dir, installedLog)); err != nil {
		t.Fatal(err)
	}
	within(t, 10*time.Second, "the start", hasStarted(dir))
	if err := errors.Join(os.Rename(program, beside(program, randomName(".old"))), stopBackground()); err != nil {
		t.Fatal(err)
	}
	if isAlive(t, filepath.Join(dir, pidFile)) {
		t.Error("it still runs")
	}
}

// startsTry returns when the copy in the background has a new version in its try, which hangs.
func startsTry(t *testing.T) *turns {
	t.Helper()
	c := newTurns(t, " hangs", []byte(deviceKey(t)), false)
	t.Cleanup(func() {
		if err := stopBackground(); err != nil {
			t.Error(err)
		}
	})
	if err := start(c.program, c.keyFile, filepath.Join(c.dir, installedLog)); err != nil {
		t.Fatal(err)
	}
	within(t, 20*time.Second, "the try", func() bool { return c.runs() == "background 1.0.0, try 1.1.0" })
	return c
}

// The dashboard is away during a try, so somebody may well ask for an update by hand.
func TestUpdateByHandDuringATry(t *testing.T) {
	c := startsTry(t)
	is(t, "1.0.0")
	old := tryWithin
	t.Cleanup(func() { tryWithin = old })
	tryWithin = -3 * time.Second
	var started []byte
	system.stop = stopBackground
	system.start = func(program, _, _ string) (err error) { started, err = os.ReadFile(program); return err }
	if code, err := run(t.Context(), screen(t), []string{"update"}); code != exitFailed || !errors.Is(err, errNotTaken) {
		t.Errorf("%d, %v", code, err)
	}
	if !bytes.Equal(started, c.before) {
		t.Errorf("it starts another version than the one from before, after %s", c.runs())
	}
	clean(c.program, ".old", ".new") // which the started one does first
	if got, _ := os.ReadFile(c.program); !bytes.Equal(got, c.before) || isInTry(c.program) {
		t.Errorf("the wrong program is installed, with %v", filesIn(c.dir))
	}
}

// When this user signs out during a try, or the power goes out, the version that did not pass is what starts next.
func TestATryThatWasCutOff(t *testing.T) {
	c := startsTry(t)
	if err := stopBackground(); err != nil {
		t.Fatal(err)
	}
	within(t, 5*time.Second, "the end of the try too", func() bool {
		file, err := os.OpenFile(c.program, os.O_RDWR, 0) // Windows allows that when it does not run
		if err == nil {
			file.Close()
		}
		return err == nil
	})
	if got, _ := os.ReadFile(c.program); !bytes.Equal(got, c.after) {
		t.Fatal("the new version was not in its place")
	}
	if err := start(c.program, c.keyFile, filepath.Join(c.dir, installedLog)); err != nil {
		t.Fatal(err)
	}
	within(t, 20*time.Second, "the version from before, with another try", func() bool {
		return c.runs() == "background 1.0.0, try 1.1.0, background 1.1.0, background 1.0.0, try 1.1.0"
	})
	if got, _ := os.ReadFile(beside(c.program, beforeFile)); !bytes.Equal(got, c.before) {
		t.Errorf("the version from before is gone: %v", filesIn(c.dir))
	}
}

// Disconnect deletes the folder at once, and Windows does not delete a program that runs.
func TestRemoveDuringATry(t *testing.T) {
	c := startsTry(t)
	if err := stopBackground(); err != nil {
		t.Fatal(err)
	}
	if _, err := removeFiles(c.dir); err != nil {
		t.Error(err)
	}
}

// Windows gives the number of a process that has ended to another one.
func TestStopBackgroundLeavesOthersAlone(t *testing.T) {
	dir := inTemp(t)
	elsewhere := t.TempDir()
	program := filepath.Join(elsewhere, "vps-connect.exe")
	copyOfThis(t, program)
	other := exec.Command(program, "background", filepath.Join(elsewhere, firstKey))
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, pidFile)
	if err := os.WriteFile(path, []byte(strconv.Itoa(other.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stopBackground(); err != nil {
		t.Error(err)
	}
	if !isAlive(t, path) {
		t.Error("stopped another program")
	}
}

// Runs the command as Windows does at sign-in, from a folder with everything in its name that may break it.
func TestStartCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's \u2019test\u2018 $HOME & 100%")
	program, key := filepath.Join(dir, "vps-connect.exe"), filepath.Join(dir, firstKey)
	copyOfThis(t, program)
	line := startCommand(program, key)
	path, arguments, _ := strings.Cut(line, " ")
	powerShell, err := exec.LookPath(path)
	if err != nil {
		t.Skip(err)
	}
	cmd := exec.Command(powerShell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: path + " " + arguments, CreationFlags: windows.CREATE_NO_WINDOW}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s\n%s", err, line, out)
	}
	within(t, 20*time.Second, "the start", hasStarted(dir))
	raw, err := os.ReadFile(filepath.Join(dir, "started"))
	if err != nil || !strings.EqualFold(filepath.Base(string(raw)), firstKey) || filepath.Base(filepath.Dir(string(raw))) != filepath.Base(dir) {
		t.Errorf("started with the key %q, %v", raw, err)
	}
	stop(t, filepath.Join(dir, pidFile))

	// Windows ignores a longer command. A user name has up to 20 characters.
	folder := `C:\Users\` + strings.Repeat("x", 20) + `\AppData\Roaming\VPS Control\`
	longest := plainName(strings.Repeat("y", 100)) + "-99" + keyEnding
	if n := len(startCommand(folder+"vps-connect.exe", folder+longest)); n > 260 {
		t.Errorf("the command has %d characters", n)
	}
}

func stop(t *testing.T, pidFile string) {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	_ = process.Kill()
	_, _ = process.Wait()
}

func TestRemoveFilesFromTheInstalledCopy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VPS Control")
	program := filepath.Join(dir, "vps-connect.exe")
	copyOfThis(t, program)
	if err := os.WriteFile(filepath.Join(dir, firstKey), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "remove-files", dir)
	cmd.Env = append(os.Environ(), "TMP="+t.TempDir(), "TEMP=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v %s", err, out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder is still there: %v", err)
	}
}

func TestProgramsWithRules(t *testing.T) {
	const rule = `v2.10|Action=Allow|Active=TRUE|Dir=In|Protocol=6|Profile=Public|App=%s|Name=vps-connect.exe|Desc=vps-connect.exe|Defer=User|`
	const ours = `C:\users\me\appdata\roaming\vps control\vps-connect.exe`
	rules := []string{
		strings.ReplaceAll(rule, "%s", ours),
		strings.ReplaceAll(rule, "%s", ours), // for UDP
		strings.ReplaceAll(rule, "%s", `C:\users\other\appdata\roaming\vps control\vps-connect.exe`),
		`v2.10|Action=Allow|Name=` + ours + "|", "", "x",
	}
	installed := `C:\Users\me\AppData\Roaming\VPS Control\vps-connect.exe`
	if got := programsWithRules(rules, []string{installed, `C:\download\vps-connect.exe`}); !slices.Equal(got, []string{ours}) {
		t.Errorf("%q", got)
	}
	if got := programsWithRules(rules, []string{`C:\download\vps-connect.exe`}); len(got) != 0 {
		t.Errorf("%q", got)
	}
	if len(firewallRules()) == 0 {
		t.Error("could not read the rules of this computer")
	}
}

// Uses a key of its own: the real one may belong to the vps-connect of this computer.
func TestDeleteValue(t *testing.T) {
	path := `Software\vps-connect-test-` + rand.Text()
	if err := deleteValue(path, valueName); err != nil {
		t.Errorf("without the key: %v", err)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, path)
	defer k.Close()
	if err := errors.Join(k.SetStringValue(valueName, "x"), k.SetStringValue("other", "x")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := deleteValue(path, valueName); err != nil {
			t.Error(err)
		}
	}
	if names, err := k.ReadValueNames(-1); err != nil || !slices.Equal(names, []string{"other"}) {
		t.Errorf("%q, %v", names, err)
	}
}

// Windows holds on to a program for a moment after its end, and so does a virus scanner that looks at it.
func TestReplaceWaitsUntilWindowsLetsGo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "program.exe")
	if err := os.WriteFile(path, []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	letGo := time.AfterFunc(400*time.Millisecond, func() { windows.CloseHandle(held) })
	defer letGo.Stop()
	if err := replace(path, []byte("new"), 0o700); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(path); string(raw) != "new" {
		t.Errorf("%q, %v", raw, err)
	}
}
