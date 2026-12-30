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

func (g guest) spareNote(vps) string  { return filepath.Join(g.config, spareNoteFile) } // there is never one
func (h host) spareNote(v vps) string { return filepath.Join(h.agentState(v.own()), spareNoteFile) }

func (g guest) keys(vps) (hostkey.Store, error) { return hostkey.Store{}, errNone }

func (h host) keys(v vps) (hostkey.Store, error) {
	return hostkey.Store{Folder: h.sshDir(v.own()), Agent: filepath.Join(h.agentState(v.own()), ordersFolder), Spare: spareNameFor(v.own())}, nil
}

// sshDir has the SSH key for the VPS with this name.
func (p places) sshDir(name string) string {
	if name == usualName {
		return p.data
	}
	return filepath.Join(p.data, sshFolder+name)
}

// sshFiles are what is there of that key.
func (p places) sshFiles(name string) []string {
	if name == usualName {
		return hostKeyIn(p.data)
	}
	return []string{p.sshDir(name)}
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
