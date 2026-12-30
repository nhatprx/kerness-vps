//go:build darwin

package main

import (
	"os"
	"path/filepath"

	"vps-control/internal/terminal"
)

func newMachine(*terminal.Screen) machine {
	home, _ := os.UserHomeDir()
	library := filepath.Join(home, "Library")
	return newGuest(filepath.Join(library, "Caches"), filepath.Join(library, "LaunchAgents", "vps-control.connect.plist"))
}
