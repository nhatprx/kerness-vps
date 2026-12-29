package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName = "VPS Control"
)

// startBackground runs the program now, without a window, and whenever this user signs in.
func startBackground(program, key, logFile string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	// At sign-in Windows gives a console program a window. PowerShell's hidden start avoids that.
	start := `powershell.exe -NoProfile -WindowStyle Hidden -Command "Start-Process -WindowStyle Hidden -FilePath '` +
		quote(program) + `' -ArgumentList 'background','\"` + quote(key) + `\"'"`
	if err := k.SetStringValue(valueName, start); err != nil {
		return err
	}
	out, err := os.Create(logFile)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(program, "background", key)
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Start()
}

func quote(path string) string { return strings.ReplaceAll(path, "'", "''") }

// stopBackground ends the installed copy, and nothing else that happens to have the same name.
func stopBackground() error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(dir, pidFile))
	if err != nil {
		return nil // never ran
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil {
		return nil
	}
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return nil // has ended
	}
	defer windows.CloseHandle(process)
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(process, 0, &name[0], &size); err != nil {
		return err
	}
	if !strings.EqualFold(windows.UTF16ToString(name[:size]), filepath.Join(dir, "vps-connect.exe")) {
		return nil // the number now belongs to another program
	}
	if err := windows.TerminateProcess(process, 0); err != nil {
		return err
	}
	_, err = windows.WaitForSingleObject(process, uint32((5 * time.Second).Milliseconds()))
	return err
}

func forgetBackground() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(valueName); !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
