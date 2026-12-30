//go:build !windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// hold locks a file that others cannot even open. The system lets go of it when this program ends, however that happens.
func (h host) hold() (unlock func(), err error) {
	if !h.isRoot { // so it changes nothing here
		return func() {}, nil
	}
	for range 10 {
		file, err := os.OpenFile(h.lock, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, err
		}
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = errBusy
		}
		if err != nil {
			file.Close()
			return nil, err
		}
		opened, err1 := file.Stat()
		now, err2 := os.Lstat(h.lock)
		if err1 == nil && err2 == nil && os.SameFile(opened, now) {
			return func() {
				if file != nil {
					_ = os.Remove(h.lock) // before the lock is gone, or it could be that of the next one
					_ = file.Close()
					file = nil
				}
			}, nil
		}
		file.Close() // the one before has deleted it just now
	}
	return nil, errBusy
}

// mayMake says whether there is room for a VPS with this name.
func (h host) mayMake(p plan) error {
	if h.isWhole() { // another window has made it one since this program has begun
		return errIsWhole
	}
	if exists(h.settingsOf(p.vps)) {
		if p.isMain() {
			return errors.New("This computer has a VPS already. To bring its programs up to date, use the command update. To make one more VPS, use add with a name for it, such as add web")
		}
		return fmt.Errorf("There is a VPS called %s already. Choose another name", p.vps)
	}
	if other := h.unfinished(); other != "" && other != p.vps {
		return fmt.Errorf("The installation of %s %s. Run %s add first: it goes on with that one, or removes it", other, notDone, npx)
	}
	if !p.isMain() && !exists(h.program("vps-agent")) {
		return errors.New("The programs for a VPS are not on this computer any more. Make the first VPS with add alone, and then this one")
	}
	if exists(h.key(p.vps, "")) { // then the folder is from a try that was cut off, and nobody has used it
		return nil
	}
	left, err := os.ReadDir(h.folder(p.vps))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || len(left) > 0 {
		return fmt.Errorf("There are files in %s that no installation here has left behind, perhaps the disk of an earlier VPS. Move away what you still need, and delete the rest. The command delete %s also deletes them", h.folder(p.vps), p.vps)
	}
	return nil
}
