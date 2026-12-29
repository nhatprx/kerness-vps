package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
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
	program, key := filepath.Join(dir, "vps-connect.exe"), filepath.Join(dir, installedKey)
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
	if _, err := place(dir, os.Args[0], []byte("key")); err != nil {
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

// Windows gives the number of a process that has ended to another one.
func TestStopBackgroundLeavesOthersAlone(t *testing.T) {
	dir := inTemp(t)
	elsewhere := t.TempDir()
	program := filepath.Join(elsewhere, "vps-connect.exe")
	copyOfThis(t, program)
	other := exec.Command(program, "background", filepath.Join(elsewhere, installedKey))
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
	program, key := filepath.Join(dir, "vps-connect.exe"), filepath.Join(dir, installedKey)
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
	if err != nil || !strings.EqualFold(filepath.Base(string(raw)), installedKey) || filepath.Base(filepath.Dir(string(raw))) != filepath.Base(dir) {
		t.Errorf("started with the key %q, %v", raw, err)
	}
	stop(t, filepath.Join(dir, pidFile))

	// Windows ignores a longer command. A user name has up to 20 characters.
	folder := `C:\Users\` + strings.Repeat("x", 20) + `\AppData\Roaming\VPS Control\`
	if n := len(startCommand(folder+"vps-connect.exe", folder+installedKey)); n > 260 {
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
	if err := os.WriteFile(filepath.Join(dir, installedKey), []byte("key"), 0o600); err != nil {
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
