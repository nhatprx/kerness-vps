//go:build linux

package main

import (
	"os"
	"path/filepath"

	"vps-control/internal/terminal"
)

func newMachine(*terminal.Screen) machine {
	home, _ := os.UserHomeDir()
	config, _ := os.UserConfigDir()
	cache := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(cache) { // like the launcher in npm/ does it
		cache = filepath.Join(home, ".cache")
	}
	return newGuest(cache, filepath.Join(config, "systemd", "user", "vps-connect.service"))
}
