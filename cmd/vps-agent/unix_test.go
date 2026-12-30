//go:build !windows

package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-control/internal/host"
	"vps-control/internal/hostupdate"
)

func TestWords(t *testing.T) {
	settingsFolder = t.TempDir()
	for args, want := range map[string]bool{"": false, "help": false, "run now": false, "machine": false, "run": true, "machine vps": true, "console vps": true} {
		isService, err := runService(strings.Fields(args))
		if isService != want || want == (err == nil) { // there is nothing installed
			t.Errorf("%q: %v, %v", args, isService, err)
		}
	}
	if code := installPrograms(nil); code == 0 {
		t.Error("it did nothing, and says that it worked")
	}
}

// Those of the main VPS are where version 1.0.2 had them, and cmd/vps-setup makes the same ones.
func TestFoldersOfTheAgent(t *testing.T) {
	before := settingsFolder
	defer func() { settingsFolder = before }()
	settingsFolder = "/etc/vps-host"
	state := filepath.Dir(triggerFile) // another one on macOS
	for dir, want := range map[string]string{settingsFolder: state, settingsFolder + "/others/web": state + "/others/web"} {
		if got := nowFile(dir); got != want+"/now.json" || string(ordersFolder(dir)) != want+"/orders" {
			t.Errorf("%s: %s, %s", dir, got, ordersFolder(dir))
		}
	}
}

// The file name decides which service this is, so the settings of another VPS are a mistake.
func TestSettingsOfAnotherVPS(t *testing.T) {
	settingsFolder = t.TempDir()
	text := `{"name":"web","port":51820,"folder":"/x","hypervisor":"/x","limitCPU":2,"limitMemoryGB":4}`
	if err := os.WriteFile(filepath.Join(settingsFolder, "vps.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runMachine(t.Context(), "vps"); err == nil || !strings.Contains(err.Error(), "are for web") {
		t.Error(err)
	}
}

func TestConsole(t *testing.T) {
	ours, theirs := net.Pipe()
	keys, keyboard := io.Pipe()
	var screen bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- passOn(t.Context(), ours, keys, &screen) }()
	go func() { _, _ = keyboard.Write([]byte("root\r\x03")); _, _ = keyboard.Write([]byte("ls\x1dnot this")) }()
	got := make([]byte, 100)
	n, err := io.ReadAtLeast(theirs, got, len("root\r\x03ls"))
	if string(got[:n]) != "root\r\x03ls" || err != nil { // Ctrl+C is for the VPS
		t.Errorf("%q, %v", got[:n], err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	go func() { done <- passOn(t.Context(), ours, strings.NewReader(""), io.Discard) }()
	if err := <-done; err != nil { // the terminal was closed
		t.Error(err)
	}
	waits, _ := io.Pipe()
	go func() { done <- passOn(t.Context(), ours, waits, io.Discard) }()
	theirs.Close()
	if err := <-done; err == nil {
		t.Error("nobody hears that the VPS is gone")
	}
}

func TestUpdater(t *testing.T) {
	u := &updater{trigger: filepath.Join(t.TempDir(), "update"), folder: t.TempDir()}
	if last, isReady := u.Status(); last != nil || isReady || u.Start(t.Context()) == nil {
		t.Error("there is nothing that updates the programs yet")
	}
	if err := os.WriteFile(u.trigger, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Hour)
	_ = os.Chtimes(u.trigger, before, before)
	if err := u.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(u.trigger); err != nil || info.ModTime().Sub(before) < time.Minute || info.Size() != 0 {
		t.Error("the file was not touched, or has something in it")
	}
	if last, isReady := u.Status(); last != nil || !isReady {
		t.Error(last, isReady)
	}
	status := filepath.Join(u.folder, hostupdate.StatusFile)
	write := func(text string) {
		if err := os.WriteFile(status, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"stage":"undone","version":"1.2.0","from":"1.1.0","error":"broken","at":12,"later":true}`)
	one, _ := u.Status()
	other, _ := u.Status()
	want := host.UpdateStatus{Stage: "undone", Version: "1.2.0", From: "1.1.0", Error: "broken", At: 12}
	if one == nil || *one != want || one == other { // the agent compares the last one with the next one
		t.Errorf("%+v", one)
	}
	write("{")
	if last, isReady := u.Status(); last != nil || !isReady {
		t.Error(last, isReady)
	}
}
