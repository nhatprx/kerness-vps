package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const wait = "wait"

// waits plays an installer that puts things back after Ctrl+C, which takes a moment.
func waits(args []string) bool {
	if len(args) != 2 || args[0] != wait {
		return false
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	_ = os.WriteFile(args[1], nil, 0o600)
	select {
	case <-interrupts:
		time.Sleep(500 * time.Millisecond)
		os.Exit(130)
	case <-time.After(time.Minute):
		os.Exit(1)
	}
	return true
}

// The terminal shows its next line when vps.exe ends, so that must not be before the program that it has started.
func TestCtrlC(t *testing.T) {
	vps := install(t)
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(vps, wait, ready)
	// Only for a group of its own can a test send this. Go makes the same signal of Ctrl+Break and Ctrl+C.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the program did not start")
		}
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid)); err != nil {
		t.Skip(fmt.Sprintf("this test has no console: %v", err))
	}
	if _ = cmd.Wait(); cmd.ProcessState.ExitCode() != 130 {
		t.Errorf("ended with %d, before the program that it started", cmd.ProcessState.ExitCode())
	}
}
