package hostupdate

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// lock holds until unlock is called or this program ends. Nobody else can open the file until then.
func lock(path string) (unlock func(), err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	file, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = windows.CloseHandle(file) }, nil
}

// flush writes everything to the disks that these files are on. It needs administrator rights, which the updater has.
func flush(paths []string) {
	done := map[string]bool{}
	for _, path := range paths {
		if volume := filepath.VolumeName(path); !done[volume] {
			done[volume] = true
			_ = flushVolume(volume)
		}
	}
}

func flushVolume(volume string) error {
	name, err := windows.UTF16PtrFromString(`\\.\` + volume)
	if err != nil {
		return err
	}
	disk, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(disk)
	return windows.FlushFileBuffers(disk)
}
