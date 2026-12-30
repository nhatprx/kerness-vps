package main

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"vps-control/internal/hostkey"
)

const exampleFolder = `E:\Backup`

func (in installer) spareNote(v vps) string {
	return filepath.Join(in.agentFolder(v.own()), spareNoteFile)
}

// typedFolder also takes a path that Explorer has copied, which is in quotes.
func typedFolder(text string) string { return strings.Trim(strings.TrimSpace(text), `"`) }

// sparePlaces are the USB drives and then the other disks. The one with Windows is not among them.
func sparePlaces() []place {
	system, _ := windows.GetSystemDirectory()
	var sticks, disks []place
	for _, root := range hostkey.Spares() {
		name, err := windows.UTF16PtrFromString(root)
		if err != nil || strings.EqualFold(filepath.VolumeName(root), filepath.VolumeName(system)) {
			continue
		}
		var free uint64
		if windows.GetDiskFreeSpaceEx(name, &free, nil, nil) != nil || free == 0 { // a card reader without a card, or a DVD
			continue
		}
		letter := filepath.VolumeName(root)
		switch windows.GetDriveType(name) {
		case windows.DRIVE_REMOVABLE:
			sticks = append(sticks, place{"USB stick " + letter, "unplug it and put it away", "safest", root})
		case windows.DRIVE_FIXED:
			disks = append(disks, place{"Drive " + letter, "another disk of this computer", "", root})
		}
	}
	return append(sticks, disks...)
}
