//go:build !windows

package main

import (
	"path/filepath"
	"strings"

	"vps-control/internal/hostkey"
)

const (
	exampleFolder = "/media/me/STICK"

	// ordersFolder is next to the trigger, see internal/hostkey.
	ordersFolder = "orders"
)

func (g guest) spareNote() string { return filepath.Join(g.config, spareNoteFile) } // there is never one
func (h host) spareNote() string  { return filepath.Join(filepath.Dir(h.trigger), spareNoteFile) }

func (g guest) keys(vps) (hostkey.Store, error) { return hostkey.Store{}, errNone }

func (h host) keys(vps) (hostkey.Store, error) {
	return hostkey.Store{Folder: h.data, Agent: filepath.Join(filepath.Dir(h.trigger), ordersFolder)}, nil
}

func typedFolder(text string) string { return strings.TrimSpace(text) }

// sparePlaces are the drives that a desktop has opened. Others can be anything, and their folder can be typed.
func sparePlaces() (places []place) {
	for _, folder := range hostkey.Spares() {
		if strings.HasPrefix(folder, "/media/") || strings.HasPrefix(folder, "/run/media/") {
			places = append(places, place{"USB stick " + filepath.Base(folder), folder + ", unplug it and put it away", "safest", folder})
		}
	}
	return places
}
