package terminal

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	getConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	getConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	getClassName          = windows.NewLazySystemDLL("user32.dll").NewProc("GetClassNameW")
)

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
	if !isWindowsTerminal() {
		s.signs = classic
	}
	return true
}

// isWindowsTerminal is about fonts: Windows Terminal finds a missing character in another one.
func isWindowsTerminal() bool {
	if os.Getenv("WT_SESSION") != "" {
		return true
	}
	// Started with a double click, the program is not told. But then its own window is only a stand-in.
	window, _, _ := getConsoleWindow.Call()
	var name [64]uint16
	n, _, _ := getClassName.Call(window, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	return n > 0 && windows.UTF16ToString(name[:n]) == "PseudoConsoleWindow"
}

// ownsWindow is true after a double click, for example. In the window of a shell, the shell is there too.
func ownsWindow() bool {
	var programs [2]uint32
	n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&programs[0])), uintptr(len(programs)))
	return n == 1
}

// discard throws away what was typed and not read yet.
func discard(in int) { _ = windows.FlushConsoleInputBuffer(windows.Handle(in)) }
