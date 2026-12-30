//go:build !windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The files of the version before are put back right after this, so nothing may still write new ones.
func TestRunNew(t *testing.T) {
	folder := t.TempDir()
	program, beats := filepath.Join(folder, "new"), filepath.Join(folder, "beats")
	run := func(script string, within time.Duration) error {
		if err := os.WriteFile(program, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), within)
		defer cancel()
		return runNew(ctx, program)
	}
	writes := "(while :; do echo x >>'" + beats + "'; done) >/dev/null 2>&1 &\nsleep 0.2\n"
	for name, tc := range map[string]struct {
		script, want string
		within       time.Duration
	}{
		"works": {writes + "[ \"$1\" = programs ]", "", time.Minute}, // a busy computer can be slow
		"fails": {writes + "echo why; exit 1", "why", time.Minute},
		"hangs": {writes + "sleep 60", "killed", time.Second},
	} {
		err := run(tc.script, tc.within)
		if tc.want == "" && err != nil {
			t.Errorf("%s: %v", name, err)
		} else if tc.want != "" {
			wantError(t, err, tc.want)
		}
		before, err := os.Stat(beats)
		if err != nil {
			t.Fatal(name, err)
		}
		time.Sleep(100 * time.Millisecond)
		if after, err := os.Stat(beats); err != nil || after.Size() != before.Size() {
			t.Errorf("%s: something still writes", name)
		}
	}
}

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

// systemd stops an update when the computer shuts down. That may not end the program at once, because it puts the old files back.
func TestSystemStopsAnUpdate(t *testing.T) {
	for args, want := range map[string]bool{"service now": true, "service": true, "programs": true, "add service": false, "": false} {
		if got := isForSystem(strings.Fields(args)); got != want {
			t.Errorf("%q: %v", args, got)
		}
	}
	ctx := untilInterrupted(t.Context())
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Error("the update does not know that it has to stop")
	}
}
