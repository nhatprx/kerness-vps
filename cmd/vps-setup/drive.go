//go:build windows

package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/windows"

	"vps-control/internal/hostkey"
	"vps-control/internal/terminal"
)

const (
	leastDisk = 60 // GB, for the VPS
	// leastSystemDisk is what Windows' own drive needs for downloads, also when the VPS is on another one.
	leastSystemDisk = 5
)

type drive struct {
	Letter   string `json:"letter"`
	Label    string `json:"label"`
	Kind     string `json:"kind"` // SSD, HDD, or something else when Windows does not know
	Free     int64  `json:"free"`
	Size     int64  `json:"size"`
	IsSystem bool   `json:"isSystem"`
}

func (d drive) String() string {
	about := fmt.Sprintf("%d GB free", d.Free/gigabyte)
	if d.Kind == "SSD" || d.Kind == "HDD" {
		about = d.Kind + "   " + about
	}
	switch {
	case d.IsSystem:
		about += "   Windows is here too"
	case d.Kind == "HDD":
		about += "   slower"
	default:
		about += fmt.Sprintf("   the VPS gets up to %d GB", d.Free/gigabyte*4/5)
	}
	return about
}

// sparePlaces are the drives for a spare key: USB sticks first, and never the drive of Windows, where the hidden key is.
func sparePlaces() (list []place) {
	system, _ := windows.GetSystemWindowsDirectory()
	for _, root := range hostkey.Spares() {
		name, err := windows.UTF16PtrFromString(root)
		if err != nil || strings.EqualFold(filepath.VolumeName(system)+`\`, root) {
			continue
		}
		var free uint64
		if windows.GetDiskFreeSpaceEx(name, &free, nil, nil) != nil { // a card reader without a card, or a locked drive
			continue
		}
		switch letter := strings.TrimSuffix(root, `\`); windows.GetDriveType(name) {
		case windows.DRIVE_REMOVABLE:
			list = append(list, place{name: stick + " " + letter, detail: "unplug it and put it away", folder: root, isStick: true})
		case windows.DRIVE_FIXED:
			list = append(list, place{name: "Drive " + letter, detail: "another drive of this computer", folder: root})
		}
	}
	sticksFirst(list)
	return list
}

// notOnThisPC is about a folder that somebody has typed. Another computer in the network may not be there when it is needed.
func notOnThisPC(folder string) string {
	if volume := filepath.VolumeName(folder); len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(folder) {
		return `Type the whole path, beginning with the drive, for example E:\Backup`
	}
	return ""
}

// fitting are the drives on which the VPS can live, the best one first.
func fitting(all []drive) (fit []drive, err error) {
	for _, d := range all { // Windows lists them in any order
		if d.IsSystem && d.Free < leastSystemDisk*gigabyte {
			return nil, fmt.Errorf("The drive %s: needs at least %d GB of free space for the downloads", d.Letter, leastSystemDisk)
		}
		if d.Free >= leastDisk*gigabyte {
			fit = append(fit, d)
		}
	}
	if len(fit) == 0 {
		return nil, fmt.Errorf("No drive in this PC has %d GB of free space. USB drives do not count, because the VPS would stop without them", leastDisk)
	}
	// Databases are slow on a hard disk. Otherwise the one with the most room is best.
	slices.SortStableFunc(fit, func(a, b drive) int {
		return cmp.Or(cmp.Compare(slowness(a), slowness(b)), cmp.Compare(b.Free, a.Free))
	})
	return fit, nil
}

func askDrive(w window, drives []drive, at int, canGoBack bool) (int, error) {
	var choices []terminal.Choice
	roomiest := slices.MaxFunc(drives, func(a, b drive) int { return cmp.Compare(a.Free, b.Free) })
	for _, d := range drives {
		c := terminal.Choice{Name: strings.TrimSpace(d.Letter + ":  " + d.Label), Detail: d.String()}
		if len(drives) > 1 && d.Letter == roomiest.Letter {
			c.Tag = "most room"
		}
		choices = append(choices, c)
	}
	return w.Pick(terminal.Page{Title: "Where should the VPS live?", CanGoBack: canGoBack,
		Text: "It gets up to 80% of the free space, and only takes what it uses. An SSD is much faster."}, choices, at)
}

func slowness(d drive) int {
	switch d.Kind {
	case "SSD":
		return 0
	case "HDD":
		return 2
	}
	return 1
}

// The letter stays in a file for as long as the VPS exists. Without it the VPS is on Windows' own drive.
func (in installer) driveFile(p plan) string { return filepath.Join(in.dir, driveFile+p.Name) }

const driveFile = "drive-"

var validLetter = regexp.MustCompile(`^[A-Z]$`)

func (in installer) home(p plan) string {
	raw, err := os.ReadFile(in.driveFile(p))
	if letter := string(raw); err == nil && validLetter.MatchString(letter) {
		return in.homeOn(drive{Letter: letter})
	}
	return in.dir
}

func (in installer) homeOn(d drive) string {
	if d.IsSystem {
		return in.dir
	}
	return filepath.Join(in.pc.root(d.Letter), product)
}

// settle makes d the home of the VPS.
func (in installer) settle(p plan, d drive) error {
	if d.IsSystem {
		return in.forgetDrive(p)
	}
	if !validLetter.MatchString(d.Letter) {
		return fmt.Errorf("The drive %q is not known", d.Letter)
	}
	// The folder is first: a letter without a folder of ours would lead to that of somebody else.
	if err := in.pc.ownDir(in.homeOn(d)); err != nil {
		return err
	}
	return replaceFile(in.driveFile(p), []byte(d.Letter))
}

func (in installer) forgetDrive(p plan) error {
	return removeFile(in.driveFile(p))
}
