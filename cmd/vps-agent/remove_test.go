//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestEndProcessOnlyEndsTheService(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(system, "waitfor.exe") // waits for a signal that never comes
	cmd := exec.Command(program, "/t", "60", "VpsControlTest")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	id := uint32(cmd.Process.Pid)
	if err := endProcess(id, `C:\Program Files\VPS Agent\vps-agent.exe`); err == nil {
		t.Error("took another program for the service")
	}
	select {
	case <-ended:
		t.Fatal("ended another program")
	case <-time.After(100 * time.Millisecond):
	}
	if err := endProcess(id, program); err != nil {
		t.Error(err)
	}
	<-ended
	if err := endProcess(id, program); err != nil {
		t.Errorf("when it has ended already: %v", err)
	}
}

func TestRemoveProfile(t *testing.T) {
	defer func(before time.Duration) { tryAgainAfter = before }(tryAgainAfter)
	tryAgainAfter = time.Millisecond
	before := windowsProfiles
	defer func() { windowsProfiles = before }()
	for _, tc := range []struct {
		name  string
		busy  int
		then  error
		fails bool
	}{
		{"at once", 0, nil, false},
		{"after a moment", 9, nil, false},
		{"none there, only a folder", 0, windows.ERROR_FILE_NOT_FOUND, false},
		{"never", 10, nil, true},
	} {
		folder := filepath.Join(t.TempDir(), "vps-agent")
		if err := os.MkdirAll(filepath.Join(folder, "AppData"), 0o700); err != nil {
			t.Fatal(err)
		}
		tries := 0
		windowsProfiles.folder = func() (string, error) { return folder, nil }
		windowsProfiles.delete = func(sid string) error {
			if tries++; sid != "S-1-5-80-1" {
				t.Errorf("the profile of %s", sid)
			}
			if tries <= tc.busy {
				return windows.ERROR_INVALID_PARAMETER
			}
			return tc.then
		}
		err := removeProfile("S-1-5-80-1")
		if _, e := os.Stat(folder); (err != nil) != tc.fails || errors.Is(e, os.ErrNotExist) == tc.fails {
			t.Errorf("%s: %v, folder: %v", tc.name, err, e)
		}
	}
}

// Removal finds what older versions made by these names.
func TestTheNamesStayTheSame(t *testing.T) {
	if serviceName != "vps-agent" || account != `NT SERVICE\vps-agent` {
		t.Error("the service has another name")
	}
	dir, err := programDir()
	if err != nil || filepath.Base(dir) != "VPS Agent" {
		t.Errorf("%s, %v", dir, err)
	}
}
