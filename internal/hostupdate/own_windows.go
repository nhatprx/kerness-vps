package hostupdate

import (
	"os"

	"golang.org/x/sys/windows"
)

// OpenSelf keeps the file of this program as it is until it is closed: nobody can change, rename or replace it. An installer
// with administrator rights copies itself to where only administrators may write, and it may run in a folder where others can
// write too. So it opens itself before anything else, and copies what it has open.
func OpenSelf() (*os.File, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return openAlone(path)
}

func openAlone(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var handle windows.Handle
	err = patiently(func() (err error) {
		handle, err = windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		return err
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}
