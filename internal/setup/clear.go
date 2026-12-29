package setup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// DiskFile is the disk of the VPS, in the folder of its virtual machine. setup.ps1 names it too.
const DiskFile = "disk.vhdx"

// AddressFile is in the folder of the keys as soon as the VPS runs.
const AddressFile = "address"

// ClearFailedTry makes room for a new VPS at next. The last try was at last, which may be on another drive. It never got
// to the end if its keys are there without an address. Any other disk is a VPS that somebody may have used, also when
// setup did not finish its work on Windows afterwards.
func ClearFailedTry(name, last, next, keys string) error {
	if exists(keys) && !exists(filepath.Join(keys, AddressFile)) {
		if err := os.RemoveAll(last); err != nil {
			return err
		}
	}
	if disk := filepath.Join(next, DiskFile); exists(disk) {
		return fmt.Errorf("Hyper-V has no virtual machine called %s, but the disk of one is still in the folder below. Setup does not touch it, because your data may be in there. "+
			"If you renamed the virtual machine, give it its old name again. If you do not need the data, delete this folder and try again:\n  %s", name, next)
	}
	return errors.Join(os.RemoveAll(next), os.RemoveAll(keys))
}

// These folders hold keys for a moment.
const (
	seedFolder  = "seed-"
	AgentFolder = "agent-"
)

// ClearTemporary deletes what setup left in dir when it was cut off, for example by a power cut.
func ClearTemporary(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		isOurs := strings.HasPrefix(entry.Name(), seedFolder) || strings.HasPrefix(entry.Name(), AgentFolder)
		if isOurs && entry.IsDir() && !exists(filepath.Join(path, DiskFile)) { // a VPS for trying out may have such a name
			err = errors.Join(err, os.RemoveAll(path))
		}
	}
	return err
}

// exists is also true when Windows does not say, so that nothing is deleted by mistake.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
