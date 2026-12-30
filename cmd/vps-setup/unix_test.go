//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A computer that cannot have a VPS yet still has every command, and uninstall leaves nothing of VPS Connect.
func TestGuest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("SUDO_UID", "")
	s, shown := talk(t)
	g := newGuest(filepath.Join(home, ".cache"), filepath.Join(home, ".config/systemd/user/vps-connect.service"))
	if !strings.HasPrefix(g.config, home) || !strings.HasPrefix(g.cache, home) || !strings.HasPrefix(g.unit, home) {
		t.Fatalf("%+v", g)
	}
	var did []string
	g.runConnect = func(args ...string) (int, error) {
		did = append(did, strings.Join(args, " "))
		if args[0] == "disconnect" {
			os.RemoveAll(g.config)
			os.Remove(g.unit)
			return exitGone, nil
		}
		return exitDone, nil
	}
	run := func(want int, args ...string) error {
		t.Helper()
		code, err := appOn(g, s).run(t.Context(), args)
		if code != want {
			t.Errorf("%q: %d, %v, want %d\n%s", args, code, err, want, shown())
		}
		return err
	}
	for _, args := range [][]string{{"add"}, {"resume"}} {
		wantError(t, run(exitFailed, args...), "cannot have a VPS of its own yet")
	}
	wantError(t, run(exitFailed, "delete"), "no VPS on this computer")
	_ = run(exitDone, "status")
	_ = run(exitFailed, "update")
	_ = run(exitDone, "uninstall", "--check")
	if entries, _ := os.ReadDir(home); len(entries) > 0 {
		t.Errorf("a look left %v", entries)
	}
	_ = run(exitGone, "uninstall")

	plant := func(paths ...string) {
		for _, path := range paths {
			write(t, path, "x")
		}
	}
	key, program := filepath.Join(g.config, "device.conf"), filepath.Join(g.cache, "1.0.0", "vps-setup")
	for _, paths := range [][]string{{key}, {g.unit}, {program}, {key, g.unit, program}} {
		plant(paths...)
		_ = run(exitSomethingThere, "uninstall", "--check")
		_ = run(exitGone, "uninstall", "--yes")
		_ = run(exitDone, "uninstall", "--check")
	}
	plant(key)
	_ = run(exitDone, "update")
	if last := did[len(did)-1]; last != "connect" { // which keeps the key
		t.Errorf("update did %q", last)
	}

	// Started by the launcher, the program is in the cache, which goes at the end.
	g.self = program
	plant(program)
	_ = run(exitGone, "uninstall", "--yes")
	if !exists(program) || exists(g.config) {
		t.Error("the program deleted itself, or left the key")
	}

	if os.Geteuid() == 0 {
		t.Setenv("SUDO_UID", "1")
		wantError(t, run(exitFailed, "uninstall"), "without sudo")
	}
}
