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

	"vps-control/internal/terminal"
)

const (
	leastDisk        = 60                  // GB of free space, for the main VPS
	leastDiskAnother = anotherDisk * 5 / 4 // the same for any other: it gets up to 80% of it, see machine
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
	about := fmt.Sprintf("%d GB free of %d GB", d.Free/gigabyte, d.Size/gigabyte)
	if d.Kind == "SSD" || d.Kind == "HDD" {
		about = d.Kind + ", " + about
	}
	if d.IsSystem {
		about += ", has Windows"
	}
	return about
}

// chooseDrive asks where the VPS shall live, unless there is only one place or an answer from before the restart.
func (in installer) chooseDrive(all []drive, p plan) (drive, error) {
	for _, d := range all { // Windows lists them in any order
		if d.IsSystem && d.Free < leastSystemDisk*gigabyte {
			return drive{}, fmt.Errorf("The drive %s: needs at least %d GB of free space for the downloads", d.Letter, leastSystemDisk)
		}
	}
	least, gets := leastDisk, "up to 80% of the free space"
	if !p.isMain() {
		least, gets = leastDiskAnother, fmt.Sprintf("up to %d GB", anotherDisk)
	}
	var fit []drive
	for _, d := range all {
		if d.Free < int64(least)*gigabyte {
			continue
		}
		if fit = append(fit, d); d.Letter == p.Drive {
			return d, nil
		}
	}
	if len(fit) == 0 {
		return drive{}, fmt.Errorf("No drive in this PC has %d GB of free space. USB drives do not count, because the VPS would stop without them", least)
	}
	// Databases are slow on a hard disk. Otherwise the one with the most room is best.
	slices.SortStableFunc(fit, func(a, b drive) int {
		return cmp.Or(cmp.Compare(slowness(a), slowness(b)), cmp.Compare(b.Free, a.Free))
	})
	if len(fit) == 1 {
		in.screen.Say("Drive for the VPS", fmt.Sprintf("%s:  %s. It is the only one with enough space.", fit[0].Letter, fit[0]))
		return fit[0], nil
	}
	in.screen.Say("Where should the VPS live?", "It gets "+gets+", and only takes what it uses. An SSD is much faster. Use the arrows, then Enter.")
	var options []terminal.Option
	for _, d := range fit {
		options = append(options, terminal.Option{Name: strings.TrimSpace(d.Letter + ":  " + d.Label), Detail: d.String()})
	}
	chosen, err := in.screen.Choose(options)
	if err != nil {
		return drive{}, err
	}
	return fit[chosen], nil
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
	// The folder is first: an older version has only this file to say that the folder is ours, see isFromBefore.
	if err := in.pc.ownDir(in.homeOn(d)); err != nil {
		return err
	}
	return replaceFile(in.driveFile(p), []byte(d.Letter))
}

func (in installer) forgetDrive(p plan) error {
	return removeFile(in.driveFile(p))
}
