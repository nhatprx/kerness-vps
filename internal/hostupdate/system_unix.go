//go:build unix

package hostupdate

import (
	"errors"
	"os"
	"syscall"

	"vps-control/internal/disk"
)

// lock holds until unlock is called or this program ends.
func lock(path string) (unlock func(), err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = ErrBusy
		}
		return nil, err
	}
	return func() { file.Close() }, nil
}

func flush([]string) { _ = disk.Sync() }
