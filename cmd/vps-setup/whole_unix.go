//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// wholeFile is in the folder with the settings. With it, this computer is the VPS itself. No VPS can have this name.
const wholeFile = "whole_pc.json"

// wholeNote is what the commands have to know later. Everybody can read it.
type wholeNote struct {
	Name    string `json:"name"` // of the VPS, which is that of the computer
	User    string `json:"user"` // runs the dashboard, and exists only for that
	IsReady bool   `json:"isReady"`

	// What was here before, for a removal.

	Packages []string `json:"packages,omitempty"` // that were missing
	New      []string `json:"new,omitempty"`      // folders that the packages make, and leave when they go
	Cache    string   `json:"cache,omitempty"`    // the limit of ZFS for its cache
}

func (p places) wholePath() string { return filepath.Join(p.settings, wholeFile) }

func (h host) isWhole() bool { return exists(h.wholePath()) }

func (p places) readWhole() (n wholeNote, err error) {
	raw, err := os.ReadFile(p.wholePath())
	if err == nil {
		err = json.Unmarshal(raw, &n)
	}
	return n, err
}
