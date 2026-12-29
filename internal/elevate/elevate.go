//go:build windows

// Package elevate gets administrator rights for a program that was started with a double click.
package elevate

import (
	"os"

	"golang.org/x/sys/windows"
)

// IsNeeded is false once the program has the rights.
func IsNeeded() bool { return !windows.GetCurrentProcessToken().IsElevated() }

// Again starts this program once more, with the administrator prompt. The caller has to end.
func Again() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(self)
	if err != nil {
		return err
	}
	args, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(os.Args[1:]))
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, args, nil, windows.SW_SHOWNORMAL)
}
