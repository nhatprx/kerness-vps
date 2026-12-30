package terminal

import (
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	getConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
)

// endings are the ways in which somebody ends a program from outside. Go calls it SIGTERM when the window closes.
var endings = []os.Signal{os.Interrupt, syscall.SIGTERM}

// setUp reports whether the window understands colors.
func (s *Screen) setUp() bool {
	out, in := windows.Handle(os.Stdout.Fd()), windows.Handle(os.Stdin.Fd())
	var outMode, inMode uint32
	if windows.GetConsoleMode(out, &outMode) != nil {
		return false
	}
	const colors = windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if windows.SetConsoleMode(out, outMode|colors) != nil {
		return false
	}
	// PowerShell uses the same window, and may set it back.
	s.prepare = func() { _ = windows.SetConsoleMode(out, outMode|colors) }
	s.restore = func() { _ = windows.SetConsoleMode(out, outMode) }
	if windows.GetConsoleMode(in, &inMode) == nil {
		// In the older window, a click selects text and holds the program until a key is pressed.
		_ = windows.SetConsoleMode(in, inMode&^windows.ENABLE_QUICK_EDIT_MODE|windows.ENABLE_EXTENDED_FLAGS)
		s.restore = func() {
			_ = windows.SetConsoleMode(in, inMode|windows.ENABLE_EXTENDED_FLAGS)
			_ = windows.SetConsoleMode(out, outMode)
		}
	}
	return true
}

// ownsWindow is true after a double click, for example. In the window of a shell, the shell is there too.
func ownsWindow() bool {
	var programs [2]uint32
	n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&programs[0])), uintptr(len(programs)))
	return n == 1
}

// discard throws away what was typed and not read yet.
func discard(in int) { _ = windows.FlushConsoleInputBuffer(windows.Handle(in)) }

// quiet hides what somebody types while the program works. Ctrl+C still ends it.
func quiet(in int) (func() error, error) {
	var before uint32
	if err := windows.GetConsoleMode(windows.Handle(in), &before); err != nil {
		return nil, err
	}
	return func() error { return windows.SetConsoleMode(windows.Handle(in), before) },
		windows.SetConsoleMode(windows.Handle(in), before&^windows.ENABLE_ECHO_INPUT)
}

// comesMore is about the rest of a key that sends several characters. Windows gives them all at once.
func comesMore(int, time.Duration) bool { return false }
