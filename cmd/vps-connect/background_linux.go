package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// unit is a service of systemd that belongs to this user alone, so it needs no administrator rights.
const unit = "vps-connect.service"

func unitFile() (string, error) {
	base, err := os.UserConfigDir()
	return filepath.Join(base, "systemd", "user", unit), err
}

func systemctl(args ...string) (string, error) {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	// Ctrl+C is for this program, which then still has to start the service again. In a group of its own, systemctl does
	// not end with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if os.Getenv("XDG_RUNTIME_DIR") == "" { // after su, for example
		cmd.Env = append(os.Environ(), fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		err = fmt.Errorf("systemctl: %w %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), err
}

// checkBackground looks for the answer too: in a container, systemctl may do nothing and say that all is well.
func checkBackground() error {
	if out, err := systemctl("show", "--property=Version"); err != nil || !strings.Contains(out, "Version=") {
		return errors.New("This computer cannot run it in the background, because systemd does not run for your user. " +
			"Nothing was installed. Add --window to run it until you close the window: vps-connect connect KEY_FILE.conf --window")
	}
	return nil
}

func startBackground(program, key, _ string) error { // the log is in the journal
	file, err := unitFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(unitText(program, key)), 0o644); err != nil {
		return err
	}
	if _, err := systemctl("daemon-reload"); err != nil {
		return err
	}
	// The whole path, because systemd may have been started without the XDG_CONFIG_HOME of this shell.
	_, err = systemctl("enable", "--now", file)
	return err
}

// startNext has nothing to do: systemd starts the program again when it ends, and that is the new one by now.
func startNext(_, _, _ string) error { return nil }

// runWithUs needs nothing special: systemd ends all programs of a service together.
func runWithUs(cmd *exec.Cmd) error { return cmd.Run() }

// unitText goes through a shell, because systemd refuses a program with a quote or backslash in its path. The shell gets
// the paths as arguments, never as a part of its script, and is replaced by the program.
func unitText(program, key string) string {
	return `[Unit]
Description=VPS Connect

[Service]
ExecStart=/bin/sh -c ` + unitQuote(`exec "$0" "$@"`) + " " + unitQuote(program) + " background " + unitQuote(key) + `
SyslogIdentifier=vps-connect
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`
}

// unitQuote is for one argument of a command. In a unit, % and $ stand for something else, and quotes work as in Go.
func unitQuote(s string) string {
	return strings.NewReplacer("%", "%%", "$", "$$").Replace(strconv.Quote(s))
}

func stopBackground() error {
	file, err := unitFile()
	if err != nil {
		return err
	}
	if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	// Without systemd, for example after it was turned off in WSL, there is nothing to stop.
	if _, err := systemctl("stop", unit); err != nil && isRunning() {
		return fmt.Errorf("Could not stop the copy that runs in the background: %w", err)
	}
	return nil
}

// isRunning looks at the program too: the number may belong to another one by now.
func isRunning() bool {
	dir, err := programFiles()
	if err != nil {
		return false
	}
	pid, err := os.ReadFile(filepath.Join(dir, pidFile))
	if err != nil {
		return false
	}
	path, err := os.Readlink(filepath.Join("/proc", filepath.Base(strings.TrimSpace(string(pid))), "exe"))
	return err == nil && strings.TrimSuffix(path, " (deleted)") == programIn(dir)
}

func forgetBackground() error {
	file, err := unitFile()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(file); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	folder := filepath.Dir(file)
	wants := filepath.Join(folder, "default.target.wants")
	_, _ = systemctl("disable", unit) // the link that it deletes is also deleted here, for when systemd does not run
	for _, path := range []string{filepath.Join(wants, unit), file} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_, _ = systemctl("daemon-reload")
	for _, dir := range []string{wants, folder, filepath.Dir(folder)} {
		_ = os.Remove(dir) // only when nothing else is in it
	}
	return nil
}

func adviceAfterInstall() (heading, text string) {
	if me, err := user.Current(); err == nil {
		if _, err := os.Stat(filepath.Join("/var/lib/systemd/linger", me.Username)); err == nil {
			return "", ""
		}
	}
	return "It runs while you are signed in", "On a server that you leave alone, run this once, so that it goes on afterwards:\n  loginctl enable-linger"
}

func adviceAfterRemoval(string) (heading, text string) { return "", "" }

// openBrowser does not wait, because some browsers only return when their window is closed. In a session of its own, the
// browser does not end with Ctrl+C here.
func openBrowser() {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return
	}
	cmd := exec.Command("xdg-open", dashboard)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	_ = cmd.Start()
}
