package elevate

import (
	"errors"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// IsNeeded is false once the program has the rights.
func IsNeeded() bool { return !windows.GetCurrentProcessToken().IsElevated() }

// NewFolder is for a program that runs from there and then is deleted. With administrator rights it is where only
// administrators can write: every program of a person can change what is in his temporary files.
func NewFolder(name string) (string, error) {
	return newFolder(name, IsNeeded(), func() (string, error) { return windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0) })
}

func newFolder(name string, isPerson bool, programFiles func() (string, error)) (string, error) {
	if isPerson {
		return os.MkdirTemp("", name)
	}
	folder, err := programFiles()
	if err != nil {
		return "", err
	}
	return os.MkdirTemp(folder, name)
}

const withRights = "runas"

// Again starts this program once more, with the administrator prompt. The caller has to end.
func Again() error {
	process, err := start(withRights, os.Args[1:], windows.SW_SHOWNORMAL)
	if err == nil {
		windows.CloseHandle(process)
	}
	return err
}

// AndWait runs this program once more with administrator rights, in a window of its own, and returns its exit code.
// Without args it gets the ones of this program.
func AndWait(args ...string) (code int, err error) {
	if len(args) == 0 {
		args = os.Args[1:]
	}
	return wait(start(withRights, args, windows.SW_SHOWNORMAL))
}

func wait(process windows.Handle, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(process)
	if _, err := windows.WaitForSingleObject(process, windows.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	err = windows.GetExitCodeProcess(process, &code)
	return int(code), err
}

var shellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// executeInfo is the SHELLEXECUTEINFOW of Windows.
type executeInfo struct {
	size, mask               uint32
	window                   windows.Handle
	verb, file, args, folder *uint16
	show                     int32
	instance                 windows.Handle
	list                     uintptr
	class                    *uint16
	key                      windows.Handle
	hotKey                   uint32
	icon, process            windows.Handle
}

const (
	keepProcess = 0x40  // SEE_MASK_NOCLOSEPROCESS: gives back the process
	noAsync     = 0x100 // SEE_MASK_NOASYNC: this program may end right afterwards
	noUI        = 0x400 // SEE_MASK_FLAG_NO_UI: errors come back here instead of in a window
)

func start(verb string, args []string, show int32) (windows.Handle, error) {
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	info := executeInfo{mask: keepProcess | noAsync | noUI, show: show}
	info.size = uint32(unsafe.Sizeof(info))
	info.verb, _ = windows.UTF16PtrFromString(verb)
	if info.file, err = windows.UTF16PtrFromString(self); err != nil {
		return 0, err
	}
	if info.args, err = windows.UTF16PtrFromString(windows.ComposeCommandLine(args)); err != nil {
		return 0, err
	}
	// Some handlers of Windows need COM, which belongs to a thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	if ok, _, err := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 0, err
	}
	if info.process == 0 { // it was handed to something that runs already
		return 0, errors.New("Windows does not say how it went")
	}
	return info.process, nil
}
