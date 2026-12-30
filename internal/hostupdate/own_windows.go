package hostupdate

import (
	"errors"
	"fmt"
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
	file, err := openAlone(path)
	if err != nil {
		return nil, err
	}
	if err := isThisProgram(file); err != nil {
		file.Close()
		return nil, fmt.Errorf("Another program has taken the place of this one, %s. So nothing was installed. Download it again, and look for malware on this PC (%w)", path, err)
	}
	return file, nil
}

// isThisProgram is about somebody who has renamed this program since it started, and put another one in its place. Windows
// names a program that runs by where its file is now. That file is held while Windows is asked a second time, or it could
// be exchanged in between as well.
func isThisProgram(file *os.File) error {
	path, err := imagePath()
	if err != nil {
		return err
	}
	image, err := openAlone(path)
	if err != nil {
		return err
	}
	defer image.Close()
	again, err := imagePath()
	if err != nil {
		return err
	}
	this, err1 := file.Stat()
	running, err2 := image.Stat()
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if again != path || !os.SameFile(this, running) {
		return errors.New("this one is now " + again)
	}
	return nil
}

func imagePath() (string, error) {
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(windows.CurrentProcess(), 0, &name[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(name[:size]), nil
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
