package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Administrators may delete everything, so a removal must not go where somebody else has led it. os.RemoveAll follows
// links on the way to a folder, and everybody can put a link into his own folders and at the top of a drive. An os.Root
// does not leave its folder, and stays the same one whatever happens to the path. So everything below a folder that
// others can change is deleted through one.

// openAs opens the folder only when it still is this one, and no link to another.
func openAs(folder string, this os.FileInfo) (*os.Root, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err == nil && !os.SameFile(opened, this) {
		err = behindLink(folder)
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}

func behindLink(path string) error {
	return fmt.Errorf("There is a link on the way to %s, and with administrator rights this program follows none. Delete the link, or what is behind it, yourself", path)
}

// openOurs opens in.dir or a folder for VPSs on another drive.
func (in installer) openOurs(folder string) (*os.Root, error) {
	this, isOurs, err := in.pc.isOurs(folder)
	if err != nil {
		return nil, err
	}
	if !isOurs {
		return nil, fmt.Errorf("The folder %s does not belong to administrators, so nothing in it was deleted", folder)
	}
	return openAs(folder, this)
}

// open opens the folder of this person that path is in.
func (p person) open(path string) (*os.Root, error) {
	folder := p.home
	if !isInside(path, folder) { // somebody has moved it, see newPC
		folder = filepath.Dir(path)
	}
	this, err := os.Lstat(folder)
	if err != nil {
		return nil, err
	}
	return openAs(folder, this)
}

// inRoot turns an error of root into one that helps.
func inRoot(err error, path string) error {
	if err != nil && strings.Contains(err.Error(), "path escapes from parent") { // the package os has no name for it
		return behindLink(path)
	}
	return err
}

// deleteIn works when a path is gone already. A link goes, and what it leads to stays.
func deleteIn(root *os.Root, paths ...string) (err error) {
	for _, path := range paths {
		rel, e := filepath.Rel(root.Name(), path)
		if e == nil {
			e = root.RemoveAll(rel)
		}
		err = errors.Join(err, inRoot(e, path))
	}
	return err
}

func (p person) delete(path string) error {
	root, err := p.open(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return deleteIn(root, path)
}

// deleteOurs is for paths in the folder of setup. When that is not ours, they are not either.
func (in installer) deleteOurs(paths ...string) error {
	if !slices.ContainsFunc(paths, exists) || in.isForeign(in.dir) {
		return nil
	}
	root, err := in.openOurs(in.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return deleteIn(root, paths...)
}

// deleteConnect also ends what runs there, because Windows keeps the file of a program that runs.
func (p person) deleteConnect() error {
	if !exists(p.roaming) {
		return nil
	}
	root, err := p.open(p.roaming)
	if err != nil {
		return err
	}
	defer root.Close()
	folder, err := realFolder(root, p.roaming)
	if err == nil {
		err = endProgramsIn(folder)
	} else if link, e := os.Lstat(p.roaming); e == nil && link.IsDir() {
		return inRoot(err, p.roaming)
	} else {
		err = nil // it is a link itself, and only that goes
	}
	return errors.Join(err, patiently(func() error { return deleteIn(root, p.roaming) }))
}

var tryAgainAfter = time.Second // tests do not wait that long

// patiently is for deleting. Hyper-V lets go of a disk a moment after its machine is gone.
func patiently(remove func() error) error {
	for try := 1; ; try++ {
		err := remove()
		if err == nil || try == 10 {
			return err
		}
		time.Sleep(tryAgainAfter)
	}
}
