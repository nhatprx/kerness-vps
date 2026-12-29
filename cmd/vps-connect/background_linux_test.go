package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// awkward has everything in it that means something to systemd or the shell.
const awkward = `it's a "100%" $HOME/%h \x =1`

// fakeSystemctl writes down what it was asked, and fails for the command in FAIL.
func fakeSystemctl(t *testing.T) (asked func() string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$*\" >>'" + dir + "/log'\n[ -z \"$FAIL\" ] || case \"$*\" in *\"$FAIL\"*) echo no >&2; exit 1 ;; esac\n" +
		"case \"$*\" in *show*) echo \"$SHOWS\" ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("SHOWS", "Version=259")
	return func() string {
		raw, _ := os.ReadFile(filepath.Join(dir, "log"))
		_ = os.Remove(filepath.Join(dir, "log"))
		return strings.ReplaceAll(strings.TrimSpace(string(raw)), "\n", ", ")
	}
}

func TestUnitText(t *testing.T) {
	const want = `[Unit]
Description=VPS Connect

[Service]
ExecStart=/bin/sh -c "exec \"$$0\" \"$$@\"" "/home/me/it's 100%% \"$$HOME\" \\x/vps-connect" background "/home/me/it's 100%% \"$$HOME\" \\x/device.conf"
SyslogIdentifier=vps-connect
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`
	const dir = `/home/me/it's 100% "$HOME" \x/`
	if got := unitText(dir+"vps-connect", dir+firstKey); got != want {
		t.Error(got)
	}
}

func TestWithoutSystemd(t *testing.T) {
	dir := inTemp(t)
	asked := fakeSystemctl(t)
	system.check, system.stop, system.forget, system.start = checkBackground, stopBackground, forgetBackground, startBackground
	key := filepath.Join(t.TempDir(), "mac.conf")
	if err := os.WriteFile(key, []byte(deviceKey(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	refuses := func(why string) {
		t.Helper()
		if code, err := run(t.Context(), screen(t), []string{"connect", key}); code != exitFailed || err == nil || !strings.Contains(err.Error(), "--window") {
			t.Errorf("%s: %d, %v", why, code, err)
		}
		if left, _ := os.ReadDir(filepath.Dir(dir)); len(left) > 0 {
			t.Errorf("%s: left %v", why, left)
		}
	}
	t.Setenv("FAIL", "show")
	refuses("no connection")
	t.Setenv("FAIL", "")
	t.Setenv("SHOWS", "Running in chroot, ignoring command 'show'")
	refuses("in a chroot, where every command seems to work")
	asked()
	// There is nothing to remove either, and that is fine.
	if code, err := run(t.Context(), screen(t), []string{"disconnect"}); code != exitGone || err != nil || asked() != "" {
		t.Errorf("%d, %v", code, err)
	}
	t.Setenv("PATH", t.TempDir())
	refuses("no systemctl at all")
}

func TestServiceOfTheUser(t *testing.T) {
	dir := inTemp(t)
	asked := fakeSystemctl(t)
	config := filepath.Dir(dir)
	file := filepath.Join(config, "systemd", "user", unit)
	program, key := programIn(dir), filepath.Join(dir, firstKey)
	start := func() {
		t.Helper()
		if err := startBackground(program, key, ""); err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(file); string(raw) != unitText(program, key) {
			t.Errorf("%s, %v", raw, err)
		}
		if got := asked(); got != "--user daemon-reload, --user enable --now "+file {
			t.Error(got)
		}
		// This is what the real one does.
		wants := filepath.Join(filepath.Dir(file), "default.target.wants")
		if err := errors.Join(os.Mkdir(wants, 0o755), os.Symlink(file, filepath.Join(wants, unit))); err != nil {
			t.Fatal(err)
		}
	}
	isGone := func() {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(config, "systemd")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("something is left: %v", err)
		}
	}
	start()
	if err := errors.Join(stopBackground(), forgetBackground()); err != nil {
		t.Fatal(err)
	}
	if got := asked(); got != "--user stop "+unit+", --user disable "+unit+", --user daemon-reload" {
		t.Error(got)
	}
	isGone()

	// Somebody turned systemd off. Then nothing runs, and the files can still go.
	start()
	t.Setenv("FAIL", "--user")
	if err := errors.Join(stopBackground(), forgetBackground()); err != nil {
		t.Error(err)
	}
	isGone()

	// But a copy that runs and cannot be stopped keeps its files.
	asked()
	t.Setenv("FAIL", "")
	start()
	self, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(program, self, 0o700)); err != nil {
		t.Fatal(err)
	}
	running := exec.Command(program, "background", key) // the stand-in of TestMain
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = running.Process.Kill(); _ = running.Wait() }()
	within(t, 10*time.Second, "the start", func() bool { _, err := os.Stat(filepath.Join(dir, "started")); return err == nil })
	t.Setenv("FAIL", "stop")
	if err := stopBackground(); err == nil {
		t.Error("no error, but it still runs")
	}
	// The number of a process that has ended may belong to another program.
	if err := os.WriteFile(filepath.Join(dir, pidFile), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stopBackground(); err != nil {
		t.Error(err)
	}
}

func TestEnableFails(t *testing.T) {
	dir := inTemp(t)
	fakeSystemctl(t)
	t.Setenv("FAIL", "enable")
	if err := startBackground(programIn(dir), filepath.Join(dir, firstKey), ""); err == nil || !strings.Contains(err.Error(), "no") {
		t.Error(err)
	}
}

// Needs systemd for this user, and takes the place of an installed vps-connect. So it only runs when it is asked to.
func TestRealSystemd(t *testing.T) {
	if os.Getenv("TEST_SYSTEMD") == "" {
		t.Skip("set TEST_SYSTEMD=1 on a computer without vps-connect")
	}
	home := os.Getenv("HOME")
	dir := inTemp(t)
	t.Setenv("HOME", home)
	if err := checkBackground(); err != nil {
		t.Fatal(err)
	}
	// The unit goes to a folder that this systemd does not know, as with an XDG_CONFIG_HOME of the shell alone.
	base := filepath.Join(filepath.Dir(dir), awkward)
	t.Setenv("XDG_CONFIG_HOME", base)
	dir, err := programFiles()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	program, key := programIn(dir), filepath.Join(dir, firstKey)
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(program, self, 0o700)); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = systemctl("disable", "--now", unit) }()
	if err := startBackground(program, key, ""); err != nil {
		t.Fatal(err)
	}
	started := func() bool { _, err := os.Stat(filepath.Join(dir, "started")); return err == nil }
	within(t, 10*time.Second, "the start", started)
	if raw, _ := os.ReadFile(filepath.Join(dir, "started")); string(raw) != key || !isRunning() {
		t.Errorf("got the key %q, running: %v", raw, isRunning())
	}
	if out, err := systemctl("is-enabled", unit); err != nil {
		t.Errorf("%s, %v", out, err)
	}
	// It comes back after a crash.
	if err := errors.Join(os.Remove(filepath.Join(dir, "started")), exec.Command("pkill", "-9", "-f", "vps-connect background").Run()); err != nil {
		t.Fatal(err)
	}
	within(t, 15*time.Second, "the start after a crash", started)
	if err := stopBackground(); err != nil || isRunning() {
		t.Errorf("%v, running: %v", err, isRunning())
	}
	if err := forgetBackground(); err != nil {
		t.Error(err)
	}
	if out, err := systemctl("cat", unit); err == nil {
		t.Errorf("systemd still knows it: %s", out)
	}
	if _, err := os.Lstat(filepath.Join(base, "systemd")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("something is left: %v", err)
	}
}
