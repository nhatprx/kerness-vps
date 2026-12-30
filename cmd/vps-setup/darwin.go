//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"syscall"

	vm "vps-control/internal/machine"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

func newMachine(screen *terminal.Screen) machine {
	home, _ := os.UserHomeDir()
	m := mac{
		run: runProgram, commands: vm.Commands, isVfkit: setup.IsVfkit, download: setup.DownloadVfkit,
		kill: func(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) },
	}
	isRoot := os.Geteuid() == 0
	if isRoot {
		syscall.Umask(0o022)
		// In that of a person, everybody with his rights could change a program before root starts it.
		_ = os.Unsetenv("TMPDIR")
	}
	return host{
		guest:  newGuest(filepath.Join(home, "Library", "Caches"), m.connectUnit(home)),
		places: m.places(), system: m, screen: screen, payload: payload,
		supervisor: vm.Open, download: setup.Download, isRoot: isRoot, isSmall: os.Getenv(smallTest) == "1",
	}
}
