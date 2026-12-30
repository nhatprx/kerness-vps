package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	noTask := errors.New("no task")
	for _, tc := range []struct {
		name    string
		busy    int
		then    error
		noTask  error
		isLater bool
		fails   bool
	}{
		{name: "at once"},
		{name: "after a moment", busy: 9},
		{name: "none there, only a folder", then: windows.ERROR_FILE_NOT_FOUND},
		{name: "not before the restart", busy: 10, isLater: true},
		{name: "never", busy: 10, noTask: noTask, fails: true},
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
		left := "of the last time"
		windowsProfiles.later = func(folder string) error { left = folder; return tc.noTask }
		windowsProfiles.forget = func() error { left = ""; return nil }
		isLater, err := removeProfile("S-1-5-80-1")
		isGone, want := !tc.isLater && !tc.fails, ""
		if !isGone {
			want = folder
		}
		if _, e := os.Stat(folder); (err != nil) != tc.fails || isLater != tc.isLater || errors.Is(e, os.ErrNotExist) != isGone || left != want {
			t.Errorf("%s: %v, %v, folder: %v, left to the restart: %q", tc.name, isLater, err, e, left)
		}
	}
}

// The reason of the updater can be read by everybody, and the log is private.
func TestTheUpdaterDoesNotTellTheLog(t *testing.T) {
	err := withoutLog(fmt.Errorf("a step: %w", notConnected{`C:\agent.log`, "cannot reach 203.0.113.7"}))
	if err == nil || strings.Contains(err.Error(), "203.0.113.7") || !strings.Contains(err.Error(), `C:\agent.log`) {
		t.Errorf("%v", err)
	}
	if other := errors.New("other"); withoutLog(other) != other || withoutLog(nil) != nil {
		t.Error("lost another error")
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
