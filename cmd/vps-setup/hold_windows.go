package main

import (
	"errors"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lockFile is in Program Files, where only administrators can make a file.
const lockFile = product + " setup.lock"

// hold opens a file that nobody else can open at the same time. Windows closes and deletes it when this program ends, however
// that happens. After a power cut the file can stay, so others may not even read it: whoever has it open would be in the way.
func (in installer) hold() (unlock func(), err error) {
	if !in.pc.isElevated() { // so it changes nothing here
		return func() {}, nil
	}
	name, err := windows.UTF16PtrFromString(filepath.Join(in.pc.programFiles, lockFile))
	if err != nil {
		return nil, err
	}
	rights, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;BA)(A;;FA;;;SY)")
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: rights}
	var file windows.Handle
	for try := 0; ; try++ {
		file, err = windows.CreateFile(name, windows.GENERIC_WRITE|windows.DELETE, 0, &attributes, windows.OPEN_ALWAYS,
			windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_FLAG_DELETE_ON_CLOSE|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err == nil {
			break
		}
		// Access is denied while the file of the one before is on its way out, and always for tests without these rights.
		isBusy := errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
		if isBusy && try < 5 { // a virus scanner looks at new files for a moment
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if isBusy {
			err = errBusy
		}
		return nil, err
	}
	isOpen := true
	return func() {
		if isOpen {
			isOpen = false
			_ = windows.CloseHandle(file)
		}
	}, nil
}
