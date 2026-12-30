//go:build linux

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"vps-control/internal/hostkey"
	"vps-control/internal/release"
	"vps-control/internal/terminal"
)

// A PC that is the VPS itself has nobody around it who could help when its disk breaks. So the copy of the key has to go to
// another drive, and there is no way to leave that out.

// disk is a drive, a part of one, or what is in such a part, as lsblk says it.
type disk struct {
	Path     string   `json:"path"`
	Type     string   `json:"type"`
	FS       string   `json:"fstype"`
	Label    string   `json:"label"`
	Size     string   `json:"size"`
	Model    string   `json:"model"`
	Bus      string   `json:"tran"`
	IsRemove bool     `json:"rm"`
	Mounts   []string `json:"mountpoints"` // with nulls in it, which are ""
	Children []disk   `json:"children"`
}

func (d disk) all() []disk {
	list := []disk{d}
	for _, child := range d.Children {
		list = append(list, child.all()...)
	}
	return list
}

func (d disk) isUSB() bool { return d.Bus == "usb" || d.IsRemove && d.Type == "disk" }

// ofUbuntu are the places that Ubuntu needs.
var ofUbuntu = []string{"/", "/boot", "/boot/efi", "/usr", "/var", "/var/lib", "/etc", "/home", "/root", "/opt", "/srv", "[SWAP]"}

// isOfUbuntu says whether Ubuntu lives on this drive, or on a part of it.
func (d disk) isOfUbuntu() bool {
	return slices.ContainsFunc(d.all(), func(one disk) bool {
		return slices.ContainsFunc(one.Mounts, func(place string) bool { return slices.Contains(ofUbuntu, place) })
	})
}

func (l linux) disks(ctx context.Context) ([]disk, error) {
	said, err := l.run(ctx, "lsblk", "--json", "--output", "PATH,TYPE,FSTYPE,LABEL,SIZE,MODEL,TRAN,RM,MOUNTPOINTS")
	if err != nil {
		return nil, fmt.Errorf("Could not look at the drives: %w", err)
	}
	var list struct {
		Devices []disk `json:"blockdevices"`
	}
	if err := json.Unmarshal([]byte(said), &list); err != nil {
		return nil, fmt.Errorf("Could not read the list of drives: %w", err)
	}
	return list.Devices, nil
}

// canHoldFiles are the file systems that sticks have.
var canHoldFiles = []string{"vfat", "exfat", "ntfs", "ext4", "ext3", "ext2", "btrfs", "xfs", "f2fs"}

// stickPart is where the copy can go.
type stickPart struct {
	disk
	model string
}

// stickParts are those of all USB drives but the one of Ubuntu.
func stickParts(all []disk) (list []stickPart) {
	for _, d := range all {
		if !d.isUSB() || d.isOfUbuntu() {
			continue
		}
		for _, part := range d.all() {
			if slices.Contains(canHoldFiles, part.FS) {
				list = append(list, stickPart{part, strings.TrimSpace(d.Model)})
			}
		}
	}
	return list
}

func (p stickPart) choice() terminal.Choice {
	name := "USB stick"
	if label := oneLine(p.Label); label != "" {
		name += " " + label
	}
	return terminal.Choice{Name: name, Detail: strings.Join(slices.DeleteFunc([]string{oneLine(p.model), p.Size, p.Path}, func(s string) bool { return s == "" }), ", "), Tag: safest}
}

// oneLine is for what somebody else has written on a stick.
func oneLine(text string) string {
	text = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, text)
	return strings.TrimSpace(text)
}

// sticks mounts what nobody has mounted, as on a server without a desktop, and only for as long as the questions take.
type sticks struct {
	pc      linux
	isSmall bool
	opened  map[string]string // the folder of each device that is mounted here
}

func (s *sticks) letGo() {
	for device, folder := range s.opened {
		if _, err := s.pc.run(context.Background(), "umount", folder); err == nil {
			_ = os.Remove(folder)
			delete(s.opened, device)
		}
	}
}

func (s *sticks) open(ctx context.Context, p stickPart) (folder string, err error) {
	for _, place := range p.Mounts {
		if filepath.IsAbs(place) {
			return s.pc.path(place), nil
		}
	}
	if folder := s.opened[p.Path]; folder != "" {
		return folder, nil
	}
	if folder, err = os.MkdirTemp("", temporary+"stick-"); err != nil {
		return "", err
	}
	kind := p.FS
	if kind == "ntfs" {
		kind = "ntfs3" // the one that is in the kernel
	}
	if _, err := s.pc.run(ctx, "mount", "-t", kind, "-o", "nosuid,nodev,noexec", p.Path, folder); err != nil {
		return "", errors.Join(fmt.Errorf("Could not open the stick: %w", err), os.Remove(folder))
	}
	if s.opened == nil {
		s.opened = map[string]string{}
	}
	s.opened[p.Path] = folder
	return folder, nil
}

// where is for a file on a stick, whose folder is only there for a moment.
func (s *sticks) where(file string) string {
	for device, folder := range s.opened {
		if filepath.Dir(file) == folder {
			return filepath.Base(file) + " on the USB stick " + device
		}
	}
	return file
}

// openAll opens every stick, to look for a key on it.
func (s *sticks) openAll(ctx context.Context) (folders []string) {
	all, _ := s.pc.disks(ctx)
	for _, p := range stickParts(all) {
		if folder, err := s.open(ctx, p); err == nil {
			folders = append(folders, folder)
		}
	}
	return folders
}

// ask ends when the copy is on another drive, and was the same when it came back from there.
func (s *sticks) ask(ctx context.Context, k *spareKey, canGoBack bool) error {
	page := terminal.Page{Title: "Which USB stick gets the copy of the key?", CanGoBack: canGoBack,
		Text: "When the disk of this PC breaks or its key is lost, only the stick can stop the VPS or set a new password. Unplug it after the installation and put it away."}
	for {
		all, err := s.pc.disks(ctx)
		if err != nil {
			return err
		}
		parts := stickParts(all)
		var choices []terminal.Choice
		for _, p := range parts {
			choices = append(choices, p.choice())
		}
		if len(parts) == 0 {
			choices = []terminal.Choice{{Name: stick, Detail: "plug one in, wait a few seconds, then press Enter", Tag: safest}}
		}
		choices = append(choices, terminal.Choice{Name: anotherFolder, Detail: "on another drive than the one of Ubuntu"})
		at := max(0, slices.IndexFunc(choices, func(c terminal.Choice) bool { return c.Name == k.chosen }))
		i, err := k.window.Pick(page, choices, at)
		if err != nil {
			return err
		}
		k.chosen = choices[i].Name
		problem, err := s.save(ctx, k, parts, i, i == len(choices)-1)
		if errors.Is(err, terminal.ErrBack) {
			continue
		}
		if err != nil {
			return err
		}
		if problem == nil {
			return nil
		}
		err = k.window.Confirm(terminal.Page{Title: "The copy is not saved yet", Text: problem.Error(), CanGoBack: true}, "choose again")
		if err != nil && !errors.Is(err, terminal.ErrBack) {
			return err
		}
	}
}

// save returns a problem when another place can help.
func (s *sticks) save(ctx context.Context, k *spareKey, parts []stickPart, i int, isTyped bool) (problem, err error) {
	var folder string
	switch {
	case isTyped:
		k.notPlace = func(folder string) string { return s.wrongPlace(ctx, folder) }
		if folder, err = k.askFolder(); err != nil {
			return nil, err
		}
	case len(parts) == 0:
		return errors.New("There is no USB stick yet, or this PC cannot read it. Plug one in and wait a few seconds. It keeps the files that it has."), nil
	default:
		if folder, problem = s.open(ctx, parts[i]); problem != nil {
			return problem, nil
		}
	}
	file := filepath.Join(folder, k.fileName)
	if problem, err = k.save(file); problem != nil || err != nil {
		return problem, err
	}
	forgetCache(file)
	if !k.isSpare(file) {
		return errors.New("The copy was not the same when it came back from the stick. Take another stick."), nil
	}
	return nil, nil
}

// forgetCache lets the next one who reads a file ask the drive, and not the memory. Without it, a broken stick looks fine.
func forgetCache(path string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	_ = file.Sync()
	_ = unix.Fadvise(int(file.Fd()), 0, 0, unix.FADV_DONTNEED)
}

// wrongPlace is about a folder that somebody has typed. It has to be on a drive in this PC that Ubuntu does not need.
func (s *sticks) wrongPlace(ctx context.Context, folder string) string {
	if !filepath.IsAbs(folder) {
		return "Type the whole path, beginning with /"
	}
	if !exists(folder) {
		return "" // whoever asks says that
	}
	said, _ := s.pc.run(ctx, "findmnt", "--noheadings", "--output", "SOURCE", "--target", folder)
	device, _, _ := strings.Cut(strings.TrimSpace(said), "[") // what follows is a part of a btrfs
	all, err := s.pc.disks(ctx)
	if err != nil {
		return err.Error()
	}
	for _, d := range all {
		if !slices.ContainsFunc(d.all(), func(one disk) bool { return device != "" && one.Path == device }) {
			continue
		}
		if !d.isOfUbuntu() && (d.Type != "loop" || s.isSmall) {
			return ""
		}
	}
	return cmp.Or(device, "This folder") + " is on the drive of Ubuntu, in the network or only in memory. When that is lost, the copy would be lost too. Type a folder on another drive, for example a USB stick."
}

// saveCopy is for the command key. The rules are those of the installation.
func (w whole) saveCopy(ctx context.Context, store hostkey.Store) (string, error) {
	usb := &sticks{pc: w.pc, isSmall: w.isSmall}
	defer usb.letGo()
	k := &spareKey{window: windowOf(w.screen), example: exampleFolder, fileName: store.SpareFile(), store: &store}
	err := w.screen.Full(cmp.Or(release.Version, "development"), func() error { return usb.ask(ctx, k, false) })
	return usb.where(k.saved), err
}

// spares are the folders in which the key of this PC can be, also on sticks that nobody has opened.
func (w whole) spares(ctx context.Context) (folders []string, letGo func()) {
	usb := &sticks{pc: w.pc, isSmall: w.isSmall}
	return append(hostkey.Spares(), usb.openAll(ctx)...), usb.letGo
}
