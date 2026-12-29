package setup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// DiskFile is the disk of the VPS, in the folder of its virtual machine. setup.ps1 names it too.
const DiskFile = "disk.vhdx"

// ClearFailedTry makes room for a new VPS at next. The last try was at last, which may be on another drive. Its keys are
// only there while it is not complete: without them, and anywhere else, a disk is a VPS that somebody used.
func ClearFailedTry(name, last, next, keys string) error {
	if exists(keys) {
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

// exists is also true when Windows does not say, so that nothing is deleted by mistake.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
