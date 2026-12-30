package hostkey

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"vps-control/internal/elevate"
)

// purpose is mixed into the seal, so that no other program opens it by accident.
var purpose = []byte("vps-control host key v1")

// seal ties the key to this Windows: a copy of the file, or of the whole disk without its registry, opens nowhere else. Every
// program on this PC could open it, so the rights of the file are what keeps others out.
func seal(text []byte) ([]byte, error) {
	return protect(text, func(in, extra, out *windows.DataBlob) error {
		return windows.CryptProtectData(in, nil, extra, 0, nil, windows.CRYPTPROTECT_LOCAL_MACHINE|windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

func unseal(sealed []byte) ([]byte, error) {
	return protect(sealed, func(in, extra, out *windows.DataBlob) error {
		return windows.CryptUnprotectData(in, nil, extra, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

func protect(content []byte, work func(in, extra, out *windows.DataBlob) error) ([]byte, error) {
	if len(content) == 0 {
		return nil, errors.New("there is nothing in it")
	}
	in := windows.DataBlob{Size: uint32(len(content)), Data: &content[0]}
	extra := windows.DataBlob{Size: uint32(len(purpose)), Data: &purpose[0]}
	var out windows.DataBlob
	if err := work(&in, &extra, &out); err != nil {
		return nil, err
	}
	result := unsafe.Slice(out.Data, out.Size)
	copied := append([]byte{}, result...)
	clear(result)
	_, err := windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return copied, err
}

// quiet keeps Windows from opening a window about a drive without a disk, from now on.
func quiet() {
	before := windows.SetErrorMode(windows.SEM_FAILCRITICALERRORS)
	windows.SetErrorMode(before | windows.SEM_FAILCRITICALERRORS | windows.SEM_NOOPENFILEERRORBOX)
}

// isLocal is false for the network: another computer must not learn who is signed in here, and may never answer.
func isLocal(place string) bool {
	volume := filepath.VolumeName(place)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(place) {
		return false
	}
	return isDrive(volume + `\`)
}

func isDrive(root string) bool {
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return false
	}
	switch windows.GetDriveType(name) {
	case windows.DRIVE_REMOVABLE, windows.DRIVE_FIXED, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
		return true
	}
	return false
}

// Spares are the folders in which a spare key can be: the root of every drive of this PC.
func Spares() (places []string) {
	drives, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	for i := range 26 {
		if root := string(rune('A'+i)) + `:\`; drives&(1<<i) != 0 && isDrive(root) {
			places = append(places, root)
		}
	}
	return places
}

func isInUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// rights are those of a file or a folder. more adds to who may use it.
func rights(more string) (*windows.SecurityAttributes, error) {
	text := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" + more
	if token := windows.GetCurrentProcessToken(); !token.IsElevated() { // only in tests
		me, err := me()
		if err != nil {
			return nil, err
		}
		text += me
	}
	list, err := windows.SecurityDescriptorFromString(text)
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: list}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	return &attributes, nil
}

func me() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return "(A;OICI;FA;;;" + user.User.Sid.String() + ")", nil
}

func makeFolder(path string) error {
	attributes, err := rights("")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, attributes); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	if info, err := os.Lstat(path); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", path)
	}
	return nil
}

const agentService = "vps-agent" // it runs with an account of its own

// create makes a new file with its rights. In the folder of the agent, everybody could read it without them.
func (s Store) create(path string, who audience) (*os.File, error) {
	more, agent := "", elevate.ServiceSID(agentService)
	switch who {
	case agentTakes:
		more = "(A;;FRSD;;;" + agent + ")"
	case agentWrites:
		more = "(A;;FRFW;;;" + agent + ")"
	case forPerson:
		var err error
		if more, err = me(); err != nil {
			return nil, err
		}
	}
	attributes, err := rights(more)
	if err != nil {
		return nil, err
	}
	return open(path, windows.GENERIC_WRITE, 0, attributes, windows.CREATE_NEW)
}

func openPlain(path string) (*os.File, error) {
	file, err := open(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	handle := windows.Handle(file.Fd())
	if kind, err := windows.GetFileType(handle); err != nil || kind != windows.FILE_TYPE_DISK {
		file.Close()
		return nil, notPlain(path)
	}
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		file.Close()
		return nil, notPlain(path)
	}
	return file, nil
}

// open follows no link.
func open(path string, access, share uint32, attributes *windows.SecurityAttributes, how uint32) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, access, share, attributes, how, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// NTFS keeps its folders right by itself, and other drives cannot be asked for it.
func syncFolder(string) error { return nil }

func tryLock(path string) (unlock func(), err error) {
	file, err := open(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, errLocked
	}
	if err != nil {
		return nil, err
	}
	return func() { file.Close() }, nil
}
