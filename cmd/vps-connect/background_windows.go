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

func checkBackground() error { return nil }

// startBackground runs the program now, without a window, and whenever this user signs in.
func startBackground(program, key, logFile string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue(valueName, startCommand(program, key)); err != nil {
		return err
	}
	return start(program, key, logFile)
}

func start(program, key, logFile string) error {
	out, err := os.Create(logFile)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(program, "background", key)
	cmd.Stderr = out
	cmd.Dir = filepath.Dir(program) // nobody can delete the folder that a program runs in
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Start()
}

// startCommand is what Windows runs at sign-in. There, a console program gets a window. PowerShell's hidden start avoids
// that. Windows ignores a command with more than 260 characters, so the folder, which has the name of the user in it, is
// there only once: the program and its key are both in it.
func startCommand(program, key string) string {
	return `powershell.exe -NoProfile -WindowStyle Hidden -Command "cd -LiteralPath '` + quote(filepath.Dir(program)) +
		`'; Start-Process -WindowStyle Hidden .\` + filepath.Base(program) + ` 'background','` + filepath.Base(key) + `'"`
}

// quote is for a text between single quotes. PowerShell takes the curved ones for the same.
func quote(path string) string {
	for _, sign := range []string{"'", "\u2018", "\u2019", "\u201a", "\u201b"} {
		path = strings.ReplaceAll(path, sign, sign+sign)
	}
	return path
}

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
	if event, _ := windows.WaitForSingleObject(process, 0); event == windows.WAIT_OBJECT_0 {
		return nil // has ended, but another program still looks at it. Windows does not tell its name any more
	}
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
